# Chapter City

Self-hosted, Servarr-style automation and library manager for **Manga, Manhwa, Manhua, and Webtoons** — built in Go with Echo, `templ`, HTMX, Toonkit, and SQLite.

Chapter City watches the series you add to your libraries, maintains accurate canonical chapter and volume lists across **AniList**, **MangaDex**, and **MangaUpdates**, searches both **Torznab/Newznab** indexers (Prowlarr/Jackett/Nyaa/Usenet) and **direct scanlator sites** (Asura Scans, Flame Comics, Genz Toon, MangaDex), downloads individual chapters or volume/season batch packs via a built-in CBZ downloader, **qBittorrent**, or **SABnzbd**, and organizes `.cbz` archives with `ComicInfo.xml` ready for **Komga**, **Kavita**, or **OPDS** readers.

## Architecture At A Glance

| Layer | Choice |
| --- | --- |
| Language & HTTP | Go 1.26, Echo (`labstack/echo/v4`), `templ`, HTMX 2.x, `samber/do/v2` |
| Design System | [Toonkit](../toonkit) warm-paper palette (standalone Tailwind CSS v4 CLI, zero Node.js, zero custom app JS) |
| Database | Pure-Go SQLite (`modernc.org/sqlite`, WAL + FTS5) with Ent ORM & Atlas migrations (`CGO_ENABLED=0`) |
| Background Work | Servarr-style SQLite Command Queue (`System -> Tasks`) + Tracked Downloads poller (`Activity -> Queue`) |
| Metadata | Merged **AniList + MangaDex + MangaUpdates** (opt-in NSFW toggle, off by default) |
| Acquisition | **Torznab / Newznab** (Prowlarr/Jackett) + **Direct Scanlator Adapters** (optional FlareSolverr URL) |
| Download Clients | Built-in HTTP Image-to-CBZ downloader + **qBittorrent** + **SABnzbd** |
| Output & Readers | `.cbz` + `ComicInfo.xml` (hardlink-friendly, opt-in WebP transcode, Recycle Bin), Komga/Kavita webhooks, OPDS v1.2 |
| Deployment | Single self-contained distroless Docker container (`:8080`, `/config`, `/manga`, `/downloads`) |

## Quickstart (Docker Compose)

```yaml
services:
  chaptercity:
    image: chaptercity:latest
    container_name: chaptercity
    user: "1000:1000"
    ports:
      - "8080:8080"
    volumes:
      - ./config:/config
      - /data/manga:/manga
      - /data/downloads:/downloads
    restart: unless-stopped
```

Open `http://localhost:8080`, create a **Library** pointing to `/manga`, configure your indexers/download clients, and add your first series.

## Documentation

- [`docs/PRODUCT_CONCEPT.md`](docs/PRODUCT_CONCEPT.md) — product scope, workflows, multi-metadata rules, profiles, reader integration
- [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md) — Go package layout, DI, Echo routes, Command Queue, Tracked Downloads, import pipeline
- [`docs/DATA_MODEL.md`](docs/DATA_MODEL.md) — SQLite pragmas, Ent schemas, Atlas migrations, FTS5 search
- [`docs/INDEXERS_AND_DOWNLOADS.md`](docs/INDEXERS_AND_DOWNLOADS.md) — Torznab/Newznab, direct scanlators, release parser, decision engine, CBZ/qBittorrent/SABnzbd
- [`docs/UI_DESIGN.md`](docs/UI_DESIGN.md) — Toonkit styling, Servarr sidebar layout, HTMX polling & OOB contract
- [`docs/OPERATIONS.md`](docs/OPERATIONS.md) — single-container Docker setup, backups, auth modes, security hardening
- [`docs/adr/README.md`](docs/adr/README.md) — Architecture Decision Records (`0001`–`0008`)
- [`ROADMAP.md`](ROADMAP.md) — implementation milestones (`M0`–`M6`) and acceptance gates

## License

Licensed under the [GNU General Public License v3.0](LICENSE).
