package app

// HTTP handlers for the web interface and JSON API.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os/exec"
	"strings"
	"time"
)

// newHTTPHandler wires the page, static assets, and API endpoints together.
func newHTTPHandler(cfg Config, db *sql.DB, known *KnownMACs, tmpl *template.Template, staticFS fs.FS, dnsmasqVersion string, nativeBuild bool) http.Handler {
	mux := http.NewServeMux()
	enableLeaseRelease := nativeBuild && validInterfaceName(cfg.DHCPInterface)
	mux.HandleFunc("/api/version", versionStatusHandler(cfg))
	mux.HandleFunc("/", homeHandler(cfg, tmpl, dnsmasqVersion, enableLeaseRelease))
	mux.Handle("/static/", http.StripPrefix("/static/", http.FileServer(http.FS(staticFS))))
	mux.HandleFunc("/known-macs", knownMACsHandler(cfg, known))
	mux.HandleFunc("/device-vendor", deviceVendorHandler(db))
	mux.HandleFunc("/leases", leasesHandler(cfg, db, known))
	mux.HandleFunc("/dhcp-events", dhcpEventsHandler(db))
	mux.Handle("/ui-settings", newUISettingsStore(db).handler())
	if enableLeaseRelease {
		mux.HandleFunc("/release-lease", releaseLeaseHandler(cfg))
	}
	if cfg.HTTPSecure {
		return httpsSecureProxyMiddleware(cfg, mux)
	}
	return mux
}

