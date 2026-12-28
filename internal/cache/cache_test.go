package cache

import (
	"fmt"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestPutGetMemoryEviction(t *testing.T) {
	c, err := New(t.TempDir(), 100, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if err := c.Put(fmt.Sprint("k", i), make([]byte, 40)); err != nil {
			t.Fatal(err)
		}
	}
	st := c.Stats()
	if st.MemBytes > 100 || st.MemItems != 2 || st.DiskItems != 3 {
		t.Errorf("stats %+v", st)
	}
	// k0 evicted from memory but still served from disk, then promoted.
	if d, ok := c.Get("k0"); !ok || len(d) != 40 {
		t.Fatal("disk fallback failed")
	}
	if st := c.Stats(); st.MemBytes > 100 {
		t.Errorf("mem over budget: %+v", st)
	}
}

func TestDiskEvictionLRU(t *testing.T) {
	dir := t.TempDir()
	c, _ := New(dir, 10, 100) // memory too small to hold anything
	for i := 0; i < 3; i++ {
		_ = c.Put(fmt.Sprint("k", i), make([]byte, 40))
	}
	// 3*40 > 100 => k0 evicted.
	if _, ok := c.Get("k0"); ok {
		t.Error("k0 should be evicted")
	}
	// Touch k1, then add k3: k2 must go, k1 survives.
	if _, ok := c.Get("k1"); !ok {
		t.Fatal("k1 missing")
	}
	_ = c.Put("k3", make([]byte, 40))
	if _, ok := c.Get("k2"); ok {
		t.Error("k2 should be evicted")
	}
	if _, ok := c.Get("k1"); !ok {
		t.Error("k1 should survive")
	}
	if st := c.Stats(); st.DiskBytes > 100 {
		t.Errorf("disk over budget %+v", st)
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 2 {
		t.Errorf("files on disk=%d want 2", len(ents))
	}
}

func TestOversizedItemSkipped(t *testing.T) {
	c, _ := New(t.TempDir(), 10, 20)
	if err := c.Put("big", make([]byte, 50)); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.Get("big"); ok {
		t.Error("oversized item must not be stored")
	}
}

func TestReopenIndexesAndRespectsBudget(t *testing.T) {
	dir := t.TempDir()
	c, _ := New(dir, 1000, 1000)
	for i := 0; i < 4; i++ {
		_ = c.Put(fmt.Sprint("k", i), make([]byte, 100))
		time.Sleep(5 * time.Millisecond)
	}
	// Make k0 the oldest by explicit mtime, drop a stale tmp file.
	old := time.Now().Add(-time.Hour)
	_ = os.Chtimes(filepath.Join(dir, fileKey("k0")+".bin"), old, old)
	_ = os.WriteFile(filepath.Join(dir, "put-x.tmp"), []byte("x"), 0o644)

	c2, err := New(dir, 1000, 250) // smaller budget: keeps newest 2
	if err != nil {
		t.Fatal(err)
	}
	st := c2.Stats()
	if st.DiskItems != 2 || st.DiskBytes > 250 {
		t.Errorf("after reopen %+v", st)
	}
	if _, ok := c2.Get("k0"); ok {
		t.Error("oldest should be evicted")
	}
	if _, ok := c2.Get("k3"); !ok {
		t.Error("newest should remain")
	}
	if _, err := os.Stat(filepath.Join(dir, "put-x.tmp")); err == nil {
		t.Error("stale tmp not removed")
	}
}

func TestGetDetectsVanishedFile(t *testing.T) {
	dir := t.TempDir()
	c, _ := New(dir, 1, 1000) // no memory caching
	_ = c.Put("k", make([]byte, 10))
	_ = os.Remove(filepath.Join(dir, fileKey("k")+".bin"))
	if _, ok := c.Get("k"); ok {
		t.Error("expected miss")
	}
	if c.Stats().DiskItems != 0 {
		t.Error("index not cleaned")
	}
}

func TestStoreAndGetImage(t *testing.T) {
	c, _ := New(t.TempDir(), 8<<20, 32<<20)
	src := image.NewNRGBA(image.Rect(0, 0, 2400, 1200))
	for y := 0; y < 1200; y++ {
		for x := 0; x < 2400; x += 7 {
			src.SetNRGBA(x, y, color.NRGBA{uint8(x), uint8(y), 90, 255})
		}
	}
	if err := c.StoreImage("abc", src); err != nil {
		t.Fatal(err)
	}
	th, ok := c.GetImage("abc", Thumb)
	if !ok || th.Bounds().Dx() != 320 || th.Bounds().Dy() != 160 {
		t.Fatalf("thumb %v ok=%v", th, ok)
	}
	px, ok := c.GetImage("abc", Proxy)
	if !ok || px.Bounds().Dx() != 1600 || px.Bounds().Dy() != 800 {
		t.Fatalf("proxy ok=%v", ok)
	}
	if _, ok := c.GetImage("nope", Thumb); ok {
		t.Error("unexpected hit")
	}
	if !strings.HasPrefix(Key("abc", Thumb), "thumb-") {
		t.Error("key format")
	}
}

func TestConcurrentUse(t *testing.T) {
	c, _ := New(t.TempDir(), 500, 2000)
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				k := fmt.Sprint("k", (g*7+i)%20)
				_ = c.Put(k, make([]byte, 50))
				c.Get(k)
			}
		}(g)
	}
	wg.Wait()
	st := c.Stats()
	if st.MemBytes > 500 || st.DiskBytes > 2000 {
		t.Errorf("budget exceeded %+v", st)
	}
}

func TestNewValidates(t *testing.T) {
	if _, err := New(t.TempDir(), 0, 10); err == nil {
		t.Error("expected error")
	}
}
