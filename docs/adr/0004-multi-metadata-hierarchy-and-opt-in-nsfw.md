# ADR 0004: Merged Multi-Metadata (`AniList` + `MangaDex` + `MangaUpdates`) with Opt-In NSFW

- **Status**: Accepted
- **Date**: 2026-12-23

## Context

No single public manga database provides everything an *arr manager needs: AniList excels at rich covers, staff (Authors/Artists), non-spoiler tags, genres, and popularity, but does not expose per-chapter lists or titles for ongoing series; MangaDex provides accurate multi-language chapter/volume lists and titles; MangaUpdates tracks current chapter counts and official volume releases for titles absent from MangaDex. Furthermore, as a self-hosted private tool, users may legitimately want to track adult/18+ titles.

## Decision

1. Implement a unified `internal/metadata` service combining **AniList**, **MangaDex**, and **MangaUpdates**:
   - Use **AniList** as primary canonical visual/descriptive metadata (with fallback to MangaDex/MangaUpdates when absent).
   - Build canonical chapter & volume lists via a merged priority hierarchy: **MangaDex -> MangaUpdates -> linked direct scanlator providers**, deduplicated by canonical `(chapter_kind, number_numeric)`.
   - Support admin-locked custom display titles (`title_canonical_locked`) so metadata refreshes never clobber user-chosen titles.
2. Make NSFW/18+ content an **opt-in instance setting** (`nsfw_enabled = false` by default, toggleable in `Settings -> General`).

## Consequences

- **Positive**: Accurate live chapter lists for both manga (MangaDex/MU) and manhwa/webtoons (Asura/Flame/Genz/MU); full user control over content rating.
- **Trade-offs**: Requires cross-linking IDs (`anilist_id`, `mangadex_id`, `mangaupdates_id`, `mal_id`) and graceful degradation when one upstream API is temporarily unavailable.

## Alternatives Considered

- **AniList-Only**: Rejected because AniList lacks per-chapter listings for ongoing series.
- **Strict SFW-Only**: Appropriate for a public website, unnecessarily restrictive for a private self-hosted library manager.