// httpsSecureProxyMiddleware only allows requests forwarded by the local trusted
// reverse proxy over HTTPS when HTTPS-secure mode is enabled. The shared token
// must be configured in both LeaseLens and the reverse proxy.
func httpsSecureProxyMiddleware(cfg Config, next http.Handler) http.Handler {
	manager := cfg.ProxyTokenManager
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		remoteHost, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
		if err != nil {
			remoteHost = strings.TrimSpace(r.RemoteAddr)
		}
		remoteIP := net.ParseIP(strings.Trim(remoteHost, "[]"))
		trustedLocal := remoteIP != nil && remoteIP.IsLoopback()
		providedToken := r.Header.Get("X-LeaseLens-Proxy-Token")
		tokenOK := manager != nil && manager.Valid(providedToken, time.Now())
		protoOK := strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
		if !trustedLocal || !tokenOK || !protoOK {
			http.Error(w, "HTTPS access through the trusted reverse proxy is required", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func versionStatusHandler(cfg Config) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		type result struct {
			Version       string `json:"version"`
			LatestVersion string `json:"latestVersion,omitempty"`
			Repository    string `json:"repository"`
			ReleaseURL    string `json:"releaseUrl,omitempty"`
			UpdatedAt     string `json:"updatedAt,omitempty"`
			RunURL        string `json:"runUrl,omitempty"`
		}
		out := result{Version: cfg.AppVersion, Repository: strings.TrimRight(cfg.RepoURL, "/")}
		client := &http.Client{Timeout: 5 * time.Second}
		fetch := func(url string, dst any) error {
			req, _ := http.NewRequestWithContext(r.Context(), http.MethodGet, url, nil)
			req.Header.Set("Accept", "application/vnd.github+json")
			req.Header.Set("User-Agent", "LeaseLens")
			resp, err := client.Do(req)
			if err != nil {
				return err
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				return fmt.Errorf("GitHub HTTP %s", resp.Status)
			}
			return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(dst)
		}
		// Derive owner/repository from the configured GitHub repository URL.
		repoPath := strings.TrimPrefix(out.Repository, "https://github.com/")
		var release struct {
			TagName string `json:"tag_name"`
			HTMLURL string `json:"html_url"`
		}
		if repoPath != "" && fetch("https://api.github.com/repos/"+repoPath+"/releases/latest", &release) == nil {
			out.LatestVersion = release.TagName
			out.ReleaseURL = release.HTMLURL
		}
		var runs struct {
			WorkflowRuns []struct {
				HTMLURL    string `json:"html_url"`
				UpdatedAt  string `json:"updated_at"`
				Conclusion string `json:"conclusion"`
			} `json:"workflow_runs"`
		}
		if repoPath != "" && fetch("https://api.github.com/repos/"+repoPath+"/actions/runs?per_page=20", &runs) == nil {
			for _, run := range runs.WorkflowRuns {
				if run.Conclusion == "success" {
					out.UpdatedAt = run.UpdatedAt
					out.RunURL = run.HTMLURL
					break
				}
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(out)
	}
}

func homeHandler(cfg Config, tmpl *template.Template, dnsmasqVersion string, enableLeaseRelease bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		data := PageData{Version: cfg.AppVersion, ReleaseDate: cfg.ReleaseDate, RepoURL: cfg.RepoURL, SystemName: cfg.SystemName, DnsmasqVersion: dnsmasqVersion, EnableLeaseRelease: enableLeaseRelease, ShowDHCPEvents: true}
		if err := tmpl.Execute(w, data); err != nil {
			LogErrorf("cannot render home page: %v", err)
			http.Error(w, "template error", http.StatusInternalServerError)
		}
	}
}

// knownMACsHandler supports individual mark/unmark, reset, and bulk-marking
// currently detected and configured IPv4 DHCP reservations.
func knownMACsHandler(cfg Config, known *KnownMACs) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			LogWarnf("rejected non-POST request to /known-macs method=%s", r.Method)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			MAC    string `json:"mac"`
			Action string `json:"action"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body) != nil {
			LogWarnf("rejected invalid JSON request to /known-macs")
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}

		action := body.Action
		if action == "" {
			action = "mark"
		}
		var err error
		markedCount := 0
		var markedMACs []string
		switch action {
		case "mark":
			err = known.mark(body.MAC)
		case "unmark":
			err = known.unmark(body.MAC)
		case "reset":
			err = known.reset()
		case "mark-reservations":
			var leases []LeaseEntry
			leases, err = readLeaseEntries(cfg.LeasePath, cfg.HostsPath)
			if err == nil {
				macs := make([]string, 0, len(leases))
				for _, lease := range leases {
					mac := strings.TrimSpace(lease.MACAddress)
					if lease.StaticIP && macRE.MatchString(mac) {
						macs = append(macs, mac)
					}
				}
				markedCount, err = known.markMany(macs)
			}
		case "mark-all-ipv4-reservations":
			markedMACs, err = readIPv4ReservationMACs(cfg.HostsPath)
			if err != nil {
				LogErrorf("cannot read DHCP hosts file path=%s: %v", cfg.HostsPath, err)
				http.Error(w, "cannot read DHCP hosts file (check DNSMASQ_HOSTS_FILE and file permissions)", http.StatusInternalServerError)
				return
			}
			markedCount, err = known.markMany(markedMACs)
		default:
			LogWarnf("rejected unknown known-MAC action action=%q", action)
			http.Error(w, "invalid action", http.StatusBadRequest)
			return
		}
		if err != nil {
			LogErrorf("known-MAC action failed action=%s: %v", action, err)
			http.Error(w, "cannot save known MACs (check KNOWN_MACS_FILE permissions)", http.StatusInternalServerError)
			return
		}

		switch action {
		case "mark":
			LogInfof("device marked as known")
		case "unmark":
			LogInfof("device marked as new again; ntfy notification will be sent only on the next DHCP add/login event")
		case "reset":
			LogInfof("remembered-device list reset")
		case "mark-reservations":
			LogInfof("currently detected DHCP reservations processed for remembered-device list count=%d", markedCount)
		case "mark-all-ipv4-reservations":
			LogInfof("configured IPv4 DHCP reservations processed for remembered-device list count=%d", markedCount)
		}

		w.Header().Set("Content-Type", "application/json")
		if action == "mark-reservations" {
			if err := json.NewEncoder(w).Encode(map[string]any{"ok": true, "count": markedCount}); err != nil {
				LogDebugf("client disconnected while writing reservation action response: %v", err)
			}
			return
		}
		if action == "mark-all-ipv4-reservations" {
			if err := json.NewEncoder(w).Encode(map[string]any{"ok": true, "count": markedCount, "macs": markedMACs}); err != nil {
				LogDebugf("client disconnected while writing all-IPv4-reservations response: %v", err)
			}
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}
}

func leasesHandler(cfg Config, db *sql.DB, known *KnownMACs) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		leases, err := readLeases(cfg.LeasePath, cfg.HostsPath)
		if err != nil {
			LogErrorf("cannot read DHCP leases file path=%s: %v", cfg.LeasePath, err)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":"leases file unavailable"}`))
			return
		}
		overrides, err := loadDeviceVendorOverrides(db)
		if err != nil {
			LogErrorf("cannot load manufacturer overrides: %v", err)
			http.Error(w, "manufacturer data unavailable", http.StatusServiceUnavailable)
			return
		}
		for i := range leases {
			if override := overrides[strings.ToUpper(strings.TrimSpace(leases[i].MACAddress))]; override != "" {
				leases[i].Vendor = override
				leases[i].VendorOverride = true
			}
		}
		groups := readReservationGroups(cfg.HostsPath)
		for i := range leases {
			mac := strings.ToUpper(strings.TrimSpace(leases[i].MACAddress))
			leases[i].Group = groups[mac]
			ip := net.ParseIP(leases[i].IPAddress)
			// IPv6 entries without a valid MAC stay visible but are not labelled new.
			if ip != nil && ip.To4() == nil && !macRE.MatchString(mac) {
				leases[i].IsNew = false
				continue
			}
			isKnown, err := known.has(mac)
			if err != nil {
				LogErrorf("database: cannot check remembered device mac=%s: %v", mac, err)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"error":"device database unavailable"}`))
				return
			}
			leases[i].IsNew = !isKnown
		}
		if strings.TrimSpace(cfg.DHCPEventsPath) != "" {
			if err := importLegacyDHCPEvents(db, cfg.DHCPEventsPath); err != nil {
				LogWarnf("cannot import legacy DHCP events from %s: %v", cfg.DHCPEventsPath, err)
			} else {
				LogDebugf("database: legacy DHCP event log import checked path=%s", cfg.DHCPEventsPath)
			}
		}
		if err := pruneDHCPEvents(db, cfg.DHCPEventsMaxEntries); err != nil {
			LogWarnf("database: cannot enforce DHCP event retention limit: %v", err)
		}
		if err := applyDHCPEventStateFromDB(leases, db, time.Now()); err != nil {
			LogWarnf("database: cannot load DHCP event state: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		LogDebugf("served lease list count=%d", len(leases))
		if err := json.NewEncoder(w).Encode(map[string]any{"leases": leases}); err != nil {
			LogDebugf("client disconnected while writing leases response: %v", err)
		}
	}
}

// runDHCPRelease is a seam for tests; production always calls the fixed
// dhcp_release utility through non-interactive sudo.
var runDHCPRelease = func(ctx context.Context, iface, ip, mac, clientID string) ([]byte, error) {
	return exec.CommandContext(ctx, "sudo", "-n", "/usr/bin/dhcp_release", iface, ip, mac, clientID).CombinedOutput()
}

// releaseLeaseHandler uses dnsmasq-utils' dhcp_release utility rather than
// editing the lease file directly. The endpoint only exists in native builds
// with an explicitly configured DHCP interface.
func releaseLeaseHandler(cfg Config) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			IP  string `json:"ip"`
			MAC string `json:"mac"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&body); err != nil {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		ip := net.ParseIP(strings.TrimSpace(body.IP))
		mac := strings.ToUpper(strings.TrimSpace(body.MAC))
		if ip == nil || ip.To4() == nil || !macRE.MatchString(mac) {
			http.Error(w, "a valid IPv4 address and MAC address are required", http.StatusBadRequest)
			return
		}
		ipText := ip.To4().String()
		leases, err := readLeaseEntries(cfg.LeasePath, cfg.HostsPath)
		if err != nil {
			LogErrorf("cannot read DHCP leases before release: %v", err)
			http.Error(w, "cannot read DHCP lease file", http.StatusServiceUnavailable)
			return
		}
		var target *LeaseEntry
		for i := range leases {
			entry := &leases[i]
			parsed := net.ParseIP(entry.IPAddress)
			if parsed != nil && parsed.To4() != nil && parsed.To4().String() == ipText && strings.EqualFold(entry.MACAddress, mac) {
				target = entry
				break
			}
		}
		if target == nil {
			http.Error(w, "no matching IPv4 lease found; refresh the page and try again", http.StatusConflict)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		clientID := strings.TrimSpace(target.ClientID)
		if clientID == "" {
			clientID = "*"
		}
		output, err := runDHCPRelease(ctx, cfg.DHCPInterface, ipText, mac, clientID)
		if err != nil {
			LogErrorf("native IPv4 lease release failed interface=%s ip=%s mac=%s: %v output=%q", cfg.DHCPInterface, ipText, mac, err, strings.TrimSpace(string(output)))
			message := "could not release DHCP lease; install dnsmasq-utils and configure sudo permission for /usr/bin/dhcp_release"
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				message = "DHCP lease release timed out"
			}
			http.Error(w, message, http.StatusBadGateway)
			return
		}
		LogInfof("native IPv4 DHCP lease release requested interface=%s ip=%s mac=%s", cfg.DHCPInterface, ipText, mac)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintln(w, `{"ok":true}`)
	}
}

