// Package cache provides a bounded two-level (memory + disk) LRU cache for
// thumbnails and editor proxies, keyed by source-file SHA-256.
package cache

import (
	"bytes"
	"container/list"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/shaoyanji/fotopress/internal/imgutil"
)

// Image kinds and their longer-edge sizes.
const (
	ThumbSize = 320
	ProxySize = 1600
)

// Kind selects a cached rendition.
type Kind string

const (
	Thumb Kind = "thumb"
	Proxy Kind = "proxy"
)

func (k Kind) size() int {
	if k == Proxy {
		return ProxySize
	}
	return ThumbSize
}

// Key builds the cache key for a source fingerprint and rendition.
func Key(sha string, k Kind) string { return string(k) + "-" + sha }

type entry struct {
	key  string
	size int64
	data []byte // memory level only
}

// lru is a byte-bounded LRU index.
type lru struct {
	max   int64
	used  int64
	ll    *list.List
	items map[string]*list.Element
}

func newLRU(max int64) *lru {
	return &lru{max: max, ll: list.New(), items: map[string]*list.Element{}}
}

// touch moves key to the front and reports whether it exists.
func (l *lru) touch(key string) (*entry, bool) {
	el, ok := l.items[key]
	if !ok {
		return nil, false
	}
	l.ll.MoveToFront(el)
	return el.Value.(*entry), true
}

// add inserts or replaces an entry and returns evicted entries.
func (l *lru) add(e *entry) []*entry {
	if old, ok := l.items[e.key]; ok {
		l.used -= old.Value.(*entry).size
		l.ll.Remove(old)
		delete(l.items, e.key)
	}
	l.items[e.key] = l.ll.PushFront(e)
	l.used += e.size
	var evicted []*entry
	for l.used > l.max && l.ll.Len() > 0 {
		back := l.ll.Back()
		ev := back.Value.(*entry)
		l.ll.Remove(back)
		delete(l.items, ev.key)
		l.used -= ev.size
		evicted = append(evicted, ev)
	}
	return evicted
}

func (l *lru) remove(key string) {
	if el, ok := l.items[key]; ok {
		l.used -= el.Value.(*entry).size
		l.ll.Remove(el)
		delete(l.items, key)
	}
}

// Cache is safe for concurrent use.
type Cache struct {
	dir  string
	mu   sync.Mutex
	mem  *lru
	disk *lru
}

// New opens (creating if needed) a cache rooted at dir. memBytes and
// diskBytes bound the two levels. Existing files on disk are indexed in
// modification-time order so the oldest are evicted first.
func New(dir string, memBytes, diskBytes int64) (*Cache, error) {
	if memBytes <= 0 || diskBytes <= 0 {
		return nil, errors.New("cache: sizes must be positive")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	c := &Cache{dir: dir, mem: newLRU(memBytes), disk: newLRU(diskBytes)}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	type fi struct {
		name string
		size int64
		mod  time.Time
	}
	var files []fi
	for _, e := range ents {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasSuffix(name, ".tmp") {
			_ = os.Remove(filepath.Join(dir, name)) // leftovers from a crash
			continue
		}
		if !strings.HasSuffix(name, ".bin") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		files = append(files, fi{name, info.Size(), info.ModTime()})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].mod.Before(files[j].mod) })
	for _, f := range files { // oldest first => ends up at the back
		key := strings.TrimSuffix(f.name, ".bin")
		for _, ev := range c.disk.add(&entry{key: key, size: f.size}) {
			_ = os.Remove(c.path(ev.key))
		}
	}
	return c, nil
}

// fileKey maps an arbitrary key to a safe file stem.
func fileKey(key string) string {
	h := sha256.Sum256([]byte(key))
	return hex.EncodeToString(h[:16])
}

func (c *Cache) path(fkey string) string { return filepath.Join(c.dir, fkey+".bin") }

// Put stores data under key in both levels. Items larger than a level's
// budget are not stored in that level.
func (c *Cache) Put(key string, data []byte) error {
	fk := fileKey(key)
	c.mu.Lock()
	defer c.mu.Unlock()
	if int64(len(data)) <= c.mem.max {
		cp := append([]byte(nil), data...)
		c.mem.add(&entry{key: key, size: int64(len(cp)), data: cp})
	}
	if int64(len(data)) > c.disk.max {
		return nil
	}
	tmp, err := os.CreateTemp(c.dir, "put-*.tmp")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(data)
	cerr := tmp.Close()
	if werr != nil || cerr != nil {
		_ = os.Remove(tmp.Name())
		return errors.Join(werr, cerr)
	}
	if err := os.Rename(tmp.Name(), c.path(fk)); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	for _, ev := range c.disk.add(&entry{key: fk, size: int64(len(data))}) {
		_ = os.Remove(c.path(ev.key))
	}
	return nil
}

// Get returns the cached bytes for key. A disk hit is promoted to memory and
// its modification time refreshed so recency survives restarts.
func (c *Cache) Get(key string) ([]byte, bool) {
	fk := fileKey(key)
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.mem.touch(key); ok {
		c.disk.touch(fk)
		return append([]byte(nil), e.data...), true
	}
	if _, ok := c.disk.touch(fk); !ok {
		return nil, false
	}
	data, err := os.ReadFile(c.path(fk))
	if err != nil {
		c.disk.remove(fk) // file vanished
		return nil, false
	}
	now := time.Now()
	_ = os.Chtimes(c.path(fk), now, now)
	if int64(len(data)) <= c.mem.max {
		c.mem.add(&entry{key: key, size: int64(len(data)), data: data})
	}
	return append([]byte(nil), data...), true
}

// Stats reports current usage.
type Stats struct {
	MemBytes, DiskBytes int64
	MemItems, DiskItems int
}

// Stats returns a snapshot of cache usage.
func (c *Cache) Stats() Stats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return Stats{c.mem.used, c.disk.used, c.mem.ll.Len(), c.disk.ll.Len()}
}

// StoreImage encodes the thumbnail and proxy renditions of img as JPEG and
// stores both under the source fingerprint sha. img should already be
// orientation-corrected.
func (c *Cache) StoreImage(sha string, img image.Image) error {
	for _, k := range []Kind{Thumb, Proxy} {
		small := imgutil.FlattenOnWhite(imgutil.Resize(img, k.size()))
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, small, &jpeg.Options{Quality: 85}); err != nil {
			return fmt.Errorf("cache: encode %s: %w", k, err)
		}
		if err := c.Put(Key(sha, k), buf.Bytes()); err != nil {
			return err
		}
	}
	return nil
}

// GetImage returns the decoded rendition for sha, if cached.
func (c *Cache) GetImage(sha string, k Kind) (image.Image, bool) {
	data, ok := c.Get(Key(sha, k))
	if !ok {
		return nil, false
	}
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, false
	}
	return img, true
}
