# System Architecture

## 1. High-Level Topology

Chapter City is a **single-binary, single-container Go modular monolith** backed by embedded **SQLite** (pure-Go `modernc.org/sqlite`). Web UI, REST API, OPDS feed, Command Queue, Scheduled Tasks, Tracked Downloads poller, and the Built-in CBZ Downloader all run inside one lightweight process with zero external database or broker dependencies.

```
                         ┌────────────────────────────────────────────────────────────┐
                         │                Chapter City (Single Container)             │
                         │                                                            │
  Browser (HTMX) ───────▶│  Echo HTTP Server (:9393)                                  │
  API Clients ──────────▶│   ├─ Web UI (templ + HTMX + Toonkit, zero custom JS)       │
  OPDS Readers ─────────▶│   ├─ /api/v1 (OpenAPI 3.0.3, X-Api-Key auth)               │
                         │   └─ /opds   (OPDS v1.2 catalog + local CBZ streaming)     │
                         │                         │                                  │
                         │  Application Services (samber/do/v2 composition root)      │
                         │   ├─ internal/library   (Libraries, Series, Disk Scanner)  │
                         │   ├─ internal/metadata  (AniList + MangaDex + MangaUpdates)│
                         │   ├─ internal/indexer   (Torznab/Newznab + Direct Sites)   │
                         │   ├─ internal/decision  (Release Parser + Profile Scoring) │
                         │   ├─ internal/download  (Built-in CBZ, qBittorrent, SAB)   │
                         │   ├─ internal/importer  (Unpack, ComicInfo, Hardlink/Move) │
                         │   ├─ internal/jobs      (Command Queue + Cron + Pollers)   │
                         │   └─ internal/notify    (Komga, Kavita, Discord, Ntfy)     │
                         │                         │                                  │
                         │  Storage Layer                                             │
                         │   ├─ Ent ORM + Pure-Go SQLite (/config/chaptercity.db)     │
                         │   ├─ Local Cover Cache (/config/media/covers/)             │
                         │   └─ Shared Media & Download Volume (/data)                │
                         └─────────────────────────┬──────────────────────────────────┘
                                                   │
            ┌──────────────────────┬───────────────┴──────────────┬───────────────────────┐
            ▼                      ▼                              ▼                       ▼
     Metadata APIs        Indexers & Scanlators           Download Clients         Readers / Alerts
  (AniList, MangaDex,   (Prowlarr/Torznab/Newznab,         (qBittorrent, SABnzbd,    (Komga, Kavita,
     MangaUpdates)       YAML Scanlators + Flare/CDP)       Built-in CBZ HTTP)        Discord, Ntfy)
```

## 2. Go Package Layout & Dependency Direction

