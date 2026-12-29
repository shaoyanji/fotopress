package editor

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"math/rand"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/shaoyanji/fotopress/internal/cache"
	"github.com/shaoyanji/fotopress/internal/project"
)

func testEnv(t *testing.T) Env {
	c, err := cache.New(t.TempDir(), 32<<20, 128<<20)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	return Env{Cache: c, OutDir: t.TempDir(), Now: func() time.Time { return now }}
}

func ref(i int, w, h int) project.PhotoRef {
	return project.PhotoRef{Path: fmt.Sprintf("/nonexistent/%03d.jpg", i), SHA256: fmt.Sprintf("sha%03d", i), Width: w, Height: h,
		Taken: time.Date(2026, 6, 1, 10, i, 0, 0, time.UTC), Score: float64(i)}
}

// bookEditor builds a hand-made A4-landscape book: pages 0..5, photos on
// pages 0, 1 and 2, with predictable frames.
func bookEditor(t *testing.T) *Editor {
	t.Helper()
	p, err := project.New(project.Photobook, "Test", "a4-landscape")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 8; i++ {
		p.Photos = append(p.Photos, ref(i, 6000, 4000))
	}
	frame := func(sha string, x, y, w, h float64) project.Item {
		return project.Item{Kind: project.ItemPhoto, Photo: sha, X: x, Y: y, W: w, H: h, Zoom: 1}
	}
	p.Pages = []project.Page{
		{Items: []project.Item{frame("sha000", 20, 10, 100, 80)}},
		{Items: []project.Item{frame("sha001", 10, 10, 130, 90), frame("sha002", 150, 10, 100, 90)}},
		{Items: []project.Item{frame("sha003", 20, 10, 120, 100)}},
		{}, {}, {},
	}
	e, err := New(p, "", testEnv(t))
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func calEditor(t *testing.T) *Editor {
	t.Helper()
	p, _ := project.New(project.Calendar, "Cal", "a4-portrait")
	p.Pages = make([]project.Page, 13)
	e, _ := New(p, "", testEnv(t))
	return e
}

func near(a, b, tol float64) bool { d := a - b; return d < tol && d > -tol }

func solid(w, h int, c color.NRGBA) *image.NRGBA {
	m := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			m.SetNRGBA(x, y, c)
		}
	}
	return m
}

// writePhotos creates n JPEG files (distinct content, increasing mtime) and returns their directory.
func writePhotos(t *testing.T, n int) string {
	t.Helper()
	dir := t.TempDir()
	base := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	for i := 0; i < n; i++ {
		w, h := 480, 320
		if i%4 == 1 {
			w, h = 320, 480
		}
		m := image.NewNRGBA(image.Rect(0, 0, w, h))
		r := rand.New(rand.NewSource(int64(i)))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				v := uint8((x*3 + y*5 + i*41) % 256)
				m.SetNRGBA(x, y, color.NRGBA{v, uint8(255 - int(v)/2), uint8(i * 13), 255})
			}
		}
		for k := 0; k < 12; k++ {
			x0, y0 := r.Intn(w-40), r.Intn(h-40)
			c := color.NRGBA{uint8(r.Intn(256)), uint8(r.Intn(256)), uint8(r.Intn(256)), 255}
			for y := y0; y < y0+30; y++ {
				for x := x0; x < x0+30; x++ {
					m.SetNRGBA(x, y, c)
				}
			}
		}
		var b bytes.Buffer
		if err := jpeg.Encode(&b, m, nil); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, fmt.Sprintf("IMG_%03d.jpg", i))
		if err := os.WriteFile(p, b.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		at := base.Add(time.Duration(i/8)*30*time.Hour + time.Duration(i%8)*20*time.Minute)
		os.Chtimes(p, at, at)
	}
	return dir
}

func freshCache(t *testing.T) *cache.Cache {
	c, err := cache.New(t.TempDir(), 32<<20, 128<<20)
	if err != nil {
		t.Fatal(err)
	}
	return c
}
