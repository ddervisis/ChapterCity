# Data Model (SQLite + Ent + Atlas + FTS5)

## 1. SQLite Runtime Configuration (`internal/db`)

Chapter City uses **pure-Go SQLite (`modernc.org/sqlite`)** so the entire application compiles statically (`CGO_ENABLED=0`) into `gcr.io/distroless/static-debian12:nonroot`.

- **Database Path**: `${CONFIG_DIR}/chaptercity.db` (default `/config/chaptercity.db`).
- **Connection Pragmas** (applied on every connection via DSN/hook):
  - `PRAGMA journal_mode = WAL;` (concurrent readers alongside single writer)
  - `PRAGMA synchronous = NORMAL;` (safe and fast under WAL)
  - `PRAGMA busy_timeout = 5000;` (prevents transient `SQLITE_BUSY` errors)
  - `PRAGMA foreign_keys = ON;` (strict referential integrity)
  - `PRAGMA temp_store = MEMORY;`
  - `PRAGMA cache_size = -16000;` (~16 MiB page cache)
- **Split Write / Read Pool Discipline**:
  - **Write DB (`writeDB` -> Ent write client)**: `SetMaxOpenConns(1)` with DSN `_txlock=immediate` so every write transaction acquires SQLite's `RESERVED` lock upfront instead of upgrading mid-transaction from `SHARED` (which would otherwise fail immediately with `SQLITE_BUSY` regardless of `busy_timeout`).
  - **Read DB (`readDB` -> Ent read client & FTS5 queries)**: Separate pool with `PRAGMA query_only = ON;` and `SetMaxOpenConns(max(4, runtime.NumCPU()))` so concurrent HTTP requests, HTMX pollers, and OPDS readers never block behind background writes under WAL.
- **At-Rest Credential Encryption**:
  - Sensitive third-party secrets stored in SQLite (`Indexer.api_key_enc`, `DownloadClient.password_enc`, `DownloadClient.api_key_enc`, `Connection.secrets_enc`) are encrypted in Go via **AES-256-GCM** using a 32-byte master key loaded from `${CONFIG_DIR}/master.key` (`0600`) or `CHAPTERCITY_MASTER_KEY`. Database backups (`VACUUM INTO`) therefore never contain plaintext third-party credentials.
- **Migrations**:
  - Ent schemas in `ent/schema/` define the source of truth.
  - Atlas generates versioned SQLite SQL files in `migrations/` (`--format=goose`), embedded via `//go:embed`.
  - On startup, before applying pending schema migrations, Chapter City automatically creates a timestamped safety copy of `chaptercity.db` under `/config/backups/pre-migrate/` when a schema upgrade is detected.

## 2. Core Ent Entities

All entities inherit `id` (`UUID` stored as canonical string UUIDv7, immutable PK), `created_at` (`timestamp`), and `updated_at` (`timestamp`) via shared Ent mixins.

### 2.1 `Library`
A named top-level collection mapped to a folder on disk (e.g., `Manga -> /manga`, `Manhwa -> /manhwa`).

| Field | Type | Notes |
| --- | --- | --- |
| `name` | `string` | Unique human label (`Manga`, `Manhwa`, `Webtoons`). |
| `root_path` | `string` | Absolute directory path on disk (unique, validated writable on create/health check). |
| `default_quality_profile_id` | `uuid` | FK -> `QualityProfile`. |
| `default_release_profile_id` | `uuid` | Nullable FK -> `ReleaseProfile`. |
| `naming_template` | `string` | Default: `{Series Title}/Vol.{Volume:00} Ch.{Chapter:000} - {Chapter Title} [{Group}].cbz` (or volume-omitted variant when no volume). |
| `volume_naming_template` | `string` | Default: `{Series Title}/{Series Title} - Vol.{Volume:00} [{Group}].cbz`. |
| `transcode_webp` | `bool` | Default `false`; when `true`, built-in CBZ downloads convert page images to WebP. |
| `webp_quality` | `int` | Default `85` (`50..100`). |
| `write_sidecar_metadata` | `bool` | Default `false`; optionally writes `cover.webp` and `series.json` into series folders for Komga/Kavita. |

### 2.2 `QualityProfile` & `ReleaseProfile`
- **`QualityProfile`**:
  - `name` (unique), `upgrade_allowed` (`bool`), `upgrade_volume_over_chapters` (`bool`, default `true`), `cutoff_tier` (`enum`: `official_digital_volume | scanlator_volume | official_digital_chapter | direct_web_chapter | raw_volume | raw_chapter`), `tier_order_json` (`[]string` ordered highest-to-lowest priority + enabled flags).
