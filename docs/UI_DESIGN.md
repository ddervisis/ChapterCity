# UI Design & Toonkit System

## 1. Visual Language (Toonkit Warm-Paper *arr Aesthetic)

Chapter City pairs Servarr's proven operational clarity with **[Toonkit](https://github.com/ddervisis/toonkit)**'s warm-paper, bold-ink, tactile keycap design system:

- **Default Toonkit Palette**:
  - Light canvas: `--color-paper: #fbf6ed`, sticker surfaces `#fff9f2` (`bg-paper-soft`), `--color-ink: #231e2d`, accents `--color-powder` (`#b9b6fb`), `--color-candy` (`#ff87ad`), `--color-butter` (`#f5c84b`), `--color-leaf` (`#8fd0a8`), `--color-lilac` (`#c9a8e6`).
  - Dark mode: deep slate canvas (`#2b2733`) with Toonkit's **light-sticker `.surface` contract** — cards, `.cap` buttons, tables, modals, and sidebar panels stay crisp high-contrast warm-paper stickers with zero muddy dark-on-dark ambiguity.
- **Zero-Node, Zero-Custom-JS Asset Pipeline**:
  - Standalone Tailwind CSS v4 CLI compiles `assets/styles/site.css` -> `static/site.css --minify` (all `@import` lines strictly above `@source "../../web/templates"` and `@custom-variant dark`).
  - Self-hosted Nunito WOFF2 display fonts (`static/fonts/`), `static/icons.svg` sprite, `static/favicon.svg`, and vendored `static/htmx.min.js` embedded via `//go:embed`.
  - **Zero custom app JavaScript**: native HTML `<details>`, `popover="auto"`, `<datalist>`, Go cookie theme (`POST /preferences/theme`), HTMX `hx-swap-oob` toasts/badges, and auto-stopping HTMX polling (`hx-trigger="every 2s"`).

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

- **Live OOB Sidebar Badges & Bottom-Left Task/Toast Tray**: `Activity` shows active queue count (`#nav-badge-queue`), `Wanted` shows missing monitored count (`#nav-badge-wanted`), and `System` shows a warning badge (`#nav-badge-health`) when health checks detect an issue — updated via HTMX OOB swaps. Action notices, scan completions, errors, and running tasks render compactly in the pinned bottom-left sidebar tray (`#sidebar-tasks` + `#toast-region`) like Sonarr/Radarr, never pushing the top action toolbar down.
- **Zero-JS Progressive Disclosure (`Show / Hide Advanced`)**: Settings pages (`Media Management`, `Profiles`, `Indexers`, `Download Clients`, `General`) share a Servarr-style top action toolbar backed by a Go cookie (`POST /preferences/advanced`) hiding advanced fields until enabled while safely preserving saved advanced values on form submission.
- **Mobile Drawer**: Native `popover="auto"` `.site-drawer` mirroring the exact sidebar sections.

## 3. Page-by-Page Blueprint

### 3.1 Series Index (`/`)
- Full-width workspace (zero centered max-width dead space) with a flush Toonkit icon-over-text Servarr action toolbar (**Update All**, **RSS Sync**) plus inline FTS5 search (`hx-get="/"`, `hx-trigger="input changed delay:200ms"`), Root Folder/Status/Sort selectors, and **Poster Grid** (`grid-cols-[repeat(auto-fill,minmax(11.5rem,1fr))]` `.cap-card` with owned/total progress bar) vs **Dense Table** toggle (`Add New` and `Library Import` live in the `Series` sidebar sub-nav and empty-state CTA).

### 3.2 Add New Series (`/add` & `/add/import`)
- **Search Tab**: Multi-metadata search bar querying AniList + MangaDex + MangaUpdates (with an opt-in NSFW badge/toggle when enabled in Settings). Full unclipped result cards showing cover, full English/Romaji/Native titles, Authors/Artists, release date (`YYYY-MM-DD`), format/status, and `Already in Library` link OR inline **Add Form** (Root Folder `<select>`, Quality Profile, Release Profile, Monitoring preset, Display Title selector, **Add Series**).
- **Library Import Tab** (directly linked under `Series` in the sidebar): Select a Root Folder -> scans unmapped folders on disk (inspecting `ComicInfo.xml` when present, falling back to folder name) -> shows folder name, detected archive count, inline HTMX title search (`GET /add/import/search`) when auto-guesses miss, Quality/Release Profile + Monitoring selectors, and 1-click **Import & Map**.

