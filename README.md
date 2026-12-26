<p align="center">
  <img src="static/favicon.svg" alt="Chapter City" width="72" height="72">
</p>

<h1 align="center">Chapter City</h1>

<p align="center">
  Self-hosted, *arr-style automation and library manager for <strong>Manga, Manhwa, Manhua, and Webtoons</strong>.
</p>

<p align="center">
  <a href="https://github.com/ddervisis/ChapterCity/actions/workflows/ci.yml"><img src="https://github.com/ddervisis/ChapterCity/actions/workflows/ci.yml/badge.svg?branch=main" alt="CI"></a>
  <a href="https://github.com/ddervisis/ChapterCity/releases/latest"><img src="https://img.shields.io/github/v/release/ddervisis/ChapterCity?display_name=tag" alt="Latest Release"></a>
  <a href="https://github.com/ddervisis/ChapterCity/pkgs/container/chaptercity"><img src="https://img.shields.io/badge/Docker-amd64%20%7C%20arm64-2496ED?logo=docker&amp;logoColor=white" alt="Docker multi-arch"></a>
  <img src="https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&amp;logoColor=white" alt="Go 1.26">
  <a href="LICENSE"><img src="https://img.shields.io/github/license/ddervisis/ChapterCity" alt="License: GPL-3.0"></a>
</p>

<p align="center">
  <a href="#-preview">Preview</a> ·
  <a href="#-features">Features</a> ·
  <a href="#-quickstart">Quickstart</a> ·
  <a href="#-tech-stack">Tech Stack</a> ·
  <a href="#-documentation">Documentation</a> ·
  <a href="https://github.com/users/ddervisis/projects/3">Project Board</a>
</p>

---

Chapter City tracks the series in your collection, maintains canonical chapter and volume lists across **AniList**, **MangaDex**, and **MangaUpdates**, searches **Torznab / Newznab** indexers (Prowlarr, Jackett, Usenet) alongside **direct scanlator sources** (hot-reloadable YAML definitions & MangaDex), downloads via the built-in CBZ downloader, **qBittorrent**, or **SABnzbd**, and organizes `.cbz` archives with `ComicInfo.xml` ready for **Komga**, **Kavita**, or **OPDS** readers.

## 📸 Preview

<table>
  <tr>
    <td align="center" width="50%">
      <a href="docs/images/series-index.jpg"><img src="docs/images/series-index.jpg" alt="Series Index — Poster Grid with owned progress bars"></a>
      <br><sub><strong>Series Index</strong> — Poster grid, FTS5 search &amp; progress bars</sub>
    </td>
    <td align="center" width="50%">
      <a href="docs/images/series-detail.jpg"><img src="docs/images/series-detail.jpg" alt="Series Detail — Volume and Chapter tree with live download progress"></a>
      <br><sub><strong>Series Detail</strong> — Volume/Chapter tree &amp; live download status</sub>
    </td>
  </tr>
  <tr>
    <td align="center" width="50%">
      <a href="docs/images/interactive-search.jpg"><img src="docs/images/interactive-search.jpg" alt="Interactive Search — Sortable candidates with provider filters and Decision Engine scores"></a>
      <br><sub><strong>Interactive Search</strong> — Sortable hits, provider filters &amp; scores</sub>
    </td>
    <td align="center" width="50%">
      <a href="docs/images/activity-queue.jpg"><img src="docs/images/activity-queue.jpg" alt="Activity Queue — Live CBZ, qBittorrent, and Manual Import tracking"></a>
      <br><sub><strong>Activity Queue</strong> — Live CBZ, qBittorrent &amp; Manual Import</sub>
    </td>
  </tr>
</table>

## ✨ Why Chapter City?

- **Built for serialized comics from line 1** — Native `Root Folder → Series → Volume → Chapter 124.5` domain model supporting multi-language releases, scanlator groups, and volume-over-chapter upgrades.
- **Hybrid acquisition** — Combine official digital tankōbon/batch packs from **Torznab / Newznab** with ongoing weekly drops from **MangaDex** and declarative **YAML scanlator definitions**.
- **Single ~30 MB distroless container** — Pure-Go SQLite (`WAL` + `FTS5`), zero external database, zero Node.js, zero custom app JS, and ~40 MB idle RAM.
- **Seeding-safe & archive-hardened** — Hardlink-first torrent imports, optional Recycle Bin, strict `os.Root` containment, Zip-Slip/Zip-Bomb caps, pure-Go `.cbr` support, and AES-256-GCM at-rest secret encryption.

## 📦 Features

| Area | Capabilities |
| --- | --- |
| **Metadata** | Merged **AniList + MangaDex + MangaUpdates** with opt-in NSFW toggle (off by default), local WebP cover cache, and alias management |
| **Indexers & Search** | **Torznab / Newznab** (Prowlarr/Jackett), **MangaDex API**, and **YAML scanlator engine** with 5 CMS presets, multi-mirror failover, live streaming **Interactive Search** with sortable columns, provider filters, and side-by-side **Inspect & Compare** previews |
| **Download Clients** | Built-in HTTP Image-to-CBZ downloader (with resume & image integrity checks) + **qBittorrent** + **SABnzbd** |
| **Library & Profiles** | Named **Root Folders**, existing disk **Library Import**, Quality & Release Profiles (cutoffs, volume-over-chapter upgrades, language/group/keyword/size rules), configurable CBZ image format (`Original`, `Original + JPEG Page 1`, `JPEG`, `WebP`), and **Recycle Bin** |
| **Readers & Alerts** | `.cbz` + `ComicInfo.xml` (recognizing existing `.cbr`/`.epub`/`.pdf`), **Komga** & **Kavita** scan webhooks, **Discord** / **Ntfy** / **Webhook** alerts, and built-in **OPDS v1.2** feed |
| **Operations & API** | Optional auth (`none` / `forms` with Argon2id + login rate limit / `external`), built-in `VACUUM INTO` online backups & restore, live log viewer, `/api/v1` OpenAPI 3.0.3 REST API + zero-JS `/api/v1/docs` |

