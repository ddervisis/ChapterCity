# Chapter City Roadmap

Single source of truth for Chapter City's self-hosted Servarr-style implementation milestones, acceptance gates, and post-v1 evolution. Every milestone is a vertical, verifiable slice.

---

## v1.0 — Self-Hosted Manga/Manhwa/Manhua Automation Manager

### M0 — Repository Skeleton, Pure-Go SQLite & Toonkit App Shell
**Dependencies:** None

- [x] Initialize Go 1.26 module (`github.com/ddervisis/ChapterCity`), standard layout (`cmd/chaptercity`, `internal/*`, `ent/schema`, `api`, `web/templates`, `assets`, `static`, `migrations`, `deploy`).
- [x] Copy Toonkit default theme (`assets/styles/`, self-hosted Nunito fonts, `icons.svg`, `favicon.svg`) and vendor `static/htmx.min.js`; embed `static/` via `//go:embed`.
- [x] Add `Makefile`, `.golangci.yml`, `.gitignore`, `docker-compose.yml` (hot-reload dev container, single container — zero external DB!), multi-stage `deploy/docker/Dockerfile` (`CGO_ENABLED=0`, `-tags nodynamic`, distroless non-root runtime with built-in `--healthcheck`), and GitHub Actions CI.
- [x] Wire `internal/config` (auto-generated `/config/config.toml` `0600` with precedence Env vars > `config.toml` > defaults), `internal/crypto` (AES-256-GCM credential cipher keyed by `/config/master.key` `0600` or `CHAPTERCITY_MASTER_KEY`), pure-Go SQLite (`modernc.org/sqlite`, WAL + `busy_timeout=5000` + `foreign_keys=ON` + split Write DB `MaxOpenConns(1)`/`_txlock=immediate` and Read DB concurrent pool), `internal/netutil` (dialer-level `net.Dialer.Control` SSRF split: strict public vs. LAN-allowed local integrations blocking cloud metadata), Echo (`labstack/echo/v4` + `samber/slog-echo` with secret redaction + HTML/HTMX-OOB/JSON `HTTPErrorHandler`), and `internal/app` via `samber/do/v2` with `/healthz`, `/readyz`, and graceful shutdown.
- [x] Render the Toonkit `.app-shell` Servarr sidebar layout (`Series`, `Add New`, `Wanted`, `Activity`, `Calendar`, `Settings`, `System`), server-rendered Go cookie theme (`POST /preferences/theme`), and `#toast-region` OOB toasts.
- [x] Implement Servarr-style authentication modes (`none`, `forms` username+password with Argon2id + per-IP login brute-force rate limit + timing-safe checks + SQLite `user_sessions`, `external` reverse-proxy mode) and generated header-only `X-Api-Key` for `/api/v1/*` (with `X-Api-Key` or HTTP Basic for `/opds/*`).

**Done when:** `docker compose up` serves the Toonkit `.app-shell` on `:8080`, `/config/config.toml`, `/config/master.key`, and `/config/chaptercity.db` initialize cleanly with `0600` key/config perms, Light/Dark/Auto works with zero FOUC, auth modes / rate-limiting / header-only API key middleware / AES-256-GCM cipher pass unit tests, and `make lint && make test` pass inside Docker.

---

### M1 — SQLite Data Layer, Libraries, Profiles & Multi-Metadata Ingestion
**Dependencies:** M0

- [x] Define Ent schemas in `ent/schema/` with shared `UUIDMixin` (UUIDv7) and `TimeMixin`: `Library`, `QualityProfile`, `ReleaseProfile`, `Series`, `SeriesAlias`, `Volume`, `Chapter`, `MediaFile`, `Indexer`, `DownloadClient`, `TrackedDownload`, `HistoryEvent`, `BlocklistItem`, `Command`, `ScheduledTask`, `Connection`, `AppSetting`, `UserSession`.
- [x] Generate versioned Atlas SQLite migrations in `migrations/` (including `series_fts` FTS5 virtual table + triggers for fast local title/alias search) and embed auto-migration on boot (with automatic pre-migration SQLite backup).
- [x] Implement `internal/domain` pure helpers: title normalizer, chapter/volume/batch-range release parser (`Vol. 01-05`, `v01-v12`, `Ch. 124.5`, `Season 1`, `Complete`, language & scanlator group extraction), BCP-47 normalizer, naming template renderer, and quality scoring primitives with thorough table-driven tests.
- [x] Build `internal/metadata` unified multi-metadata aggregator:
  - **AniList** GraphQL client (canonical info, cover, staff Authors/Artists, non-spoiler Themes/Format tags, external links, scores, opt-in NSFW filter).
  - **MangaDex** API client (canonical chapter lists with exact chapter/volume numbers, chapter titles, multi-language release metadata).
  - **MangaUpdates** API client (current release counts, official volume tracking, scanlator release dates for titles absent from MangaDex).
  - Merged canonical chapter list builder (`MangaDex -> MangaUpdates -> linked direct scanlator providers`) deduplicated by canonical chapter number.
