# UI Design & Toonkit System

## 1. Visual Language (Toonkit Warm-Paper *arr Aesthetic)

Chapter City pairs Servarr's proven operational clarity with **[Toonkit](https://github.com/ddervisis/toonkit)**'s warm-paper, bold-ink, tactile keycap design system:

- **Default Toonkit Palette**:
  - Light mode: warm-paper canvas (`--color-paper: #fbf6ed`), card surfaces `#fff9f2` (`bg-paper-soft`), `--color-ink: #231e2d`, `--color-border: #231e2d`, `--color-accent: #6c5ce7`, accents `--color-powder` (`#b9b6fb`), `--color-candy` (`#ff87ad`), `--color-butter` (`#f5c84b`), `--color-leaf` (`#8fd0a8`), `--color-lilac` (`#c9a8e6`).
  - Dark mode (`#theme-state[data-theme="dark"]` & `prefers-color-scheme: dark` when `#theme-state[data-theme="auto"]`, switched in place via HTMX OOB + CSS `:has()` with zero page reload): **Dark Plum-Charcoal** semantic palette — deep canvas (`#15131c`), elevated dark cards/sidebar/modals (`#1e1b28`), nested wells/headers (`#2b263b`), crisp off-white text (`#ede8f2`), subtle plum-slate borders (`--color-border: #4d4566`, overriding `.border-ink` so 2px outlines never flash stark white), darkened accent bands (`#3b336b` indigo header, `#25203a` hero & volume/chapter card headers, `#1c5c3e`/`#237a4e` emerald Owned/Enabled badges, `#4c3d96`/`#5645a8` Royal Lilac secondary buttons), Cool Silver-Mist (`#dcd6ea`) neutral `.cap` keycaps and `.chip` pills, vivid `#6c5ce7`/`#a79bfa` violet active/hover accents, white `.toggle` knobs, vivid progress bars, and light SVG `.select-chevron` arrows.
- **Zero-Node, Zero-Custom-JS Asset Pipeline**:
  - Standalone Tailwind CSS v4 CLI compiles `assets/styles/site.css` -> `static/site.css --minify` (all `@import` lines strictly above `@source "../../web/templates"` and `@custom-variant dark`).
  - Self-hosted Nunito WOFF2 display fonts (`static/fonts/`), Lucide (`ISC`) inline SVG icon sprite (`static/icons.svg` + custom `#logo` brand mark), `static/favicon.svg`, and vendored `static/htmx.min.js` embedded via `//go:embed`.
  - **Zero custom app JavaScript**: native HTML `<details>`, `popover="auto"`, `<datalist>`, Go cookie + HTMX OOB theme switcher (`POST /preferences/theme`), HTMX `hx-swap-oob` toasts/badges, and auto-stopping HTMX polling (`hx-trigger="every 2s"`).

## 2. Global Navigation (`.app-shell` Servarr Sidebar)

```
┌─────────────────────────────────────────────────────────────────────────┐
│ [Logo] Chapter City     [Quick Search library / Add New...]   [L|D|A]   │
├──────────────────┬──────────────────────────────────────────────────────┤
│  ▪ Series        │   - Breadcrumb / Action Bar                          │
│    - Add New     │   - Filter / View Controls                           │
│    - Library Imp │   - Live HTMX Content Region                         │
│  ▪ Calendar      │                                                      │
│  ▪ Activity  [2] │                                                      │
│    - Queue       │                                                      │
│    - History     │                                                      │
│    - Blocklist   │                                                      │
│  ▪ Wanted   [12] │                                                      │
│    - Missing     │                                                      │
│    - Cutoff      │                                                      │
│  ───────────     │                                                      │
│  ▪ Settings      │                                                      │
│    - Media Mgmt  │   (Naming, Importing, CBZ Format, & Root Folders)    │
│    - Profiles    │                                                      │
│    - Indexers    │                                                      │
│    - Download Cl │                                                      │
│    - Connect     │                                                      │
│    - General     │                                                      │
│  ▪ System    [!] │                                                      │
│    - Status      │                                                      │
│    - Tasks       │                                                      │
│    - Backup      │                                                      │
│    - Logs        │                                                      │
└──────────────────┴──────────────────────────────────────────────────────┘
```

