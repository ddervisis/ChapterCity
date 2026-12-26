# Product Concept

## 1. Vision & Core Problem

Self-hosters running media stacks (Sonarr for TV, Radarr for Movies, Komga/Kavita for reading) lack a lean, fast, Go-native automation manager built specifically for **Manga, Manhwa, Manhua, and Webtoons**. Existing book tools (like Readarr, now retired) were designed around an `Author -> Book -> Edition` model tied to Goodreads, which fundamentally clashes with serialized comics (`Series -> Volume -> Chapter 124.5 -> Multi-Language / Multi-Scanlator Release`) and direct web scanlator workflows.

**Chapter City** fills that gap as a **self-hosted Servarr-style manga automation manager**:

- You create **Root Folders** (e.g., `Manga`, `Manhwa`, `Webtoons`) pointing to folders on disk.
- You add desired series from merged **AniList + MangaDex + MangaUpdates** metadata (instead of blindly scraping everything on the internet).
- Chapter City maintains the accurate canonical chapter & volume list for every tracked series.
- You can **interactively search** any chapter, volume, or full series across **Torznab/Newznab** indexers (Prowlarr/Jackett/Usenet) AND **direct scanlator sources** (YAML scanlator definitions & MangaDex) — or let Chapter City **automatically monitor & grab** missing chapters and volume/season batch packs according to your Quality & Release Profiles.
- Downloads are saved cleanly as `.cbz` archives with `ComicInfo.xml`, hardlinked when torrent-seeding, and announced immediately to **Komga**, **Kavita**, or **OPDS** readers.

## 2. Product Boundaries & Policies (v1)

| Dimension | v1 Decision | Rationale |
| --- | --- | --- |
| **Deployment Model** | Single self-hosted container with local **SQLite** database (`/config/chaptercity.db`). | Zero external DB setup; matches Sonarr/Radarr/Readarr operational simplicity. |
| **Users & Auth** | Single-household with Servarr-style optional auth (`none`, `forms`, `external` proxy) + `X-Api-Key`. | Fits LAN, Tailscale, Authelia/Authentik, and standalone deployments seamlessly. |
| **Metadata Authority** | Merged **AniList + MangaDex + MangaUpdates**. | AniList delivers rich art/staff/tags/scores; MangaDex & MangaUpdates supply accurate live chapter/volume lists and release dates. |
| **Content Rating** | **Opt-in NSFW/18+ toggle** (disabled by default in Settings). | Safe default while giving self-hosters full control over their private library. |
| **Languages** | **Multi-language from day 1** via Release Profiles (BCP-47 codes, priority order). | Readers follow English, Japanese, German, French, Spanish, and other scanlations. |
| **Acquisition Sources** | **Both** Torznab/Newznab (Prowlarr/Jackett/Usenet) **and** Direct Web Scanlators (with optional FlareSolverr & Headless Browser CDP proxies, plus multi-mirror failover). | Covers both official tankōbon/batch torrents and fast-moving webtoon/manhwa scanlator chapters. |
| **Download Clients** | Built-in HTTP Image-to-CBZ downloader + **qBittorrent** + **SABnzbd**. | Covers direct scanlators, torrents, and usenet cleanly in v1 behind a pluggable interface. |
| **Output Format** | `.cbz` + `ComicInfo.xml` (recognizing existing `.cbr`/`.epub`/`.pdf` on disk); configurable CBZ image format (`original`, `jpeg_first`, `jpeg`, or `webp`). | Universal compatibility with Komga, Kavita, Panels, KOReader, and desktop thumbnailers without forced quality loss. |
| **Reading Experience** | **Komga & Kavita** library scan webhooks + **OPDS v1.2** feed (no built-in web reader). | Integrates with best-in-class self-hosted readers instead of duplicating them. |
| **Frontend Philosophy** | Server-rendered Go + `templ` + HTMX + Toonkit (**zero custom app JS**, zero Node.js). | Tiny memory footprint (~40 MB RAM), instant UI responsiveness, zero JS build chain. |

## 3. Core User Journeys