```
ChapterCity/
├── cmd/
│   └── chaptercity/          # Single entrypoint (--healthcheck, --restore, --version)
├── ent/
│   ├── generate.go           # //go:generate go run -mod=mod entgo.io/ent/cmd/ent generate ...
│   └── schema/               # Ent entity definitions + shared mixins (UUIDv7, timestamps)
├── internal/
│   ├── acquisition/          # Indexer CRUD, YAML orchestration, Tracked Downloads manager, Interactive Search, Inspect & Grab
│   ├── app/                  # samber/do/v2 DI composition root & ordered graceful shutdown
│   ├── auth/                 # Auth modes (none/forms/external), Argon2id, login rate limit, sessions, X-Api-Key
│   ├── config/               # Bootstrap config loader (Env vars > /config/config.toml > defaults)
│   ├── crypto/               # AES-256-GCM at-rest secret cipher keyed by /config/master.key
│   ├── db/                   # modernc.org/sqlite split Write (MaxOpenConns=1, _txlock=immediate) & Read pools, migrations
│   ├── decision/             # Release title/range parser + Quality/Release Profile decision engine
│   ├── domain/               # Pure Go types, chapter/volume normalization, naming renderer, errors
│   ├── download/             # Built-in CBZ downloader + ExternalClient adapters (qBittorrent, SABnzbd)
│   ├── ent/                  # Generated Ent ORM client (gitignored)
│   ├── importer/             # Completed download unpacker (os.Root + Zip-Slip/Bomb guards), ComicInfo, image conversion, hardlink
│   ├── indexer/              # Unified Indexer interface: Torznab, Newznab, YAML Scanlator Engine + MangaDex + FlareSolverr + CDP
│   ├── jobs/                 # Servarr Command Queue, Scheduled Tasks, worker lanes
│   ├── library/              # Root Folders (Libraries), Series/Chapter queries, FTS5 search, Disk Scanner, Existing Import
│   ├── media/                # Cover WebP cache, CBZ/CBR (rardecode/v2)/EPUB/PDF reader & ComicInfo.xml codec
│   ├── metadata/             # Merged AniList + MangaDex + MangaUpdates metadata & chapter-list builder
│   ├── netutil/              # Dialer-level SSRF HTTP factory (strict public vs. LAN-allowed local clients)
│   ├── notify/               # Komga/Kavita scan triggers + Discord/Ntfy/Webhook notifications
│   ├── sysops/               # System health checks, SQLite VACUUM INTO backups/restore, structured log ring buffer
│   ├── version/              # Build-time version/commit/date metadata injected via -ldflags
│   └── web/                  # Echo server, HTML/HTMX handlers, /api/v1 JSON & OpenAPI 3.0.3 docs, /opds feed
├── assets/                   # Toonkit CSS sources (compiled by standalone Tailwind v4 CLI)
├── static/                   # Embedded static assets (site.css gitignored, fonts, icons.svg, htmx.min.js)
├── web/templates/            # templ layouts, components, pages, view-models
├── migrations/               # Atlas/Goose versioned SQLite SQL migrations (embedded via //go:embed)
├── scripts/                  # Dev/CI utilities (repeatable README screenshot generator, container smoke test)
└── deploy/                   # Multi-stage distroless Dockerfile & compose templates
```

### Dependency Direction Rules

1. `internal/domain` imports only Go stdlib + `golang.org/x/text` (zero DB, HTTP, or framework imports).
2. `internal/indexer`, `internal/download`, `internal/metadata`, `internal/media`, and `internal/notify` never import `internal/ent` or `internal/web`.
3. `internal/decision` is pure domain logic (no DB or network I/O), making release parsing & profile scoring 100% deterministic and unit-testable.
4. `internal/web` owns `echo.Context`, mapping HTTP inputs to application service calls and returning `templ` views, `/api/v1` JSON DTOs, or `/opds` Atom XML.
5. `web/templates/` imports only `internal/domain` and `web/templates/view` structs — zero Ent, Echo, or SQL logic in `.templ` files.

## 3. Servarr Command Queue + Tracked Downloads Architecture

Mirroring Sonarr/Radarr/Readarr, Chapter City intentionally separates **background commands** from **download tracking**:

### 3.1 Command Queue & Scheduled Tasks (`internal/jobs`)
- Backed by SQLite `commands` and `scheduled_tasks` tables (zero external broker).
- Deduplicates identical in-flight commands (e.g., never runs two `RefreshSeries` for the same series simultaneously).
- Bounded in-process worker lanes prevent slow scrapes or disk scans from starving interactive operations:
  - `metadata` lane (concurrency 2): `RefreshSeries`.
  - `indexer` lane (concurrency 2): `RssSync`, `SyncDefinitions`, `SeriesSearch`, `ChapterSearch`, `VolumeSearch`.
  - `library` lane (concurrency 2): `DiskScan`, `LibraryImport`, `BackupDatabase`, `CheckHealth`, `Housekeeping`.
- Built-in periodic scheduler enqueues commands on configurable intervals (`RSS Sync` 30m, `Refresh Series` 12h, `Disk Scan` 24h, `Sync Definitions` 24h, `Check Health` 6h, `Housekeeping` 24h, `Backup` weekly) — every task also has a 1-click **Run Now** button in `System -> Tasks`.