- **Live OOB Sidebar Badges & Bottom-Left Task/Toast Tray**: `Activity` shows active queue count (`#nav-badge-queue`), `Wanted` shows missing monitored count (`#nav-badge-wanted`), and `System` shows a warning badge (`#nav-badge-health`) when health checks detect an issue — kept live across every page via a lightweight `GET /partials/nav-badges` (`every 10s`) OOB poller plus immediate OOB swaps on actions. Action notices, scan completions, errors, and running tasks render compactly in the pinned bottom-left sidebar tray (`#sidebar-tasks` + `#toast-region`) like Sonarr/Radarr, never pushing the top action toolbar down.
- **Zero-JS Progressive Disclosure (`Show / Hide Advanced`)**: Settings pages (`Media Management`, `Profiles`, `Indexers`, `Download Clients`, `General`) share a Servarr-style top action toolbar backed by a Go cookie (`POST /preferences/advanced`) hiding advanced fields until enabled while safely preserving saved advanced values on form submission.
- **Mobile Drawer**: Native `popover="auto"` `.site-drawer` mirroring the exact sidebar sections.

## 3. Page-by-Page Blueprint

### 3.1 Series Index (`/`)
- Full-width workspace (zero centered max-width dead space) with a sticky Servarr `.toolbar-action` bar (**Update All**, **RSS Sync** left; clearable FTS5 search chip, **Options** popover modal, and exclusive zero-JS Toonkit `<details name="series-toolbar-menu">` **View**, **Sort**, and **Filter** icon dropdowns right).
- Supports three views (**Posters**, **Overview** horizontal poster + synopsis/metadata cards, and **Table** sortable dense rows) plus a cookie-persisted **Poster Options** modal (`POST /preferences/posters`, `chaptercity_posters` `HttpOnly` cookie) configuring Poster Size (`Small`/`Medium`/`Large`), Detailed Progress Bar, Title/Monitored/Root Folder/Format/Quality Profile visibility, and hover Quick Search (`Add New` and `Library Import` live in the `Series` sidebar sub-nav and empty-state CTA).

### 3.2 Add New Series (`/add` & `/add/import`)
- **Search Tab**: Multi-metadata search bar querying AniList + MangaDex + MangaUpdates (with an opt-in NSFW badge/toggle when enabled in Settings). Full unclipped result cards showing cover, full English/Romaji/Native titles, Authors/Artists, release date (`YYYY-MM-DD`), format/status, and `Already in Library` link OR inline **Add Form** (Root Folder `<select>`, Quality Profile, Release Profile, Monitoring preset, Display Title selector, **Add Series**).
- **Library Import Tab** (directly linked under `Series` in the sidebar): Select a Root Folder -> scans unmapped folders on disk (inspecting `ComicInfo.xml` when present, falling back to folder name) -> shows folder name, detected archive count, inline HTMX title search (`GET /add/import/search`) when auto-guesses miss, Quality/Release Profile + Monitoring selectors, and 1-click **Import & Map**.