func validInterfaceName(value string) bool {
	if value == "" || len(value) > 15 {
		return false
	}
	for _, r := range value {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '.' || r == ':' || r == '-') {
			return false
		}
	}
	return true
}

// dhcpEventsHandler serves the recent DHCP event history from the configured database.
func dhcpEventsHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		rows, err := db.Query(`SELECT event_time, action, ip_address, mac, hostname FROM dhcp_events ORDER BY event_time DESC, id DESC LIMIT 100`)
		if err != nil {
			LogErrorf("cannot query DHCP event history: %v", err)
			http.Error(w, "DHCP event history unavailable", http.StatusServiceUnavailable)
			return
		}
		defer rows.Close()
		type event struct {
			Time     string `json:"time"`
			Action   string `json:"action"`
			IP       string `json:"ip"`
			MAC      string `json:"mac"`
			Hostname string `json:"hostname"`
		}
		result := make([]event, 0, 100)
		for rows.Next() {
			var e event
			if err := rows.Scan(&e.Time, &e.Action, &e.IP, &e.MAC, &e.Hostname); err != nil {
				LogErrorf("cannot scan DHCP event history: %v", err)
				http.Error(w, "DHCP event history unavailable", http.StatusInternalServerError)
				return
			}
			result = append(result, e)
		}
		if err := rows.Err(); err != nil {
			http.Error(w, "DHCP event history unavailable", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"events": result})
	}
}

