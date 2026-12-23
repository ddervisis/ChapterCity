# ADR 0002: Pure-Go SQLite (`modernc.org/sqlite`) with Ent ORM, Atlas Migrations, and FTS5

- **Status**: Accepted
- **Date**: 2026-12-23

## Context

As a self-hosted *arr-style appliance, requiring users to run and maintain a separate PostgreSQL server adds unnecessary operational friction. We want zero-dependency embedded storage while preserving `CGO_ENABLED=0` static distroless Docker builds, type-safe ORM queries, and fast local title/alias search.

## Decision

1. Use **SQLite** via pure-Go **`modernc.org/sqlite`** stored at `${CONFIG_DIR}/chaptercity.db` (`WAL` mode, `synchronous = NORMAL`, `busy_timeout = 5000`, `foreign_keys = ON`).
2. Split SQLite access into two pools:
   - **Write DB**: `SetMaxOpenConns(1)` with `_txlock=immediate` so write transactions acquire SQLite's `RESERVED` lock upfront instead of deadlocking mid-transaction on `SHARED -> RESERVED` upgrades.
   - **Read DB**: Concurrent WAL reader pool (`PRAGMA query_only = ON;`, `SetMaxOpenConns(max(4, runtime.NumCPU()))`) so HTTP page loads, HTMX pollers, and OPDS streaming never block on writes.
3. Keep **Ent ORM** for all standard CRUD, predicates, and transactions, paired with **Atlas** versioned SQLite migrations embedded in the binary and applied automatically on startup (with an automatic pre-migration safety backup).
4. Use a SQLite **FTS5** virtual table (`series_fts`) kept in sync via triggers for fast local title/alias full-text search (parameterized raw `sql.DB` SQL strictly for FTS5 and `VACUUM INTO`).
5. Encrypt third-party credentials stored in SQLite (`Indexer`, `DownloadClient`, `Connection`) at rest via **AES-256-GCM** using a separate 32-byte key in `/config/master.key` (`0600` or `CHAPTERCITY_MASTER_KEY`).

## Consequences

- **Positive**: Zero external DB container; eliminates `SQLITE_BUSY` lock upgrade failures under concurrent UI/worker workloads; single-file online backups (`VACUUM INTO`) that never expose plaintext third-party credentials; static `CGO_ENABLED=0` distroless builds; familiar Ent + Atlas workflow.
- **Trade-offs**: Write transactions are serialized through the single write pool connection (more than sufficient for single-household *arr workloads); users must preserve `/config/master.key` (or `CHAPTERCITY_MASTER_KEY`) alongside backups to decrypt third-party credentials on restore.

## Alternatives Considered

- **PostgreSQL**: Great for public multi-replica sites, unnecessary operational weight for a single-household self-hosted *arr container.
- **CGO `mattn/go-sqlite3`**: Slightly higher raw write throughput, rejected because CGO breaks static distroless builds and complicates cross-arch (`amd64`/`arm64`) Docker builds.
- **`sqlc` without Ent**: Clean SQL, rejected because Ent + Atlas already fits the project's complex relational graph (`Library`, `Series`, `Volume`, `Chapter`, `MediaFile`, `TrackedDownload`) cleanly.
