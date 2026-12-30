# Development Guide

This guide is for contributors and developers working on the **Go backend (`api/`)** and **Vue web client (`web/`)**.

For end-user setup on macOS, Windows, Ubuntu/Linux, or single-container Docker, see **[SELF_HOSTING.md](./SELF_HOSTING.md)**.

---

## Prerequisites

- **Node.js ≥ 20** (22 recommended) + `npm`
- **Go 1.27+** (matches `api/go.mod`)
- **Docker + Docker Compose** (for the Postgres + MinIO dev stack and integration tests)

---

## Run the full developer stack (Postgres + MinIO + API)

`docker-compose.yml` starts Postgres 17 (`:5432`), MinIO (`:9000` S3 API, `:9001` web console), and the Go API (`:8080`, which already builds and embeds the Vue SPA).

```bash
docker compose up --build
```

- **Web UI + API:** `http://localhost:8080`
- **MinIO console:** `http://localhost:9001` (`fusion-dev` / `fusion-dev-secret`)

### Two boot modes in `docker-compose.yml`

By default, `docker-compose.yml` sets `FUSION_SETUP_WIZARD=true` and `FUSION_HEADLESS_SETUP=false`, so a fresh stack opens the **Setup Wizard** at `/setup`:

- If you pick **Amazon S3 / S3-Compatible** in the Setup Wizard to target the bundled MinIO container:
  - **S3 Endpoint:** `minio:9000`
  - **Public endpoint:** `localhost:9000`
  - **Bucket:** `fusion-media`
  - **Region:** `us-east-1`
  - **Access Key ID:** `fusion-dev`
  - **Secret Access Key:** `fusion-dev-secret`
  - **Use HTTPS / TLS:** **unchecked**
- If you want **headless OTP dev mode** immediately (no Setup Wizard — required for `scripts/smoke_upload.py` and `web/tests/e2e-roundtrip.cjs`), start on a fresh `fusiondata` volume (or without an existing `/data/fusion-config.json`):
  ```bash
  FUSION_HEADLESS_SETUP=true FUSION_SETUP_WIZARD=false docker compose up -d --build
  ```
  In headless dev mode, `DEV_MODE=true` returns OTP codes on screen as `devCode` and pre-configures MinIO automatically.

### Optional: Vite hot-reload dev server (`:5173`)

For active frontend work, run Vite separately while the API runs on `:8080`. Vite proxies `/v1` to `http://localhost:8080` (`web/vite.config.ts`).

```bash
cd web
npm install
npm run dev
```

Open `http://localhost:5173` (port `5173` is strict so S3 CORS origins match exactly).

---

## Run without Docker (local Postgres + MinIO + Go + Vite)

```bash
# 1. Postgres (example via Homebrew)
createdb fusion && psql -d fusion -c "CREATE ROLE fusion LOGIN SUPERUSER PASSWORD 'fusion'"

# 2. MinIO (example via Homebrew)
MINIO_ROOT_USER=fusion-dev MINIO_ROOT_PASSWORD=fusion-dev-secret \
MINIO_API_CORS_ALLOW_ORIGIN=http://localhost:5173 \
  minio server --address :9000 --console-address :9001 /tmp/fusion-minio

# 3. Ensure embedded SPA directory exists on a fresh clone
mkdir -p api/cmd/server/webdist && touch api/cmd/server/webdist/.gitkeep

# 4. API (headless dev mode pointing at local Postgres + MinIO)
cd api && DATABASE_URL='postgres://fusion:fusion@localhost:5432/fusion?sslmode=disable' \
  FUSION_HEADLESS_SETUP=true FUSION_SETUP_WIZARD=false \
  S3_ENDPOINT=localhost:9000 S3_PUBLIC_ENDPOINT=localhost:9000 \
  S3_ACCESS_KEY=fusion-dev S3_SECRET_KEY=fusion-dev-secret S3_BUCKET=fusion-media \
  DEV_MODE=true go run ./cmd/server

# 5. Web client
cd web && npm install && npm run dev
```

Key notes:
- `S3_PUBLIC_ENDPOINT` is the host baked into presigned URLs, so it must be reachable from the browser/client.
- MinIO needs `MINIO_API_CORS_ALLOW_ORIGIN` matching the browser origin (`http://localhost:5173` or `http://localhost:8080`).

---

## Environment variables

