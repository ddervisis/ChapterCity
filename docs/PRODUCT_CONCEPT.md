# Product Concept

## 1. Vision & Core Problem

Self-hosters running media stacks (Sonarr for TV, Radarr for Movies, Komga/Kavita for reading) lack a lean, fast, Go-native automation manager built specifically for **Manga, Manhwa, Manhua, and Webtoons**. Existing book tools (like Readarr, now retired) were designed around an `Author -> Book -> Edition` model tied to Goodreads, which fundamentally clashes with serialized comics (`Series -> Volume -> Chapter 124.5 -> Multi-Language / Multi-Scanlator Release`) and direct web scanlator workflows.

**Chapter City** fills that gap as a **self-hosted Servarr-style manga automation manager**:

- You create **Libraries** (e.g., `Manga`, `Manhwa`, `Webtoons`) pointing to folders on disk.
- You add desired series from merged **AniList + MangaDex + MangaUpdates** metadata (instead of blindly scraping everything on the internet).
- Chapter City maintains the accurate canonical chapter & volume list for every tracked series.
- You can **interactively search** any chapter, volume, or full series across **Torznab/Newznab** indexers (Prowlarr/Jackett/Nyaa/Usenet) AND **direct scanlator websites** (Asura Scans, Flame Comics, Genz Toon, MangaDex) — or let Chapter City **automatically monitor & grab** missing chapters and volume/season batch packs according to your Quality & Release Profiles.
- Downloads are saved cleanly as `.cbz` archives with `ComicInfo.xml`, hardlinked when torrent-seeding, and announced immediately to **Komga**, **Kavita**, or **OPDS** readers.

## 2. Product Boundaries & Policies (v1)

| Dimension | v1 Decision | Rationale |
| --- | --- | --- |
| **Deployment Model** | Single self-hosted container with local **SQLite** database (`/config/chaptercity.db`). | Zero external DB setup; matches Sonarr/Radarr/Readarr operational simplicity. |
| **Users & Auth** | Single-household with Servarr-style optional auth (`none`, `forms`, `external` proxy) + `X-Api-Key`. | Fits LAN, Tailscale, Authelia/Authentik, and standalone deployments seamlessly. |
| **Metadata Authority** | Merged **AniList + MangaDex + MangaUpdates**. | AniList delivers rich art/staff/tags/scores; MangaDex & MangaUpdates supply accurate live chapter/volume lists and release dates. |
| **Content Rating** | **Opt-in NSFW/18+ toggle** (disabled by default in Settings). | Safe default while giving self-hosters full control over their private library. |
| **Languages** | **Multi-language from day 1** via Release Profiles (BCP-47 codes, priority order). | Readers follow English, Japanese, German, French, Spanish, and other scanlations. |
| **Acquisition Sources** | **Both** Torznab/Newznab (Prowlarr/Nyaa/Usenet) **and** Direct Web Scanlators (with optional FlareSolverr URL). | Covers both official tankōbon/batch torrents and fast-moving webtoon/manhwa scanlator chapters. |
| **Download Clients** | Built-in HTTP Image-to-CBZ downloader + **qBittorrent** + **SABnzbd**. | Covers direct scanlators, torrents, and usenet cleanly in v1 behind a pluggable interface. |
| **Output Format** | `.cbz` + `ComicInfo.xml` (recognizing existing `.cbr`/`.epub`/`.pdf` on disk); keep original images with opt-in WebP transcoding. | Universal compatibility with Komga, Kavita, Panels, KOReader, and Mihon without forced quality loss. |
| **Reading Experience** | **Komga & Kavita** library scan webhooks + **OPDS v1.2** feed (no built-in web reader in v1). | Integrates with best-in-class self-hosted readers instead of duplicating them. |
| **Frontend Philosophy** | Server-rendered Go + `templ` + HTMX + Toonkit (**zero custom app JS**, zero Node.js). | Tiny memory footprint (~40 MB RAM), instant UI responsiveness, zero JS build chain. |

## 3. Core User Journeys