### 3.3 Series Detail (`/series/{id}`)
- **Flush Top Action Toolbar (`surface border-b-2 border-ink bg-paper-soft`)**:
  - Stacked icon-over-label Toonkit `.cap` buttons grouped by vertical dividers: **Refresh & Scan** (HTMX `hx-post` showing a live `#sidebar-tasks` spinner card while running and updating the active tab + bottom-left toast in place), **Search Monitored**, **Interactive Search**, **Manage Files** (badged in `bg-butter` with unmatched count when `> 0`; opens wide native `popover="auto"` `#manage-files-dialog` matching Sonarr's Manage Episodes modal to edit chapter/volume mappings, release group, quality, language, or delete selected files), **Monitoring** (opens native `popover="auto"` `#monitoring-dialog` with 8 one-off Servarr bulk presets, pure-CSS `i` `.hover-card` legend, and `POST /series/:id/monitoring`), **Edit** (opens native `popover="auto"` `#edit-series-dialog` to update Monitored, Quality Profile, Release Profile with Root Folder Default fallback, and Root Folder via `POST /series/:id/edit`), **Metadata** | **Delete** (opens native `popover="auto"` confirm dialog with `Delete files on disk` checkbox defaulted OFF).
- **Full-Width Hero Band (`surface border-b-2 border-ink bg-powder-soft`)**:
  - Framed WebP cover, borderless Servarr-style bookmark **Monitored** toggle (`.icon-action`) beside `<h1>` title, Romaji + Author/Artist byline, compact metadata strip (disk path, total disk size, Root Folder, active Quality Profile & Release Profile chips, format, publication status, start date, `#series-owned-summary` owned/total chip, native `popover="auto"` **Links** & **Tags** buttons), and full-width synopsis.
- **Full-Width Connected Toonkit Tabs (`?tab=chapters|files|details`, HTMX-switched into `#series-tab-panel` with OOB sync of active-tab toolbar/dialog inputs)**:
  - **Chapters & Volumes**: Collapsible `<details class="volume-group-card">` per Volume (Volumes ordered descending so newest is at top and lowest at bottom, `Unassigned Chapters` at top; strictly the topmost group starts `open`, older Volumes start collapsed with a pure-CSS rotating chevron; chapters default to ascending `Ch. 1` → highest). Each card contains a zebra-striped `<table>` with clickable sortable column headers (`?sort=&dir=`, HTMX `innerHTML` swap on `#series-tab-panel`), cookie-backed **Table Options** (`POST /preferences/table`, `chaptercity_table_chapters` `HttpOnly` cookie, including selectable/sortable `Score` with pure-CSS Toonkit `.score-hover-card` breakdown pills), borderless Servarr monochrome `.icon-action` controls (bookmark toggle left, Automatic Search `#search` + Interactive Search `#user` right, with `.htmx-request` spin/dim and native `title` tooltips), and live 2s auto-stopping HTMX polling while downloads or searches are active.
  - **Files (`N`)**: Shares the full **Manage Files** table form (`POST /series/{id}/files/manage`) with clickable sortable column headers on the Files tab, listing every scanned `MediaFile` on disk with selection checkboxes, relative path, format/pages, Chapter/Volume mapper, editable release group, quality tier, language, size, color-coded confidence `%` pill + pure-CSS `data-tooltip`, a Sonarr-style **Select...** bulk action menu (Change Quality / Release Group / Language via `POST /series/{id}/files/bulk`), **Delete Selected**, and **Save Changes** (locking `100% · Manual` across future rescans).
  - **Metadata & Aliases**: Full-width Storage/Profiles grid + Alternative Titles with 1-click **Use as Title**.

### 3.4 Activity (`/activity/queue`, `/activity/history`, `/activity/blocklist`)
- **Queue**: Auto-polling (`hx-trigger="every 2s"` while active downloads exist, slowing/stopping when empty) showing series, chapter/volume range, source/client, live progress bar (`24/48 pages` or `68% · 42.1 MiB`), status (including derived `Verifying…` / `Check Failed` badges), **Cancel**, **Remove & Blocklist**, and **Manual Import** modal for `import_pending` items.
- **History**: Filterable, sortable table (`All`, `Grabbed`, `Imported`, `Upgraded`, `Failed`, `Deleted`) with archive verification badges.
- **Blocklist**: Table of blocked releases with 1-click **Remove from Blocklist**.

### 3.5 Wanted (`/wanted/missing`, `/wanted/cutoff`), Calendar (`/calendar`), Settings (`/settings/*`), System (`/system/*`)
- **Wanted**: Paginated table of monitored missing or cutoff-unmet chapters with bulk checkboxes + **Search Selected** / **Search All**.
- **Calendar**: 7-day / monthly schedule grid of recent & upcoming chapter/volume drops.
- **Settings**: Sticky Servarr action toolbars (`Show Advanced` + zero-JS HTMX dirty-checked `No Changes` / `Save Changes` on `Media Management`, `General`, and `Indexers`), reusable zero-JS Servarr File/Folder Browser modal (`#fs-browser-dialog`, blocking `/proc`/`/sys`/`/dev` and symlinks), inline `Test` buttons (`Test qBittorrent`, `Test SABnzbd`, `Test Indexer`, `Test FlareSolverr`, `Test Browser`, `Test Komga/Kavita/Discord`) returning instant OOB toasts, and up/down priority buttons for Quality Profile tiers (zero JS drag-and-drop needed). Interactive Search includes live per-indexer status & streaming results, clickable release titles, `Age` column, `✓ Official` badges, instant HTMX provider/group filter pills, sortable candidate column headers (`Source`, `Release Title`, `Coverage`, `Quality`, `Lang`, `Age`, `Size / Peers`, `Score`), and on-demand **Inspect** / side-by-side **Compare** (Page 1 + Middle Page proxied previews, format, resolution, and estimated size) backed by a 15-min sliding in-memory cache.
- **System**: Health check banner cards, `Tasks` table with live HTMX polling + **Run Now**, `Backup` list with **Backup Now** + Download + Restore, and `Logs` viewer.
