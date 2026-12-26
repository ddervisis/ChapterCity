# AGENTS.md

Chapter City is a self-hosted, Servarr-style Go modular monolith for managing and downloading Manga, Manhwa, Manhua, and Webtoons (Echo + `templ` + HTMX + `/api/v1` OpenAPI + `/opds` + Ent + pure-Go SQLite + `samber/do/v2`), styled with Toonkit (standalone Tailwind CSS v4 CLI, zero Node.js, zero custom app JS) and packaged as a single self-contained distroless Docker container.

## Go development

Before any Go coding, review, debugging, troubleshooting, or setup task, load the `samber/cc-skills-golang@golang-how-to` skill first — it routes to whichever other Go skills the task needs.

Load matching domain skills before editing specialized areas:

- `web/templates/`, HTMX attributes, or `internal/web/` HTML handlers -> `templ-htmx`, `htmx`
- `ent/schema/`, Ent hooks/queries, or Atlas migrations -> `entgo-skills`
- `deploy/docker/` or `docker-compose*.yml` -> `docker-patterns`, `multi-stage-dockerfile`
- Staging or preparing git commits -> `batch-commit` (stage logical file or hunk batches, provide one-sentence Git imperative mood commit message, never run `git commit` or `git push`)

## Context pointers

Read the owning document before editing its area:

- `docs/PRODUCT_CONCEPT.md` — product boundaries, *arr user journeys, named Libraries, multi-metadata (AniList + MangaDex + MangaUpdates), opt-in NSFW, Release/Quality Profiles, Komga/Kavita/OPDS posture.
- `docs/ARCHITECTURE.md` — Go package layout, dependency direction, `samber/do/v2` wiring, Echo route groups (`web`, `/api/v1`, `/opds`), Servarr Command Queue + Tracked Downloads split, Completed Download Import pipeline.
- `docs/DATA_MODEL.md` — pure-Go SQLite (`modernc.org/sqlite`), split Write (`MaxOpenConns(1)`, `_txlock=immediate`) / Read (`WAL`) pools, AES-256-GCM encrypted credential columns, Ent entities, Atlas SQLite migrations, FTS5 virtual table.
- `docs/INDEXERS_AND_DOWNLOADS.md` — Torznab/Newznab + Direct Scanlator adapters, optional FlareSolverr proxy, release range parser, decision engine scoring/cutoffs, built-in CBZ + qBittorrent + SABnzbd downloaders, `os.Root` Zip-Slip / `io.LimitReader` Zip-Bomb guards, pure-Go `rardecode/v2`, hardlinking & Recycle Bin.
- `docs/UI_DESIGN.md` — Toonkit default warm-paper palette, standalone Tailwind CSS v4 CLI, zero custom app JS, `.app-shell` Servarr sidebar, MangaDex-style chapter tree, live HTMX polling & OOB toasts, dark-mode `.surface` sticker contract.
- `docs/OPERATIONS.md` — single-container PID 1 distroless deployment (`/config`, `/data`), `/config/config.toml` bootstrap layering, `/config/master.key` AES-256-GCM secret encryption, auth modes (`none` / `forms` / `external` + header-only `X-Api-Key`), built-in SQLite `VACUUM INTO` backups, security hardening.
- `docs/SERVARR_PARITY.md` — Servarr/Mangarr feature & settings parity tracker (v1 implemented matrix, v1.1–v1.3 planned additions, and intentionally excluded items).
- `ROADMAP.md` — active v1 milestones (`M0`–`M6`), acceptance gates, and post-v1 phases.
- `docs/adr/README.md` — architectural decisions (`0001`–`0010`) and trade-offs.
- `../toonkit/docs/` (`TOKENS.md`, `COMPONENTS.md`, `AUTHORING.md`, `NEW_PROJECT.md`) — upstream Toonkit class, token, and icon reference.
- `../ChapterCity_archived/` — archived v1 public aggregator reference for reusable Toonkit assets, AniList client, scanlator parsers, `netutil`, and Echo/HTMX helpers.

## Architectural invariants