### 3.3 Series Detail (`/series/{id}`)
- **Flush Top Action Toolbar (`surface border-b-2 border-ink bg-paper-soft`)**:
  - Compact flat Servarr `.toolbar-action` icon-over-2-line-label buttons grouped by vertical dividers: **Refresh & Scan** (HTMX `hx-post` showing a live `#sidebar-tasks` spinner card while running and updating `#series-tab-panel` + bottom-left toast in place), **Search Monitored**, **Interactive Search** | **Manage Files** (tinted in `bg-butter-soft` with unmatched count when `> 0`; lazy-loads wide sortable native `popover="auto"` `#manage-files-dialog` via `GET /series/:id/files-dialog` with 50 files/page pagination, shared `<datalist>` on `> 200` targets, Sonarr-style **Select...** bulk action menu via `POST /series/:id/files/bulk`, **Delete Selected**, and **Save Changes**), **Monitoring** (opens native `popover="auto"` `#monitoring-dialog` with 8 one-off Servarr bulk presets, pure-CSS `i` `.hover-card` legend, and `POST /series/:id/monitoring`), **Edit** (opens native `popover="auto"` `#edit-series-dialog` to update Monitored, Quality Profile, Release Profile with Root Folder Default fallback, and Root Folder via `POST /series/:id/edit`) | **Delete** (`.toolbar-action--danger`, opens native `popover="auto"` confirm dialog with `Delete files on disk` checkbox defaulted OFF).
- **Full-Width Hero Band (`surface border-b-2 border-ink bg-powder-soft`)**:
  - Framed WebP cover, borderless Servarr-style bookmark **Monitored** toggle (`.icon-action`) beside `<h1>` title + `#copy` **Alternate Titles** pure-CSS `.hover-card` (with 1-click **Use as Title** via `POST /series/:id/display-title`), calm plain-text metadata subtitle (`★ Score · MediaType · Year · Story · Art`), 6 focused pills (disk path with Root Folder tooltip, disk usage, publication status with Quality/Release Profile tooltip, `#series-owned-summary` owned volumes/chapters pill, native `popover="auto"` **Links** & **Tags** buttons), and full-width synopsis.
- **Chapters & Volumes (`#series-tab-panel`, directly below the hero)**:
  - Collapsible `<details class="volume-group-card">` per Volume (Volumes ordered descending so newest is at top and lowest at bottom, `Chapters` at top; CSS `content-visibility: auto` on collapsed cards). Groups with `> 50` chapters start collapsed and lazy-load via HTMX `hx-trigger="toggle once"` (`GET /series/:id/chapters-page`, with `hx-disinherit="hx-target hx-swap"`), appending subsequent 50-row chunks automatically on scroll via `hx-trigger="intersect once, click"` (`hx-target="this"`, `?append=1`). Owned volume packs display unified `Owned` + `FORMAT · Quality` header badges and file rows. Each chapter table supports clickable sortable column headers, cookie-backed **Table Options** (`POST /preferences/table`, `chaptercity_table_chapters` `HttpOnly` cookie, including selectable/sortable `Score` with pure-CSS Toonkit `.score-hover-card` breakdown pills), borderless Servarr monochrome `.icon-action` controls (bookmark toggle left, Automatic Search `#search` + Interactive Search `#user` right), and live 2s auto-stopping HTMX polling while downloads or searches are active.

### 3.4 Activity (`/activity/queue`, `/activity/history`, `/activity/blocklist`)
- **Queue**: Flush sticky Servarr `.toolbar-action` bar (**Refresh**, **Remove Selected** with optional blocklist confirm, **Options** modal backed by `POST /preferences/table` with `Page Size` `20`/`50`/`100` and customizable columns), dense single-line rows with Sonarr-matched state status icons (`#cloud` queued, `#cloud-download` downloading/failed, `#clock` verifying, `#download` completed/importing/import pending) + tooltips, live progress bars, compact `#x` Remove / `#user` Manual Import actions, `« ‹ page › »` pagination + `Total records` footer, and adaptive HTMX polling (`every 2s` active / `every 5s` idle) that automatically pauses via `POST /activity/queue/selection` while any row checkbox is checked and resumes immediately once cleared.
- **History**: Flush sticky Servarr `.toolbar-action` bar (**Refresh** | **Options** modal backed by `POST /preferences/table` with `Page Size` `20`/`50`/`100` and customizable columns `Series`, `Chapter / Vol`, `Source Title`, `Quality`, `Language`, `Date`, `Indexer`, `Release Group`, `Protocol`, `Verification` + exclusive Toonkit **Filter** dropdown for `All` / `Grabbed` / `Imported` / `Upgraded` / `Failed` / `Deleted`), dense `14px` regular-weight single-line table with leading colored Event Type icon, trailing `ⓘ` Details popover modal (`GET /activity/history/:id`, including **Mark as Failed** -> blocklist via `POST /activity/history/:id/failed` on grabbed events), SQL-paginated `« ‹ page › »` SVG pagination + `Total records` footer, and adaptive HTMX polling (`every 5s` active / `every 10s` idle).
- **Blocklist**: Flush sticky Servarr `.toolbar-action` bar (**Remove Selected** via `POST /activity/blocklist/selection` + `POST /activity/blocklist/remove-bulk`, **Clear** with confirmation popover via `POST /activity/blocklist/clear` | **Options** modal backed by `POST /preferences/table` with `Page Size` `20`/`50`/`100` and customizable columns `Series Name`, `Source Title`, `Protocol`, `Date`, `Indexer`, `Reason`), dense `14px` regular-weight single-line table with trailing `ⓘ` Details modal (`GET /activity/blocklist/:id`) + `#x` Remove action, and `« ‹ page › »` SVG pagination + `Total records` footer.

