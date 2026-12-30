<#
.SYNOPSIS
  Build self-contained Fusion Photos binaries (Go API + embedded Web UI + SQLite)
  on Windows without needing Bash. Uses host Go 1.27+ if present, otherwise Docker golang:1.27-alpine.

.EXAMPLE
  powershell -ExecutionPolicy Bypass -File .\scripts\build_selfhost.ps1
  powershell -ExecutionPolicy Bypass -File .\scripts\build_selfhost.ps1 -All
#>
param(
  [switch]$All
)

$ErrorActionPreference = 'Stop'

$Root = (Resolve-Path (Join-Path $PSScriptRoot '..')).Path
Set-Location $Root

if (-not (Get-Command node -ErrorAction SilentlyContinue) -or -not (Get-Command npm -ErrorAction SilentlyContinue)) {
  Write-Error "Node.js (>= 20, 22 recommended) and npm are required to build the web UI. Install from https://nodejs.org/ and re-run."
  exit 1
}

$HasGo = [bool](Get-Command go -ErrorAction SilentlyContinue)
$HasDocker = [bool](Get-Command docker -ErrorAction SilentlyContinue)

if (-not $HasGo -and -not $HasDocker) {
  Write-Error "Go 1.27+ or Docker Desktop is required to build the server binary. Install Go from https://go.dev/dl/ or Docker Desktop from https://www.docker.com/."
  exit 1
}

$UseDocker = -not $HasGo
if ($HasGo) {
  $GoVer = (& go env GOVERSION 2>$null)
  if (-not $GoVer) { $GoVer = (& go version) }
  if ($GoVer -match 'go1\.(\d+)' -and [int]$Matches[1] -lt 27) {
    if ($HasDocker) {
      Write-Host "Note: Host Go ($GoVer) is older than required go1.27; falling back to Docker golang:1.27-alpine."
      $UseDocker = $true
    } else {
      Write-Error "api/go.mod requires Go 1.27+, but found $GoVer. Upgrade Go from https://go.dev/dl/ or install Docker Desktop."
      exit 1
    }
  }
}

Write-Host "1) Building web client..."
Push-Location (Join-Path $Root 'web')
try {
  & npm ci --no-audit --no-fund
  if ($LASTEXITCODE -ne 0) { throw "npm ci failed with exit code $LASTEXITCODE" }
  & npm run build
  if ($LASTEXITCODE -ne 0) { throw "npm run build failed with exit code $LASTEXITCODE" }
} finally {
  Pop-Location
}

$WebDistSrc = Join-Path $Root 'web\dist'
$WebDistDst = Join-Path $Root 'api\cmd\server\webdist'
$DistDir = Join-Path $Root 'dist'

try {
  if (Test-Path $WebDistDst) { Remove-Item -Recurse -Force $WebDistDst }
  Copy-Item -Recurse -Force $WebDistSrc $WebDistDst

  if (-not (Test-Path $DistDir)) { New-Item -ItemType Directory -Path $DistDir | Out-Null }

  function Build-One {
    param([string]$GoOs, [string]$GoArch)
    $OutName = "dist/fusion-photos-$GoOs-$GoArch"
    if ($GoOs -eq 'windows') { $OutName = "$OutName.exe" }
    Write-Host "2) Building $OutName..."

    if (-not $UseDocker) {
      Push-Location (Join-Path $Root 'api')
      $PrevCgo = $env:CGO_ENABLED
      $PrevOs = $env:GOOS
      $PrevArch = $env:GOARCH
      try {
        $env:CGO_ENABLED = '0'
        $env:GOOS = $GoOs
        $env:GOARCH = $GoArch
        & go build -ldflags="-s -w" -o "../$OutName" ./cmd/server
        if ($LASTEXITCODE -ne 0) { throw "go build failed for $GoOs/$GoArch (exit code $LASTEXITCODE)" }
      } finally {
        $env:CGO_ENABLED = $PrevCgo
        $env:GOOS = $PrevOs
        $env:GOARCH = $PrevArch
        Pop-Location
      }
    } else {
      $GoModCache = Join-Path $env:USERPROFILE 'go\pkg\mod'
      $GoBuildCache = Join-Path $env:TEMP 'fusion-gocache'
      if (-not (Test-Path $GoModCache)) { New-Item -ItemType Directory -Path $GoModCache | Out-Null }
      if (-not (Test-Path $GoBuildCache)) { New-Item -ItemType Directory -Path $GoBuildCache | Out-Null }
      & docker run --rm `
        -v "${Root}:/work" `
        -v "${GoModCache}:/go/pkg/mod" `
        -v "${GoBuildCache}:/root/.cache/go-build" `
        -w /work/api `
        -e CGO_ENABLED=0 `
        -e "GOOS=$GoOs" `
        -e "GOARCH=$GoArch" `
        golang:1.27-alpine `
        go build -ldflags="-s -w" -o "/work/$OutName" ./cmd/server
      if ($LASTEXITCODE -ne 0) { throw "docker go build failed for $GoOs/$GoArch (exit code $LASTEXITCODE)" }
    }
  }

  if ($All) {
    Build-One -GoOs 'darwin' -GoArch 'arm64'
    Build-One -GoOs 'darwin' -GoArch 'amd64'
    Build-One -GoOs 'linux' -GoArch 'amd64'
    Build-One -GoOs 'linux' -GoArch 'arm64'
    Build-One -GoOs 'windows' -GoArch 'amd64'
    Build-One -GoOs 'windows' -GoArch 'arm64'
  } else {
    $HostArch = 'amd64'
    if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64' -or $env:PROCESSOR_ARCHITEW6432 -eq 'ARM64') {
      $HostArch = 'arm64'
    }
    Build-One -GoOs 'windows' -GoArch $HostArch
  }
} finally {
  if (Test-Path $WebDistDst) { Remove-Item -Recurse -Force $WebDistDst }
  New-Item -ItemType Directory -Path $WebDistDst | Out-Null
  New-Item -ItemType File -Path (Join-Path $WebDistDst '.gitkeep') -Force | Out-Null
}

Write-Host "Done! Artifacts in .\dist\"
Get-ChildItem $DistDir | Format-Table Name, Length -AutoSize
