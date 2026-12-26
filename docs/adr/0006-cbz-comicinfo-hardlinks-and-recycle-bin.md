# ADR 0006: `.cbz` + `ComicInfo.xml` Standard, Opt-In WebP, Hardlinks, and Recycle Bin

- **Status**: Accepted
- **Date**: 2026-12-23

## Context

Self-hosted comic/manga readers (Komga, Kavita, Panels, KOReader, YACReader) rely on standard archive formats, consistent folder/file naming, and embedded `ComicInfo.xml` metadata. Meanwhile, torrent users must keep original files seeding without doubling disk usage, and upgrades/deletions must be safe against accidental data loss.

## Decision

1. Produce **`.cbz`** archives with embedded **`ComicInfo.xml`** for all Chapter City-assembled downloads, while recognizing existing `.cbz`, `.cbr` (read in pure Go via `github.com/nwaples/rardecode/v2` with zero `unrar` binary), `.epub`, and `.pdf` files during disk scans and existing-library imports.
2. Enforce strict **`os.Root` containment**, **Zip-Slip path rejection** (disallowing `..`, absolute paths, drive prefixes, and symlinks), and **`io.LimitReader` Zip-Bomb caps** (per-entry bytes, total uncompressed bytes, and max entry count) on every archive inspection and extraction.
3. Keep **original downloaded page image formats** by default, with a global Media Management setting (`AppSetting.cbz_image_format` & `cbz_image_quality`) supporting `Original`, `Original + JPEG Page 1` (for thumbnail compatibility), `JPEG`, or pure-Go **`WebP`** via `gen2brain/webp` (`-tags nodynamic`).
4. Support global configurable **naming templates** (`AppSetting.default_chapter_template`, `default_volume_template`), **hardlinking** for completed torrent imports (falling back to atomic copy/move across filesystems, never mutating seeding files in place), optional per-Root-Folder `cover.webp` / `series.json` sidecar files, and an optional **Recycle Bin** for upgraded or deleted files.
5. Integrate with **Komga & Kavita** via post-import library scan webhooks and expose an **OPDS v1.2** feed rather than building a web manga reader.

## Consequences

- **Positive**: Zero-copy seeding-safe imports, instant compatibility with Komga/Kavita/OPDS readers, safe reversible upgrades via Recycle Bin, and zero image quality loss by default.
- **Trade-offs**: Users must configure a shared parent Docker volume (e.g., `/data`) to get atomic hardlinks between `/data/downloads` and `/data/manga`.

## Alternatives Considered

- **Built-In Web Reader**: Duplicates Komga/Kavita instead of keeping Chapter City focused on rock-solid *arr automation.
- **Always Transcoding to WebP**: Saves disk space, but degrades lossless scans and slows imports for users who prefer original files.
