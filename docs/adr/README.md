# Architecture Decision Records (ADRs)

This directory records the foundational architectural decisions for **Chapter City** (self-hosted Servarr-style Manga/Manhwa/Manhua manager), capturing context, chosen design, trade-offs, and rejected alternatives.

## Index

| ID | Title | Status |
| --- | --- | --- |
| [0001](0001-go-templ-htmx-toonkit-stack.md) | Go Modular Monolith with Echo, `templ`, HTMX, `samber/do/v2`, and Toonkit (Zero Custom JS) | Accepted |
| [0002](0002-pure-go-sqlite-ent-atlas-fts5.md) | Pure-Go SQLite (`modernc.org/sqlite`) with Ent ORM, Atlas Migrations, and FTS5 | Accepted |
| [0003](0003-servarr-command-queue-and-tracked-downloads.md) | Servarr-Style SQLite Command Queue and Tracked Downloads Manager | Accepted |
| [0004](0004-multi-metadata-hierarchy-and-opt-in-nsfw.md) | Merged Multi-Metadata (`AniList` + `MangaDex` + `MangaUpdates`) with Opt-In NSFW | Accepted |
| [0005](0005-hybrid-acquisition-torznab-newznab-and-direct-scanlators.md) | Unified Acquisition Across Torznab/Newznab and Direct Web Scanlators (Optional FlareSolverr & Headless Browser CDP) | Accepted |
| [0006](0006-cbz-comicinfo-hardlinks-and-recycle-bin.md) | `.cbz` + `ComicInfo.xml` Standard, Opt-In WebP, Hardlinks, and Recycle Bin | Accepted |
| [0007](0007-servarr-auth-modes-and-api-key.md) | Servarr-Style Optional Auth (`none`/`forms`/`external`), `X-Api-Key`, and OPDS v1.2 | Accepted |
| [0008](0008-single-distroless-container-deployment.md) | Single Self-Contained Distroless Container (`:8080`, `UID:GID`, Built-In SQLite Backups) | Accepted |
| [0009](0009-declarative-yaml-scanlator-engine-and-definition-sync.md) | Declarative YAML Scanlator Engine & 2-Tier Definition Sync | Accepted |
| [0010](0010-huma-v2-openapi.md) | Huma v2 on Echo for Typed `/api/v1` REST API & Auto-Generated OpenAPI 3.0.3 | Accepted |
