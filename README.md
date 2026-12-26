# Chapter City

Self-hosted, *arr-style automation and library manager for **Manga, Manhwa, Manhua, and Webtoons**.

Chapter City tracks the series in your libraries, keeps chapter and volume lists updated across **AniList**, **MangaDex**, and **MangaUpdates**, searches **Torznab/Newznab** indexers (Prowlarr/Jackett/Usenet) and **direct scanlator sources** (hot-reloadable YAML definitions & MangaDex), downloads chapters or volume packs via the built-in CBZ downloader, **qBittorrent**, or **SABnzbd**, and organizes `.cbz` archives with `ComicInfo.xml` ready for **Komga**, **Kavita**, or **OPDS** readers.

## Features At A Glance

| Area | Capabilities |
| --- | --- |
| Metadata | Merged **AniList + MangaDex + MangaUpdates** with opt-in NSFW toggle (off by default) |
| Indexers & Search | **Torznab / Newznab** (Prowlarr/Jackett), **MangaDex API**, and **YAML scanlator sources** (with optional FlareSolverr & Headless Browser proxies, multi-mirror failover, live Interactive Search, and side-by-side Inspect & Compare) |
| Download Clients | Built-in CBZ downloader + **qBittorrent** + **SABnzbd** with live progress & image integrity verification |
| Library & Profiles | Named Root Folders, Quality & Release Profiles, hardlink-first torrent imports, Recycle Bin, configurable CBZ image format |
| Readers & Alerts | `.cbz` + `ComicInfo.xml`, **Komga** & **Kavita** scan triggers, **Discord** / **Ntfy** / **Webhook** alerts, built-in **OPDS v1.2** feed |
| Operations | Single self-contained Docker container (`:8080`, `/config`, single shared `/data` mount), built-in backups & `/api/v1` REST API |

## Quickstart (Docker Compose)

```yaml
services:
  chaptercity:
    image: ghcr.io/ddervisis/chaptercity:latest # or :edge for latest main builds
    container_name: chaptercity
    user: "1000:1000"
    ports:
      - "8080:8080"
    volumes:
      - ./config:/config
      - /data:/data # Single shared mount (/data/manga & /data/downloads) for zero-copy hardlinks
    restart: unless-stopped
```

Open `http://localhost:8080`, add a **Root Folder** under **Settings → Media Management** pointing to `/data/manga`, configure your indexers/download clients, and add your first series.

## Documentation

- [`docs/PRODUCT_CONCEPT.md`](docs/PRODUCT_CONCEPT.md) — product scope, workflows, multi-metadata rules, profiles, reader integration
- [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md) — Go package layout, DI, Echo routes, Command Queue, Tracked Downloads, import pipeline
- [`docs/DATA_MODEL.md`](docs/DATA_MODEL.md) — SQLite pragmas, Ent schemas, Atlas migrations, FTS5 search
- [`docs/INDEXERS_AND_DOWNLOADS.md`](docs/INDEXERS_AND_DOWNLOADS.md) — Torznab/Newznab, direct scanlators, release parser, decision engine, CBZ/qBittorrent/SABnzbd
- [`docs/UI_DESIGN.md`](docs/UI_DESIGN.md) — Toonkit styling, Servarr sidebar layout, HTMX polling & OOB contract
- [`docs/OPERATIONS.md`](docs/OPERATIONS.md) — single-container Docker setup, backups, auth modes, security hardening
- [`docs/SERVARR_PARITY.md`](docs/SERVARR_PARITY.md) — Servarr/Mangarr feature and settings parity matrix
- [`docs/adr/README.md`](docs/adr/README.md) — Architecture Decision Records (`0001`–`0010`)
- [`ROADMAP.md`](ROADMAP.md) — implementation milestones (`M0`–`M6`) and acceptance gates

## License

Licensed under the [GNU General Public License v3.0](LICENSE).
