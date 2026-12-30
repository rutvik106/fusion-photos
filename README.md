# Fusion Photos

Self-hosted personal photo archive with a clean Google Photos–style web app and a single lightweight server binary.

Back up your photos directly to a **local or portable drive** (readable `Photos/YYYY/YYYY-MM/` folders you can open anytime in Finder or File Explorer) or to an **S3-compatible bucket** (AWS S3, Backblaze B2, Wasabi, MinIO). No Postgres or MinIO required for personal self-hosting.

> **Web app vs. Android app:** The **backend and web app** run completely standalone and are open source. The **Android companion app** (automatic background camera backup) is distributed separately as an optional companion that connects to your self-hosted server via QR code in **Settings & Phone**.

---

## Quick Start (choose one)

### Option 1 — Desktop installer (recommended)

Visit [Fusion Photos Releases](https://github.com/rutvik106/fusion-photos/releases/latest) on the computer where you want to keep your photos. Choose the installer for Windows, macOS or Ubuntu/Debian Linux. The first release includes macOS ad-hoc-signed and unsigned Windows installers. Operating-system security prompts may appear until trusted signing is available.

Open Fusion Photos after installation. Your browser opens automatically to the setup wizard. Fusion Photos will also start when you sign in to your computer. Keep the computer awake and connected when you want to back up your phone.

You can use the computer's existing storage or an external drive. No programming tools or cloud account are required. See the [installation walkthrough](./docs/SELF_HOSTING.md#desktop-installers) for the download names and operating-system steps.

### Option 2 — Docker (if you already use Docker Desktop / Docker Engine)

Download `docker-compose.yml` and the Docker image archive for your computer (amd64 or arm64) from the latest release. Save them in one folder. Then run:

```bash
docker load -i fusion-photos-docker-linux-amd64.tar.gz
docker compose up -d --pull never
```

Use the arm64 archive name on ARM computers.

The archive contains the prebuilt container. The [Docker guide](./docs/SELF_HOSTING.md#prebuilt-docker-image) also describes registry access and building from source.

Open **http://localhost:8080** in your browser and follow the 2-step **Setup Wizard**.

> **Want to store photos on a specific folder or external USB drive?** See the Docker section in [docs/SELF_HOSTING.md](./docs/SELF_HOSTING.md#option-a-docker-single-container) before starting so the drive is mounted into `/storage`.

---

### Option 3 — Single native binary (no Docker required at runtime)

Runs directly on your machine as one self-contained executable (API + embedded web UI + SQLite). Download a prebuilt archive or executable from the release, or build from source as described below.

**Prerequisites to build from source:**
- **Node.js ≥ 20** (22 recommended) + `npm`
- **Go 1.27+** — *or* **Docker** (used only to compile the Go binary)

**macOS / Ubuntu / Linux**

```bash
chmod +x scripts/build_selfhost.sh
./scripts/build_selfhost.sh

# Run the built binary (works on macOS arm64/amd64 and Linux amd64/aarch64)
OS=$(uname -s | tr '[:upper:]' '[:lower:]')
ARCH=$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/')
./dist/fusion-photos-${OS}-${ARCH}
```

**Windows (PowerShell)**

```powershell
powershell -ExecutionPolicy Bypass -File .\scripts\build_selfhost.ps1
.\dist\fusion-photos-windows-amd64.exe
```

*(On Windows on ARM, run `.\dist\fusion-photos-windows-arm64.exe`.)*

Then open **http://localhost:8080** in your browser.

---

## First-Time Setup Wizard

1. **Owner account:** Enter a server name, your email, and a password (at least 10 characters).
2. **Primary storage:**
   - **Local or Portable Drive (Recommended):** Pick a detected drive or browse to a folder (e.g., `/Volumes/MyDrive/FusionPhotos`, `D:\FusionPhotos`, or `/mnt/mydrive/FusionPhotos`). Click **Test storage connection**, then **Save & open library**.
   - **Amazon S3 / S3-Compatible:** Enter your endpoint, bucket, region, and access keys.
3. Choose **Open photo library** or **Connect my phone**.
4. If connecting a phone, join the same Wi-Fi and scan the pairing QR code in the companion app.

---

## What's included

- **Google Photos–style web UI:** Date-grouped gallery, full-screen viewer, details panel, search bar, light/dark mode, batch select, 30-day Trash with undo/restore.
- **Direct readable storage:** Originals live under `Photos/YYYY/YYYY-MM/<filename>` with hidden web thumbnails under `.fusion-thumbs/`. Portable-drive mount-marker protection (`.fusion-photos-storage`) prevents accidental writes to your boot disk if a USB drive is unplugged.
- **Google Photos Takeout import (`/import`):** Scan an extracted Takeout folder, pair sidecars/albums/Live Photos, deduplicate, and upload in batches.
- **Complete resumable export (`/export`):** Snapshot your library and export real files with a manifest and integrity report (direct folder write in Chrome/Edge; per-file download fallback in Safari/Firefox).
- **Flexible auth:** Password sign-in by default, plus optional email OTP via standard SMTP (Gmail, Fastmail, etc.) or Amazon SES, and short-lived QR pairing for the companion app.
- **Legacy encrypted vault support:** New backups use direct readable storage; accounts with older E2EE photos can still unlock and convert them from **Settings & Phone**.

---

## Guides

- **[Self-Hosting Guide (`docs/SELF_HOSTING.md`)](./docs/SELF_HOSTING.md)** — Detailed step-by-step instructions for **macOS**, **Windows**, **Ubuntu/Linux**, and **Docker**, running 24/7 on startup (`LaunchAgent`, `systemd`, Task Scheduler/NSSM), mounting external drives, remote access with **Tailscale** / HTTPS, data backup & reset paths, and troubleshooting.
- **[Development Guide (`docs/DEVELOPMENT.md`)](./docs/DEVELOPMENT.md)** — Full Postgres + MinIO dev stack, Vite hot-reload setup, environment variables, AWS S3 CORS/IAM setup, SES configuration, running tests, and architecture notes.
- **[Desktop Importer (`desktop/README.md`)](./desktop/README.md)** — Early Tauri scaffold for TB-scale Takeout imports.
- **[AWS Infrastructure (`infra/README.md`)](./infra/README.md)** — Optional Terraform configuration for production AWS S3 replication + Aurora Postgres.

---

## Repository layout

```text
api/                        Go server (API, SQLite/Postgres, local/S3 storage, embedded SPA)
web/                        Vue 3 + TypeScript + Vite web client
scripts/
  build_selfhost.sh         Build single binary on macOS / Linux (Bash)
  build_selfhost.ps1        Build single binary on Windows (PowerShell)
  test_integration.sh       DB + S3 integration tests (developer stack)
docker-compose.selfhost.yml Single-container self-host stack (SQLite + local/S3)
docker-compose.yml          Developer stack (Postgres + MinIO + API)
docs/
  SELF_HOSTING.md           Beginner-friendly OS-by-OS setup, 24/7 services & troubleshooting
  DEVELOPMENT.md            Dev stack, env vars, AWS S3, testing & architecture
desktop/                    Optional Tauri importer scaffold
infra/                      Optional Terraform AWS setup
shared/                     Cross-client crypto test vectors
```

## License

Fusion Photos server and web client are available under the [MIT License](./LICENSE).