### 3.1 Setup Root Folders, Media Management & Profiles (`Settings`)
1. Under **Settings → Media Management**, configure global chapter/volume naming templates (with live preview), hardlinking, Recycle Bin, CBZ image format (`Original`, `Original + JPEG Page 1`, `JPEG`, `WebP`), and one or more named **Root Folders** (e.g., `Manga -> /data/manga`, `Manhwa -> /data/manhwa`), each specifying:
   - Root folder path on disk (with zero-JS File Browser).
   - Default **Quality Profile** & **Release Profile**.
   - Optional folder sidecar metadata (`cover.webp`, `series.json`).
2. Configure **Quality Profiles** (priority order of tiers: e.g., `Official Digital Volume > Scanlator Volume > Official Digital Chapter > Direct Web Chapter > Raw`, plus upgrade cutoff and optional "Upgrade individual chapters when covered by a Volume pack").
3. Configure **Release Profiles** (preferred languages, preferred/ignored scanlator groups, must-contain / must-not-contain keywords, min/max size limits).
4. Configure **Indexers** (Prowlarr/Jackett Torznab/Newznab feeds + direct scanlators/MangaDex + Source Manifest picker + optional FlareSolverr & Headless Browser URLs) and **Download Clients** (qBittorrent, SABnzbd, Built-in CBZ limits).

### 3.2 Add Series or Import Existing Disk Library (`Add New` / `Library Import`)
- **Add New Series**: Search across AniList, MangaDex, and MangaUpdates -> preview cover, authors/artists, genres, release date, and chapter count -> choose target **Root Folder**, **Quality/Release Profile**, **Monitoring mode** (`All`, `Future Only`, `Missing Only`, `None`), and optional **Display Title** -> click **Add Series**.
- **Library Import**: Point Chapter City at an existing Root Folder (e.g. `/data/manga`) -> scans subdirectories & `ComicInfo.xml` -> suggests metadata matches -> confirms and indexes all already-owned `.cbz`/`.cbr`/`.epub`/`.pdf` chapters and volumes without re-downloading.

### 3.3 Series Detail & Interactive / Automatic Search (`/series/{id}`)
- Flush top action toolbar (**Refresh & Scan**, **Search Monitored**, **Interactive Search**, **Manage Files**, **Monitoring**, **Edit**, **Metadata**, **Delete**) + full-width MangaDex-style hero (Cover, Title, Romaji, Author/Artist byline, Monitoring toggle, Root Folder/Profile chips, Links & Tags popovers, Synopsis).
- Full-width connected tabs (**Chapters & Volumes**, **Files**, **Metadata & Aliases**):
  - **Chapters & Volumes**: Grouped by Volume (collapsible `<details>`) with sortable columns, cookie-backed Table Options, **Monitored** toggle, status badge (`Missing`, `Downloading 65%`, `Owned`, `Owned via Vol. 01`, `Cutoff Unmet`), and 1-click **Automatic Search** & **Interactive Search** (live streaming per-indexer progress, provider filter pills, clickable titles, Age, on-demand **Inspect & Side-by-Side Compare** with Page 1 + Middle Page previews, and **Grab**).
  - **Files**: Manage Files editor for mapping unmatched archives, editing quality/group/language in bulk, or deleting files.

### 3.4 Activity Queue, History, Blocklist & Manual Import (`Activity`)
- **Queue**: Live HTMX-polled table showing active qBittorrent torrents, SABnzbd NZBs, and built-in CBZ page downloads (`24/48 pages`), size, status, **Cancel**, **Remove & Blocklist**, and **Manual Import** (for packs whose naming couldn't be matched unambiguously).
- **History**: Filterable, sortable log of `Grabbed`, `Imported`, `Upgraded`, `Failed`, and `Deleted` events.
- **Blocklist**: Releases rejected or failed so automatic RSS sync never grabs them again (with 1-click unblock).

### 3.5 Wanted, Calendar & System (`Wanted`, `Calendar`, `System`)
- **Wanted**: `Missing` (all monitored chapters without files) and `Cutoff Unmet` (owned files eligible for quality/volume upgrade), with bulk **Search Selected** / **Search All**.
- **Calendar**: Recent releases and upcoming scheduled/estimated chapter & volume drops.
- **System**: `Status & Health Checks` (disk space, DB health, client/indexer connectivity, hardlink check), `Tasks` (Command Queue & scheduled jobs with **Run Now**), `Backup` (SQLite online backups + download/restore), and `Logs`.
