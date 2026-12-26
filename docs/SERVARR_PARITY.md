# Chapter City — Servarr Parity Tracker

This document is the design reference comparing **Chapter City** against established **Servarr** applications (Sonarr, Radarr, and Readarr/Mangarr forks), classifying options as **Implemented (v1)**, **Planned (v1.1–v1.3)**, or **Intentionally Excluded** (Readarr audio/ebook or non-Docker baggage). Live task tracking, Epics, and status live in the [Chapter City GitHub Project](https://github.com/users/ddervisis/projects/3) and [Milestones](https://github.com/ddervisis/ChapterCity/milestones).

Every planned item must preserve Chapter City's core architectural invariants: pure-Go SQLite (`CGO_ENABLED=0`), Ent-first persistence, `os.Root` containment, zero custom app JS (HTMX + native HTML + CSS), and `Show / Hide Advanced` progressive disclosure.

---

## 1. Navigation & Page Parity Matrix

| Area | Page / Route | Status | Notes |
| --- | --- | --- | --- |
| Primary | **Series** (`/`), **Add New** (`/add`), **Library Import** (`/add/import`) | Implemented (v1) | Direct parent link + active-only sub-links, Update All & RSS Sync toolbar |
| Primary | **Calendar** (`/calendar`) | Implemented (v1) | Chapters, volumes, and estimated releases in 7-day / monthly views |
| Primary | **Activity** (`Queue`, `History`, `Blocklist`) | Implemented (v1) | Live polling, Manual Import, relative timestamps |
| Primary | **Wanted** (`Missing`, `Cutoff Unmet`) | Implemented (v1) | Bulk search, Monitored/All toggle, cross-page sort |
| Settings | **Settings Overview** (`/settings`) | Implemented (v1) | Servarr hub listing all Settings categories |
| Settings | **Media Management** (`/settings/media`) | Implemented (v1) | Naming templates, hardlinks, Recycle Bin, CBZ image format, Root Folders, File Browser, sticky Save toolbar, Show/Hide Advanced |
| Settings | **Profiles** (`/settings/profiles`) | Implemented (v1) | Quality Profiles (cutoff, tier priority arrows, Vol > Ch) + Release Profiles, Show/Hide Advanced |
| Settings | **Indexers** (`/settings/indexers`) | Implemented (v1) | Torznab, Newznab, MangaDex API, YAML scanlators (multi-mirror failover, Source Manifest + Choose Sources, File Browser), FlareSolverr & Headless Browser CDP, live Interactive Search + Inspect & Compare, sticky Save toolbar, Show/Hide Advanced |
| Settings | **Download Clients** (`/settings/downloaders`) | Implemented (v1) | Built-in CBZ, qBittorrent, SABnzbd, type-picker modals, Show/Hide Advanced |
| Settings | **Connect** (`/settings/connections`) | Implemented (v1) | Komga, Kavita, Discord, Ntfy, Generic Webhook, type-picker modals |
| Settings | **General** (`/settings/general`) | Implemented (v1) | Host, Security (Auth + Admin Creds + API Key reveal/rotate), Live Log Level, Backups, 18+ Policy, sticky Save toolbar, Show/Hide Advanced |
| Settings | **Import Lists** (`/settings/import-lists`) | Planned (v1.2) | AniList / MyAnimeList / MangaDex reading-list auto-sync |
| Settings | **Tags** (`/settings/tags`) | Planned (v1.2) | Scope Indexers, Download Clients, and Connections to tagged Series |
| Settings | **Custom Formats** (`/settings/custom-formats`) | Planned (v1.2) | Reusable weighted scoring rules attached to Quality Profiles |
| Settings | **Metadata** (`/settings/metadata`) | Planned (v1.2) | `ComicInfo.xml` embedding policy (`New Downloads` / `All Imports`) + bulk `Embed Metadata` task |
| Settings | **UI** (`/settings/ui`) | Planned (v1.2) | Relative vs absolute dates, 12h/24h time, default Series view, Calendar first day of week |
| System | **Status**, **Tasks**, **Backup**, **Logs** | Implemented (v1) | Health checks (incl. cross-mount hardlinks & reachability), `VACUUM INTO` backups, live structured logs |
| System | **Events** | Planned (v1.2) | Structured application event table (filterable by component/level) distinct from raw log downloads |

---

## 2. Tier 1 — v1.1 Core Settings & Handling Parity

High-value Servarr options that fit directly inside existing Settings pages with minimal schema additions (`AppSetting` columns and existing `ScheduledTask` rows).

### 2.1 Settings → Indexers (`Options` & Toolbar)

| Option | Visibility | Persistence | Behavior |
| --- | --- | --- | --- |
| **Test All Indexers** toolbar button | Always visible | — | Runs `TestIndexer` concurrently across enabled indexers and reports pass/fail summary via toast & health status. |
| **RSS Sync Interval (minutes)** | Advanced | `ScheduledTask` (`RssSync.interval_minutes`) | Configurable interval (default `15`, min `10`, `0` disables automatic RSS grabbing). |
| **Missing / Cutoff Search Interval (minutes)** | Advanced | `ScheduledTask` (new `AutoSearchMissing`) | Optional periodic search for missing/cutoff items (default `0` = off; min `30` when enabled). |
| **Maximum Release Size (MiB)** | Basic | `AppSetting.indexer_max_size_mb` | Global hard ceiling on grabbed release size (`0` = unlimited), evaluated in Decision Engine before download. |
| **Usenet Minimum Age (minutes)** | Basic | `AppSetting.usenet_min_age_minutes` | Delays grabbing brand-new Newznab NZBs until propagation settles (`0` = immediate). |
| **Usenet Retention (days)** | Basic | `AppSetting.usenet_retention_days` | Rejects Newznab releases older than N days (`0` = unlimited). |

### 2.2 Settings → Download Clients (`Handling` & Toolbar)

| Option | Visibility | Persistence | Behavior |
| --- | --- | --- | --- |
| **Test All Clients** toolbar button | Always visible | — | Tests all enabled download clients and surfaces pass/fail summary toast. |
| **Completed Download Handling: Enable** | Basic | `AppSetting.enable_completed_download_handling` | Default `true`. When disabled, completed downloads remain in Queue for manual review instead of auto-importing. |
| **Remove Completed Downloads** (per-client) | Advanced | `DownloadClient.remove_completed` | Default `false` for torrents (preserves seeding; when enabled removes only once client reports seeding complete/paused); optional cleanup for Usenet/SABnzbd history. |
| **Failed Download Handling: Redownload Failed** | Basic | `AppSetting.redownload_failed` | Default `true`. Automatically blocklists failed/corrupt/integrity-failed grabs and triggers an automatic search for the next-best release. |
| **Redownload Failed from Interactive Search** | Advanced | `AppSetting.redownload_failed_interactive` | Default `false`. Controls whether manually grabbed Interactive Search failures also auto-redownload. |

### 2.3 Settings → Media Management (`Naming`, `Folders`, `Importing`, `File Management`)

| Option | Visibility | Persistence | Behavior |
| --- | --- | --- | --- |
| **Rename Chapters & Volumes** toggle | Basic | `AppSetting.rename_files` | Default `true`. When disabled, importer keeps original archive filename inside the Series folder. |
| **Replace Illegal Characters & Colon Replacement** | Basic | `AppSetting.replace_illegal_chars`, `colon_replacement` | Modes: `smart` (`: ` → ` - `), `dash`, `space_dash`, `delete`. Wired directly into `domain.SanitizePathSegment`. |
| **Series Folder Format** | Advanced | `AppSetting.series_folder_template` | Default `{Series Title}`; supports `{Series Title} ({Year})` when creating new series folders. |
| **Create Empty Series Folders** | Advanced | `AppSetting.create_empty_series_folders` | Default `false`. Creates series directory on disk during add/disk scan even before first chapter downloads. |
| **Delete Empty Folders** | Advanced | `AppSetting.delete_empty_folders` | Default `false`. Removes empty series directories during disk scan and after deleting the last media file. |
| **Minimum Free Space (MiB)** & **Skip Free Space Check** | Advanced | `AppSetting.min_free_space_mb`, `skip_free_space_check` | Default `100 MiB`. Aborts import with clear Queue warning if target Root Folder has less free space than configured. |
| **Ignore Deleted Chapters / Volumes** | Basic | `AppSetting.ignore_deleted_media` | Default `false`. When a disk scan sees a previously owned file was deleted from disk, automatically unmonitors that chapter/volume instead of re-downloading it. |
| **Propers and Repacks** | Advanced | `AppSetting.propers_and_repacks` | Modes: `prefer_and_upgrade` (default), `do_not_upgrade`, `do_not_prefer`. Controls whether `v2` / `Proper` / `Repack` releases automatically supersede existing files of the same quality tier. |
| **Rescan Series Folder After Refresh** | Advanced | `AppSetting.rescan_after_refresh` | Modes: `always` (default), `after_manual`, `never`. Controls whether scheduled metadata refreshes also run a disk scan. |
| **Change File Date** | Advanced | `AppSetting.change_file_date` | Modes: `none` (default), `release_date`. Optionally sets imported archive `mtime` to chapter/volume publication date. |

---

## 3. Tier 2 — v1.2 New Servarr Settings Pages

Dedicated sidebar pages under **Settings** (inserted in exact Sonarr/Radarr order) for workflows that outgrow single cards:

### 3.1 `Settings → Import Lists` (`/settings/import-lists`)
- Sync reading lists automatically on a scheduled interval (`ImportListSync` task) from:
  - **AniList** (public username or OAuth list: `CURRENT`, `PLANNING`, `REPEATING`)
  - **MyAnimeList** (public username or client ID: `reading`, `plan_to_read`)
  - **MangaDex** (MDList UUID)
- Per-list configuration: target Root Folder, Quality Profile, Release Profile, Monitoring preset, `Enable Automatic Add`, and `Search on Add`.
- **Import List Exclusions** table so manually deleted series are never re-added by a list sync.

### 3.2 `Settings → Custom Formats` (`/settings/custom-formats`)
- Reusable named scoring rules (e.g. `Official Digital`, `Uncensored`, `Dual Page Spreads`, `Watermarked`) composed of conditions (title regex, scanlator group, language, source protocol, release size).
- Assigned numeric positive/negative scores inside each **Quality Profile** alongside a **Minimum Custom Format Score** and **Upgrade Until Custom Format Score** cutoff.
- Integrates directly into our existing 1:1 Decision Engine score breakdown hover card (`.score-hover-card`).

### 3.3 `Settings → Tags` (`/settings/tags`)
- Create and manage lowercase tags (`manhwa`, `webtoon`, `raw`, `priority`) with usage counts across Series, Indexers, Download Clients, and Connections.
- Enables routing rules: e.g. tag a Series `webtoon` so only matching direct scanlators search it, or scope a Discord Connection to `favorites`-tagged Series.

### 3.4 `Settings → Metadata` (`/settings/metadata`)
- Consolidates archive and sidecar metadata policies:
  - **Write `ComicInfo.xml` To**: `New Downloads` (default), `All Imports` (also embeds on Library Import / Manual Import, never mutating hardlinked seeding torrents), or `Never`.
  - **Bulk `Embed Metadata` Task**: on-demand `System → Tasks` job to write/refresh `ComicInfo.xml` across existing non-hardlinked `.cbz` files.
  - **Reader Sidecar Defaults**: global default for `cover.webp` and `series.json` (overridable per Root Folder).

### 3.5 `Settings → UI` (`/settings/ui`)
- **Date & Time Display**: toggle Relative (`a few seconds ago`) vs Short/Long Absolute dates, and 12h vs 24h clock format.
- **Default Series View**: Poster Grid vs Dense Table.
- **Calendar First Day of Week**: Monday vs Sunday.

---

## 4. Tier 3 — v1.3 Advanced Automation

- **PDF-to-CBZ Conversion** (`Media Management` + `ConvertPDFToCBZ` task): optionally convert imported or existing `.pdf` manga volumes into clean `.cbz` archives (pure-Go rendering or optional sidecar tooling), archiving originals into a configurable folder with optional retention pruning.
- **Watch Root Folders for File Changes**: opt-in `fsnotify` watcher (debounced per series folder) triggering automatic incremental disk scans when external tools drop or rename `.cbz` files.
- **Volume Assembly (Build Volumes from Chapters)**: optional background job bundling completed individual chapter `.cbz` files into a provisional volume `.cbz` until an official digital volume release replaces it automatically.
- **Optional File Permissions (`Set Permissions` / `chmod` / `chown`)**: Advanced Media Management toggle for non-Docker or multi-user NAS deployments (skipped by default in single-UID distroless containers).

---

## 5. Intentionally Excluded (Out of Scope)

These Mangarr / Readarr options are intentionally excluded from Chapter City because they conflict with manga domain modeling, distroless Docker operations, or security invariants:

| Mangarr / Readarr Item | Reason Excluded |
| --- | --- |
| **Settings → Quality** (`Kilobits Per Second` sliders for MP3/FLAC/M4B/AZW3/EPUB) | Readarr audiobook/ebook legacy. Manga image archives are governed by Quality Profile tiers (`Official Digital Volume`, `Scanlator Volume`, etc.) + Release Profile MiB bounds. |
| **Settings → Metadata Source** (`OpenTome` SQLite artifact, `Google Books API Key`) | Book/ISBN catalog infrastructure. Chapter City natively merges **AniList + MangaDex + MangaUpdates** with zero external catalog downloads. |
| **Light Novel Storage** (`Ebooks` / `Audiobooks`), **Tag Audio Files**, **Scrub Audio Tags** | Out of scope — Chapter City focuses strictly on Manga, Manhwa, Manhua, and Webtoons. |
| **Settings → General → Updates** (`Branch`, `Automatic`, `Mechanism`) | Chapter City ships as an immutable read-only distroless Docker container; updates happen via container image pulls (`docker compose pull`). |
| **Settings → General → Enable SSL** | TLS termination belongs at the reverse proxy (Caddy, Traefik, Nginx) in front of the container. |
| **Settings → General → Certificate Validation (Disable)** | Disabling TLS certificate verification weakens transport security and is intentionally not offered. |
| **Import Extra Files (`.srt`, `.nfo`)** | Video/TV subtitle legacy from Sonarr/Radarr; manga metadata is handled via `ComicInfo.xml`, `cover.webp`, and `series.json`. |
