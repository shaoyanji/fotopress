package ingest

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

// TestScanPeakMemory ingests many 12 MP JPEGs with the default bounded pool
// and checks that sampled HeapAlloc stays well below the 512 MB budget.
func TestScanPeakMemory(t *testing.T) {
	if testing.Short() {
		t.Skip("memory stress test skipped in -short mode")
	}
	if raceEnabled {
		t.Skip("memory stress test skipped under the race detector (10x slower, inflated heap)")
	}
	const files = 80
	dir := t.TempDir()
	src := jpegWithExif(t, pattern(1, 4000, 3000), &exifSpec{orientation: 6, taken: "2026:01:01 10:00:00", make: "m", model: "m"})
	for i := 0; i < files; i++ {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("img%03d.jpg", i)), src, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	src = nil
	runtime.GC()

	var peak atomic.Uint64
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		var ms runtime.MemStats
		for {
			select {
			case <-stop:
				return
			case <-time.After(15 * time.Millisecond):
				runtime.ReadMemStats(&ms)
				if ms.HeapAlloc > peak.Load() {
					peak.Store(ms.HeapAlloc)
				}
			}
		}
	}()
	start := time.Now()
	ph, err := Scan(context.Background(), []string{dir}, Options{})
	close(stop)
	<-done
	if err != nil || len(ph) != files {
		t.Fatalf("scan: n=%d err=%v", len(ph), err)
	}
	mb := float64(peak.Load()) / (1 << 20)
	t.Logf("%d x 12MP in %v, peak HeapAlloc %.0f MB, workers=%d", files, time.Since(start).Round(time.Millisecond), mb, min(runtime.NumCPU(), DefaultMaxWorkers))
	if mb > 400 {
		t.Errorf("peak HeapAlloc %.0f MB exceeds 400 MB (budget 512 MB)", mb)
	}
	if ph[0].Width != 3000 || ph[0].Height != 4000 {
		t.Errorf("orientation 6 should swap dims, got %dx%d", ph[0].Width, ph[0].Height)
	}
}