- [x] Build `Settings -> Libraries`, `Settings -> Profiles` (Quality & Release Profiles with up/down priority ordering, language preferences, group prefs, keyword rules, upgrade cutoffs), and `Add New -> Search & Add Series` (choose Library, Profile, Monitoring mode, Display Title override, cached WebP cover in `/config/media/covers/`).

**Done when:** User can create a named Library pointing to `/manga`, configure a Quality/Release Profile, search across AniList/MangaDex/MangaUpdates (with opt-in NSFW toggle), add a series, and view its merged canonical chapter list in the MangaDex-style series detail page.

---

### M2 — Disk Scanner, Existing Library Import & Media Management
**Dependencies:** M1

- [x] Implement `internal/media` archive inspector & packager:
  - Read existing `.cbz`, `.cbr` (pure-Go `github.com/nwaples/rardecode/v2`, zero `unrar` binary), `.epub`, and `.pdf` files and embedded `ComicInfo.xml` metadata.
  - Enforce strict `os.Root` path containment + Zip-Slip rejection (disallowing `..`, absolute paths, and symlinks) and `io.LimitReader` Zip-Bomb caps (per-entry byte cap, total uncompressed byte cap, max entry count) on every archive inspection and extraction.
  - Generate `ComicInfo.xml` (Series, Number, Volume, Title, Writer, Penciller, Genre, Tags, LanguageISO, Web, ScanInformation) and package `.cbz` archives cleanly with optional pure-Go WebP image transcoding (`gen2brain/webp`).
  - Optional `cover.webp` / `series.json` sidecar writer inside series folders.
- [x] Implement `internal/library` Disk Scanner & File Organizer:
  - Rescan any series folder on disk, parse filenames & `ComicInfo.xml`, reconcile `MediaFile` rows with `Chapter` / `Volume` coverage (marking chapters as Owned individually or via Volume pack).
  - Hardlink-first import (falling back to copy/move), configurable naming templates with live preview in `Settings -> Media Management`, and optional Recycle Bin for safe upgrades & deletions.
- [x] Build **Import Existing Library** wizard (`Add New -> Import Existing`): scan unmapped folders inside a Library root, suggest AniList/MangaDex/MU matches, let user confirm/adjust mapping and import existing files cleanly.

**Done when:** Pointing a Library at a folder with existing `.cbz`/`.cbr` manga imports series, maps existing chapters & volumes accurately, writes/reads `ComicInfo.xml`, and safely moves upgraded/deleted files to the Recycle Bin when configured.

---

### M3 — Command Queue, Indexers (Torznab/Newznab + Direct Scanlators) & Interactive Search
**Dependencies:** M1

- [x] Implement Servarr-style SQLite **Command Queue** & **Scheduled Tasks** (`internal/jobs`):
  - Durable `commands` table (`queued | started | completed | failed | aborted`), bounded in-process worker lanes, deduplication, and periodic scheduler (`RSS Sync`, `Refresh Series`, `Disk Scan`, `Check Health`, `Backup`, `Housekeeping`).
  - `System -> Tasks` UI with live HTMX polling showing running commands, last run duration, next run time, and 1-click "Run Now".
- [x] Implement unified `internal/indexer` layer ([ADR 0009](docs/adr/0009-declarative-yaml-scanlator-engine-and-definition-sync.md)):
  - **Torznab & Newznab** client (Prowlarr / Jackett / Usenet compatible) supporting search (`t=search`/`t=book`), RSS sync, category filtering, and release range parsing (individual chapters + volume/season batch packs).
  - **Generic Declarative YAML Scanlator Engine (`internal/indexer/scanlator`) + Native MangaDex API**:
    - Single reusable polling/ripping engine executing `schema_version: 1` YAML definitions (`search`, `chapters`, `pages`) with CSS selectors, JSON/`__NEXT_DATA__` dot-paths, RE2 regexes, transform filters, custom image headers, polite per-host rate limiting, strict public SSRF guards, and optional **FlareSolverr** fallback.
    - 5 built-in CMS presets (`mangastream`, `madara`, `nextjs_json`, `generic_html`, `generic_json`), native **MangaDex** API adapter, and documented example YAML templates (zero third-party scanlator domains hardcoded in the main repo).
    - **3-tier `/config/sources/` layering** (`custom/` > `synced/` > embedded) with live reload, optional remote **HTTP manifest + SHA-256 verified YAML sync** (on-demand + scheduled task, zero `git` binary), and an in-UI **Edit YAML** + **Test Scraper** drawer in `Settings -> Indexers` writing overrides safely to `/config/sources/custom/` via `os.Root`.
