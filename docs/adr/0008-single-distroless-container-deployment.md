# ADR 0008: Single Self-Contained Distroless Container (`:9393`, `UID:GID`, Built-In SQLite Backups)

- **Status**: Accepted
- **Date**: 2026-12-23

## Context

Self-hosted *arr tools succeed operationally when they run as a single container with predictable volume mounts, low resource overhead, built-in backups, and simple health checks. We also evaluated whether running web UI, API, OPDS, Command Queue, and Tracked Downloads inside one container violates the container "one concern per container" principle.

In Go + Echo + `templ` + HTMX + SQLite, all of those subsystems compile into **one single PID 1 binary** (zero `supervisord`/`s6-overlay` multi-daemon wrapper) whose single concern is **manga library automation**, sharing local POSIX SQLite WAL file locks in-process (splitting web and worker across two containers on SQLite would introduce cross-container WAL locking contention for zero horizontal scaling benefit). Meanwhile, genuinely separate concerns — BitTorrent (**qBittorrent**), Usenet (**SABnzbd**), indexer proxying (**Prowlarr**), headless browser solving/rendering (**FlareSolverr**, **`chromedp/headless-shell`** CDP), comic reading (**Komga** / **Kavita**), and TLS/SSO reverse proxying (**Caddy** / **Authelia**) — remain strictly in their own separate containers.

## Decision

1. Package Chapter City as a **single multi-stage distroless container** (`gcr.io/distroless/static-debian12:nonroot`) running **one PID 1 Go binary** listening on port **`9393`** (configurable via `APP_ADDR` / `/config/config.toml`), handling Web UI, `/api/v1`, `/opds`, Command Queue, and Tracked Downloads in-process.
2. Keep external ecosystem components (qBittorrent, SABnzbd, Prowlarr, FlareSolverr, Headless Browser CDP, Komga/Kavita, reverse proxy) out of the image as separate containers.
3. Compile statically (`CGO_ENABLED=0`, `-tags nodynamic`) with a built-in `--healthcheck` flag probing `http://127.0.0.1:<port>/readyz` so Docker health checks work with zero shell or `curl` inside the runtime image.
4. Rely on standard Docker **`user: "UID:GID"`** ownership matching host `/config` and a single shared `/data` mount (for zero-copy hardlinks between `/data/downloads` and `/data/manga`, compatible with `read_only: true` and `cap_drop: [ALL]`).
5. Ship built-in scheduled & on-demand **SQLite Online Backups** (`VACUUM INTO` zipped under `/config/backups/`) with 1-click download and integrity-checked restore in `System -> Backup`.

## Consequences

- **Positive**: True single-process PID 1 container (no s6/supervisord hacks); tiny ~30 MB attack-surface-minimal image (~40 MB RAM); zero cross-container SQLite locking bugs; zero external DB/Nginx containers required; instant `docker compose up` onboarding; safe online backups.
- **Trade-offs**: Users on Unraid/NAS specify Docker `user: "1000:1000"` instead of LinuxServer.io `PUID`/`PGID` root-entrypoint chowning (keeping the runtime non-root and read-only).

## Alternatives Considered

- **Alpine Image with `PUID`/`PGID` Root Entrypoint**: Convenient on Unraid, rejected in favor of strict non-root `read_only: true` distroless security posture with standard Docker `user: UID:GID`.
- **Splitting Chapter City Into Separate `web` + `worker` Containers on SQLite**: Violates SQLite's local-process WAL locking sweet spot and doubles container boilerplate with no scalability benefit.
- **Multi-Container Stack (Nginx + Postgres + Web + Worker)**: Ideal for public internet scale, overkill for a personal self-hosted SQLite *arr app.