- **Pure-Go SQLite (`CGO_ENABLED=0`) & Split Pools**: Use `modernc.org/sqlite` with `WAL`, `busy_timeout=5000`, `foreign_keys=ON`, and split **Write DB** (`SetMaxOpenConns(1)`, `_txlock=immediate`) + **Read DB** (WAL concurrent `query_only=ON` readers) so `SQLITE_BUSY` is eliminated and the production image stays `gcr.io/distroless/static-debian12:nonroot` (always compile with `-tags nodynamic` for `gen2brain/webp`).
- **Bootstrap Config & Secret Encryption**: Persist minimal bootstrap/recovery settings in `/config/config.toml` (`0600`, precedence: Env vars > `config.toml` > defaults) and store rich domain entities in SQLite. Encrypt all third-party credentials in SQLite at rest using **AES-256-GCM** keyed by `/config/master.key` (`0600` or `CHAPTERCITY_MASTER_KEY`).
- **Ent-first data access**: Use Ent for all standard CRUD, predicates, and transactions. Reserve parameterized raw `sql.DB` strictly for SQLite-only features Ent cannot express natively (`FTS5` full-text search and `VACUUM INTO` online backups), with a brief comment explaining why.
- **Package boundaries**: Keep `internal/domain` limited to Go stdlib plus `golang.org/x/text`. Keep `internal/indexer` and `internal/download` free of `internal/ent` and `internal/web` imports. Keep `echo.Context` strictly inside `internal/web`. Pass plain view-model structs — never Ent clients — to `web/templates/`.
- **`samber/do/v2` discipline**: Keep the DI container at the composition root (`internal/app`). Register concrete structs and invoke via `do.MustInvokeAs[Interface](i)`; implement `do.HealthcheckerWithContext` and `do.ShutdownerWithContextAndError` for `/readyz` and ordered shutdown.
- **Zero custom app JS**: Ship only vendored `static/htmx.min.js`. Use native HTML (`<details>`, `popover="auto"`, `<datalist>`, forms), Go cookie preferences (`POST /preferences/theme`, `POST /preferences/advanced`), HTMX `hx-swap-oob` toasts/badges, and auto-stopping HTMX polling (`hx-trigger="every 2s"`). Always emit `Vary: HX-Request` on dual-mode routes. Keep `assets/styles/site.css` `@import` lines above `@source` and `@custom-variant`. Preserve the dark-mode `.surface` sticker contract and compose buttons on `.cap` / `.cap-card` (except dense Servarr table/header/inline icon-only controls styled via `.icon-action`).
- **Filesystem, Archive Safety & Seeding Preservation**: Enforce strict `os.Root` containment on all Library, download, and Recycle Bin paths, plus Zip-Slip rejection (no `..`, absolute paths, or symlinks) and `io.LimitReader` Zip-Bomb caps (per-entry, total bytes, and entry count) when inspecting/unpacking `.cbz`/`.zip`/`.cbr` (`rardecode/v2`). Default to hardlinking completed torrent imports (falling back to copy, never moving or mutating active seeding files). Never delete library files on disk when removing a series unless the user explicitly checks "Delete files on disk" (defaulted OFF).
- **SSRF, Auth & Secret Hygiene**: Route all external HTTP calls through dialer-level (`net.Dialer.Control`) SSRF-guarded HTTP clients — a strict public client (blocking loopback, RFC1918, link-local, and cloud metadata) for metadata/scanlator scrapers, and a local-integration client (allowing explicit LAN/Docker services while still blocking cloud metadata `169.254.169.254`) for user-configured qBittorrent/SABnzbd/Prowlarr/Komga/Kavita/FlareSolverr. Enforce header-only `X-Api-Key` on `/api/v1/*` (never query strings), per-IP login brute-force rate limiting on `forms` auth, and redact all keys/passwords/cookies from structured logs.
- **Generated sources**: Edit `ent/schema/`, `*.templ`, and `assets/` — never hand-edit generated `internal/ent/`, `*_templ.go`, or `static/site.css`. `/api/v1/openapi.json` and `/api/v1/docs` are generated dynamically at runtime from Huma v2 registrations in `internal/web/api_v1.go`.
- **No real copyrighted titles in code or tests**: Use strictly fictional series titles, author names, and group placeholders (e.g. `Starlight Almanac`, `Iron Lantern`, `SampleGroup`) in all code, tests, UI placeholders, and sample previews — never real manga/manhwa/manhua titles or real author names.

## Verification gate

Development and verification run inside Docker Compose (zero Node.js, no host tool prerequisites). Before declaring any code or markup task complete, run every applicable check and confirm zero errors:

```bash
make generate   # required after editing ent/schema/, *.templ, or OpenAPI annotations
make assets     # required after editing assets/ or Tailwind classes in *.templ
make lint       # gofmt -l ., go vet ./..., golangci-lint run, govulncheck ./...
make test       # go test -race -shuffle=on ./...
```

For schema changes, also generate and review an Atlas SQLite migration (`make migrate-diff NAME=<slug>`).

## Keeping docs synchronized

When changing architecture, schema, indexer/download contracts, API endpoints, UI invariants, or completing a milestone, update the matching file in `docs/` or `ROADMAP.md` in the same change. Record new cross-cutting technical choices as a numbered ADR in `docs/adr/` and index it in `docs/adr/README.md`.