## 🚀 Quickstart

### Docker Compose

```yaml
services:
  chaptercity:
    image: ghcr.io/ddervisis/chaptercity:latest # or :edge for latest main builds
    container_name: chaptercity
    user: "1000:1000" # Match host UID:GID owning /config and /data
    ports:
      - "9393:9393"
    environment:
      APP_ADDR: ":9393"
      CONFIG_DIR: "/config"
      TZ: "UTC"
    volumes:
      - ./config:/config # SQLite DB, config.toml, master.key, covers, backups, logs
      - /data:/data      # Single shared mount (/data/manga & /data/downloads) for zero-copy hardlinks
    read_only: true
    tmpfs:
      - /tmp
    cap_drop:
      - ALL
    security_opt:
      - no-new-privileges:true
    restart: unless-stopped
```

> **Tip:** Mount a single shared parent volume (`/data`) across Chapter City and qBittorrent/SABnzbd so completed torrent imports hardlink instantaneously without duplicating disk space or disrupting seeding.

<details>
<summary><strong>Optional companion services (FlareSolverr, Headless Browser CDP & Scanlator Definitions)</strong></summary>

Chapter City stays lean by keeping Chromium out of its image. If you use direct scanlator YAML definitions that require Cloudflare solving or JS-SPA rendering, run companion containers on the same Docker network:

- **FlareSolverr** (`http://flaresolverr:8191/v1`) — `ghcr.io/flaresolverr/flaresolverr:latest`
- **Headless Browser (CDP)** (`http://browser:9222`) — `chromedp/headless-shell:latest`
- **Community YAML Scanlator Definitions** — configure a manifest URL or local path under **Settings → Indexers** (see [`ddervisis/ChapterCityScanlators`](https://github.com/ddervisis/ChapterCityScanlators))

</details>

### First Steps

1. Open `http://localhost:9393` and add a **Root Folder** under **Settings → Media Management** (e.g., `/data/manga`).
2. Configure **Indexers** (Prowlarr/Torznab, Newznab, MangaDex, or YAML definitions) and **Download Clients** (built-in CBZ is ready out of the box; add qBittorrent or SABnzbd for torrents/Usenet).
3. Head to **Series → Add New** (or **Library Import** for an existing folder) to start tracking and automating downloads.

See [`docs/OPERATIONS.md`](docs/OPERATIONS.md) for environment variables, authentication modes, reverse proxy setup, backups, and cutting releases.

## 🛠️ Tech Stack

- **Backend**: Go 1.26, Echo v4, Huma v2 (`/api/v1` OpenAPI 3.0.3), Ent ORM, `samber/do/v2` DI
- **Storage**: Pure-Go SQLite (`modernc.org/sqlite`, `WAL`, split Write/Read pools, `FTS5`), Goose/Atlas migrations, AES-256-GCM credential encryption
- **UI**: `templ` SSR, HTMX (zero custom app JS), [Toonkit](https://github.com/ddervisis/toonkit) + standalone Tailwind CSS v4 CLI
- **Packaging**: Multi-arch (`linux/amd64`, `linux/arm64`) `gcr.io/distroless/static-debian12:nonroot` with SBOM & build provenance attestations

## 📚 Documentation

| Document | Covers |
| --- | --- |
| [`docs/PRODUCT_CONCEPT.md`](docs/PRODUCT_CONCEPT.md) | Product boundaries, *arr journeys, multi-metadata rules, profiles, reader integration |
| [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md) | Go package layout, DI wiring, Echo route groups, Command Queue, Tracked Downloads & import pipeline |
| [`docs/DATA_MODEL.md`](docs/DATA_MODEL.md) | SQLite pragmas, split pools, Ent schemas, migrations, FTS5 full-text search |
| [`docs/INDEXERS_AND_DOWNLOADS.md`](docs/INDEXERS_AND_DOWNLOADS.md) | Torznab/Newznab, YAML scanlator engine, FlareSolverr/CDP proxies, release parser, decision engine & downloaders |
| [`docs/UI_DESIGN.md`](docs/UI_DESIGN.md) | Toonkit warm-paper palette, `.app-shell` layout, HTMX polling/OOB patterns, dark-mode `.surface` contract |
| [`docs/OPERATIONS.md`](docs/OPERATIONS.md) | Single-container Docker deployment, env vars, auth modes, backups/restore, release channels & hardening |
| [`docs/SERVARR_PARITY.md`](docs/SERVARR_PARITY.md) | Feature and settings parity matrix vs. Sonarr/Radarr/Readarr |
| [`docs/adr/README.md`](docs/adr/README.md) | Architecture Decision Records (`0001`–`0010`) |
| [`ROADMAP.md`](ROADMAP.md) | Completed v1.0 milestones (`M0`–`M6`) and links to live GitHub [Project Board](https://github.com/users/ddervisis/projects/3) & [Milestones](https://github.com/ddervisis/ChapterCity/milestones) |

## 📄 License

Licensed under the [GNU General Public License v3.0](LICENSE).
