# ADR 0003: Servarr-Style SQLite Command Queue and Tracked Downloads Manager

- **Status**: Accepted
- **Date**: 2026-12-23

## Context

Switching from PostgreSQL to SQLite removes River's primary PostgreSQL backend. Meanwhile, *arr applications have two fundamentally different background workloads: periodic/on-demand operational commands (`RefreshSeries`, `DiskScan`, `RssSync`, `Backup`) and long-running download tracking across both external clients (qBittorrent/SABnzbd) and internal CBZ downloads.

## Decision

1. Mirror Sonarr/Radarr/Readarr's proven two-part runtime model inside the single Go process:
   - **SQLite Command Queue & Scheduled Tasks (`internal/jobs`)**: Persisted `commands` and `scheduled_tasks` tables with deduplication, bounded worker lanes (`metadata`, `indexer`, `library`), and live visibility in `System -> Tasks`.
   - **Tracked Downloads Manager (`internal/acquisition` + `internal/download`)**: Dedicated background poller synchronizing live qBittorrent/SABnzbd client state with Chapter City's built-in HTTP CBZ worker pool, driving `Activity -> Queue` and triggering `CompletedDownloadImporter` automatically on finish.
2. Zero external broker (no Redis, Postgres, or RabbitMQ).

## Consequences

- **Positive**: Matches Servarr's exact mental model (`System -> Tasks` vs `Activity -> Queue`), exposes live per-page CBZ progress and external torrent/NZB ETAs cleanly, and stays 100% self-contained on SQLite.
- **Trade-offs**: We own the lightweight (~300 LOC) SQLite command queue & scheduler implementation instead of delegating to River.

## Alternatives Considered

- **`riverqueue/river/riverdriver/riversqlite`**: Adds dependency overhead and still requires a separate Tracked Downloads poller for qBittorrent/SABnzbd live queue status anyway.
