# ADR 0004: Merged Multi-Metadata (`AniList` + `MangaDex` + `MangaUpdates`) with Opt-In NSFW

- **Status**: Accepted
- **Date**: 2026-12-23

## Context

No single public manga database provides everything an *arr manager needs: AniList excels at rich covers, staff (Authors/Artists), non-spoiler tags, genres, popularity, and total chapter/volume counts for completed series; MangaUpdates tracks current chapter counts, official volume counts, and scanlator release dates for ongoing titles; MangaDex provides chapter titles, volume assignments, and decimal/special entries, **but MangaDex chapter feeds are frequently incomplete** due to DMCA takedowns, licensed releases, or scanlators publishing off-platform. Furthermore, as a self-hosted private tool, users may legitimately want to track adult/18+ titles.

## Decision

1. Implement a unified `internal/metadata` service combining **AniList**, **MangaDex**, and **MangaUpdates**:
   - Use **AniList** as primary canonical visual/descriptive metadata (with fallback to MangaDex/MangaUpdates when absent).
   - Build a **contiguous canonical chapter skeleton (`1..N`)** from authoritative chapter counts (`max(AniList.chapters, MangaUpdates.latest_chapter, MangaDex.lastChapter, max feed chapter)`) and **contiguous volumes (`1..V`)** (`max(AniList.volumes, MangaUpdates.total_volumes, MangaDex.lastVolume, max enriched volume)`).
   - Use **MangaDex strictly as an enrichment layer** (attaching English-preferred chapter titles, volume assignments, release dates, and additive `.5`/Prologue/Extra/Oneshot specials) alongside MangaUpdates scanlator release dates, linked direct scanlators, and disk scans — so incomplete MangaDex feeds never leave gaps in the canonical chapter list.
   - Support admin-locked custom display titles (`title_canonical_locked`) so metadata refreshes never clobber user-chosen titles.
2. Make NSFW/18+ content an **opt-in instance setting** (`nsfw_enabled = false` by default, toggleable in `Settings -> General`).

## Consequences

- **Positive**: Accurate live chapter lists for both manga (MangaDex/MU) and manhwa/webtoons (Asura/Flame/Genz/MU); full user control over content rating.
- **Trade-offs**: Requires cross-linking IDs (`anilist_id`, `mangadex_id`, `mangaupdates_id`, `mal_id`) and graceful degradation when one upstream API is temporarily unavailable.

## Alternatives Considered

- **AniList-Only**: Rejected because AniList lacks per-chapter listings for ongoing series.
- **Strict SFW-Only**: Appropriate for a public website, unnecessarily restrictive for a private self-hosted library manager.