### 3.5 Wanted (`/wanted/missing`, `/wanted/cutoff`), Calendar (`/calendar`), Settings (`/settings/*`), System (`/system/*`)
- **Wanted**: Flush sticky Servarr `.toolbar-action` bar (**Search Selected**, **Unmonitor Selected** via `POST /wanted/unmonitor`, **Search All** | **Options** modal backed by `POST /preferences/table` with `Page Size` `20`/`50`/`100` and customizable columns + exclusive Toonkit **Filter** dropdown for `Monitored Series` / `Incl. Unmonitored` and Root Folders), dense `14px` regular-weight table with `« ‹ page › »` SVG pagination + `Total records` footer, and live 5s HTMX refresh while downloads are active (pausing cleanly via `POST /wanted/selection` while rows are checked).
- **Calendar**: Flush sticky Servarr `.toolbar-action` bar (**iCal Link** popover + `/calendar.ics` RFC 5545 feed, **Search for Missing** via `POST /calendar/search-missing` | **Options** modal backed by `POST /preferences/calendar` for same-day release collapse & First Day of Week + exclusive Toonkit **Filter** dropdown for `Monitored Only` / `All`), inline nav header (`« » Today` | heading | **Month | Week | Forecast | Day | Agenda**), and sleek left-border-accent release cards (**Owned** green, **Missing** red, **Upcoming** blue, **Unmonitored** muted — strictly past & upcoming releases, never active download/grab states).
- **Settings**: Sticky Servarr action toolbars (`Show Advanced` + zero-JS HTMX dirty-checked `No Changes` / `Save Changes` on `Media Management`, `General`, and `Indexers`), reusable zero-JS Servarr File/Folder Browser modal (`#fs-browser-dialog`, blocking `/proc`/`/sys`/`/dev` and symlinks), inline `Test` buttons (`Test qBittorrent`, `Test SABnzbd`, `Test Indexer`, `Test FlareSolverr`, `Test Browser`, `Test Komga/Kavita/Discord`) returning instant OOB toasts, and up/down priority buttons for Quality Profile tiers (zero JS drag-and-drop needed). Interactive Search includes live per-indexer status & streaming results, clickable release titles, `Age` column, `✓ Official` badges, instant HTMX provider/group filter pills, sortable candidate column headers (`Source`, `Release Title`, `Coverage`, `Quality`, `Lang`, `Age`, `Size / Peers`, `Score`), and on-demand **Inspect** / side-by-side **Compare** (Page 1 + Middle Page proxied previews, format, resolution, and estimated size) backed by a 15-min sliding in-memory cache.
- **System**: Live-polled `Status` health check & disk space cards (`every 15s`), `Tasks` table with adaptive HTMX polling (`every 3s` active / `every 10s` idle) + **Run Now**, `Backup` list with **Backup Now** + Download + Restore, and `Logs` viewer (`every 3s`).
