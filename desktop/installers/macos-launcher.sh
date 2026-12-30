#!/bin/bash
# Runs as the signed-in Mac user so the server can access the user's drives.
set -euo pipefail
label=com.fusionphotos.desktop-server
service="gui/$(id -u)/$label"
data="$HOME/Library/Application Support/fusion-photos"
agent="$HOME/Library/LaunchAgents/$label.plist"
binary="$(cd "$(dirname "$0")" && pwd)/fusion-photos-server"
mkdir -p "$data" "$(dirname "$agent")"
fail() {
    /usr/bin/osascript -e 'display alert "Fusion Photos could not start" message "Check whether another application uses port 8080. Server logs are in Library/Application Support/fusion-photos."'
    exit 1
}
trap fail ERR

# Reuse a running server installed by an earlier manual setup.
if ! /bin/launchctl print "$service" >/dev/null 2>&1 &&
    /usr/bin/curl -fsS --max-time 1 http://localhost:8080/v1/server/info 2>/dev/null | /usr/bin/grep -q '"setupCompleted"'; then
    /usr/bin/open http://localhost:8080
    exit 0
fi

# Keep a stable executable path for the agent even if the app is launched from
# a downloaded disk image. Preserve existing server data across upgrades.
installed="$data/fusion-photos-server"
if ! /usr/bin/cmp -s "$binary" "$installed"; then
    /bin/launchctl bootout "$service" 2>/dev/null || true
    /bin/cp "$binary" "$installed.new"
    /bin/chmod 755 "$installed.new"
    /bin/mv -f "$installed.new" "$installed"
fi
if ! /bin/launchctl print "$service" >/dev/null 2>&1; then
    tmp="$(/usr/bin/mktemp "$agent.XXXXXX")"
    /usr/bin/plutil -create xml1 "$tmp"
    /usr/bin/plutil -insert Label -string "$label" "$tmp"
    /usr/bin/plutil -insert ProgramArguments -json '[]' "$tmp"
    /usr/bin/plutil -insert ProgramArguments.0 -string "$installed" "$tmp"
    /usr/bin/plutil -insert RunAtLoad -bool YES "$tmp"
    /usr/bin/plutil -insert KeepAlive -bool YES "$tmp"
    /usr/bin/plutil -insert StandardOutPath -string "$data/server.log" "$tmp"
    /usr/bin/plutil -insert StandardErrorPath -string "$data/server.log" "$tmp"
    /bin/mv -f "$tmp" "$agent"
    /bin/launchctl enable "$service"
    /bin/launchctl bootstrap "gui/$(id -u)" "$agent"
fi
for _ in {1..30}; do
    if /usr/bin/curl -fsS --max-time 1 http://localhost:8080/v1/server/info 2>/dev/null | /usr/bin/grep -q '"setupCompleted"'; then
        /usr/bin/open http://localhost:8080
        exit 0
    fi
    /bin/sleep 1
done
fail
