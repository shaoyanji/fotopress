# fotopress

Native, bloat-free photobook and calendar builder with print-API order routing.

Status: Phases 1-4 are implemented: headless engines, print-provider adapters and CLI, and the native Gio editor.

Phase 2 adds layout, a pure-Go PDF writer and PDF export. Phase 3 adds local printing, the print-provider adapters, the cheapest-price router and the CLI. Phase 4 adds the native editor.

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

## Command line

```sh
fotopress auto-book ./photos --format a4-landscape --binding hardcover --out ./out
fotopress auto-calendar ./photos --year 2027 --region DE-BW --event "05-14=Annas Geburtstag" --out ./out
fotopress local-print ./photos --paper 10x15 --nup 4 --sheet a4 --finish luster --dispatch --dry-run
fotopress quote --project ./out/book.fpress.json --country DE
fotopress order --project ./out/book.fpress.json                      # sandbox / draft
fotopress order --project ./out/book.fpress.json --live               # prints a fingerprint and stops
fotopress order --project ./out/book.fpress.json --live --confirm-sha256 <fingerprint>
```

Copy `config.example.toml` to `~/.config/fotopress/config.toml` (mode 0600) for API keys, SKU overrides, the S3/R2 bucket and the default recipient.
Prices are never hard-coded: every figure comes from a live provider quote.

`--no-output-intent` omits the sRGB output intent if a printer rejects it. `order` refuses live orders when preflight reports errors, and always asks for the confirmation fingerprint, which covers provider, SKU, price, address and the SHA-256 of every print file.

## Editor (GUI)

`internal/editor` is the headless editing engine (selection, drag/snap, pan/zoom, tray, eyedropper, spreads, quote/order state). `internal/ui` and `cmd/fotopress-gui` draw it with [Gio](https://gioui.org) and only build with `-tags gui`; no headless package imports Gio (enforced by a test).

```sh
go run -tags gui ./cmd/fotopress-gui ./photos          # new photobook from a folder
go run -tags gui ./cmd/fotopress-gui --type calendar ./photos
go run -tags gui ./cmd/fotopress-gui book.fpress.json
```

Linux needs Gio's headers (`pkg-config libwayland-dev libxkbcommon-dev libxkbcommon-x11-dev libvulkan-dev libegl1-mesa-dev libgles2-mesa-dev libx11-dev libx11-xcb-dev libxcursor-dev libxfixes-dev libffi-dev`), or use `nix develop`. Keys: `Ctrl+Z` / `Ctrl+Shift+Z` undo/redo, `Ctrl+S` save, `I` eyedropper, `F11`/`Space` fullscreen preview, arrows navigate, `Del` removes the selected frame. Canvas: drag moves a frame (snapping; hold `Alt` to disable), dropping a photo frame onto another swaps them, `Shift`+drag pans the photo inside its frame, the wheel zooms it.

Headless checks of the GUI code without graphics headers: `go test -race -tags gui ./internal/ui/...` and `GOOS=windows CGO_ENABLED=0 go vet -tags gui ./...`.
