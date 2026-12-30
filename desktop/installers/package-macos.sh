#!/usr/bin/env bash
set -euo pipefail
# Usage: package-macos.sh /path/to/server /path/to/output.dmg
binary="$(cd "$(dirname "$1")" && pwd)/$(basename "$1")"
output="$2"
version="${FUSION_PACKAGE_VERSION:-0.2.0}"
version="${version#v}"
version="${version%%-*}"
here="$(cd "$(dirname "$0")" && pwd)"
stage="$(mktemp -d)"
trap 'rm -rf "$stage"' EXIT
app="$stage/Fusion Photos.app"
mkdir -p "$app/Contents/MacOS"
cp "$binary" "$app/Contents/MacOS/fusion-photos-server"
cp "$here/macos-launcher.sh" "$app/Contents/MacOS/FusionPhotos"
chmod +x "$app/Contents/MacOS/"*
cat > "$app/Contents/Info.plist" <<'PLIST'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>CFBundleName</key><string>Fusion Photos</string>
  <key>CFBundleDisplayName</key><string>Fusion Photos</string>
  <key>CFBundleIdentifier</key><string>com.fusionphotos.desktop</string>
  <key>CFBundleExecutable</key><string>FusionPhotos</string>
  <key>CFBundlePackageType</key><string>APPL</string>
  <key>CFBundleShortVersionString</key><string>1.0</string>
  <key>CFBundleVersion</key><string>1</string>
  <key>LSMinimumSystemVersion</key><string>12.0</string>
</dict></plist>
PLIST
plutil -replace CFBundleShortVersionString -string "$version" "$app/Contents/Info.plist"
plutil -replace CFBundleVersion -string "$version" "$app/Contents/Info.plist"
# Ad-hoc signing makes a locally built bundle executable on Apple Silicon.
# Distribution outside the Mac App Store needs Developer ID signing and notarization.
codesign --force --sign - "$app/Contents/MacOS/fusion-photos-server"
codesign --force --sign - "$app"
ln -s /Applications "$stage/Applications"
hdiutil create -ov -volname "Fusion Photos" -srcfolder "$stage" -format UDZO "$output"
