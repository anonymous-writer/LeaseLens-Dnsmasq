#!/usr/bin/env bash
# Download IEEE MA-L, MA-M and MA-S public listings and build one LeaseLens-compatible TXT file.
# Run as the normal LeaseLens service user (e.g. pi), not with sudo.
set -Eeuo pipefail

if [[ "${EUID}" -eq 0 ]]; then
  echo "Bitte dieses Script als normaler Benutzer (z. B. pi) ausführen, nicht mit sudo." >&2
  exit 1
fi

command -v curl >/dev/null 2>&1 || { echo "curl fehlt. Installiere es mit: sudo apt install curl" >&2; exit 1; }
command -v python3 >/dev/null 2>&1 || { echo "python3 fehlt." >&2; exit 1; }

TARGET_DIR="${OUI_DATABASE_DIR:-${HOME}/.local/share/leaselens/ieee}"
TARGET_FILE="${OUI_DATABASE_FILE:-${TARGET_DIR}/oui.txt}"
mkdir -p "$(dirname "$TARGET_FILE")"
WORK_DIR="$(mktemp -d "${TMPDIR:-/tmp}/leaselens-oui.XXXXXX")"
trap 'rm -rf "$WORK_DIR"' EXIT

BASE_URL="https://standards-oui.ieee.org"
UA="LeaseLens-Dnsmasq IEEE database updater (local admin tool)"

echo "Lade offizielle IEEE MA-L, MA-M und MA-S Listen ..."
curl --fail --location --silent --show-error --retry 2 --retry-delay 2 -A "$UA" \
  "$BASE_URL/oui/oui.csv" -o "$WORK_DIR/ma-l.csv"
curl --fail --location --silent --show-error --retry 2 --retry-delay 2 -A "$UA" \
  "$BASE_URL/oui28/mam.csv" -o "$WORK_DIR/ma-m.csv"
curl --fail --location --silent --show-error --retry 2 --retry-delay 2 -A "$UA" \
  "$BASE_URL/oui36/oui36.csv" -o "$WORK_DIR/ma-s.csv"

TARGET_TMP="$(mktemp "$(dirname "$TARGET_FILE")/.oui.txt.XXXXXX")"
trap 'rm -rf "$WORK_DIR"; rm -f "${TARGET_TMP:-}"' EXIT

python3 - "$WORK_DIR/ma-l.csv" "$WORK_DIR/ma-m.csv" "$WORK_DIR/ma-s.csv" "$TARGET_TMP" <<'PY'
import csv
import re
import sys
from datetime import datetime, timezone
from pathlib import Path

sources = sys.argv[1:4]
out = Path(sys.argv[4])
records = {}
expected_lengths = {6, 7, 9}

for source in sources:
    with open(source, newline='', encoding='utf-8-sig') as handle:
        reader = csv.DictReader(handle)
        if not reader.fieldnames:
            raise SystemExit(f"Ungültige IEEE-CSV-Datei: {source}")
        # IEEE headers: Registry, Assignment, Organization Name, Organization Address
        required = {"Assignment", "Organization Name"}
        if not required.issubset(set(reader.fieldnames)):
            raise SystemExit(f"Unerwartete CSV-Spalten in {source}: {reader.fieldnames}")
        for row in reader:
            prefix = re.sub(r"[^0-9A-Fa-f]", "", row.get("Assignment", "")).upper()
            vendor = (row.get("Organization Name") or "").strip()
            if len(prefix) not in expected_lengths or not re.fullmatch(r"[0-9A-F]+", prefix):
                continue
            if vendor:
                records[prefix] = vendor

if len(records) < 10000:
    raise SystemExit(f"Zu wenige gültige IEEE-Zuordnungen ({len(records)}); bestehende Datei bleibt erhalten.")

with out.open("w", encoding="utf-8", newline="\n") as handle:
    handle.write("# LeaseLens-Dnsmasq IEEE MA-L / MA-M / MA-S database\n")
    handle.write("# Source: https://standards-oui.ieee.org/\n")
    handle.write(f"# Downloaded: {datetime.now(timezone.utc).isoformat()}\n")
    handle.write(f"# Assignments: {len(records)}\n")
    for prefix in sorted(records):
        handle.write(f"{prefix} (hex) {records[prefix]}\n")

print(f"Erstellt: {out} ({len(records)} Herstellerzuordnungen)")
PY

# Replace only after all three downloads and validation have succeeded.
chmod 0644 "$TARGET_TMP"
if [[ -f "$TARGET_FILE" ]] && cmp -s "$TARGET_TMP" "$TARGET_FILE"; then
  echo "Datenbank ist bereits aktuell; keine Änderung erforderlich."
else
  mv -f "$TARGET_TMP" "$TARGET_FILE"
  echo "IEEE-Datenbank erfolgreich aktualisiert: $TARGET_FILE"
fi

echo "Letzte Aktualisierung: $(date '+%Y-%m-%d %H:%M:%S %Z')"
echo "Prüfe Espressif-Präfix 98A316:"
grep -i '^98A316 ' "$TARGET_FILE" || echo "98A316 ist in den geladenen IEEE-Listen nicht enthalten."