### 3.2 Tracked Downloads & Completed Download Import (`internal/acquisition` + `internal/download` + `internal/importer`)
- `acquisition.Service` runs the download manager on a lightweight ticker (every 15s when active downloads exist, 60s when idle) combining:
  1. Live queue/history state polled from configured **qBittorrent** and **SABnzbd** clients (scoped to Chapter City's category, e.g., `chaptercity`).
  2. Built-in **HTTP Image-to-CBZ** downloads managed by a bounded download worker pool (default 2 concurrent chapters, configurable delay, sequential per-host page fetching with two-pass cached resume).
- When any tracked download transitions to `completed`, `CompletedDownloadImporter` runs automatically:
  1. Inspects output path (single `.cbz`/`.cbr`/`.zip`, or folder containing nested chapter/volume archives from a batch/season pack).
  2. Parses each file's chapter/volume range via `internal/decision` + embedded `ComicInfo.xml` if present.
  3. If unambiguous: injects/updates `ComicInfo.xml` (with configurable CBZ image conversion from `AppSetting`), renders target path from `AppSetting` naming templates, **hardlinks** (torrents) or **moves** (usenet/CBZ) into the Root Folder, optionally moves superseded single-chapter files to the Recycle Bin when upgraded by a Volume pack, writes `HistoryEvent`, and fires `notify` hooks (Komga/Kavita scan + Discord/Ntfy).
  4. If ambiguous or unparseable: marks the queue item `import_pending` with clear reason so the user can resolve it in 2 clicks via **Manual Import** in `Activity -> Queue`.

## 4. `samber/do/v2` Composition & Ordered Shutdown

- All services are wired in `internal/app/app.go` with concrete registrations and interface consumption (`do.MustInvokeAs[Interface](i)`).
- Shutdown sequence on `SIGINT`/`SIGTERM`:
  1. Stop accepting new HTTP requests (`http.Server.Shutdown`).
  2. Pause new command dispatch and drain active Command Queue & CBZ download workers cleanly (checkpointing SQLite progress).
  3. Run SQLite WAL checkpoint (`PRAGMA wal_checkpoint(TRUNCATE)`) and close DB pools cleanly.

## 5. Echo, HTMX & Zero-Custom-JS Contract

- Three isolated Echo route groups:
  - **Web UI (`/`)**: SSR `templ` pages + HTMX partials (`IsHTMXPartial` + `Vary: HX-Request`), CSRF via Go stdlib `http.CrossOriginProtection`, optional auth middleware (`none` / `forms` with Argon2id + per-IP login rate limit / `external`).
  - **JSON API (`/api/v1`)**: **header-only** `X-Api-Key` authentication (no query-string API key so keys never leak in access logs or referrers), powered by **Huma v2** (`humaecho`) on Echo to auto-generate the OpenAPI 3.0.3 JSON spec (`/api/v1/openapi.json`, also accessible via Web UI session) and drive the self-hosted zero-JS reference page at `/api/v1/docs` with zero manual endpoint duplication.
  - **OPDS Feed (`/opds`)**: OPDS v1.2 Atom XML catalog & CBZ file download streaming (authenticated via `X-Api-Key` or HTTP Basic auth when auth is enabled).
- Central `HTTPErrorHandler`:
  - `/api/*`: structured JSON `{ code, message, request_id }`.
  - HTMX partial requests: `HX-Reswap: none` + `ToastErrorOOB` (`role="alert"`) so errors never fail silently or corrupt the DOM.
  - Full web requests: Toonkit `ErrorPage`.
- Live progress in `Activity -> Queue`, `System -> Tasks`, Series detail pages, live **Interactive Search** streaming (`/series/:id/search/poll/:searchID`), and **Test Scraper** (`/settings/indexers/definitions/:id/test/:runID`) uses **auto-stopping HTMX polling** (`hx-trigger="every 2s"` or `600ms` removed automatically when no active work remains) + OOB counter badges — **zero custom app JavaScript**.
