# fotopress

Native, bloat-free photobook and calendar builder with print-API order routing.

Status: Phases 1-3 (headless engines and CLI) are in progress; the Gio UI follows in Phase 4.

Phase 2 adds layout, a pure-Go PDF writer and PDF export.

| Package | Purpose |
| --- | --- |
| `internal/ingest` | Parallel scan, EXIF, orientation, dHash, sharpness/exposure scoring, burst clustering |
| `internal/cache` | Bounded memory + disk LRU for 320px thumbnails and 1600px proxies |
| `internal/calendar` | Month grids, ISO weeks, German holidays per Bundesland, ICS import |
| `internal/layout` | Event clustering, aspect-aware templates, panorama spreads, spine/cover geometry, calendar month sheets |
| `internal/pdf` | PDF 1.7 writer: JPEG DCT passthrough with EXIF orientation matrices, PNG SMask, embedded TrueType (CID + ToUnicode), Media/Trim/Bleed boxes, marks, sRGB output intent |
| `internal/export` | Project to PDF: combined, or separate cover + single-page interior; MD5/SHA-256 per file |
| `internal/project` | `.fpress.json` schema, undo/redo, preflight validation |

Build and test (pure Go, `CGO_ENABLED=0` works; `-race` needs cgo):

```sh
go vet ./...
go test -race -count=1 ./...
```
