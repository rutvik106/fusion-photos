#!/usr/bin/env bash
set -euo pipefail
# Usage: package-windows-nsis.sh /path/to/server.exe amd64|arm64 /path/to/installer.exe
binary="$(cd "$(dirname "$1")" && pwd)/$(basename "$1")"
arch="$2"
output="$(cd "$(dirname "$3")" && pwd)/$(basename "$3")"
version="${FUSION_PACKAGE_VERSION:-0.2.0}"
version="${version#v}"
file_version="${version%%-*}.0"
here="$(cd "$(dirname "$0")" && pwd)"
case "$arch" in
    amd64|arm64) ;;
    *) echo "Unsupported Windows architecture: $arch" >&2; exit 1 ;;
esac
makensis -V2 "-DSERVER_BINARY=$binary" "-DOUTPUT_FILE=$output" "-DPACKAGE_ARCH=$arch" "-DPACKAGE_VERSION=$version" "-DPACKAGE_FILE_VERSION=$file_version" "$here/windows-fallback.nsi"