- **`ReleaseProfile`**:
  - `name` (unique), `preferred_languages_json` (`[]string`, ordered BCP-47 list e.g. `["en", "ja"]`), `preferred_groups_json` (`[]string`), `ignored_groups_json` (`[]string`), `must_contain_json` (`[]string`), `must_not_contain_json` (`[]string`), `prefer_protocol` (`enum`: `any | torrent | usenet | direct`).

### 2.3 `Series` & `SeriesAlias`
- **`Series`**:
  - `library_id` (FK -> `Library`), `quality_profile_id` (FK -> `QualityProfile`), `release_profile_id` (nullable FK -> `ReleaseProfile`).
  - `slug` (unique URL slug), `folder_name` (relative folder inside `Library.root_path`).
  - `title_canonical` (`string`), `title_canonical_locked` (`bool`, preserves admin-picked display title across metadata refreshes), `title_romaji`, `title_native`.
  - External metadata IDs (nullable, unique when non-null): `anilist_id` (`int`), `mangadex_id` (`string`), `mangaupdates_id` (`int64`), `mal_id` (`int`).
  - `media_type` (`manga | manhwa | manhua | webtoon`), `reading_mode` (`rtl | ltr | long_strip`), `publication_status` (`releasing | finished | hiatus | cancelled | not_yet_released`).
  - `is_adult` (`bool`, default `false`), `monitored` (`bool`, default `true`), `monitor_new_chapters` (`bool`, default `true`).
  - `synopsis_html`, `cover_key` (local WebP under `/config/media/covers/`), `cover_source_url`, `start_year`, `start_date`, `genres_json` (`[]string`), `extra_meta_json` (`authors`, `artists`, `themes`, `format_tags`, `external_links`, `anilist_score`).
  - `linked_provider_refs_json` (optional per-direct-provider remote ID/URL/season-offset mappings, or dedicated `SeriesSourceLink` table below).
  - `last_metadata_sync_at`, `last_disk_scan_at`.
- **`SeriesAlias`**:
  - `series_id` (FK -> `Series`), `alias`, `alias_normalized` (NFKC lowercase), `source` (`anilist | mangadex | mangaupdates | provider | user`), unique `(series_id, alias_normalized)`.
- **`SeriesSourceLink`**:
  - Links a `Series` to a specific direct scanlator `Indexer` (e.g., `example-scanlator` -> `remote_id: "starlight-almanac"`, `remote_url`, `season_chapter_offset`).

### 2.4 `Volume`, `Chapter` & `MediaFile`
- **`Volume`**:
  - `series_id` (FK -> `Series`), `volume_number` (`float64`, e.g., `1`, `2`), `volume_display` (`string`, `"1"`), `title` (`string`), `monitored` (`bool`, default `true`), `release_date` (`nullable time`).
  - Unique `(series_id, volume_number)`.
- **`Chapter`**:
  - `series_id` (FK -> `Series`), `volume_id` (nullable FK -> `Volume`).
  - `chapter_kind` (`main | extra | prologue | oneshot`), `number_numeric` (`float64`, e.g., `124.5`), `number_display` (`string`, `"124.5"`), `title` (`string`).
  - `monitored` (`bool`, default `true`), `released_at` (`nullable time`), `metadata_source` (`mangadex | mangaupdates | provider | disk`).
  - `media_file_id` (nullable FK -> `MediaFile` — points to either a single-chapter `.cbz` OR a Volume pack `.cbz` covering this chapter!).
  - Unique `(series_id, chapter_kind, number_numeric)`.
- **`MediaFile`**:
  - Represents an actual archive file on disk inside a Library root.
  - `series_id` (FK -> `Series`), `relative_path` (unique per series, relative to `Library.root_path`), `file_format` (`cbz | cbr | epub | pdf`), `size_bytes` (`int64`), `page_count` (`int`).
  - `quality_tier` (`official_digital_volume | scanlator_volume | official_digital_chapter | direct_web_chapter | raw_volume | raw_chapter`), `language_code` (BCP-47), `scanlator_group` (`string`), `is_volume_pack` (`bool`), `volume_number` (`nullable float64`), `chapter_start` (`nullable float64`), `chapter_end` (`nullable float64`).
  - `release_title` (original grabbed release name), `match_confidence` (`0..100`), `match_source` (`unmatched | filename | comicinfo | manual`), `imported_at` (`time`).

