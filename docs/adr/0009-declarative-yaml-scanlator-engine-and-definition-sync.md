# ADR 0009: Declarative YAML Scanlator Engine & 2-Tier Definition Sync

- **Status**: Accepted
- **Date**: 2026-12-24
- **Amends**: [ADR 0005](0005-hybrid-acquisition-torznab-newznab-and-direct-scanlators.md)

## Context

Direct web scanlator sites frequently change HTML markup, CSS classes, JSON payload shapes, and domain names. Hardcoding per-site Go scrapers inside the Chapter City binary forces a new Docker release whenever a single scanlator updates its layout and couples the main repository to third-party scanlator domains.

At the same time, Chapter City ships as a single `CGO_ENABLED=0` distroless container (zero `git` binary, zero Chromium, zero custom app JS) and must safely support optional remote definition updates without introducing arbitrary remote code execution or SSRF bypasses.

## Decision

1. **Generic Declarative YAML Engine (`internal/indexer/scanlator`) + Native API Escape Hatch**:
   - Implement one central generic Go polling/ripping engine that executes declarative `schema_version: 1` YAML definitions covering three operations: `search`, `chapters`, and `pages`.
   - Support composable, non-Turing-complete extraction primitives:
     - **Extractors**: CSS selectors (HTML/DOM, including `html_json_path` for HTML wrapped in JSON), JSON dot-paths (REST APIs & `<script id="__NEXT_DATA__">` / Next.js JSON payloads), `is_official_selector` / `is_official_json_path`, and Go stdlib RE2 `regexp` (guaranteed linear-time execution, zero ReDoS).
     - **Filters & Step Flags**: composable filters (`trim`, `lower`, `upper`, `regex_extract`, `regex_replace`, `url_resolve`, `parse_chapter_number`, `parse_date`) plus boolean step controls (`reverse`, `dedupe`).
     - **Request, Mirror, Pagination & CDP controls**: HTTP method (`GET`/`POST`), URL/query/form/JSON templates (`{{base_url}}`, `{{query}}`, `{{series_url}}`, `{{chapter_url}}`, `{{chapter}}`), `mirrors` with active-domain override and automatic failover, smart interpolation + binary search pagination (`page_param`, `max_pages`, `total_items_*`, `last_page_selector`), custom headers (`Referer`/`Origin`), per-host `rate_limit_ms`, `use_flaresolverr`, and optional external Headless Browser CDP controls (`render_js`, `render_wait_ms`, `scroll_all`, `browser_eval`).
   - Ship **5 built-in CMS/layout presets** (`mangastream`, `madara`, `nextjs_json`, `generic_html`, `generic_json`) so most scanlator definitions only declare `base_url`, `preset`, and optional selector overrides.
   - Keep **native Go adapters** strictly for structured multi-step official APIs (such as **MangaDex** `/at-home/server` + rate-limit headers).

2. **Clean Core Repository (Zero Hardcoded Third-Party Scanlator Domains)**:
   - The main Chapter City repository ships only the generic engine, the 5 reusable CMS presets, and the native **MangaDex** API adapter — never hardcoded third-party scanlator domains or pre-loaded example definition cards.
   - Real scanlator definitions are supplied by users in `/config/sources/custom/` or via an optional remote HTTP(S) or `os.Root`-confined local definition manifest.

3. **2-Tier `/config/sources/` Layering + Web UI YAML Editor & Live Test Runner**:
   - Definitions resolve with strict precedence:
     1. `/config/sources/custom/<id>.yaml` (user-owned local overrides & custom sites — always wins)
     2. `/config/sources/synced/<id>.yaml` (definitions synced from optional remote/local manifest)
   - `Settings -> Indexers` provides live disk reload (`mtime` check + **Reload Sources**), an **Edit YAML** drawer writing safely to `/config/sources/custom/<id>.yaml` via `os.Root`, **Choose Sources** manifest selection persisted in `/config/sources/selected.json`, and a live streaming **Test Scraper** runner showing sample search hits, chapter rows, and extracted page counts without restarting the container.

4. **Optional Remote or Local Definition Sync via Manifest + SHA-256 Verification**:
   - Users can configure an optional remote JSON/YAML manifest URL (pointing to any Git host raw URL, self-hosted Gitea, or static HTTP server — zero `git` binary needed in the distroless image) or an `os.Root`-confined local filesystem path (with a zero-JS File Browser modal).
   - Sync runs on demand (**Sync Definitions Now**) or on a scheduled task, verifies each file's `sha256` digest, enforces per-file byte caps (256 KiB) and file count caps, validates YAML schema before committing atomically into `/config/sources/synced/` via `os.Root`, and never overwrites `/config/sources/custom/`.

5. **Non-Bypassable Engine Security Invariants**:
   - Every HTTP request and page image download initiated by a YAML definition runs exclusively through `internal/netutil`'s **strict public SSRF-guarded HTTP client** (dialer-level `net.Dialer.Control` blocking loopback, RFC1918, link-local, and cloud metadata IPs — a malicious YAML cannot target internal LAN services or `169.254.169.254`).
   - FlareSolverr and Headless Browser (CDP) routing (when enabled) remain bound solely to the admin-configured endpoints via the local integration client, and every target URL is validated via `netutil.ValidatePublicURL` before forwarding.
   - Zero arbitrary Go/server code execution in definitions.

## Consequences

- **Positive**: Users and community manifests can fix broken scanlator layouts or add new sites in seconds with zero Chapter City release or container restart; remote definition sync stays safe because definitions are pure validated data; main repo stays clean and maintainable.
- **Trade-offs**: Sites using custom JS canvas image-descrambling or bespoke cryptographic signing cannot be solved by pure YAML alone unless a dedicated engine primitive is added.

## Alternatives Considered

- **100% Declarative YAML (including MangaDex)**: Forces complex stateful branching/CDN-token logic into the YAML DSL for one well-structured API.
- **Embedded Lua / Starlark Scripting**: Handles arbitrary obfuscation, but introduces remote script execution risk on remote repo sync, sandbox maintenance, and higher authoring friction for users.
- **Bundling Hardcoded Go Scrapers per Scanlator**: Breaks whenever upstream HTML changes and couples release cadence to third-party site churn.
- **Git-Based Remote Sync**: Requires bundling `git` + OpenSSH into the distroless runtime image, inflating image size and attack surface.
