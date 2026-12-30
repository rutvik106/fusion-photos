# Self-Hosting Guide

This guide walks you through running **Fusion Photos** (server + web app) on your own **macOS**, **Windows**, **Ubuntu / Linux**, or **Docker** machine.

Everything runs as **one process on port `8080`**. No Postgres, MinIO, or separate web server is needed.

---

## Choose how to run it

| Method | Best for | What you need |
|---|---|---|
| **Desktop installer** | Most home users | Windows, Mac, or Ubuntu/Debian computer with space for your photos |
| **Option A: Docker (single container)** | Fastest setup with zero language installs | Docker Desktop (Mac/Windows) or Docker Engine + Compose (Linux) |
| **Option B: Native binary** | Mac Mini, Linux server, Windows PC, direct USB/SSD access | Node.js ≥ 20 (22 recommended) + Go 1.27+ *(or Docker just to build)* |

---

## Desktop installers

On your computer, open [Fusion Photos Releases](https://github.com/rutvik106/fusion-photos/releases/latest) and download the installer for your operating system.

| Computer | Download |
|---|---|
| Windows 64-bit PC | `fusion-photos-windows-amd64-setup.exe` |
| Windows ARM PC | `fusion-photos-windows-arm64-setup.exe` |
| Mac (Apple Silicon or Intel) | `fusion-photos-macos.dmg` |
| Ubuntu/Debian 64-bit PC | `fusion-photos-linux-amd64.deb` |
| Ubuntu/Debian ARM | `fusion-photos-linux-arm64.deb` |

The initial macOS installer has an ad-hoc signature and Developer ID notarization is pending. The Windows installer is unsigned. Download only from the official release and check its SHA-256 checksum against `SHA256SUMS.txt`. Your operating system may show a security confirmation when opening these installers.

1. **Windows:** Open the installer and follow the prompts. When Windows asks about network access, allow it on your trusted private home network. Open Fusion Photos from the desktop or Start menu.
2. **macOS:** Open the disk image, drag Fusion Photos into Applications, then open Fusion Photos. Allow access to the external drive you choose if macOS requests it.
3. **Ubuntu/Debian:** Open the package with your system's software installer, install it and launch Fusion Photos from Applications. The package uses a per-user systemd service.
4. Your browser opens at **http://localhost:8080**. Create your owner account and choose a folder or portable drive in the setup wizard.
5. Choose **Connect my phone** to display a pairing QR code. Connect your phone to the same Wi-Fi, open the Android companion and scan it.

The installers run Fusion Photos as your user and start it again when you sign in. Your computer needs to stay awake while a phone backs up. An external drive must remain connected. For backups away from home, see the remote access section of this guide.

If you installed the server using an earlier version of this guide, the installers open an existing reachable Fusion Photos library at port 8080. The normal data folder is retained across upgrades.

### Stop or remove the installed server

Stopping the server preserves your library and configured storage.

- **Windows:** Close the `fusion-photos-server.exe` process in Task Manager and disable the Fusion Photos startup entry in Settings > Apps > Startup. Uninstall Fusion Photos from Settings > Apps if desired.
- **macOS:** Run `launchctl bootout gui/$(id -u)/com.fusionphotos.desktop-server` and remove the matching file in `~/Library/LaunchAgents/com.fusionphotos.desktop-server.plist` to disable startup. You can then remove Fusion Photos.app. Your data remains in the configured storage and your user Library.
- **Ubuntu/Debian:** Run `systemctl --user disable --now fusion-photos.service` before uninstalling the desktop package. This stops the server and disables startup. Data remains in your home directory and chosen storage.

### Prebuilt Docker image

If you already have Docker, download the release's `docker-compose.yml` and place it in its own directory. Run `docker compose up -d` and open http://localhost:8080.

The release also includes downloadable Docker image archives for amd64 and arm64. If you cannot pull from the registry, save the matching archive in the same directory as the Compose file and load it locally:

```bash
docker load -i fusion-photos-docker-linux-amd64.tar.gz
docker compose up -d --pull never
```

Use the arm64 archive name on ARM systems. If you pair from Docker, use the computer's reachable LAN address or configure `PUBLIC_BASE_URL` for your domain; container-only IP addresses are not reachable from your phone.

## Option A: Docker (single container)

### 1. (Optional) Prepare a folder or external drive for your photos

By default, photos are stored inside a Docker volume. To store them in a normal folder or portable USB/SSD drive that you can browse directly:

- **macOS:** e.g. `/Volumes/MyDrive/FusionPhotos`
- **Windows:** e.g. `D:/FusionPhotos` (use forward slashes in Compose)
- **Ubuntu / Linux:** Create the folder and grant write access to the container user (`UID 10001`):
  ```bash
  sudo mkdir -p /mnt/mydrive/FusionPhotos
  sudo chown -R 10001:10001 /mnt/mydrive/FusionPhotos
  ```

Open `docker-compose.selfhost.yml`, uncomment the `/storage` line under `volumes:`, and replace the path with yours:

```yaml
    volumes:
      - fusiondata:/data
      - /mnt/mydrive/FusionPhotos:/storage
```

### 2. Start the server

```bash
docker compose -f docker-compose.selfhost.yml up -d --build
```

Check it is running:

```bash
docker compose -f docker-compose.selfhost.yml ps
```

Open **http://localhost:8080** and jump to [First-Run Setup Wizard](#first-run-setup-wizard).

> **Port 8080 already in use?** Start with another port, e.g.:
> `FUSION_PORT=8090 docker compose -f docker-compose.selfhost.yml up -d --build` (then open `http://localhost:8090`).

### Updating (Docker)

```bash
git pull
docker compose -f docker-compose.selfhost.yml up -d --build
```

---

## Option B: Native binary (macOS / Windows / Ubuntu & Linux)

Running a native binary lets Fusion Photos browse your internal and external drives directly without Docker volume mounting or UID permission setup.

### Prerequisites (to build from source)

1. **Node.js ≥ 20** (22 recommended) — <https://nodejs.org/> (includes `npm`)
2. **Go 1.27+** — <https://go.dev/dl/> *(or install Docker Desktop — the build script will automatically use `golang:1.27-alpine` if Go isn't installed or is older than 1.27)*

Verify in a terminal:

```bash
node --version
npm --version
go version   # or: docker --version
```

---

### macOS (Apple Silicon & Intel)

#### 1. Build and run

```bash
chmod +x scripts/build_selfhost.sh
./scripts/build_selfhost.sh

OS=$(uname -s | tr '[:upper:]' '[:lower:]')
ARCH=$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/')
./dist/fusion-photos-${OS}-${ARCH}
```

Open **http://localhost:8080**. Leave the terminal open for now while completing the Setup Wizard.

> **macOS Gatekeeper / downloaded binary:** If you ever download an unsigned prebuilt binary instead of building locally, clear the quarantine attribute before running:
> ```bash
> xattr -d com.apple.quarantine ./fusion-photos-darwin-arm64
> chmod +x ./fusion-photos-darwin-arm64
> ```

#### 2. Keep it running 24/7 (LaunchAgent)

1. Copy the binary to a permanent location (replace `arm64` with `amd64` on Intel Macs):
   ```bash
   sudo mkdir -p /usr/local/bin
   sudo cp dist/fusion-photos-darwin-arm64 /usr/local/bin/fusion-photos
   sudo chmod +x /usr/local/bin/fusion-photos
   ```
2. Create `~/Library/LaunchAgents/com.fusionphotos.server.plist`:
   ```xml
   <?xml version="1.0" encoding="UTF-8"?>
   <!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
   <plist version="1.0">
   <dict>
     <key>Label</key>
     <string>com.fusionphotos.server</string>
     <key>ProgramArguments</key>
     <array>
       <string>/usr/local/bin/fusion-photos</string>
     </array>
     <key>RunAtLoad</key>
     <true/>
     <key>KeepAlive</key>
     <true/>
     <key>StandardOutPath</key>
     <string>/tmp/fusion-photos.log</string>
     <key>StandardErrorPath</key>
     <string>/tmp/fusion-photos.err.log</string>
   </dict>
   </plist>
   ```
3. Load and start it:
   ```bash
   launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/com.fusionphotos.server.plist
   ```
4. **Mac Mini tips:**
   - In **System Settings → Energy** (or **Displays / Battery**), prevent automatic sleep when plugged in if you want 24/7 access.
   - If macOS asks for **Removable Volumes** access when selecting an external SSD/USB drive, click **Allow**.
   - To stop the service: `launchctl bootout gui/$(id -u) ~/Library/LaunchAgents/com.fusionphotos.server.plist`

---

### Windows (10 / 11)

#### 1. Build and run (PowerShell)

Open **PowerShell** in the project folder:

```powershell
powershell -ExecutionPolicy Bypass -File .\scripts\build_selfhost.ps1
```

Run the generated executable:

```powershell
# Intel / AMD 64-bit PC (most Windows machines)
.\dist\fusion-photos-windows-amd64.exe

# Windows on ARM64
.\dist\fusion-photos-windows-arm64.exe
```

Open **http://localhost:8080**.

> **SmartScreen & Firewall prompts:**
> - Because locally built or unsigned binaries are not code-signed, Windows Defender SmartScreen may show *"Windows protected your PC"*. Click **More info → Run anyway** (only for binaries you built or trust).
> - When Windows Firewall asks about allowing network access, allow **Private networks** if you want to reach Fusion Photos from other devices on your home Wi-Fi or Tailscale.

#### 2. Keep it running 24/7 (Task Scheduler or NSSM)

First move the `.exe` to a permanent folder, e.g. `C:\FusionPhotos\fusion-photos.exe`.

**Option 1 — Task Scheduler (built into Windows):**
1. Open **Task Scheduler → Create Task…**
2. **General:** Name it `Fusion Photos`, check **Run whether user is logged on or not** (or leave logged-on only if running under your desktop session).
3. **Triggers:** Click **New… → Begin the task: At startup** (or **At log on**).
4. **Actions:** Click **New… → Start a program**, select `C:\FusionPhotos\fusion-photos.exe`, and set **Start in** to `C:\FusionPhotos`.
5. **Settings:** Uncheck *"Stop the task if it runs longer than 3 days"* and enable *"If the task fails, restart every 1 minute"*.

**Option 2 — NSSM (true Windows Service):**
Install [NSSM](https://nssm.cc/) (or `winget install NSSM.NSSM`), then in an Administrator PowerShell:

```powershell
nssm install FusionPhotos "C:\FusionPhotos\fusion-photos.exe"
nssm set FusionPhotos AppDirectory "C:\FusionPhotos"
nssm set FusionPhotos Start SERVICE_AUTO_START
nssm start FusionPhotos
```

---

### Ubuntu / Linux (`amd64` and `arm64`)

#### 1. Build and run

```bash
chmod +x scripts/build_selfhost.sh
./scripts/build_selfhost.sh

ARCH=$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/')
./dist/fusion-photos-linux-${ARCH}
```

Open **http://localhost:8080**.

> If you downloaded a prebuilt binary, run `chmod +x ./fusion-photos-linux-amd64` (or `arm64`) first.

#### 2. Keep it running 24/7 (`systemd`)

1. Install the binary (replace `amd64` with `arm64` on ARM servers / Raspberry Pi):
   ```bash
   sudo install -m 0755 dist/fusion-photos-linux-amd64 /usr/local/bin/fusion-photos
   ```
2. Create `/etc/systemd/system/fusion-photos.service` (replace `YOUR_USER` with the Linux user that owns your photo drive):
   ```ini
   [Unit]
   Description=Fusion Photos Self-Hosted Server
   After=network-online.target
   Wants=network-online.target

   [Service]
   Type=simple
   User=YOUR_USER
   ExecStart=/usr/local/bin/fusion-photos
   Restart=always
   RestartSec=5
   # Optional: override data folder or listening port
   # Environment=DATA_DIR=/var/lib/fusion-photos
   # Environment=ADDR=:8080

   [Install]
   WantedBy=multi-user.target
   ```
3. Enable and start the service:
   ```bash
   sudo systemctl daemon-reload
   sudo systemctl enable --now fusion-photos
   sudo systemctl status fusion-photos
   ```
4. View logs anytime:
   ```bash
   journalctl -u fusion-photos -f
   ```
5. **Ubuntu Firewall (`ufw`) tip:** If you need to reach Fusion Photos from other devices on your LAN:
   ```bash
   sudo ufw allow from 192.168.0.0/16 to any port 8080 proto tcp
   ```
   *(If you use Tailscale, allow on `tailscale0` instead: `sudo ufw allow in on tailscale0 to any port 8080 proto tcp`.)*

---

## First-Run Setup Wizard

When you open **http://localhost:8080** for the first time, Fusion Photos launches the Setup Wizard:

1. **Step 1 — Owner account**
   - Pick a friendly **Server name** (e.g., `Home Photo Server`).
   - Enter your **Owner email** and a **Password (at least 10 characters)**.
2. **Step 2 — Primary storage**
   - **Local or Portable Drive (Recommended):** Click a detected drive (or `/storage` in Docker) and use **Browse** / **Create folder** to pick a destination such as `FusionPhotos`. Click **Test storage connection**.
     - Photos are saved as regular files under `Photos/YYYY/YYYY-MM/<filename>` (thumbnails live in hidden `.fusion-thumbs/`).
     - A `.fusion-photos-storage` marker file protects portable drives: if a USB drive is unplugged, Fusion Photos stops writes instead of silently filling your OS disk.
   - **Amazon S3 / S3-Compatible:** Fill in endpoint (e.g., `s3.us-east-1.amazonaws.com` or your Backblaze/Wasabi/MinIO host), bucket name, region, access key ID, and secret access key.
     - Keep **Use HTTPS / TLS** checked for cloud S3. Uncheck it only for a local plain-HTTP endpoint (such as local MinIO).
     - Click **Test storage connection**.
3. Click **Save & open library →**.

---

## Where your data lives (Backup & Reset)

| Data | Location |
|---|---|
| **Your photos & videos** | Inside the storage folder you picked (`Photos/YYYY/YYYY-MM/`), or in your S3 bucket |
| **Database & server config** (native binary) | **macOS:** `~/Library/Application Support/fusion-photos/`<br>**Linux:** `~/.config/fusion-photos/` (or `$XDG_CONFIG_HOME/fusion-photos/`)<br>**Windows:** `%AppData%\fusion-photos\` |
| **Database & server config** (Docker) | Inside the `fusiondata` volume at `/data` |

The config/database folder holds two important files:
- `fusion.db` — SQLite catalog, users, sessions, and metadata
- `fusion-config.json` — server settings, storage location, signing secret, and optional SMTP/S3 config

> **Back up both!** Back up `fusion.db` + `fusion-config.json` (stop the server first or use SQLite backup) alongside your `Photos/` folder.
>
> **How to re-run the Setup Wizard from scratch:** Stop the server and delete (or rename) `fusion-config.json` (and `fusion.db` if you want a completely fresh owner account), then restart.

You can override the config/database directory with `DATA_DIR=/your/path` and the listening port/address with `ADDR=:8090`.

---

## Accessing from other devices & Remote Access

> **Security warning:** Do **not** port-forward plain HTTP port `8080` directly to the public internet. Use **Tailscale** (recommended) or an HTTPS reverse proxy (like Caddy or Cloudflare Tunnel).

### Recommended: Tailscale (private encrypted access, zero router setup)

1. Install [Tailscale](https://tailscale.com/) on your server machine and on your laptop/phone.
2. Sign in to the same Tailscale account on both devices.
3. Open **Settings & Phone** in Fusion Photos — your Tailscale URL (e.g., `http://100.x.y.z:8080`) appears automatically along with your LAN URL.
4. *(Optional)* If you purchase the separate **Fusion Photos Android companion app**, scan the QR code on **Settings & Phone** to pair it in one step.

> **Docker note:** Inside Docker, the server may only detect the container's internal IP (`172.x.x.x:8080`) until you visit the web UI using your server's real LAN/Tailscale IP — or set `PUBLIC_BASE_URL=http://100.x.y.z:8080` in `docker-compose.selfhost.yml`.

### Optional: HTTPS with a domain (Caddy reverse proxy)

If you have your own domain pointed at your server, [Caddy](https://caddyserver.com/) handles automatic TLS certificates in three lines:

```caddyfile
photos.yourdomain.com {
    reverse_proxy localhost:8080
}
```

When running behind a reverse proxy, set `PUBLIC_BASE_URL=https://photos.yourdomain.com` so signed URLs and QR codes always use `https://`.

---

## Optional: Email sign-in codes (SMTP)

Password sign-in works out of the box with no email setup. If you also want one-time sign-in codes via email, open **Settings & Phone → Server Identity & Optional Email OTP** and enter your SMTP host, port (e.g., `587` or `465`), username, password (app password for Gmail), and sender address.

---

## Troubleshooting

- **`port 8080 is already in use` / `bind: address already in use`**
  - Native binary: run with `ADDR=:8090 ./dist/fusion-photos-...` (PowerShell: `$env:ADDR=":8090"; .\dist\fusion-photos-windows-amd64.exe`).
  - Docker: run with `FUSION_PORT=8090 docker compose -f docker-compose.selfhost.yml up -d`.
- **Storage shows "Unavailable" or "storage marker missing"**
  - Your external/portable drive was unplugged, unmounted, or its mount path changed. Reconnect the drive, make sure it mounts at the same path, and refresh the page.
  - Fusion Photos intentionally refuses to write when `.fusion-photos-storage` is missing so it doesn't silently fill your OS disk.
- **"Permission denied" selecting a folder in Docker**
  - On Linux, the container runs as UID `10001`. Run `sudo chown -R 10001:10001 /path/to/your/folder` on the host folder you mounted to `/storage`, then click **Test storage connection** again.
- **Cannot open `http://192.168.x.x:8080` from another device**
  - Check your firewall (Windows Firewall Private network prompt, or `ufw` on Ubuntu).
  - Verify both devices are on the same Wi-Fi (some guest networks isolate devices) or both connected to Tailscale.
  - Confirm you bound to `:8080` (default listens on all interfaces), not `127.0.0.1:8080`.
- **`go: go.mod requires go >= 1.27`**
  - Upgrade Go from <https://go.dev/dl/> or let the build script compile inside Docker (`golang:1.27-alpine`).
- **`pattern all:webdist: no matching files found` (when running `go run`)**
  - Create the placeholder folder before running `go run` directly: `mkdir -p api/cmd/server/webdist && touch api/cmd/server/webdist/.gitkeep`. (Using `scripts/build_selfhost.sh` or `scripts/build_selfhost.ps1` handles this automatically.)
- **Copy URL button doesn't work over `http://192.168.x.x:8080`**
  - Browsers restrict the modern clipboard API on non-HTTPS LAN addresses; the UI falls back automatically, or you can select and copy the URL text directly.
- **Forgot owner password**
  - Stop the server, back up `fusion-config.json` and `fusion.db` (see [Where your data lives](#where-your-data-lives-backup--reset)), then reset or remove `fusion.db` to re-create the owner account (existing files inside `Photos/` are untouched on disk).
