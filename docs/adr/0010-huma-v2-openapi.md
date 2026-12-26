# ADR 0010: Huma v2 on Echo for Typed `/api/v1` REST API & Auto-Generated OpenAPI 3.0.3

- **Status:** Accepted
- **Date:** 2026-12-26

## Context

Chapter City exposes a versioned JSON REST API (`/api/v1/*`) for homelab dashboards (Homepage, Homarr), companion apps, and automation scripts, alongside an OpenAPI 3.0.3 spec (`/api/v1/openapi.json`) and a self-hosted zero-JS reference page (`/api/v1/docs`).

Early prototypes maintained a manual route table in `internal/web/openapi.go`, which risked drifting from Echo's actual registered handlers and lacked typed request/response schemas. Using `swaggo/swag` comment annotations would require a separate codegen binary in Nix/Docker, still permit doc-comment drift, and produce Swagger 2.0 by default.

## Decision

Mount **Huma v2** (`github.com/danielgtaylor/huma/v2` + `humaecho.NewV4WithGroup`) onto our existing Echo v4 `/api/v1` middleware group (`apiRequestMetaMiddleware` + header-only `apiKeyMiddleware`):

1. **Single source of truth from Go types**: Every `/api/v1/*` operation is registered once with typed Go input/output DTOs (`internal/web/api_v1.go`, never leaking raw Ent structs). Huma wires Echo routing, validates path/query/JSON inputs, and generates the OpenAPI schema automatically at startup.
2. **Unified error envelope**: Custom `huma.NewError` / `huma.NewErrorWithContext` hooks emit Chapter City's `{ code, message, request_id }` envelope (`apiResponseError`), reusing `statusToCode` and Echo's generated `X-Request-ID`.
3. **Zero-JS self-hosted docs**: Disable Huma's default CDN docs/public spec routes (`OpenAPIPath = ""`, `DocsPath = ""`, `SchemasPath = ""`). Serve `api.OpenAPI().Downgrade()` (OpenAPI 3.0.3 JSON) at `GET /api/v1/openapi.json` behind `openAPIAuthMiddleware` (accepting header-only `X-Api-Key` or an authenticated Web UI session), and drive `GET /api/v1/docs` directly from `api.OpenAPI().Paths` with native `<details>` rows displaying auto-extracted parameters, JSON request bodies, and response codes.

## Consequences

- **Pros**: Zero manual endpoint duplication, zero extra CLI codegen tools in `Makefile`/`Dockerfile`, automatic input validation, exact OpenAPI 3.0.3 schemas, and strict preservation of zero custom app JS.
- **Cons**: Adds `github.com/danielgtaylor/huma/v2` to `go.mod`; `/api/v1` handlers must return explicit DTO structs rather than untyped maps or raw Ent entities.
