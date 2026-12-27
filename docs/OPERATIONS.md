# Operations, Deployment & Hardening

## 1. Single-Container Docker Deployment

Chapter City ships as **one self-contained distroless container** (`gcr.io/distroless/static-debian12:nonroot`) running both the HTTP server and all background workers in one process on port `9393`, using pure-Go SQLite (`CGO_ENABLED=0`, `-tags nodynamic`) with zero external database containers.

### 1.1 Production `docker-compose.prod.yml`

```yaml
services:
  chaptercity:
    image: ghcr.io/ddervisis/chaptercity:latest
    container_name: chaptercity
    user: "1000:1000" # Match host UID:GID owning /data
    ports:
      - "9393:9393"
    environment:
      APP_ADDR: ":9393"
      CONFIG_DIR: "/config"
      TZ: "UTC"
    volumes:
      - ./config:/config # SQLite DB, cover cache, backups, logs
      - /data:/data      # Single shared mount (/data/manga & /data/downloads) for instant zero-copy hardlinks
    read_only: true
    tmpfs:
      - /tmp
    cap_drop:
      - ALL
    security_opt:
      - no-new-privileges:true
    healthcheck:
      test: ["CMD", "/usr/local/bin/chaptercity", "--healthcheck"]
      interval: 30s
      timeout: 5s
      retries: 3
      start_period: 10s
    restart: unless-stopped
```

### 1.2 Hardlink Best Practice (TRaSH Guides Layout)
For instant zero-copy hardlinks when using qBittorrent:
- Mount a **single shared parent filesystem** (e.g., `/data:/data` containing `/data/downloads` and `/data/manga`) into both `qbittorrent` and `chaptercity` so `os.Link` operates within the same mountpoint.
- If separate mounts are used, Chapter City automatically falls back to atomic copy + rename and surfaces an informational hint in `System -> Status`.

### 1.3 Local Development (`docker-compose.yml`)
- `dev` container mounting `.:/app` and optional read-only `${SCANLATORS_DIR:-../ChapterCityScanlators}:/scanlators:ro`, running `go generate ./ent`, `templ generate --watch`, `tailwindcss --watch`, and `air` hot reload against a local `./tmp/dev-config/chaptercity.db` + `./tmp/dev-manga` + `./tmp/dev-downloads` sandbox, alongside optional dev companion `flaresolverr` (`http://flaresolverr:8191/v1`) and `browser` (`chromedp/headless-shell`, `http://browser:9222`) containers (untouched by `make lint` / `make test`; production stays a single distroless container).
- Zero host tool prerequisites (`make dev`, `make lint`, `make test`, `make generate`, `make assets`, `make migrate-diff`, `make screenshots`).
- Optional native Nix dev shell: run `nix develop` (or allow `.envrc` with `direnv`) to load Go 1.26, `gopls`, `delve`, `templ`, standalone `tailwindcss` v4, `golangci-lint`, `govulncheck`, `air`, `atlas`, `sqlite3`, and `make` directly on the host.

### 1.4 Release Channels, Multi-Arch GHCR & Cutting a Release
- Multi-architecture (`linux/amd64` + `linux/arm64`) distroless images are published to **`ghcr.io/ddervisis/chaptercity`** with SBOM and `actions/attest-build-provenance` supply-chain attestations:
  - **`:latest`, `:X`, `:X.Y`, `:X.Y.Z`**: Published automatically by `.github/workflows/release.yml` when a signed semver tag (`vX.Y.Z`) is pushed on a green-CI commit in `main`.
  - **`:X.Y.Z-rc.N`** *(prereleases)*: Pushing a tag with a `-` suffix publishes only that prerelease tag and creates a GitHub prerelease without moving `:latest`.
  - **`:edge` & `:sha-<short>`**: Published automatically on every green push to `main` after `Lint, Test & Security` and the hardened container smoke test pass.
