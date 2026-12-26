# Manual Verification Checklist

Manual-only verification cases that genuinely require a human, live external services, or a real container host. Everything automatable belongs in Go unit/integration tests (`make test`), not here. Update this checklist only when one of these external surfaces changes.

## 1. Live Scanlators, FlareSolverr & Headless Browser (CDP)
- Confirm `Settings -> Indexers` inline **Test** succeeds against live FlareSolverr (`http://flaresolverr:8191/v1`) and Headless Browser CDP (`http://browser:9222`).
- Run **Sync Definitions Now** and **Choose Sources** against the [`ChapterCityScanlators`](https://github.com/ddervisis/ChapterCityScanlators) manifest (remote URL and local path via File Browser).
- Run **Test Scraper** on at least one HTML preset, one JS-rendered (`render_js` / `browser_eval`) source, and one multi-mirror source.
- Run **Interactive Search** -> **Inspect** and **Compare** on a real chapter; verify proxied Page 1 + Middle Page previews load without leaking upstream headers or internal proxy URLs.

## 2. External Download Clients & Hardlink Import
- Configure real **qBittorrent** and/or **SABnzbd** sharing `/data` with Chapter City (`docker-compose.yml` or `docker-compose.prod.yml`).
- Grab a torrent release via **Interactive Search**, wait for completion, and verify automatic import into the Root Folder.
- Confirm zero-copy hardlink preservation (`stat` reports identical inode and link count `>= 2` between `/data/downloads/...` and `/data/manga/...`) and active torrent remains seeding untouched.

## 3. Readers & Notifications
- Trigger a real import with **Komga** / **Kavita** connection enabled and verify the target library refreshes and reads embedded `ComicInfo.xml`.
- Connect a real OPDS v1.2 client (e.g., KOReader or Panels) to `/opds` with `X-Api-Key` or Basic auth; browse a Root Folder and download a `.cbz`.

## 4. SQLite Online Backup & Restore Drill
- Run **Backup Now** in `System -> Backup`, download the `.zip`, and verify `master.key` is absent from the archive.
- Run an offline `--restore=/config/backups/<file>.zip` (or staged UI restore + restart) against a test `/config` volume and verify series, settings, and encrypted credentials survive intact.

## 5. Production Distroless Container Hardening
- Build `make docker-build` and boot `docker-compose.prod.yml` with `read_only: true`, `cap_drop: [ALL]`, and non-root `user: "UID:GID"`.
- Confirm Docker reports `healthy` via built-in `--healthcheck`.

## 6. Visual Dark-Mode & Zero-JS Fallback Audit
- Toggle Light / Dark / Auto themes (`POST /preferences/theme`) and inspect Series Index, Series Detail, Activity, and Settings for crisp `.surface` sticker contrast in Dark Mode.
- Disable JavaScript in browser DevTools and verify navigation, forms, `<details>`, `popover="auto"` modals, and theme/advanced cookie toggles still function without broken controls.
