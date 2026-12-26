## Issue

<!-- Link the issue this PR addresses: use "Fixes #123" to close on merge or "Refs #123" for partial work. -->
Fixes #

## Summary

-

## Verification

- [ ] `make lint` passes (generate, assets, `go mod tidy -diff`, `gofmt`, `go vet`, `golangci-lint`, `govulncheck`)
- [ ] `make test` passes (`-tags nodynamic -race -shuffle=on -count=1`)
- [ ] Bug fixes include committed regression tests across every changed layer (or manual steps + reason noted below)
- [ ] Schema changes include a reviewed Atlas SQLite migration (`make migrate-diff NAME=<slug>`) — N/A if no schema change
- [ ] Owning docs updated (`docs/`, `ROADMAP.md`, `AGENTS.md`, or ADR) — N/A if no documented surface changed
- [ ] Companion [`ddervisis/ChapterCityScanlators`](https://github.com/ddervisis/ChapterCityScanlators) synced if scanlator YAML schema/presets/filters/manifest changed — N/A if unchanged

## Manual Checks / Notes

<!-- Mention any tests or checks that could not be run, or manual verification performed per docs/MANUAL_TESTING.md. -->