- **Cutting a release**: once `CI` is green on `main`, push a GPG-signed semver tag (`git tag -s v1.0.0 -m "Release v1.0.0" && git push origin v1.0.0`). The workflow verifies semver syntax, `origin/main` ancestry, exact-SHA green `CI`, and a hardened `--version`/`--healthcheck` container smoke test before publishing GHCR images and creating the categorized GitHub Release (`.github/release.yml`).

## 2. Configuration (`/config/config.toml` + Env Overrides + SQLite)

Chapter City cleanly separates **bootstrap & recovery configuration** from **rich domain state**:

- **Bootstrap & Recovery File (`/config/config.toml`)**: Auto-generated on first boot (`chmod 0600`) for minimal host/recovery settings (analogous to Servarr's `config.xml`, using TOML to avoid YAML's type-coercion and indentation footguns). Editing `auth.method = "none"` in `config.toml` and restarting provides instant admin lockout recovery without touching SQLite.
- **Strict Precedence**: **Environment variables > `/config/config.toml` > defaults**.
- **Master Key (`/config/master.key`)**: Auto-generated 32-byte random key (`chmod 0600`, or supplied via `CHAPTERCITY_MASTER_KEY` hex/base64 env var) used for **AES-256-GCM** encryption of third-party credentials stored in SQLite (`Indexer`, `DownloadClient`, `Connection`).
- **Operational Domain Data (`/config/chaptercity.db`)**: Root Folders, Quality/Release Profiles, Series, Chapters, Indexers, Download Clients, Connections, NSFW toggle, FlareSolverr URL, Headless Browser URL, and Recycle Bin settings live in SQLite and are managed from the Web UI.

### 2.1 Example `/config/config.toml`

```toml
[server]
addr = ":9393"
base_url = ""

[auth]
method = "none" # "none" | "forms" | "external"
api_key = "<auto-generated-64-hex-chars>"

[logging]
level = "info" # "debug" | "info" | "warn" | "error"

[metadata]
anilist_rpm_limit = 60
```

### 2.2 Environment Variable Overrides

| Variable | Default | Purpose |
| --- | --- | --- |
| `APP_ADDR` | `:9393` | HTTP listen address (overrides `server.addr`) |
| `APP_ENV` | `production` | `development` or `production` (log format & secure cookie defaults) |
| `CONFIG_DIR` | `/config` | Writable directory for `config.toml`, `master.key`, `chaptercity.db`, `sources/{custom,synced}/`, `media/covers/`, `backups/`, `logs/` |
| `APP_BASE_URL` | `""` | Optional external URL (overrides `server.base_url`; reverse proxy subpaths, OPDS absolute URLs, webhook links) |
| `CHAPTERCITY_AUTH_METHOD` | `none` | Optional override for `auth.method` (`none`, `forms`, `external`) |
| `CHAPTERCITY_MASTER_KEY` | `""` | Optional 32-byte hex/base64 master key (takes precedence over `/config/master.key`) |
| `ANILIST_RPM_LIMIT` | `60` | AniList GraphQL request budget per minute (overrides `metadata.anilist_rpm_limit`) |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` (overrides `logging.level`) |

## 3. Authentication Modes & Security Hardening

### 3.1 Servarr-Style Auth Modes (`Settings -> General` & `config.toml`)
1. **`none`** *(default on fresh LAN install)*: Direct access to the Web UI.
2. **`forms`**: Single-admin username + password hashed with **Argon2id**, stored in `app_settings`, backed by SQLite `user_sessions` (SHA-256 hashed opaque tokens in `HttpOnly`, `SameSite=Lax`, `Secure`-when-HTTPS cookies). Protected by a **per-IP login brute-force rate limiter** (sliding window / token bucket returning `429 Too Many Requests`) and constant-time credential verification.
3. **`external`**: Assumes an upstream reverse proxy (Authelia, Authentik, Caddy, Nginx, Tailscale) handles browser authentication; bypasses built-in login form while keeping `X-Api-Key` active for `/api/v1` and `/opds`.
4. **Public Exposure Health Warning**: `System -> Status` (and the sidebar `#nav-badge-health` warning) flags a prominent security warning whenever `auth.method` is `none` or `external` and Chapter City detects signs of public exposure (e.g., non-RFC1918 `APP_BASE_URL` or public `Host`/`X-Forwarded-For` requests without configured proxy protection).