| Variable | Default | Purpose |
|---|---|---|
| `ADDR` | `:8080` | HTTP listen address |
| `DATA_DIR` | OS config dir (`fusion-photos`) | Directory for `fusion.db` (SQLite) and `fusion-config.json` |
| `CONFIG_PATH` | `<DATA_DIR>/fusion-config.json` | Override path to runtime JSON config |
| `WEB_DIR` | *(embedded `webdist/`)* | Serve built static SPA files from disk instead of embedded bundle |
| `PUBLIC_BASE_URL` | *(derived from request)* | Override public base URL for signed local-media URLs and QR codes |
| `DATABASE_URL` | `sqlite://<DATA_DIR>/fusion.db` | SQLite path or `postgres://...` connection string |
| `FUSION_SETUP_WIZARD` | `false` (compose: `true`) | Keep Setup Wizard active even when Postgres + `S3_BUCKET` are set |
| `FUSION_HEADLESS_SETUP` | `false` *(auto when Postgres + `S3_BUCKET`)* | Pre-seed `fusion-config.json` from env vars on first boot |
| `S3_ENDPOINT` / `S3_PUBLIC_ENDPOINT` | `localhost:9000` / *(same)* | Server-internal and client-reachable S3 endpoints |
| `S3_BUCKET`, `S3_REGION`, `S3_USE_SSL` | `fusion-media`, `us-east-1`, `false` | Primary S3 bucket settings |
| `S3_ACCESS_KEY`, `S3_SECRET_KEY` | `fusion-dev` / `fusion-dev-secret` | Primary S3 credentials |
| `S3_REPLICA_BUCKET` (+ `_ENDPOINT`, `_ACCESS_KEY`, `_SECRET_KEY`, `_REGION`) | *(empty)* | Optional independent replica bucket; when unset, nothing is marked remotely protected |
| `DEV_MODE` | `false` (dev compose: `true`) | Return OTP `devCode` in API responses (never enable in production) |
| `QUOTA_BYTES` | *(effectively unlimited)* | Per-user reservation/storage quota (dev compose sets `2147483648` / 2 GiB) |
| `OTP_PEPPER` | *(random ephemeral/persisted)* | 32-byte hex HMAC key (`openssl rand -hex 32`) for OTP hashes at rest |
| `OTP_TTL`, `OTP_MAX_ATTEMPTS` | `10m`, `5` | OTP expiry and max wrong guesses |
| `OTP_PER_EMAIL_LIMIT` / `_WINDOW` | `5` / `15m` | Per-email OTP request throttle |
| `OTP_PER_IP_LIMIT` / `_WINDOW` | `200` / `1h` | Per-IP auth/OTP request throttle |
| `SES_ENABLED`, `SES_REGION`, `SES_FROM` | `false`, `us-east-1`, *(empty)* | Enable Amazon SES email OTP delivery (uses default AWS credential chain) |
| `REPLICATION_INTERVAL`, `RECONCILE_INTERVAL` | `15m`, `1h` | Background worker cadences (Go duration syntax) |

See `.env.example` for a copy-paste template for `docker-compose.yml`.

---

## Switching media storage to real AWS S3

1. `cp .env.example .env` and fill in the AWS block (`S3_ENDPOINT`, `S3_PUBLIC_ENDPOINT`, `S3_USE_SSL=true`, `S3_REGION`, `S3_BUCKET`, `S3_ACCESS_KEY`, `S3_SECRET_KEY`).
   *(`.env` is gitignored.)*
2. Add a CORS policy to your bucket so the browser can `PUT`/`GET` directly via presigned URLs (replace origins with your real domain / local dev URL):
   ```json
   [
     {
       "AllowedHeaders": ["*"],
       "AllowedMethods": ["GET", "PUT", "HEAD"],
       "AllowedOrigins": ["http://localhost:8080", "http://localhost:5173"],
       "ExposeHeaders": ["ETag", "Content-Length"],
       "MaxAgeSeconds": 3000
     }
   ]
   ```
3. Ensure the IAM policy for the API allows at minimum `s3:PutObject`, `s3:GetObject`, `s3:ListBucket`, and **`s3:DeleteObject`** (required so the 30-day trash purge worker can remove objects instead of leaving orphans).
4. Recreate the API container:
   ```bash
   docker compose up -d --force-recreate api
   ```

