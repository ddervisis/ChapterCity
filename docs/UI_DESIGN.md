# UI Design & Toonkit System

## 1. Visual Language (Toonkit Warm-Paper *arr Aesthetic)

Chapter City pairs Servarr's proven operational clarity with **[Toonkit](../toonkit)**'s warm-paper, bold-ink, tactile keycap design system:

- **Default Toonkit Palette**:
  - Light canvas: `--color-paper: #efe6da`, sticker surfaces `#f7f0e6` (`bg-paper-soft`), `--color-ink: #231e2d`, accents `--color-powder` (`#b9b6fb`), `--color-candy` (`#ff87ad`), `--color-butter` (`#ffdf74`), `--color-leaf` (`#9ad486`), `--color-lilac` (`#d8b4fe`).
  - Dark mode: deep slate canvas (`#1b1724`) with Toonkit's **light-sticker `.surface` contract** — cards, `.cap` buttons, tables, modals, and sidebar panels stay crisp high-contrast warm-paper stickers with zero muddy dark-on-dark ambiguity.
- **Zero-Node, Zero-Custom-JS Asset Pipeline**:
  - Standalone Tailwind CSS v4 CLI compiles `assets/styles/site.css` -> `static/site.css --minify` (all `@import` lines strictly above `@source "../../web/templates"` and `@custom-variant dark`).
  - Self-hosted Nunito WOFF2 display fonts (`static/fonts/`), `static/icons.svg` sprite, `static/favicon.svg`, and vendored `static/htmx.min.js` embedded via `//go:embed`.
  - **Zero custom app JavaScript**: native HTML `<details>`, `popover="auto"`, `<datalist>`, Go cookie theme (`POST /preferences/theme`), HTMX `hx-swap-oob` toasts/badges, and auto-stopping HTMX polling (`hx-trigger="every 2s"`).

## 2. Global Navigation (`.app-shell` Servarr Sidebar)

```
┌─────────────────────────────────────────────────────────────────────────┐
│ [Logo] Chapter City     [Quick Search library / Add New...]   [L|D|A]   │
├──────────────────┬──────────────────────────────────────────────────────┤
│ CONSOLE          │  Main Workspace                                      │
│  ▪ Series        │   - Breadcrumb / Action Bar                          │
│  ▪ Add New       │   - Filter / View Controls                           │
│  ▪ Wanted   [12] │   - Live HTMX Content Region                         │
│  ▪ Activity  [2] │                                                      │
│  ▪ Calendar      │                                                      │
│  ───────────     │                                                      │
│  ▪ Settings      │                                                      │
│    - Libraries   │                                                      │
│    - Profiles    │                                                      │
│    - Indexers    │                                                      │
│    - Downloaders │                                                      │
│    - Media Mgmt  │                                                      │
│    - Connections │                                                      │
│    - General     │                                                      │
│  ▪ System    [!] │                                                      │
│    - Status      │                                                      │
│    - Tasks       │                                                      │
│    - Backup      │                                                      │
│    - Logs        │                                                      │
└──────────────────┴──────────────────────────────────────────────────────┘
```

- **Live OOB Sidebar Badges**: `Activity` shows active queue count (`#nav-badge-queue`), `Wanted` shows missing monitored count (`#nav-badge-wanted`), and `System` shows a warning badge (`#nav-badge-health`) when health checks detect an issue — updated via HTMX OOB swaps.
- **Mobile Drawer**: Native `popover="auto"` `.site-drawer` mirroring the exact sidebar sections.

## 3. Page-by-Page Blueprint

### 3.1 Series Index (`/`)
- Filter bar: Library pills (`All Libraries`, `Manga`, `Manhwa`, ...), Status filter (`All`, `Monitored`, `Missing`, `Continuing`, `Ended`), Sort (`Title`, `Latest Release`, `Missing Count`, `Added`, `Disk Size`), and View toggle (**Poster Grid** using flush-cover `.cap-card` with owned/total progress bar `43 / 54` vs **Dense Table**).
- Instant FTS5 search box filtering tracked series via HTMX (`hx-get="/"`, `hx-trigger="input changed delay:200ms"`).