### 3.2 API Key & OPDS Auth
- First boot generates a cryptographically random 32-byte hex `api_key` (`crypto/rand`) saved in `/config/config.toml` (`0600`), rotatable anytime in `Settings -> General`.
- `/api/v1/*` enforces **header-only `X-Api-Key`** (query string `?apikey=` is intentionally rejected on `/api/v1/*` so credentials never leak into reverse-proxy access logs, browser history, or `Referer` headers), verified via `crypto/subtle.ConstantTimeCompare`.
- `/opds/*` accepts `X-Api-Key` or HTTP Basic auth (username + password when `forms` auth is enabled, or `apikey` as password) so OPDS readers like KOReader and Panels work seamlessly.

### 3.3 Hardening Invariants
- **At-Rest Secret Encryption**: All stored third-party secrets (Torznab/Newznab API keys, qBittorrent/SABnzbd credentials, Komga/Kavita/Discord/Webhook tokens) are encrypted via **AES-256-GCM** using `/config/master.key` (or `CHAPTERCITY_MASTER_KEY`). SQLite backups in `/config/backups/` never contain plaintext credentials.
- **CSRF Protection**: Go 1.26 stdlib `http.CrossOriginProtection` (`Sec-Fetch-Site`/`Origin`) on all state-changing Web UI routes.
- **Filesystem & Archive Containment**: Every file scan, import, unpack, rename, hardlink, recycle, and OPDS download uses Go stdlib **`os.Root`** containment inside configured `Library.root_path`, `download` paths, or `recycle_bin_path`, rejecting Zip-Slip (`..`, absolute paths, symlinks) and capping decompressed archive entries/totals with `io.LimitReader` against Zip-Bombs.
- **Dialer-Level SSRF Split (`internal/netutil`)**: Enforces IP validation inside `net.Dialer.Control` (post-DNS resolution, defeating DNS rebinding). Public metadata/scanlator scrapers block loopback, RFC1918/private, link-local, and cloud metadata IPs; user-configured local integrations (qBittorrent, SABnzbd, Prowlarr, FlareSolverr, Headless Browser CDP, Komga, Kavita) allow explicit LAN/Docker hostnames while still blocking cloud metadata (`169.254.169.254`, `fd00:ec2::254`), and `netutil.ValidatePublicURL` validates every target URL before forwarding to FlareSolverr or CDP.
- **Secret Redaction**: `X-Api-Key`, `Authorization`, `Cookie`/`Set-Cookie`, passwords, and webhook tokens are masked in UI responses and stripped/redacted by logging middleware before writing to structured logs.
- **Baseline HTTP Headers**: `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`, plus tight CSP (`script-src 'self'`).

## 4. SQLite Online Backups & Restore (`System -> Backup`)

- **Zero-Lock Online Backup**: Uses SQLite's native `VACUUM INTO ?` (creating a clean, compacted, point-in-time snapshot without stopping writes or corrupting WAL!) bundled into `${CONFIG_DIR}/backups/chaptercity_backup_YYYYMMDD_HHMMSS.zip` with a SHA-256 manifest. Because third-party secrets are encrypted with `/config/master.key`, backups intentionally omit `master.key` — keep a separate copy of `/config/master.key` (or store `CHAPTERCITY_MASTER_KEY` in your secret manager) for disaster recovery.
- **Pre-Migration Safety Backup**: Automatically triggered before any Atlas schema migration runs on startup.
- **Scheduled Retention**: Weekly by default with automatic retention pruning (keeps last 10 backups by default).
- **Restore**: One-click restore in `System -> Backup` validates the archive (SHA-256 + SQLite `PRAGMA integrity_check`), creates a pre-restore safety backup, and stages `restore_pending.db` for clean atomic replacement on next restart (or run `--restore=/config/backups/...zip` offline before startup).
