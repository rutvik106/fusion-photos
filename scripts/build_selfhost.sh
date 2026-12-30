#!/usr/bin/env bash
# Build self-contained Fusion Photos binaries (Go API + embedded Web UI + SQLite)
# for macOS, Linux, and Windows. Uses host `go` (1.27+) if present, otherwise Docker `golang:1.27-alpine`.
#
# Usage:
#   ./scripts/build_selfhost.sh          # builds for current OS/arch into ./dist/
#   ./scripts/build_selfhost.sh --all    # builds darwin/arm64, darwin/amd64, linux/amd64, linux/arm64, windows/amd64, windows/arm64
set -euo pipefail

cd "$(dirname "$0")/.."
ROOT="$PWD"

if ! command -v node >/dev/null 2>&1 || ! command -v npm >/dev/null 2>&1; then
  echo "Error: Node.js (>= 20, 22 recommended) and npm are required to build the web UI." >&2
  echo "Install from https://nodejs.org/ and re-run this script." >&2
  exit 1
fi

if ! command -v go >/dev/null 2>&1 && ! command -v docker >/dev/null 2>&1; then
  echo "Error: Go 1.27+ or Docker is required to build the server binary." >&2
  echo "Install Go from https://go.dev/dl/ or Docker Desktop from https://www.docker.com/." >&2
  exit 1
fi

if command -v go >/dev/null 2>&1; then
  go_ver="$(go env GOVERSION 2>/dev/null || go version | awk '{print $3}')"
  if [[ "$go_ver" =~ ^go1\.([0-9]+) ]] && [ "${BASH_REMATCH[1]}" -lt 27 ]; then
    if command -v docker >/dev/null 2>&1; then
      echo "Note: Host Go ($go_ver) is older than required go1.27; falling back to Docker golang:1.27-alpine."
      USE_DOCKER=1
    else
      echo "Error: api/go.mod requires Go 1.27+, but found $go_ver." >&2
      echo "Upgrade Go from https://go.dev/dl/ or install Docker Desktop and re-run." >&2
      exit 1
    fi
  else
    USE_DOCKER=0
  fi
else
  USE_DOCKER=1
fi

echo "1) Building web client..."
(cd web && npm ci --no-audit --no-fund && npm run build)

WEBDIST="api/cmd/server/webdist"
cleanup() {
  rm -rf "$WEBDIST"
  mkdir -p "$WEBDIST"
  touch "$WEBDIST/.gitkeep"
}
trap cleanup EXIT

rm -rf "$WEBDIST"
cp -R web/dist "$WEBDIST"

mkdir -p dist

build_one() {
  local goos="$1"
  local goarch="$2"
  local out="dist/fusion-photos-${goos}-${goarch}"
  if [ "$goos" = "windows" ]; then
    out="${out}.exe"
  fi
  echo "2) Building ${out}..."
  if [ "$USE_DOCKER" -eq 0 ]; then
    (cd api && CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" go build -ldflags="-s -w" -o "../${out}" ./cmd/server)
  else
    mkdir -p "$HOME/go/pkg/mod" /tmp/fusion-gocache
    docker run --rm \
      -v "$ROOT:/work" \
      -v "$HOME/go/pkg/mod:/go/pkg/mod" \
      -v "/tmp/fusion-gocache:/root/.cache/go-build" \
      -w /work/api \
      -e CGO_ENABLED=0 \
      -e GOOS="$goos" \
      -e GOARCH="$goarch" \
      golang:1.27-alpine \
      go build -ldflags="-s -w" -o "/work/${out}" ./cmd/server
  fi
}

if [ "${1:-}" = "--all" ]; then
  build_one darwin arm64
  build_one darwin amd64
  build_one linux amd64
  build_one linux arm64
  build_one windows amd64
  build_one windows arm64
else
  host_os="$(uname -s | tr '[:upper:]' '[:lower:]')"
  case "$host_os" in
    mingw*|msys*|cygwin*) host_os="windows" ;;
  esac
  host_arch="$(uname -m)"
  case "$host_arch" in
    x86_64|amd64) host_arch="amd64" ;;
    arm64|aarch64) host_arch="arm64" ;;
  esac
  build_one "$host_os" "$host_arch"
fi

echo "Done! Artifacts in ./dist/"
ls -lh dist/
