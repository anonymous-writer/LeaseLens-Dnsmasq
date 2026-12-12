# LeaseLens-Dnsmasq

**A lightweight network dashboard for dnsmasq DHCP leases, written in Go.**

<p align="center">
  <img src="https://raw.githubusercontent.com/anonymous-writer/LeaseLens-Dnsmasq/main/docs/LeaseLens-Statusicons/LeaseLens-Dnsmasq%20Network%20Dashboard.png" alt="LeaseLens-Dnsmasq Network Dashboard" width="65%">
</p>

<p align="center">
  <a href="https://github.com/anonymous-writer/LeaseLens-Dnsmasq">
    <img src="https://img.shields.io/badge/GitHub-Repository-181717?logo=github" alt="GitHub Repository">
  </a>
  <a href="https://hub.docker.com/r/1968michael1968/leaselens-dnsmasq">
    <img src="https://img.shields.io/badge/Docker%20Hub-Image-2496ED?logo=docker&logoColor=white" alt="Docker Hub">
  </a>
</p>

LeaseLens provides a web-based overview of your network devices and DHCP leases. Identify devices, monitor their availability and manage known devices from one central interface.

## Features

- **DHCP monitoring:** Searchable and sortable IPv4/IPv6 lease overview.
- **Device discovery:** Detects new devices and remembers acknowledged devices.
- **Reachability checks:** HTTP/HTTPS and ping status indicators.
- **Manufacturer lookup:** Local IEEE OUI database with support for custom database files.
- **Manual manufacturer editing:** Save custom manufacturer names and restore automatic detection.
- **Device details:** Hostname, IP and MAC addresses, DHCP reservation status, lease expiry and web interface links.
- **DHCP reservations:** Detects configured reservations using the optional dnsmasq hosts file.
- **Database support:** SQLite by default, with optional PostgreSQL.
- **Persistent settings:** Stores dashboard preferences and device information.
- **Multilingual interface:** English, German, Spanish and Russian.
- **Dark and light themes:** Responsive interface for desktop and mobile.

## Screenshots

<p align="center">
  <img src="https://raw.githubusercontent.com/anonymous-writer/leaselens-dnsmasq/main/docs/screenshot1.png" alt="LeaseLens dashboard" width="85%">
</p>

<p align="center">
  <img src="https://raw.githubusercontent.com/anonymous-writer/leaselens-dnsmasq/main/docs/screenshot2.png" alt="LeaseLens device overview" width="85%">
</p>

<p align="center">
  <img src="https://raw.githubusercontent.com/anonymous-writer/leaselens-dnsmasq/main/docs/screenshot3.png" alt="LeaseLens device details" width="85%">
</p>

## Quick Start

```bash
mkdir -p data

docker run -d \
  --name leaselens-dnsmasq \
  --restart unless-stopped \
  --network host \
  -e PORT=3008 \
  -v /var/lib/dnsmasq:/var/lib/dnsmasq:ro \
  -v ./data:/data \
  ghcr.io/anonymous-writer/leaselens-dnsmasq:latest
```

Open the dashboard:

`http://<your-server-ip>:3008`

Host networking allows LeaseLens to check devices on your local network. Do not use `-p` with host networking.

## Configuration

By default, LeaseLens reads:

- `/var/lib/dnsmasq/dnsmasq.leases`
- `/var/lib/dnsmasq/dnsmasq.dhcphosts` (optional)

Persistent application data is stored in `/data`.

| Variable | Description |
|---|---|
| `PORT` | Web server port |
| `HOST` | Listening address |
| `DNSMASQ_LEASES_FILE` | DHCP lease file |
| `DNSMASQ_HOSTS_FILE` | Optional DHCP hosts file |
| `OUI_DATABASE_FILE` | Custom IEEE manufacturer database |
| `KNOWN_MACS_FILE` | Remembered-device list |
| `LOG_LEVEL` | `DEBUG`, `INFO`, `WARN` or `ERROR` |

A YAML configuration file can also be supplied using `CONFIG_FILE`.

## Docker Image

The current release images are published to GitHub Container Registry (GHCR) for:

- `linux/amd64`
- `linux/arm64`

Stable releases use version tags and `latest`. The `go-beta` tag follows pre-releases.

**Note:** The GitHub release workflow publishes to GHCR. Docker Hub images are managed separately.

## Security

LeaseLens runs as a non-root user inside the container.

The API does not provide authentication. Keep the application on a trusted network and do not expose it directly to the public internet.

## Project Links

- [GitHub Repository & Documentation](https://github.com/anonymous-writer/LeaseLens-Dnsmasq)
- [GitHub Releases](https://github.com/anonymous-writer/LeaseLens-Dnsmasq/releases)
- [Docker Hub – LeaseLens-Dnsmasq](https://hub.docker.com/r/1968michael1968/leaselens-dnsmasq)
- [GitHub Container Registry (GHCR)](https://github.com/anonymous-writer/leaselens-dnsmasq/pkgs/container/leaselens-dnsmasq)

## License

This project is licensed under the MIT License. See the [LICENSE](https://github.com/anonymous-writer/LeaseLens-Dnsmasq/blob/main/LICENSE) file for details.