- [x] Implement the **Decision Engine**: score every search hit against the series's Quality Profile, Release Profile (preferred/ignored scanlators, language, keywords, size limits, upgrade cutoff), and `BlocklistItem` table — attaching clear human-readable rejection reasons for every disqualified release.
- [x] Build `Settings -> Indexers` (add/edit/test/enable Torznab, Newznab, MangaDex, and YAML Direct Scanlator sources, plus Definition Sync URL, Edit YAML override drawer, and live Test Scraper preview) and **Interactive Search** + **Automatic Search** on Series, Volume, and individual Chapter rows (HTMX modal/panel listing scored hits, source badges, language, size/pages, batch range, rejection reasons, and 1-click **Grab**).

**Done when:** User can configure a Torznab/Newznab indexer (e.g. Prowlarr), sync or author/edit a YAML scanlator definition in `/config/sources/custom/` or the UI without restarting, test search/chapter/page extraction live, click **Interactive Search** on a chapter or volume/batch pack to see ranked results with transparent scores/rejection reasons, and trigger manual or scheduled tasks from `System -> Tasks`.

---

### M4 — Download Clients, Tracked Downloads & Completed Download Import
**Dependencies:** M2, M3

- [x] Implement `internal/download` clients behind a clean `DownloadClient` interface:
  - **Built-in HTTP Image-to-CBZ Downloader**: polite per-host rate-limited sequential page downloader with bounded concurrency (configurable 1–2 simultaneous chapters), retry/resume on partial page failures, optional FlareSolverr routing, live `downloaded_pages / total_pages` progress persisted in SQLite, assembling `.cbz` + `ComicInfo.xml` (and optional WebP transcode).
  - **qBittorrent** Web API v2 client (category tagging, add torrent/magnet, poll live progress/ETA/save-path, remove/keep seeding).
  - **SABnzbd** API client (category tagging, add NZB URL, poll live queue & history, cleanup).
- [x] Implement **Tracked Downloads & Completed Download Handler**:
  - Polls qBittorrent/SABnzbd + built-in CBZ downloads on a background loop; updates `TrackedDownload` rows.
  - On completion: inspects single files or nested batch/volume folders, unpacks/matches individual `.cbz`/volume files to `Chapter`/`Volume` rows, hardlinks (torrents) or moves (usenet/CBZ) into the Library using the naming template, optionally replaces lower-quality single chapters when an official Volume pack upgrades them (moving old files to Recycle Bin), and records `HistoryEvent`.
- [x] Build `Settings -> Download Clients` (add/edit/test qBittorrent, SABnzbd, Built-in CBZ settings) and the **Activity** triad (`Activity -> Queue` with live 2s HTMX progress bars, Cancel, Remove & Blocklist, and **Manual Import** for unmatched downloads; `Activity -> History`; `Activity -> Blocklist`).

**Done when:** Grabbing a chapter from a direct scanlator downloads pages into a tagged `.cbz` with live page progress; grabbing a volume pack torrent/NZB sends it to qBittorrent/SABnzbd, tracks live progress in `Activity -> Queue`, and automatically hardlinks/imports nested chapters/volumes into the Library upon completion.

---

### M5 — Automation, Wanted, Calendar, Connections & OPDS
**Dependencies:** M3, M4

- [x] Wire automated **RSS / Scanlator Sync** scheduled task: periodically polls enabled Torznab/Newznab RSS feeds and linked direct scanlators, runs the Decision Engine for monitored missing/cutoff-unmet chapters & volume packs, and auto-grabs top-scoring non-blocklisted releases.
- [x] Build **Wanted** (`Wanted -> Missing` monitored chapters + `Wanted -> Cutoff Unmet` upgradeable chapters/volumes with bulk "Search Selected / Search All") and **Calendar** (recent releases + estimated/scheduled upcoming chapter & volume drops).
- [x] Implement `internal/notify` **Connections** (`Settings -> Connections`):
  - **Komga** and **Kavita** post-import library scan triggers.
  - **Discord**, **Ntfy**, and **Generic JSON Webhook** notifications (configurable per event: On Grab, On Import, On Upgrade, On Health Issue).
