# ADR 0007: Servarr-Style Optional Auth (`none`/`forms`/`external`), `X-Api-Key`, and OPDS v1.2

- **Status**: Accepted
- **Date**: 2026-12-23

## Context

Self-hosters deploy *arr apps across diverse network setups: isolated home LANs or Tailscale (no app login wanted), reverse proxies with SSO like Authelia/Authentik (`external`), or directly exposed HTTPS requiring a simple built-in login (`forms`). Meanwhile, scripts, mobile apps, and OPDS readers need non-interactive authentication.

## Decision

1. Persist minimal bootstrap & recovery configuration in an auto-generated **`/config/config.toml`** (`chmod 0600`, precedence: **Env vars > `config.toml` > defaults**), analogous to Servarr's `config.xml` without YAML's implicit-typing footguns. Editing `auth.method = "none"` in `config.toml` and restarting enables clean admin lockout recovery without touching SQLite.
2. Provide three configurable authentication modes in `Settings -> General` / `config.toml` (mirroring Sonarr/Radarr/Readarr):
   - **`none`**: Open local UI (default on initial setup).
   - **`forms`**: Single-admin username + **Argon2id** password hash with SQLite `user_sessions` (`HttpOnly`, `SameSite=Lax`, `Secure`-when-HTTPS cookies), protected by a **per-IP login brute-force rate limiter** and constant-time checks.
   - **`external`**: Delegates browser auth to an upstream reverse proxy while keeping API/OPDS key checks active.
   - Surface a prominent health warning in `System -> Status` whenever `auth.method` is `none` or `external` and Chapter City looks publicly exposed.
3. Generate a random 32-byte `api_key` on first boot stored in `/config/config.toml` (rotatable in Settings, verified via `crypto/subtle.ConstantTimeCompare`):
   - `/api/v1/*` enforces **header-only `X-Api-Key`** (rejecting `?apikey=` query strings so keys never leak into access logs, browser history, or referrers) and redacts keys in structured logs.
   - `/opds/*` accepts `X-Api-Key` or HTTP Basic auth so OPDS readers (KOReader, Panels) work out of the box.
4. Encrypt stored third-party credentials inside SQLite (`Indexer`, `DownloadClient`, `Connection`) using **AES-256-GCM** keyed by a separate 32-byte **`/config/master.key`** (`0600` or `CHAPTERCITY_MASTER_KEY`) so database backups never leak plaintext secrets.

## Consequences

- **Positive**: Zero OIDC setup hurdle for homelab users; clean file-based lockout recovery via `config.toml`; strong OWASP hygiene (Argon2id, brute-force rate limiting, header-only `/api/v1` keys, encrypted-at-rest secrets, public-exposure warnings).
- **Trade-offs**: Single-household admin model in v1 (no multi-tenant per-user RBAC); `/api/v1` clients must pass `X-Api-Key` as an HTTP header rather than a URL query parameter.

## Alternatives Considered

- **Mandatory Generic OIDC**: Great for a public website's `/admin`, unnecessary friction for a personal self-hosted container.
- **Allowing `?apikey=` Query Strings on `/api/v1`**: Convenient for casual browser URLs, rejected because query-string secrets routinely leak into reverse-proxy logs, browser history, and `Referer` headers.
- **YAML Config File (`/config/config.yaml`)**: Familiar from Docker Compose, rejected in favor of TOML to avoid YAML's Norway problem (`no`/`off`/`on` boolean coercion) and indentation errors during manual lockout edits.
- **Plaintext Third-Party Credentials in SQLite**: Simpler backup restore, rejected so exported SQLite backups cannot expose Prowlarr/qBittorrent/Discord/Komga credentials.
