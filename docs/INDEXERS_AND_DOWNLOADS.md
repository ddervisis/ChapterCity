# Indexers, Release Parsing & Download Pipeline

## 1. Unified Acquisition Model

Chapter City supports **both** standard *arr protocol indexers and direct web scanlator sites under a clean `internal/indexer` package:

| Source Type | Protocol | Ideal For | Download Client |
| --- | --- | --- | --- |
| **Torznab** (Prowlarr, Jackett) | `torrent` | Official digital tankōbon volumes, multi-volume batch packs (`v01-v15`), complete series, scanlation batches | **qBittorrent** |
| **Newznab** (Prowlarr, NZBHydra2, Usenet) | `usenet` | Official digital volumes, high-speed archive packs | **SABnzbd** |
| **Direct Scanlators** (Declarative YAML definitions + MangaDex API) | `direct` | Latest individual chapters, manhwa/webtoons absent from torrent trackers | **Built-in HTTP CBZ Downloader** |

### 1.1 Declarative YAML Scanlator Engine & 2-Tier Definition Sync ([ADR 0009](adr/0009-declarative-yaml-scanlator-engine-and-definition-sync.md))
- Instead of hardcoding fragile per-site HTML scrapers in Go, `internal/indexer/scanlator` implements a single generic polling/ripping engine driven by `schema_version: 1` **YAML definitions** (Cardigann/Prowlarr style), while reserving native Go adapters strictly for structured APIs like **MangaDex**.
- **5 Built-in CMS Presets**: `mangastream`, `madara`, `nextjs_json`, `generic_html`, and `generic_json`. A definition for a standard Theme/CMS site only needs `id`, `name`, `base_url`, `preset`, and optional selector overrides (plus optional `mirrors: [...]` for multi-domain sites — switchable via an **Active Domain / Mirror** dropdown in Edit Indexer with automatic failover on error). Custom sites define `search`, `chapters`, and `pages` steps using CSS selectors (including `html_json_path` for HTML fragments wrapped in JSON), JSON/`__NEXT_DATA__` dot-paths, linear-time Go RE2 regexes, composable filters (`trim`, `lower`, `upper`, `regex_extract`, `regex_replace`, `url_resolve`, `parse_chapter_number`, `parse_date`), request template placeholders (`{{base_url}}`, `{{query}}`, `{{query_js}}`, `{{query_normalized}}`, `{{series_url}}`, `{{chapter}}`, `{{chapter_url}}`, with automatic punctuation-to-space fallback on FTS-backed sites), and `reverse`/`dedupe` step flags. Multi-group aggregator sites are supported natively via `is_official_selector` / `is_official_json_path` (mapping official releases to the higher `Official Digital Chapter` quality tier so automatic searches prioritize official sources by default), per-`(chapter, group)` deduplication, smart interpolation + binary search chapter pagination (`page_param`, `max_pages`, `total_items_selector` / `total_items_regex` / `last_page_selector` with boundary expansion), and optional JS-SPA rendering via `render_js` + `render_wait_ms`, `pages.scroll_all`, and `request.browser_eval` (executed inside an optional external Headless Browser CDP endpoint, keeping Chapter City's production distroless image zero-Chromium). Interactive Search surfaces live per-indexer status & streaming results, clickable release titles, `Age`, `✓ Official` badges, instant HTMX provider/group filter pills + sortable table headers across all 8 data columns, and on-demand **Inspect & Side-by-Side Compare** (`internal/acquisition/inspect.go`: Page 1 + Middle Page proxied previews, format, resolution, and estimated size) backed by a 15-min sliding TTL in-memory cache.
- **Clean Core Repo**: Chapter City ships only the generic engine, the 5 presets, and the native MangaDex adapter (no hardcoded third-party scanlator domains or pre-loaded example definition cards).
- **2-Tier `/config/sources/` Layering** (zero restart required):
  1. `/config/sources/custom/<id>.yaml` — user-owned local definitions/overrides (editable via filesystem mount OR the built-in **Edit YAML** + **Test Scraper** drawer in `Settings -> Indexers`, persisted via `os.Root`).
  2. `/config/sources/synced/<id>.yaml` — definitions pulled from an optional user-configured remote HTTP(S) manifest URL or local filesystem path (JSON/YAML index with per-file `sha256` verification, 256 KiB cap, strict `os.Root` containment for local paths, zero `git` binary, plus a zero-JS Servarr-style File Browser modal for picking local paths). Users can browse the manifest via **Choose Sources** in `Settings -> Indexers` to select/deselect individual definitions (persisted in `/config/sources/selected.json`, pruning unchecked synced YAMLs without touching `custom/`) and optionally auto-enable selected definitions as Direct YAML indexers.
- **Non-Bypassable Safety**: Every request and page-image fetch from any YAML definition is forced through `internal/netutil`'s **Public Scraper Client** (dialer-level SSRF protection), polite per-host rate limiting (`rate_limit_ms`), and optional admin-configured FlareSolverr fallback.

```yaml
# Example /config/sources/custom/sample-scans.yaml
schema_version: 1
id: sample-scans
name: Sample Scans
base_url: https://scans.example
preset: mangastream
language: en
rate_limit_ms: 800
use_flaresolverr: false
# Optional overrides when upstream HTML changes:
chapters:
  list_selector: "#chapterlist li"
  number:
    attr: "data-num"
    filters:
      - name: parse_chapter_number
pages:
  image_selector: "#readerarea img"
  image_attr: "data-src"
  image_headers:
    Referer: "{{chapter_url}}"
```

### Optional FlareSolverr & Headless Browser (CDP) Proxies & Dialer-Level SSRF Split
- Some scanlator sites occasionally serve Cloudflare Turnstile/JS interstitials (`403 cf-mitigated: challenge`), while JS-rendered SPAs may require live DOM rendering, scrolling, or in-page API evaluation.
- `Settings -> Indexers` includes a **FlareSolverr URL** defaulted to `http://flaresolverr:8191/v1` (clearable to disable; `System -> Status` health checks only warn if unreachable when at least one enabled indexer uses FlareSolverr) and a **Headless Browser (CDP) URL** defaulted to `http://browser:9222` (clearable to disable; pointing at an external `chromedp/headless-shell` container with an inline `Test` button in `Settings -> Indexers`), keeping Chapter City's single production distroless image completely free of Chromium.
- Before forwarding any YAML target URL to FlareSolverr or CDP, Chapter City validates the resolved target IP(s) via `netutil.ValidatePublicURL` (blocking loopback, RFC1918, link-local, and cloud metadata).
- Individual direct scanlator indexers can toggle `use_flaresolverr = true`; when enabled and a direct HTTP request hits a Cloudflare challenge, Chapter City falls back cleanly to FlareSolverr for the page/cookies without bundling Chromium into Chapter City's tiny distroless image.
- **Dialer-Level SSRF Protection (`internal/netutil`)**: All HTTP clients validate the **resolved destination IP inside `net.Dialer.Control`** (defeating DNS rebinding) using two strictly separated transport profiles:
  - **Public Scraper Client** (metadata APIs, direct scanlators, page image downloads): blocks loopback (`127.0.0.0/8`, `::1`), RFC1918/ULA private ranges, link-local (`169.254.0.0/16`, `fe80::/10`), multicast, and cloud metadata endpoints.
  - **Local Integration Client** (user-configured Prowlarr/Jackett Torznab/Newznab, FlareSolverr, Headless Browser CDP, qBittorrent, SABnzbd, Komga, Kavita, self-hosted webhooks): permits explicit RFC1918/Docker/loopback hostnames while still blocking cloud metadata IPs (`169.254.169.254`, `fd00:ec2::254`, link-local metadata) at the dialer level.

## 2. Release Parser & Batch Range Extraction (`internal/decision`)

Every torrent/usenet release title and filename on disk runs through a deterministic, table-driven Go parser extracting:

- **Series Title**: stripped of bracketed release groups (`[SampleGroup]`, `(Digital)`), resolution/format tags (`[CBZ]`, `[Webtoon]`), and chapter/volume suffixes.
- **Volume / Batch Ranges**:
  - Single volume: `Vol. 04`, `v04`, `Volume 4`, `Tome 04`
  - Volume packs / Season packs: `Vol. 01-05`, `v01-v12`, `Volumes 1-10`, `Season 1`, `Complete`, `Batch`
  - Single chapter: `Ch. 124`, `Chapter 124.5`, `c124`, `#124`, `Prologue`, `Extra 1`, `Oneshot`
  - Chapter batches: `Ch. 001-050`, `c001-050`, `Chapters 1-25`
- **Quality Tier**:
  - `official_digital_volume` (`Digital`, `Official`, `Yen Press`, `Seven Seas`, `VIZ`, `Kodansha`, `Kobo`, `Comixology` + volume)
  - `scanlator_volume` (volume pack without official digital markers)
  - `official_digital_chapter` (official simulpub single chapter)
  - `direct_web_chapter` (direct scanlator scrape or single scanlated chapter archive)
  - `raw_volume` / `raw_chapter` (`RAW`, `JP Raw`, `KR Raw`)
- **Language & Scanlator Group**: BCP-47 language tag (default `en`, detects `[ES]`, `[FR]`, `[DE]`, `[PT-BR]`, `[JP]`, `Spanish`, `French`, etc.) and `[Group Name]` credit.

## 3. Decision Engine & Scoring (`internal/decision`)

When searching (Automatic Search, Interactive Search, or scheduled RSS Sync), every candidate release is evaluated against:

1. **Hard Rejections** (shown transparently in Interactive Search so the user still has manual Grab override!):
   - Present in `BlocklistItem` for this series.
   - Language not allowed by the series's `ReleaseProfile`.
   - Quality tier disabled in the series's `QualityProfile`.
   - Missing a `must_contain` keyword or matching a `must_not_contain` / `ignored_groups` entry.
   - Outside `ReleaseProfile.min_size_mb` / `max_size_mb` bounds (when size is reported).
   - Target chapters already owned at or above the profile's `cutoff_tier` (unless `upgrade_volume_over_chapters` allows a higher-ranked Volume pack to upgrade single chapters).
   - Zero seeders on torrent releases (`MinTorrentSeeders = 1`).
2. **Ranking Score** (1:1 identical across Interactive Search and owned Chapter files; higher wins on Automatic Search & RSS Sync):
   - Quality tier position in `QualityProfile` (highest weight, `rank × 1000`).
   - Explicit language score (`+150` when defined and no `ReleaseProfile` restricts languages, or `(len - i) × 150` by rank in `ReleaseProfile.preferred_languages`; unset/empty language scores `0`).
   - Preferred scanlator group bonus (`(len - i) × 100` in `ReleaseProfile.preferred_groups`).
   - Batch coverage bonus (when covering multiple chapters in a volume pack, `min(chapters, 100) × 5`).
   - Deterministic tie-breakers on equal score (never inflating numeric score): `ReleaseProfile.prefer_protocol` (`torrent` / `usenet` / `direct`), then `Indexer.priority` (`1..50`), then title.

## 4. Download Clients (`internal/download`)

### 4.1 Built-in HTTP Image-to-CBZ Downloader
- Bound to a dedicated internal worker pool (default `max_concurrent_downloads = 2`, configurable `page_delay_ms = 400`).
- Fetches chapter page URLs from the direct scanlator adapter (`FetchChapterPages(ctx, chapterRef)`).
- Downloads each page sequentially per host through the polite SSRF-guarded HTTP client, updating `TrackedDownload.pages_done / pages_total` in SQLite (which HTMX polls live in `Activity -> Queue`).
- Retries transient page errors with backoff; cleans up staging temp files on cancel or fatal failure.
- Optionally converts downloaded pages (`original`, `jpeg_first`, `jpeg`, or `webp` via pure-Go `gen2brain/webp`) according to `AppSetting.cbz_image_format` / `cbz_image_quality`.
- Packages pages (`0001.ext`, `0002.ext`, ...) + generated `ComicInfo.xml` into a valid `.cbz` ZIP archive and hands it to `CompletedDownloadImporter`.

### 4.2 qBittorrent (Web API v2) & SABnzbd
- **qBittorrent**: Authenticates either via `>=5.2` API Key (`Authorization: Bearer <key>`, skipping `/api/v2/auth/login`) or `/api/v2/auth/login` cookie (accepting HTTP `200` `"Ok."` and `204 No Content`), adds `.torrent` URLs or magnet links with configured `category` (default `chaptercity`), `initial_state` (`started` / `force_started` / `stopped`), `sequential_order`, `first_and_last_first`, and `content_layout` (`default` / `original` / `subfolder`), polls `/api/v2/torrents/info?category=...`, maps `save_path` / `content_path` via optional Remote Path Mapping, preserves seeding by **hardlinking** imported files into the Library, and optionally updates category via `/api/v2/torrents/setCategory` when `post_import_category` is configured.
- **SABnzbd**: Calls `/api?mode=addurl&cat=...` (with API key and optional HTTP Basic auth), polls `mode=queue` and `mode=history`, maps completed `storage` path, and moves imported files cleanly into the Library.

## 5. Completed Download Import, Hardlinks & Recycle Bin (`internal/importer`)

1. **Inspection & Archive Hardening (Zip-Slip, Zip-Bomb, Pure-Go `.cbr`)**:
   - Single `.cbz`/`.cbr`/`.epub`/`.pdf` -> inspect `ComicInfo.xml` + filename. Existing `.cbr`/`.rar` archives are read in pure Go via **`github.com/nwaples/rardecode/v2`** (zero `unrar` binary, preserving `CGO_ENABLED=0` distroless builds).
   - Directory or nested `.zip`/`.rar` batch pack -> walk all contained comic archives/folders and match each to its corresponding `Volume` or `Chapter` range (`Ch. 001`..`050` or `Vol. 01`..`05`).
   - **Zip-Slip & Zip-Bomb Guards**: Every archive inspection and extraction runs through Go stdlib **`os.Root`** scoped strictly to the staging/library directory, rejects any archive entry containing `..`, absolute paths, drive prefixes, or symlinks, and wraps every decompressed stream in `io.LimitReader` with hard caps on per-entry uncompressed bytes (e.g. 50 MiB/page), total uncompressed archive bytes (e.g. 2 GiB/archive), and maximum entry count (e.g. 2,000 entries).
   - If any file cannot be matched with high confidence -> flag `TrackedDownload.state = import_pending` for **Manual Import** in `Activity -> Queue`.
2. **Metadata Injection**:
   - For `.cbz` files created by Chapter City (or copied/unpacked), embed/update `ComicInfo.xml` with canonical `Series`, `Number`, `Volume`, `Title`, `Writer`, `Penciller`, `Genre`, `Tags`, `LanguageISO`, `Year`, `PageCount`, `Web` (AniList URL), and `ScanInformation`.
   - *(Note: when hardlinking a torrent-seeding `.cbz`, never mutate the hardlinked file in place so torrent piece hashes stay 100% intact for seeding! Only inject `ComicInfo.xml` on built-in CBZ downloads, copied archives, or Usenet moves.)*
3. **Target Path & Hardlinking**:
   - Render destination path from `AppSetting.default_chapter_template` / `default_volume_template`, sanitizing illegal filesystem characters and strictly enforcing containment inside `Library.root_path`.
   - If `use_hardlinks == true` and source is a torrent on the same filesystem: `os.Link(src, dst)` (zero extra disk space, seeding stays 100% active!). Falls back to atomic temp-file copy + rename across filesystems.
4. **Upgrades & Recycle Bin**:
   - When an official Volume pack upgrades previously downloaded individual chapters (or a higher quality chapter replaces an older file):
     - If `recycle_bin_path` is configured: move replaced files into `${recycle_bin_path}/{Series}/{filename}` (pruned automatically after `recycle_bin_cleanup_days`).
     - Otherwise delete the replaced file cleanly.
   - Optionally write `cover.webp` / `series.json` into the series folder when `Library.write_sidecar_metadata == true`.
5. **Post-Import Hooks**:
   - Update `MediaFile` + `Chapter.media_file_id` in SQLite.
   - Write `HistoryEvent` (`imported` or `upgraded`).
   - Trigger enabled **Connections** (Komga/Kavita library scan + Discord/Ntfy/Webhook alert).