- [x] Expose **OPDS v1.2** feed (`/opds`, protected by API key or Basic auth) serving Libraries, Series, and local `.cbz` downloads directly to OPDS-compatible readers (KOReader, Panels, Chunky, Paperback).

**Done when:** Monitored series automatically grab and import new chapter drops on schedule, Komga/Kavita refreshes immediately after import, notifications fire cleanly, Wanted & Calendar reflect live library state, and an OPDS client can browse and download CBZs from `/opds`.

---

### M6 — Public `/api/v1` OpenAPI, System Health, Backups & Production Launch
**Dependencies:** M4, M5

- [x] Complete versioned `/api/v1` JSON API (authenticated via `X-Api-Key`) with OpenAPI 3.0.3 spec (`/api/v1/openapi.json` & self-hosted zero-JS reference at `/api/v1/docs`) covering Libraries, Series, Chapters, Search/Grab, Queue, History, Tasks, and System Status.
- [x] Build **System** suite:
  - `System -> Status & Health Checks`: disk space per Root Folder, database size, unreachable download clients/indexers/FlareSolverr, missing root folders, cross-mount hardlink check, and auth-exposure warning when `auth.method` is `none`/`external` on an apparently public host/reverse proxy.
  - `System -> Backup`: scheduled & on-demand SQLite Online Backup (`VACUUM INTO`) bundled into `/config/backups/chaptercity_backup_YYYYMMDD_HHMMSS.zip`, 1-click download, retention pruning, and integrity-checked staged/CLI restore workflow.
  - `System -> Logs`: live tailable structured log viewer + log download.
- [x] Finalize single-container production `Dockerfile` (`distroless`, `CGO_ENABLED=0`, `-tags nodynamic`, `--healthcheck`), `docker-compose.prod.yml` documentation, backup/restore drill verification, and full launch audit (`make lint`, `make test`, `govulncheck`, dark-mode sticker audit, zero-JS fallback verification).

**Done when:** Single `chaptercity` container deploys cleanly with `/config` and a single shared `/data` volume, passes all health/lint/race/vuln/backup-restore drills, and automates end-to-end manga/manhwa/manhua acquisition smoothly.

---

## Post-v1 Roadmap

For the full feature-by-feature comparison against Sonarr, Radarr, and Mangarr/Readarr (including planned v1.1–v1.3 settings and intentionally excluded items), see [`docs/SERVARR_PARITY.md`](docs/SERVARR_PARITY.md).

### v1.1 — Servarr Core Settings & Handling Parity
- **Indexers**: `Test All Indexers` toolbar action, configurable `RSS Sync Interval`, global `Maximum Release Size (MiB)`, Usenet `Minimum Age` & `Retention`, optional periodic missing/cutoff search interval.
- **Download Clients**: `Test All Clients` toolbar action, `Completed Download Handling` toggle, per-client `Remove Completed Downloads`, `Failed Download Handling` (`Redownload Failed` + automatic blocklist).
- **Media Management**: `Rename Chapters/Volumes` toggle, `Replace Illegal Characters` / `Colon Replacement`, `Series Folder Format`, `Delete Empty Folders`, `Minimum Free Space` guard, `Ignore Deleted Chapters/Volumes` (auto-unmonitor on disk delete), `Propers and Repacks`, `Rescan After Refresh` policy.

### v1.2 — Client Breadth & New Servarr Settings Pages
- Additional download clients: **Transmission**, **Deluge**, **NZBGet**.
- `Settings -> Import Lists` (sync AniList / MyAnimeList / MangaDex reading lists automatically + exclusions).
- `Settings -> Custom Formats` (reusable weighted scoring rules attached to Quality Profiles).
- `Settings -> Tags` (scope Indexers, Download Clients, and Connections to tagged Series).
- `Settings -> Metadata` (`ComicInfo.xml` embedding policy + bulk `Embed Metadata` task) & `Settings -> UI` (date/time format, defaults) + `System -> Events`.

### v1.3 — Advanced Automation
- **Volume Assembly** (merge completed individual chapter CBZs into provisional volume CBZs until an official volume replaces them).
- **PDF-to-CBZ Conversion**, opt-in **Watch Root Folders** (`fsnotify` auto-rescan), and optional `chmod`/`chown` permissions.
- Optional Prowlarr auto-sync `/api/v1` compatibility shim.

### v2.0 — Optional Built-In Reader & Multi-User Extensions
- Optional built-in web reader (RTL / LTR / Long-Strip directly from local `.cbz` files) for users who don't run Komga/Kavita.
- Request front-end integration (Overseerr / Jellyseerr / Storyrr-compatible request API).
