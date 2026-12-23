# ADR 0001: Go Modular Monolith with Echo, `templ`, HTMX, `samber/do/v2`, and Toonkit (Zero Custom JS)

- **Status**: Accepted
- **Date**: 2026-12-23

## Context

Chapter City is a self-hosted, Servarr-style automation manager for Manga, Manhwa, Manhua, and Webtoons. We considered forking Readarr or Sonarr (C#/.NET + React) vs. building a native Go application. Readarr was retired because its `Author -> Book -> Edition` schema was tightly coupled to Goodreads/BookInfo, which clashes fundamentally with serialized comics (`Library -> Series -> Volume -> Chapter 124.5 -> Multi-Language Release`) and direct web scanlator CBZ downloads.

## Decision

1. Build Chapter City from the ground up as a **Go 1.26 modular monolith** using **Echo v4**, **`templ`**, **HTMX 2.x**, and **`samber/do/v2`**.
2. Style the UI with **Toonkit** compiled via the standalone Tailwind CSS v4 CLI (zero Node.js, zero JS bundler, **zero custom app JavaScript** — only vendored `static/htmx.min.js`).
3. Use native HTML (`<details>`, `popover="auto"`, `<datalist>`, forms), Go cookie theme switching, HTMX `hx-swap-oob` toasts/badges, and auto-stopping HTMX polling (`hx-trigger="every 2s"`) for live Queue and Task progress.

## Consequences

- **Positive**: Native `Library -> Series -> Volume -> Chapter` domain model from line 1; ~30–50 MB RAM footprint; instant single-binary compilation; reuses proven Toonkit, AniList, direct scanlator, and Echo/HTMX patterns from `ChapterCity_archived`.
- **Trade-offs**: Must implement Torznab/Newznab, qBittorrent, SABnzbd, and Decision Engine plumbing in Go (scoped cleanly to ~1,000 LOC total rather than maintaining 150k+ LOC of legacy C#/React).

## Alternatives Considered

- **Forking Readarr (C# + React)**: Rejected due to broken Goodreads/BookInfo dependency, mismatched `Author -> Book` model, and foreign CBZ/web-scanlator acquisition needs.
- **Forking Sonarr (C# + React)**: Closer structurally (`Series -> Season -> Episode`), rejected due to massive TV/TVDB/video-codec baggage and heavy C#/React/Node build stack.