For a production-shaped multi-AZ / cross-region setup with Terraform, see [`infra/README.md`](../infra/README.md).

---

## Enabling real email OTP

- **SMTP (recommended for self-hosting):** Configure host, port, username, password, and sender directly in the web UI under **Settings & Phone**.
- **Amazon SES (for AWS deployments):** Verify a sender domain/address in SES, set `SES_ENABLED=true`, `SES_REGION`, `SES_FROM`, grant the runtime IAM role `ses:SendEmail`, and set a fixed `OTP_PEPPER` (`openssl rand -hex 32`).

---

## Running tests & verification

### Unit tests (no Docker stack required)

```bash
# Go API unit tests
cd api && go vet ./... && go test ./...

# Web client type-check, build, and pure JS test suites
cd web
npx vue-tsc -b && npm run build
npm run test:import    # Takeout sidecar/album/ZIP/ZIP64 foundations
npm run test:lib       # Signed-URL retry + account-scoped catalog
npm run test:crypto    # Legacy E2EE round-trip + shared/crypto-vectors.json
```

### Integration tests (Postgres + MinIO)

```bash
docker compose up -d db minio
./scripts/test_integration.sh   # detects the active compose network automatically
```

### End-to-end scripts (require headless dev mode)

Start the compose stack with `FUSION_HEADLESS_SETUP=true FUSION_SETUP_WIZARD=false docker compose up -d --build` on a fresh `/data` volume, then run:

```bash
# Backend-only API smoke test (OTP, vault, upload, validation, sync, export, tenancy)
python3 scripts/smoke_upload.py

# Web crypto + real S3 round-trip (requires root .env)
cd web && node tests/e2e-roundtrip.cjs
```

---

## Building cross-platform self-host binaries

- **macOS / Linux:**
  ```bash
  ./scripts/build_selfhost.sh          # current OS/arch -> ./dist/
  ./scripts/build_selfhost.sh --all    # darwin/arm64, darwin/amd64, linux/amd64, linux/arm64, windows/amd64
  ```
- **Windows (PowerShell):**
  ```powershell
  powershell -ExecutionPolicy Bypass -File .\scripts\build_selfhost.ps1
  powershell -ExecutionPolicy Bypass -File .\scripts\build_selfhost.ps1 -All
  ```

Both scripts build `web/dist`, temporarily copy it into `api/cmd/server/webdist`, compile with `CGO_ENABLED=0` (using host Go 1.27+ or Docker `golang:1.27-alpine`), and restore `api/cmd/server/webdist/.gitkeep` on exit.

---

## Architecture notes & current behavior

- **Direct media transfers:** Media bytes go directly between the client and storage via 15-minute signed URLs (S3 presigned URLs in S3 mode, or HMAC-signed `/v1/local-media/*` URLs in local-drive mode).
- **Direct readable storage (current default):** New backups store files directly under `Photos/YYYY/YYYY-MM/<filename>` with derivatives in `.fusion-thumbs/`. Client-side E2EE for *new* backups is disabled (`EncryptionEnabled = false` in `runtime_config.go`), while legacy encrypted vaults remain unlockable and convertible to `Photos/` via **Settings & Phone**.
- **Portable-drive safety:** Local mode writes a `.fusion-photos-storage` marker file on setup and refuses I/O if the marker disappears (preventing accidental boot-disk writes when a USB drive is unplugged).
- **Local-first gallery:** IndexedDB caches the catalog for instant render and syncs incrementally via a per-user cursor. The cached catalog is account-scoped via `GET /v1/me`.
- **Multipart & resumable uploads:** Large objects (≥ 32 MiB) use server-owned multipart upload IDs, per-part signed PUTs, and `ListParts` reconciliation on resume.
- **Complete export (`/export`):** Creates an immutable snapshot (7-day retention), builds `fusion-photos-export-manifest.json`, downloads/verifies originals + Live Photo companions with IndexedDB resume, and writes `fusion-photos-export-report.json`.
- **Browser limits:** Requests `navigator.storage.persist()`, detects cache eviction, retries expired signed URLs once (`fetchSigned`), handles 401 session expiry gracefully, and falls back to bounded one-file-at-a-time downloads on Safari/Firefox.
- **Honest remote-protection reporting:** Assets are reported as `protected` only after every resource is verified present in an independent `S3_REPLICA_BUCKET`. Local single-drive mode reports honestly that no remote replica is configured.