// deviceVendorHandler persists a user-defined manufacturer override per MAC address.
// POST with a vendor name saves/updates; DELETE restores automatic IEEE lookup.
func deviceVendorHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		mac := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("mac")))
		if r.Method == http.MethodPost {
			var body struct {
				MAC    string `json:"mac"`
				Vendor string `json:"vendor"`
			}
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
				http.Error(w, "invalid request", http.StatusBadRequest)
				return
			}
			mac = strings.ToUpper(strings.TrimSpace(body.MAC))
			vendor := strings.TrimSpace(body.Vendor)
			if !macRE.MatchString(mac) || vendor == "" || len(vendor) > 120 {
				http.Error(w, "valid MAC address and manufacturer name (1-120 characters) are required", http.StatusBadRequest)
				return
			}
			_, err := db.Exec(adaptSQL(`INSERT INTO device_vendor_overrides(mac,vendor_name,updated_at) VALUES(?,?,CURRENT_TIMESTAMP) ON CONFLICT(mac) DO UPDATE SET vendor_name=EXCLUDED.vendor_name, updated_at=CURRENT_TIMESTAMP`), mac, vendor)
			if err != nil {
				LogErrorf("cannot save manufacturer override mac=%s: %v", mac, err)
				http.Error(w, "cannot save manufacturer", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}
		if r.Method == http.MethodDelete {
			if !macRE.MatchString(mac) {
				http.Error(w, "valid MAC address is required", http.StatusBadRequest)
				return
			}
			if _, err := db.Exec(adaptSQL(`DELETE FROM device_vendor_overrides WHERE mac=?`), mac); err != nil {
				LogErrorf("cannot reset manufacturer override mac=%s: %v", mac, err)
				http.Error(w, "cannot reset manufacturer", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func loadDeviceVendorOverrides(db *sql.DB) (map[string]string, error) {
	rows, err := db.Query(`SELECT mac, vendor_name FROM device_vendor_overrides`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[string]string)
	for rows.Next() {
		var mac, vendor string
		if err := rows.Scan(&mac, &vendor); err != nil {
			return nil, err
		}
		result[strings.ToUpper(strings.TrimSpace(mac))] = vendor
	}
	return result, rows.Err()
}