### 3.2 Add New Series (`/add` & `/add/import`)
- **Search Tab**: Multi-metadata search bar querying AniList + MangaDex + MangaUpdates (with an opt-in NSFW badge/toggle when enabled in Settings). Full unclipped result cards showing cover, full English/Romaji/Native titles, release date (`YYYY-MM-DD`), format/status, and `Already in Library` link OR inline **Add Form** (Library `<select>`, Quality Profile, Release Profile, Monitoring preset, Display Title selector, **Add Series** / **Add + Search Missing**).
- **Import Existing Library Tab**: Select a Library root -> scans unmapped folders on disk -> shows folder name + detected CBZ count + suggested AniList/MangaDex/MU match -> 1-click **Import & Map**.

### 3.3 Series Detail (`/series/{id}`)
- **Compact Hero Band (`bg-powder-soft border-b-2 border-ink`)**:
  - Framed WebP cover, Title + Romaji + Author/Artist byline, Monitored toggle button, format/status/year/owned-chapters chips, and action keycaps: **Refresh Metadata**, **Rescan Disk**, **Search Monitored**, **Interactive Pack Search**, **Edit Settings**, **Delete** (opens native `popover` confirm dialog with `Delete files on disk` checkbox defaulted OFF).
  - Synopsis right below.
- **2-Column MangaDex-Style Body (`lg:grid-cols-[17.5rem_minmax(0,1fr)]`)**:
  - **Left Metadata Sidebar**: Authors, Artists, Genres, Themes, Format, Track links (AniList/MAL/MangaDex/MU), Disk Path & Size, Linked Direct Sources (with per-provider search/link!), and Alternative Titles (with 1-click **Use as Display Title**).
  - **Right Volume & Chapter Tree (`#series-chapters`)**:
    - Collapsible `<details open class="chapter-tree">` per Volume (with volume-level Monitored toggle + **Auto Search Vol** + **Interactive Vol Search**) and flat/tree rows per Chapter:
      - Monitored bookmark toggle (`hx-post`), Chapter number & title, status pill (`Missing`, `Downloading 65%` live-polled, `CBZ · Official Digital`, `Via Vol. 01`, `Cutoff Unmet`), file size/language/group, and compact **Auto Search** + **Interactive Search** + **Delete File** buttons.
    - Clicking **Interactive Search** opens a Toonkit `popover` / inline scored release panel listing every Torznab/Newznab + Direct Scanlator result with Quality Tier, Language, Group, Size/Pages, Batch Range, Seeders, Rejection badges, and **Grab** button.

### 3.4 Activity (`/activity/queue`, `/activity/history`, `/activity/blocklist`)
- **Queue**: Auto-polling (`hx-trigger="every 2s"` while active downloads exist, slowing/stopping when empty) showing series, chapter/volume range, source/client, live progress bar (`24/48 pages` or `68% · 4.2 MB/s`), status, **Cancel**, **Remove & Blocklist**, and **Manual Import** modal for `import_pending` items.
- **History**: Filterable table (`Grabbed`, `Imported`, `Upgraded`, `Failed`, `Deleted`) with expandable details.
- **Blocklist**: Table of blocked releases with 1-click **Remove from Blocklist**.

### 3.5 Wanted (`/wanted/missing`, `/wanted/cutoff`), Calendar (`/calendar`), Settings (`/settings/*`), System (`/system/*`)
- **Wanted**: Paginated table of monitored missing or cutoff-unmet chapters with bulk checkboxes + **Search Selected** / **Search All**.
- **Calendar**: 7-day / monthly schedule grid of recent & upcoming chapter/volume drops.
- **Settings**: Clean tabbed Toonkit forms with inline `Test` buttons (Test qBittorrent, Test SABnzbd, Test Indexer, Test FlareSolverr, Test Komga/Kavita/Discord) returning instant OOB toasts, and up/down priority buttons for Quality Profile tiers (zero JS drag-and-drop needed).
- **System**: Health check banner cards, `Tasks` table with live HTMX polling + **Run Now**, `Backup` list with **Backup Now** + Download + Restore, and `Logs` viewer.
