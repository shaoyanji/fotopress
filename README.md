# fotopress

Native, bloat-free photobook and calendar builder with print-API order routing.

Status: Phases 1-3 (headless engines and CLI) are in progress; the Gio UI follows in Phase 4.

| Package | Purpose |
| --- | --- |
| `internal/ingest` | Parallel scan, EXIF, orientation, dHash, sharpness/exposure scoring, burst clustering |
| `internal/cache` | Bounded memory + disk LRU for 320px thumbnails and 1600px proxies |
| `internal/calendar` | Month grids, ISO weeks, German holidays per Bundesland, ICS import |
| `internal/project` | `.fpress.json` schema, undo/redo, preflight validation |

Build and test (pure Go, `CGO_ENABLED=0` works; `-race` needs cgo):

```sh
go vet ./...
go test -race -count=1 ./...
```