### 3.1 Setup Libraries & Profiles (`Settings`)
1. Create one or more named **Libraries** (e.g., `Manga -> /manga`, `Manhwa -> /manhwa`), each specifying:
   - Root folder path on disk.
   - Default **Quality Profile** & **Release Profile**.
   - Default file/folder naming template (e.g., `{Series Title}/Vol.{Volume:00} Ch.{Chapter:000} - {Chapter Title} [{Group}].cbz`).
   - Image handling (`Keep Originals` vs `Transcode to WebP`) and optional folder sidecar metadata (`cover.webp`, `series.json`).
2. Configure **Quality Profiles** (priority order of tiers: e.g., `Official Digital Volume > Scanlator Volume > Direct Web Scanlator > Raw`, plus upgrade cutoff and optional "Upgrade individual chapters when covered by a Volume pack").
3. Configure **Release Profiles** (preferred languages, preferred/ignored scanlator groups, must-contain / must-not-contain keywords).
4. Configure **Indexers** (Prowlarr/Jackett Torznab/Newznab feeds + direct scanlators Asura/Flame/Genz/MangaDex + optional FlareSolverr URL) and **Download Clients** (qBittorrent, SABnzbd, Built-in CBZ limits).

### 3.2 Add Series or Import Existing Disk Library (`Add New`)
- **Add New Series**: Search across AniList, MangaDex, and MangaUpdates -> preview cover, authors/artists, genres, release date, and chapter count -> choose target **Library**, **Quality/Release Profile**, **Monitoring mode** (`All`, `Future Only`, `Missing Only`, `None`), and optional **Display Title** -> click **Add Series** (or **Add + Search Missing**).
- **Import Existing Library**: Point Chapter City at an existing `/manga` folder -> scans subdirectories & `ComicInfo.xml` -> suggests metadata matches -> confirms and indexes all already-owned `.cbz`/`.cbr`/`.epub`/`.pdf` chapters and volumes without re-downloading.

### 3.3 Series Detail & Interactive / Automatic Search (`/series/{id}`)
- Compact MangaDex-style hero (Cover, Title, Romaji, Author/Artist byline, Monitoring toggle, **Refresh Metadata**, **Rescan Disk**, **Search Monitored**, **Interactive Pack Search**, **Edit / Delete**) + Synopsis.
- Two-column body:
  - **Left Metadata Sidebar**: Authors, Artists, Genres, Themes, Format, Track links (AniList/MAL/MangaDex/MU), Alternative Titles, and Disk Path/Size.
  - **Right Chapter & Volume Tree**: Grouped by Volume (collapsible `<details open>`) or flat chapter list:
    - Each chapter shows its **Monitored** toggle, chapter number & title, status badge (`Missing`, `Downloading 65%`, `Owned [CBZ · Official Digital]`, `Owned via Vol. 01`, `Cutoff Unmet`), and two 1-click actions:
      - **Automatic Search** (finds and grabs the highest-scoring release automatically).
      - **Interactive Search** (opens a live scored table of every hit from Torznab/Newznab & direct scanlators showing source, language, group, quality tier, size/pages, batch range, rejection reasons, and **Grab** button).
    - Volume/Series header also offers **Search Volume / Batch Pack** to grab full `Vol. 01-05`, `Season 1`, or `Complete` packs in one click.

### 3.4 Activity Queue, History, Blocklist & Manual Import (`Activity`)
- **Queue**: Live HTMX-polled table showing active qBittorrent torrents, SABnzbd NZBs, and built-in CBZ page downloads (`24 / 48 pages`), ETA, status, **Cancel**, **Remove & Blocklist**, and **Manual Import** (for packs whose naming couldn't be matched unambiguously).
- **History**: Full searchable log of `Grabbed`, `Downloaded`, `Imported`, `Upgraded`, `Failed`, and `Deleted` events.
- **Blocklist**: Releases rejected or failed so automatic RSS sync never grabs them again (with 1-click unblock).

### 3.5 Wanted, Calendar & System (`Wanted`, `Calendar`, `System`)
- **Wanted**: `Missing` (all monitored chapters without files) and `Cutoff Unmet` (owned files eligible for quality/volume upgrade), with bulk **Search Selected** / **Search All**.
- **Calendar**: Recent releases and upcoming scheduled/estimated chapter & volume drops.
- **System**: `Status & Health Checks` (disk space, DB health, client/indexer connectivity, hardlink check), `Tasks` (Command Queue & scheduled jobs with **Run Now**), `Backup` (SQLite online backups + download/restore), and `Logs`.
