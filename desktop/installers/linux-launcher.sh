#!/bin/sh
set -eu
# If a server was installed manually, open that existing library.
if curl -fsS --max-time 1 http://localhost:8080/v1/server/info 2>/dev/null | grep -q '"setupCompleted"'; then
    xdg-open http://localhost:8080
    exit 0
fi
data="${XDG_CONFIG_HOME:-$HOME/.config}/fusion-photos"
units="${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user"
mkdir -p "$data" "$units"
cat > "$units/fusion-photos.service" <<'UNIT'
[Unit]
Description=Fusion Photos
[Service]
ExecStart=/usr/bin/fusion-photos-server
Restart=on-failure
RestartSec=5
[Install]
WantedBy=default.target
UNIT
systemctl --user daemon-reload
systemctl --user enable --now fusion-photos.service
for _ in $(seq 1 30); do
    if curl -fsS --max-time 1 http://localhost:8080/v1/server/info 2>/dev/null | grep -q '"setupCompleted"'; then
        xdg-open http://localhost:8080
        exit 0
    fi
    sleep 1
done
message="Fusion Photos could not start. Check port 8080 and the user service logs."
if command -v zenity >/dev/null 2>&1; then zenity --error --text="$message"; fi
printf '%s\n' "$message" >&2
exit 1