### 2.5 Indexers, Download Clients, Activity & System
- **`Indexer`**:
  - `name`, `kind` (`torznab | newznab | direct_yaml | direct_mangadex`), `definition_id` (YAML definition ID for `direct_yaml`), `enabled` (`bool`), `enable_rss` (`bool`), `enable_interactive_search` (`bool`), `enable_auto_search` (`bool`).
  - `base_url`, `api_key_enc` (AES-256-GCM encrypted ciphertext for Torznab/Newznab), `categories_json` (`[]int`, e.g., `[7030]` Comics), `rate_limit_rpm` (`int`), `priority` (`int`, `1..50`), `use_flaresolverr` (`bool`), `last_error`, `last_checked_at`.
- **`DownloadClient`**:
  - `name`, `kind` (`builtin_cbz | qbittorrent | sabnzbd`), `enabled` (`bool`), `priority` (`int`).
  - `host`, `port`, `use_ssl`, `url_base`, `username`, `password_enc` (AES-256-GCM), `api_key_enc` (AES-256-GCM), `category` (default `chaptercity`), `remote_path_mapping_from`, `remote_path_mapping_to`, `max_concurrent_downloads` (for `builtin_cbz`, default `2`), `page_delay_ms` (default `400`).
- **`TrackedDownload`**:
  - `download_client_id` (FK -> `DownloadClient`), `external_id` (torrent hash / SAB nzo_id / CBZ UUID), `series_id` (FK -> `Series`), `chapter_id` (nullable FK -> `Chapter`), `volume_id` (nullable FK -> `Volume`), `indexer_id` (nullable FK -> `Indexer`).
  - `release_title`, `protocol` (`torrent | usenet | direct`), `quality_tier`, `language_code`, `scanlator_group`, `source_url`.
  - `state` (`queued | downloading | completed | importing | import_pending | imported | failed | canceled`), `progress_pct` (`float64`), `pages_done` (`int`), `pages_total` (`int`), `size_bytes` (`int64`), `output_path` (`string`), `status_message` (`string`), `grabbed_at`.
- **`HistoryEvent`**:
  - `series_id`, `chapter_id` (nullable), `volume_id` (nullable), `event_type` (`grabbed | downloaded | imported | upgraded | failed | deleted`), `release_title`, `source_name`, `quality_tier`, `language_code`, `details_json`, `occurred_at`.
- **`BlocklistItem`**:
  - `series_id`, `release_title`, `indexer_name`, `protocol`, `source_url`, `reason`, `blocked_at`.
- **`Command` & `ScheduledTask`**:
  - `Command`: `name` (`RssSync | RefreshSeries | DiskScan | SeriesSearch | ChapterSearch | VolumeSearch | BackupDatabase | CheckHealth | Housekeeping | SyncDefinitions`), `lane` (`metadata | indexer | library`), `dedup_key`, `body_json`, `status` (`queued | started | completed | failed | aborted`), `message`, `started_at`, `ended_at`.
  - `ScheduledTask`: `name` (unique), `interval_minutes`, `last_execution_at`, `last_duration_ms`, `next_execution_at`.
- **`Connection`**:
  - `name`, `kind` (`komga | kavita | discord | ntfy | webhook`), `enabled` (`bool`), `on_grab`, `on_import`, `on_upgrade`, `on_health_issue`, `config_json` (non-secret URLs/library IDs), `secrets_enc` (AES-256-GCM encrypted API keys/webhook tokens/auth headers).
- **`AppSetting` & `UserSession`**:
  - `AppSetting`: singleton operational settings persisted in SQLite (`auth_username`, `auth_password_hash` Argon2id, `nsfw_enabled`, `flaresolverr_url`, `browser_cdp_url`, `source_manifest_url`, `recycle_bin_path`, `recycle_bin_cleanup_days`, `use_hardlinks`, `default_chapter_template`, `default_volume_template`, `cbz_image_format`, `cbz_image_quality`, `backup_interval_days`, `backup_retention_count`). Bootstrap/recovery settings (`server.addr`, `server.base_url`, `auth.method`, `auth.api_key`, `log.level`) live in `/config/config.toml` (overridable via env vars).
  - `UserSession`: `token_hash` (SHA-256), `expires_at`, `user_agent`.

## 3. SQLite FTS5 Full-Text Search

A SQLite `FTS5` virtual table (`series_fts`) mirrors `series.title_canonical`, `series.title_romaji`, `series.title_native`, and concatenated `series_aliases` via SQLite triggers (created in an Atlas migration):
- Enables instant `<5ms` prefix & multi-token search across the local library (`Series` index filter & `Add New` duplicate checks) using parameterized raw SQL (`SELECT series_id FROM series_fts WHERE series_fts MATCH ? ORDER BY bm25(series_fts) LIMIT ?`), with a concise comment noting why raw SQL is used instead of Ent.
