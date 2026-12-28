# AGENTS.md

Chapter City is a self-hosted, Servarr-style Go modular monolith for managing and downloading Manga, Manhwa, Manhua, and Webtoons (Echo + `templ` + HTMX + `/api/v1` OpenAPI + `/opds` + Ent + pure-Go SQLite + `samber/do/v2`), styled with Toonkit (standalone Tailwind CSS v4 CLI, zero Node.js, zero custom app JS) and packaged as a single self-contained distroless Docker container.

## Collaboration

Do not just agree with the user by default. If a request would weaken the project, hurt maintainability, reduce correctness, or make the task outcome worse, push back clearly and suggest the better path.

## Go development & skills

Before any Go coding, review, debugging, troubleshooting, or setup task, load the `samber/cc-skills-golang@golang-how-to` skill first — it routes to whichever other Go skills the task needs.

Load matching domain skills before editing specialized areas:

- `web/templates/`, HTMX attributes, or `internal/web/` HTML handlers -> `templ-htmx`, `htmx`
- `ent/schema/`, Ent hooks/queries, or Atlas migrations -> `entgo-skills`
- `deploy/docker/` or `docker-compose*.yml` -> `docker-patterns`, `multi-stage-dockerfile`

## Git workflow

- Before starting any PR-sized change: run `git fetch origin`, confirm local `main` matches `origin/main`, and create a feature branch (`feat/…`, `fix/…`, `docs/…`, `chore/…`) from that fresh base.
- Never open PRs directly from `main` or push directly to `main`. If work starts on `main`, verify `main` matches `origin/main` and move the work to a feature branch before committing.
- Preserve user work: keep unrelated local modifications and untracked files intact.
- Link every PR to a GitHub issue (`Fixes #N` when closing on merge; `Refs #N` for partial work) and verify via `gh pr view <PR> --json closingIssuesReferences`. If no issue exists yet, create one with `gh issue create` first (and add it to the [Chapter City Project](https://github.com/users/ddervisis/projects/3)) unless the user explicitly opts out. Keep the linked issue's Project status current (`In Progress` while coding, `In Review` once the PR is open).
- Commit in clean logical slices using capitalized Git imperative mood with no trailing period and no AI co-author trailers (matching existing history). Always GPG-sign commits (never pass `--no-gpg-sign` — if signing fails due to a locked YubiKey/pinentry error, ask the user to unlock in their terminal via `echo test | gpg --clearsign >/dev/null` and retry).
- When ready, push the feature branch and open a ready-for-review PR (never a draft) with `gh pr create --label ...` (copying the linked issue's non-`epic` labels onto the PR so `.github/release.yml` categorizes GitHub Release notes accurately) unless the user asks not to.
- Monitor `.github/workflows/ci.yml` checks to completion. If a check fails, diagnose and fix it on the same branch, push, and wait for green. **Merging is the maintainer's job — agents never merge PRs.**
- Start each subsequent change on a new branch from fresh `main`; never reuse a merged branch.

## Context pointers

Read the owning document before editing its area:

| Doc | Owns |
| --- | --- |
| `README.md` | Project overview, feature summary, quick start, and doc links |
| `docs/PRODUCT_CONCEPT.md` | Product boundaries, *arr journeys, Root Folders, multi-metadata (AniList + MangaDex + MangaUpdates), opt-in NSFW, profiles, Komga/Kavita/OPDS posture |
| `docs/ARCHITECTURE.md` | Go package layout, dependency direction, `samber/do/v2` wiring, Echo route groups (`web`, `/api/v1`, `/opds`), Command Queue + Tracked Downloads, Completed Download Import |
| `docs/DATA_MODEL.md` | Pure-Go SQLite (`modernc.org/sqlite`), split Write/Read pools, AES-256-GCM credentials, Ent entities, Atlas/Goose migrations, `series_fts` FTS5 |
| `docs/INDEXERS_AND_DOWNLOADS.md` | Torznab/Newznab + YAML scanlator engine + MangaDex, FlareSolverr & Headless Browser CDP proxies, multi-mirror failover, Inspect & Compare, release parser, decision engine, built-in CBZ / qBittorrent / SABnzbd, `os.Root` & `rardecode/v2` guards, hardlinks & Recycle Bin |
| `docs/UI_DESIGN.md` | Toonkit warm-paper light + Dark Plum-Charcoal dark palette, standalone Tailwind CSS v4 CLI, zero custom app JS, `.app-shell` sidebar, Series Detail & Interactive Search UX, HTMX polling & OOB toasts |
| `docs/OPERATIONS.md` | Single-container PID 1 distroless deployment (`/config`, `/data`), `/config/config.toml` layering, `/config/master.key`, auth modes (`none`/`forms`/`external` + header-only `X-Api-Key`), `VACUUM INTO` backups, security hardening |
| `docs/SERVARR_PARITY.md` | Servarr/Mangarr feature & settings parity tracker (v1 shipped matrix, v1.1–v1.3 planned additions, excluded items) |
| `ROADMAP.md` | Completed v1.0 milestones (`M0`–`M6`) & links to live GitHub Milestones/Project |
| `docs/adr/README.md` | Architecture Decision Records (`0001`–`0010`) and trade-offs |
| `docs/MANUAL_TESTING.md` | Manual-only verification cases requiring live third-party services, real download clients, or container host drills |
| [`ddervisis/ChapterCityScanlators`](https://github.com/ddervisis/ChapterCityScanlators) | External community YAML scanlator definitions & `manifest.json` (must stay synced when changing `internal/indexer/scanlator` schema/presets/filters/manifest contract) |
| [`ddervisis/toonkit`](https://github.com/ddervisis/toonkit) | Upstream Toonkit class, token, and icon reference (`docs/TOKENS.md`, `docs/COMPONENTS.md`, `docs/AUTHORING.md`, `docs/NEW_PROJECT.md`) |

## Architectural invariants

- **Pure-Go SQLite (`CGO_ENABLED=0`) & Split Pools**: Use `modernc.org/sqlite` with `WAL`, `busy_timeout=5000`, `foreign_keys=ON`, and split **Write DB** (`SetMaxOpenConns(1)`, `_txlock=immediate`) + **Read DB** (WAL concurrent `query_only=ON` readers) so `SQLITE_BUSY` is eliminated and the production image stays `gcr.io/distroless/static-debian12:nonroot` (always compile with `-tags nodynamic` for `gen2brain/webp`).
- **Bootstrap Config & Secret Encryption**: Persist minimal bootstrap/recovery settings in `/config/config.toml` (`0600`, precedence: Env vars > `config.toml` > defaults) and store rich domain entities in SQLite. Encrypt all third-party credentials in SQLite at rest using **AES-256-GCM** keyed by `/config/master.key` (`0600` or `CHAPTERCITY_MASTER_KEY`).
- **Ent-first data access**: Use Ent for all standard CRUD, predicates, and transactions. Reserve parameterized raw `sql.DB` strictly for SQLite-only features Ent cannot express natively (`FTS5` full-text search and `VACUUM INTO` online backups), with a brief comment explaining why.
- **Package boundaries**: Keep `internal/domain` limited to Go stdlib plus `golang.org/x/text`. Keep `internal/indexer` and `internal/download` free of `internal/ent` and `internal/web` imports. Keep `echo.Context` strictly inside `internal/web`. Pass plain view-model structs — never Ent clients — to `web/templates/`.
- **`samber/do/v2` discipline**: Keep the DI container at the composition root (`internal/app`). Register concrete structs and invoke via `do.MustInvokeAs[Interface](i)`; implement `do.HealthcheckerWithContext` and `do.ShutdownerWithContextAndError` for `/readyz` and ordered shutdown.
- **Zero custom app JS**: Ship only vendored `static/htmx.min.js`. Use native HTML (`<details>`, `popover="auto"`, `<datalist>`, forms), Go cookie preferences (`POST /preferences/theme`, `POST /preferences/advanced`, `POST /preferences/table`, `POST /preferences/posters`), HTMX `hx-swap-oob` toasts/badges, and auto-stopping HTMX polling (`hx-trigger="every 2s"`). Always emit `Vary: HX-Request` on dual-mode routes. Keep `assets/styles/site.css` `@import` lines above `@source` and `@custom-variant`. Keep Light mode warm-paper and Dark mode Dark Plum-Charcoal via semantic CSS tokens (`--color-paper*`, `--color-ink*`, `--color-border`, `--color-accent`), and compose buttons on `.cap` / `.cap-card` (except dense Servarr table/header/inline icon-only controls styled via `.icon-action` and flush page toolbar icon-over-2-line-label actions styled via `.toolbar-action`).
- **Filesystem, Archive Safety & Seeding Preservation**: Enforce strict `os.Root` containment on all Root Folder, download, and Recycle Bin paths, plus Zip-Slip rejection (no `..`, absolute paths, or symlinks) and `io.LimitReader` Zip-Bomb caps (per-entry, total bytes, and entry count) when inspecting/unpacking `.cbz`/`.zip`/`.cbr` (`rardecode/v2`). Default to hardlinking completed torrent imports (falling back to copy, never moving or mutating active seeding files). Never delete library files on disk when removing a series unless the user explicitly checks "Delete files on disk" (defaulted OFF).
- **Outbound HTTP Class (`internal/netutil`), SSRF, Auth & Secret Hygiene**: Construct every outbound HTTP client via `internal/netutil` — `NewPublicHTTPClient` (blocking loopback, RFC1918, link-local, cloud metadata) for metadata/scanlator scrapers and `NewLocalIntegrationHTTPClient` / `NewLocalIntegrationDialer` (allowing explicit LAN/Docker services while still blocking cloud metadata `169.254.169.254`) for user-configured qBittorrent/SABnzbd/Prowlarr/Komga/Kavita/FlareSolverr/Headless Browser CDP (with `netutil.ValidatePublicURL` enforced before forwarding target URLs to FlareSolverr or CDP). `TestOutboundHTTPUsesNetutil` in `internal/netutil/http_test.go` enforces this across all non-test `cmd/` and `internal/` code. Keep internal Docker/LAN hosts out of client-facing URLs and non-admin error strings (proxy scanlator sample images server-side). Enforce header-only `X-Api-Key` on `/api/v1/*` (never query strings), per-IP login brute-force rate limiting on `forms` auth, and redact all keys/passwords/cookies from structured logs.
- **Absence vs. Blindness & No Silent Dedupe**: Distinguish an empty result ("0 hits returned") from a source/network/disk failure ("indexer timed out / blocked / failed") across Interactive Search, Inspect, and Disk Scans — never swallow errors into an empty list. Surface distinct user-selectable releases/records rather than silently collapsing them.
- **Opt-In NSFW Fail-Closed Chokepoint**: Enforce `AppSetting.nsfw_enabled` (default `false`) server-side at metadata search and series ingestion chokepoints; fail closed if adult-content classification cannot be determined.
- **External Scanlators Contract ([`ddervisis/ChapterCityScanlators`](https://github.com/ddervisis/ChapterCityScanlators))**: Changing `internal/indexer/scanlator` YAML schema fields, built-in presets, filter names, or manifest format affects the companion repo. Keep that repo synchronized in the same effort and note any required companion update in the PR body (CI here cannot see the external repo).
- **Generated sources**: Edit `ent/schema/`, `*.templ`, and `assets/` — never hand-edit generated `internal/ent/`, `*_templ.go`, or `static/site.css`. `/api/v1/openapi.json` and `/api/v1/docs` are generated dynamically at runtime from Huma v2 registrations in `internal/web/api_v1.go`.
- **No real copyrighted titles in code or tests**: Use strictly fictional series titles, author names, and group placeholders (e.g. `Starlight Almanac`, `Iron Lantern`, `SampleGroup`) in all code, tests, UI placeholders, and sample previews — never real manga/manhwa/manhua titles or real author names.

## Verification gate

Development and verification run inside Docker Compose (zero Node.js, no host tool prerequisites). Before declaring any code or markup task complete, run every applicable check and confirm zero errors:

```bash
make generate   # required after editing ent/schema/ or *.templ
make assets     # required after editing assets/ or Tailwind classes in *.templ
make lint       # generate + assets + go mod tidy -diff + gofmt + go vet + golangci-lint + govulncheck
make test       # go test -tags nodynamic -race -shuffle=on -count=1 ./...
```

- **Bug-fix regression coverage**: Every bug fix requires committed automated regression tests proving the failure before the fix and passing afterward across every changed layer (domain/service + web/HTMX); running existing suites or manual smoke tests is not a substitute. If a case cannot be automated (e.g., live third-party scanlator/FlareSolverr/CDP), record why plus exact manual steps and observed results in the PR while automating every exerciseable part.
- **Disclose gaps**: Explicitly report any tests or checks that could not be run.
- **Schema changes**: Generate and review an Atlas SQLite migration (`make migrate-diff NAME=<slug>`).

## Documentation

- Docs describe **shipped reality** — keep planned or aspirational items strictly inside `ROADMAP.md` and `docs/SERVARR_PARITY.md`.
- Update the owning doc in the same PR whenever touching a documented surface (architecture, schema, indexer/download contracts, API endpoints, env vars, UI invariants, or milestones).
- **Sync drifting counts & inventories**: Entity counts, ADR ranges, preset/filter lists, routes, and env vars drift fastest — `grep` for old counts/names and update every occurrence in the same change.
- Record new cross-cutting technical choices as a numbered ADR in `docs/adr/` and index it in `docs/adr/README.md`.
- Update `docs/MANUAL_TESTING.md` only when a manual-only external surface changes; put everything automatable in Go tests.
