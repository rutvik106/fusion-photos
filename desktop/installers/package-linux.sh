#!/usr/bin/env bash
set -euo pipefail
# Usage: package-linux.sh /path/to/server amd64|arm64 /path/to/output.deb
binary="$1"
arch="$2"
output="$3"
version="${FUSION_PACKAGE_VERSION:-0.2.0}"
version="${version#v}"
here="$(cd "$(dirname "$0")" && pwd)"
stage="$(mktemp -d)"
trap 'rm -rf "$stage"' EXIT
mkdir -p "$stage/DEBIAN" "$stage/usr/bin" "$stage/usr/share/applications"
install -m755 "$binary" "$stage/usr/bin/fusion-photos-server"
install -m755 "$here/linux-launcher.sh" "$stage/usr/bin/fusion-photos"
cat > "$stage/DEBIAN/control" <<CONTROL
Package: fusion-photos
Version: $version
Architecture: $arch
Maintainer: Fusion Photos
Depends: systemd, curl, xdg-utils
Section: utils
Priority: optional
Description: Self-hosted Fusion Photos server and web library
CONTROL
cat > "$stage/usr/share/applications/fusion-photos.desktop" <<'DESKTOP'
[Desktop Entry]
Type=Application
Name=Fusion Photos
Comment=Open your personal photo archive
Exec=/usr/bin/fusion-photos
Icon=folder-pictures
Terminal=false
Categories=Graphics;Photography;
DESKTOP
dpkg-deb --root-owner-group --build "$stage" "$output"
