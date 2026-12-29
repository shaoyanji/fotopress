// Package ingest scans photo folders: it reads EXIF, applies orientation,
// fingerprints files, computes perceptual hashes and quality scores, and
// groups near-duplicate burst shots.
package ingest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"

	"github.com/shaoyanji/fotopress/internal/imgutil"
)

// Sizes used during analysis and for the callback proxy.
const (
	AnalysisSize = 512  // longer edge used for hash and quality scoring
	ProxySize    = 1600 // longer edge of the image handed to Options.OnImage
)

// DefaultMaxWorkers caps the default pool size: each worker holds one fully
// decoded image, so memory grows with the pool.
const DefaultMaxWorkers = 6

var supportedExt = map[string]bool{
	".jpg": true, ".jpeg": true, ".png": true, ".webp": true,
	".tif": true, ".tiff": true,
}

// Photo is the result of ingesting one image file.
type Photo struct {
	Path        string    `json:"path"`
	SHA256      string    `json:"sha256"`
	Size        int64     `json:"size"`
	Width       int       `json:"width"`  // display pixels after orientation
	Height      int       `json:"height"` // display pixels after orientation
	Taken       time.Time `json:"taken"`
	TakenEXIF   bool      `json:"takenExif"` // false when Taken is the file mtime
	Orientation int       `json:"orientation"`
	Make        string    `json:"make,omitempty"`
	Model       string    `json:"model,omitempty"`
	HasGPS      bool      `json:"hasGps,omitempty"`
	Lat         float64   `json:"lat,omitempty"`
	Lon         float64   `json:"lon,omitempty"`
	HasAlpha    bool      `json:"hasAlpha,omitempty"`
	DHash       uint64    `json:"dhash"`
	Sharpness   float64   `json:"sharpness"`
	Exposure    float64   `json:"exposurePenalty"`
	Score       float64   `json:"score"`
	FocusX      float64   `json:"focusX"` // focal point offset from centre, -0.5..0.5
	FocusY      float64   `json:"focusY"`
}

// Options configure Scan.
type Options struct {
	// Workers bounds concurrent decodes. Zero means min(NumCPU, DefaultMaxWorkers).
	Workers int
	// Recursive walks sub-directories of directory arguments.
	Recursive bool
	// OnImage, if set, receives the oriented image downscaled to ProxySize.
	// It is called from worker goroutines and must be safe for concurrent
	// use. The image must not be retained after the call returns.
	OnImage func(p *Photo, proxy image.Image)
	// OnError is called for files that could not be ingested. Optional.
	OnError func(path string, err error)
}

// Collect expands files and directories into a sorted list of supported
// image paths.
func Collect(paths []string, recursive bool) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	add := func(p string) {
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		if supportedExt[strings.ToLower(filepath.Ext(p))] && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	for _, root := range paths {
		st, err := os.Stat(root)
		if err != nil {
			return nil, err
		}
		if !st.IsDir() {
			add(root)
			continue
		}
		err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if p != root && !recursive {
					return filepath.SkipDir
				}
				return nil
			}
			add(p)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	sort.Strings(out)
	return out, nil
}

// Scan ingests all supported images found under paths using a bounded worker
// pool. Results are returned sorted by capture time, then path. Files that
// fail are reported through Options.OnError and skipped. Scan returns early
// with ctx.Err() when the context is cancelled.
func Scan(ctx context.Context, paths []string, opt Options) ([]*Photo, error) {
	files, err := Collect(paths, opt.Recursive)
	if err != nil {
		return nil, err
	}
	workers := opt.Workers
	if workers <= 0 {
		workers = min(runtime.NumCPU(), DefaultMaxWorkers)
	}
	jobs := make(chan string)
	var mu sync.Mutex
	var photos []*Photo
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for path := range jobs {
				if ctx.Err() != nil {
					continue
				}
				p, err := IngestFile(path, opt.OnImage)
				if err != nil {
					if opt.OnError != nil {
						opt.OnError(path, err)
					}
					continue
				}
				mu.Lock()
				photos = append(photos, p)
				mu.Unlock()
			}
		}()
	}
feed:
	for _, f := range files {
		select {
		case jobs <- f:
		case <-ctx.Done():
			break feed
		}
	}
	close(jobs)
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sort.Slice(photos, func(i, j int) bool {
		if !photos[i].Taken.Equal(photos[j].Taken) {
			return photos[i].Taken.Before(photos[j].Taken)
		}
		return photos[i].Path < photos[j].Path
	})
	return photos, nil
}

// IngestFile analyses a single file.
func IngestFile(path string, onImage func(*Photo, image.Image)) (*Photo, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}

	// One pass: hash while reading into memory (bounded by file size).
	h := sha256.New()
	data, err := io.ReadAll(io.TeeReader(f, h))
	if err != nil {
		return nil, err
	}
	p := &Photo{
		Path:        path,
		SHA256:      hex.EncodeToString(h.Sum(nil)),
		Size:        st.Size(),
		Orientation: 1,
		Taken:       st.ModTime().UTC(),
	}

	if ex, err := ParseEXIF(bytesReader(data)); err == nil {
		p.Orientation = ex.Orientation
		p.Make, p.Model = ex.Make, ex.Model
		p.HasGPS, p.Lat, p.Lon = ex.HasGPS, ex.Lat, ex.Lon
		if !ex.Taken.IsZero() {
			p.Taken, p.TakenEXIF = ex.Taken, true
		}
	}

	img, _, err := image.Decode(bytesReader(data))
	if err != nil {
		return nil, fmt.Errorf("decode %s: %w", path, err)
	}
	data = nil
	p.HasAlpha = imgutil.HasAlpha(img)
	b := img.Bounds()
	p.Width, p.Height = b.Dx(), b.Dy()
	if p.Orientation >= 5 {
		p.Width, p.Height = p.Height, p.Width
	}
	// Downscale before rotating so the full-resolution decode is the only
	// large allocation per worker.
	proxy := imgutil.ApplyOrientation(imgutil.Resize(img, ProxySize), p.Orientation)
	img = nil

	small := imgutil.Resize(proxy, AnalysisSize)
	p.DHash = DHash(small)
	p.Sharpness = Sharpness(small)
	p.Exposure = ExposurePenalty(small)
	p.Score = Quality(p.Sharpness, p.Exposure)
	p.FocusX, p.FocusY = imgutil.Focus(small)

	if onImage != nil {
		onImage(p, proxy)
	}
	return p, nil
}

// EncodeJPEG is a convenience for tests and callers needing a JPEG encoder
// with the project's default quality.
func EncodeJPEG(w io.Writer, img image.Image) error {
	return jpeg.Encode(w, img, &jpeg.Options{Quality: 90})
}

// LoadOriented decodes an image, applies its EXIF orientation and scales it
// down so the longer edge is at most maxDim. It returns the oriented image
// together with the full-resolution display size.
func LoadOriented(path string, maxDim int) (img image.Image, fullW, fullH int, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, 0, 0, err
	}
	o := 1
	if ex, err := ParseEXIF(bytesReader(data)); err == nil {
		o = ex.Orientation
	}
	src, _, err := image.Decode(bytesReader(data))
	if err != nil {
		return nil, 0, 0, fmt.Errorf("decode %s: %w", path, err)
	}
	b := src.Bounds()
	fullW, fullH = b.Dx(), b.Dy()
	if o >= 5 {
		fullW, fullH = fullH, fullW
	}
	small := imgutil.ApplyOrientation(imgutil.Resize(src, maxDim), o)
	return small, fullW, fullH, nil
}
