# ADR 0005: Unified Acquisition Across Torznab/Newznab and Direct Web Scanlators (Optional FlareSolverr & Headless Browser CDP)

- **Status**: Accepted (amended by [ADR 0009](0009-declarative-yaml-scanlator-engine-and-definition-sync.md))
- **Date**: 2026-12-23

## Context

Official tankōbon volumes and complete series/season batch packs live primarily on BitTorrent and Usenet trackers (accessible via Prowlarr/Jackett Torznab & Newznab feeds), whereas fast-moving ongoing manhwa, manhua, and webtoons often appear first — or exclusively — on direct web scanlator sites and MangaDex.

## Decision

1. Model both **Torznab/Newznab indexers** and **direct web scanlator sources** behind a unified `internal/indexer` search & RSS abstraction fed into one shared **Decision Engine** (`QualityProfile` + `ReleaseProfile` + `Blocklist`). Per [ADR 0009](0009-declarative-yaml-scanlator-engine-and-definition-sync.md), direct web scanlators run on a generic declarative YAML scraping engine (with 2-tier `/config/sources/{custom,synced}/` definitions + optional SHA-256 remote/local manifest sync) alongside a native Go adapter for structured APIs like MangaDex.
2. Support three download clients in v1 (`download.ChapterCBZ` + `download.ExternalClient`):
   - **Built-in HTTP Image-to-CBZ Downloader** (for direct scanlators, bounded concurrency & per-host polite rate limiting).
   - **qBittorrent** Web API v2 (for torrents).
   - **SABnzbd** API (for Usenet NZBs).
3. Support optional user-configured **FlareSolverr URL** (`http://flaresolverr:8191/v1`) and **Headless Browser (CDP) URL** (`http://browser:9222`, e.g. `chromedp/headless-shell`) in `Settings -> Indexers` for sites behind Cloudflare challenges or JS-rendered SPAs, keeping Chromium completely out of Chapter City's container image.
4. Enforce a **dialer-level SSRF split (`net.Dialer.Control`)** in `internal/netutil` to defeat DNS rebinding: a strict public HTTP client (blocking loopback, RFC1918, link-local, and cloud metadata) for metadata APIs and direct web scanlators, and a local-integration HTTP client (allowing explicit LAN/Docker services like qBittorrent, SABnzbd, Prowlarr, FlareSolverr, Headless Browser CDP, Komga, Kavita while still blocking cloud metadata IPs `169.254.169.254` / `fd00:ec2::254`, plus `netutil.ValidatePublicURL` before forwarding target URLs to FlareSolverr or CDP).

## Consequences

- **Positive**: Users can seamlessly grab a `Vol. 01-15` official digital batch via qBittorrent/SABnzbd AND stay current on weekly Ch. 151+ releases from direct scanlators in one unified workflow.
- **Trade-offs**: Direct scanlator YAML definitions require periodic updates when upstream markup or domains change (mitigated by hot-reloadable YAML definitions, multi-mirror failover, and remote manifest sync per [ADR 0009](0009-declarative-yaml-scanlator-engine-and-definition-sync.md)).

## Alternatives Considered

- **Torznab/Newznab Only**: Misses most ongoing manhwa/manhua scanlations.
- **Direct Scanlators Only**: Misses official digital tankōbon volumes and high-speed batch packs.
- **Bundling Headless Chromium**: Bloats Docker image by 400+ MB and RAM; external optional FlareSolverr and Headless Browser (CDP) containers keep Chapter City lean.
