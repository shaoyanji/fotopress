// Package project defines the .fpress.json document model: schema, load/save
// with source fingerprints, undo/redo history and preflight validation.
package project

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/shaoyanji/fotopress/internal/calendar"
	"github.com/shaoyanji/fotopress/internal/ingest"
)

// CurrentVersion is the schema version written by this build.
const CurrentVersion = 1

// Type is the kind of product a project describes.
type Type string

const (
	Photobook Type = "photobook"
	Calendar  Type = "calendar"
	// Prints is a set of single-sheet photo prints (local photo paper); it has
	// no page-parity or binding rules.
	Prints Type = "prints"
)

// CustomFormat is the Format value that selects Project.CustomSize.
const CustomFormat = "custom"

// BleedMode names how interior pages receive bleed.
const (
	BleedThreeEdge = "three-edge" // binding edge stays flush with the trim (default)
	BleedFourEdge  = "four-edge"  // all four edges carry bleed (e.g. Lulu)
)

// Binding for photobooks.
type Binding string

const (
	Softcover Binding = "softcover"
	Hardcover Binding = "hardcover"
	Layflat   Binding = "layflat"
)

// Size is a page size in millimetres.
type Size struct{ W, H float64 }

// Formats maps format keys to trim size (portrait/landscape as named).
var Formats = map[string]Size{
	"a4-portrait":  {210, 297},
	"a4-landscape": {297, 210},
	"a5-portrait":  {148, 210},
	"a5-landscape": {210, 148},
	"a3-portrait":  {297, 420},
	"a3-landscape": {420, 297},
	"square-210":   {210, 210},
	"square-297":   {297, 297},
}

// Default print geometry from the product spec.
const (
	DefaultBleedMM      = 3.0
	DefaultSafeMM       = 6.0
	DefaultGutterSafeMM = 10.0
)

// PhotoRef links a source image to the project by path and fingerprint.
type PhotoRef struct {
	Path     string    `json:"path"`
	SHA256   string    `json:"sha256"`
	Width    int       `json:"width"`
	Height   int       `json:"height"`
	Taken    time.Time `json:"taken"`
	HasAlpha bool      `json:"hasAlpha,omitempty"`
	Hidden   bool      `json:"hidden,omitempty"`
	Score    float64   `json:"score,omitempty"`
	BurstOf  string    `json:"burstOf,omitempty"` // sha of the burst primary, if a hidden duplicate
	FocusX   float64   `json:"focusX,omitempty"`  // focal point offset from centre, -0.5..0.5
	FocusY   float64   `json:"focusY,omitempty"`
}

// PhotoRefFrom converts an ingest result into a project reference.
func PhotoRefFrom(p *ingest.Photo) PhotoRef {
	return PhotoRef{Path: p.Path, SHA256: p.SHA256, Width: p.Width, Height: p.Height,
		Taken: p.Taken, HasAlpha: p.HasAlpha, Score: p.Score, FocusX: p.FocusX, FocusY: p.FocusY}
}

// ItemKind distinguishes frame types.
type ItemKind string

const (
	ItemPhoto ItemKind = "photo"
	ItemText  ItemKind = "text"
	ItemRect  ItemKind = "rect" // solid fill, optionally translucent (Color, Opacity)
)

// Crop is a window into the orientation-corrected source image in
// normalised coordinates (0..1, origin top-left).
type Crop struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

// Item is a positioned element. Coordinates are millimetres from the top-left
// of the trim box; negative values and values beyond the page extend into the
// bleed.
type Item struct {
	Kind  ItemKind `json:"kind"`
	X     float64  `json:"x"`
	Y     float64  `json:"y"`
	W     float64  `json:"w"`
	H     float64  `json:"h"`
	Photo string   `json:"photo,omitempty"` // SHA256 of a PhotoRef

	// Photo cropping. If Crop is set it is used verbatim (the frame shows
	// exactly that window). Otherwise the image is cover-fitted, magnified by
	// Zoom (>=1, 0 means 1) and positioned by FocusX/FocusY, offsets from the
	// centre in -0.5..0.5 (zero value = centred).
	Crop   *Crop   `json:"crop,omitempty"`
	Zoom   float64 `json:"zoom,omitempty"`
	FocusX float64 `json:"focusX,omitempty"`
	FocusY float64 `json:"focusY,omitempty"`

	Text     string  `json:"text,omitempty"`
	Font     string  `json:"font,omitempty"` // "sans", "sans-bold", "sans-italic"
	SizePt   float64 `json:"sizePt,omitempty"`
	Align    string  `json:"align,omitempty"`    // "left" (default), "center", "right"
	Rotate   float64 `json:"rotate,omitempty"`   // degrees counter-clockwise about (X, Y)
	Tracking float64 `json:"tracking,omitempty"` // extra letter spacing in pt
	Shadow   bool    `json:"shadow,omitempty"`
	Color    string  `json:"color,omitempty"`   // "#rrggbb"
	Opacity  float64 `json:"opacity,omitempty"` // 0 means 1

	// BorderMM draws a frame of this width inside a photo or rect item.
	BorderMM    float64 `json:"borderMM,omitempty"`
	BorderColor string  `json:"borderColor,omitempty"` // "#rrggbb", default white
}

// Page holds the items of one page (books) or one month sheet (calendars).
type Page struct {
	Background string `json:"background,omitempty"`
	Items      []Item `json:"items"`
}

// CalendarSettings configure calendar projects.
type CalendarSettings struct {
	StartYear  int              `json:"startYear"`
	StartMonth int              `json:"startMonth"` // 1-12
	WeekStart  int              `json:"weekStart"`  // time.Weekday; 1 = Monday
	ISOWeeks   bool             `json:"isoWeeks"`
	Region     string           `json:"region,omitempty"` // "", "DE", "DE-BW", ...
	Events     []calendar.Event `json:"events,omitempty"`
	PunchMM    float64          `json:"punchMM,omitempty"` // Wire-O punch safe zone from the top edge
}

// Cover holds the wraparound cover content of a photobook.
type Cover struct {
	Title     string `json:"title,omitempty"`
	Subtitle  string `json:"subtitle,omitempty"`
	SpineText string `json:"spineText,omitempty"`
	BackText  string `json:"backText,omitempty"`
	Photo     string `json:"photo,omitempty"`     // SHA256 of the front photo
	Color     string `json:"color,omitempty"`     // background, default white
	TextColor string `json:"textColor,omitempty"` // default #222222
}

// Project is the root document.
type Project struct {
	Version  int       `json:"version"`
	Type     Type      `json:"type"`
	Name     string    `json:"name"`
	Created  time.Time `json:"created"`
	Modified time.Time `json:"modified"`

	Format string `json:"format"`
	// CustomSize is the trim size when Format is "custom".
	CustomSize *Size `json:"customSize,omitempty"`
	// BleedMode is "three-edge" (default) or "four-edge".
	BleedMode string  `json:"bleedMode,omitempty"`
	Binding   Binding `json:"binding,omitempty"`
	PaperGSM  int     `json:"paperGsm,omitempty"`
	BleedMM   float64 `json:"bleedMM"`
	// SpineMM overrides the estimated spine width, e.g. with a value reported
	// by the print provider. Zero means estimate from page count and paper.
	SpineMM float64 `json:"spineMM,omitempty"`
	Cover   *Cover  `json:"cover,omitempty"`

	Photos   []PhotoRef        `json:"photos"`
	Pages    []Page            `json:"pages"`
	Calendar *CalendarSettings `json:"calendar,omitempty"`
}

// New returns an empty project with defaults for the given type.
func New(t Type, name, format string) (*Project, error) {
	if _, ok := Formats[format]; !ok && format != CustomFormat {
		return nil, fmt.Errorf("project: unknown format %q", format)
	}
	if t != Photobook && t != Calendar && t != Prints {
		return nil, fmt.Errorf("project: unknown type %q", t)
	}
	now := time.Now().UTC().Truncate(time.Second)
	p := &Project{Version: CurrentVersion, Type: t, Name: name, Created: now, Modified: now,
		Format: format, BleedMM: DefaultBleedMM, Photos: []PhotoRef{}, Pages: []Page{}}
	switch t {
	case Photobook:
		p.Binding, p.PaperGSM = Softcover, 170
	case Calendar:
		p.Calendar = &CalendarSettings{StartYear: now.Year() + 1, StartMonth: 1, WeekStart: int(1), ISOWeeks: true, PunchMM: 15}
	}
	return p, nil
}

// TrimSize returns the trim size of the project's format.
func (p *Project) TrimSize() (Size, error) {
	if p.Format == CustomFormat {
		if p.CustomSize == nil || p.CustomSize.W <= 0 || p.CustomSize.H <= 0 {
			return Size{}, fmt.Errorf("project: custom format needs a positive customSize")
		}
		return *p.CustomSize, nil
	}
	s, ok := Formats[p.Format]
	if !ok {
		return Size{}, fmt.Errorf("project: unknown format %q", p.Format)
	}
	return s, nil
}

// PhotoBySHA looks up a photo reference.
func (p *Project) PhotoBySHA(sha string) (*PhotoRef, bool) {
	for i := range p.Photos {
		if p.Photos[i].SHA256 == sha {
			return &p.Photos[i], true
		}
	}
	return nil, false
}

// AddPhotos merges ingest results, skipping fingerprints already present.
// It returns the number added.
func (p *Project) AddPhotos(photos []*ingest.Photo) int {
	n := 0
	for _, ph := range photos {
		if _, ok := p.PhotoBySHA(ph.SHA256); ok {
			continue
		}
		p.Photos = append(p.Photos, PhotoRefFrom(ph))
		n++
	}
	return n
}

// MarkBursts hides non-primary burst members and records their primary.
func (p *Project) MarkBursts(bursts []ingest.Burst) {
	for _, b := range bursts {
		for _, m := range b.Members {
			ref, ok := p.PhotoBySHA(m.SHA256)
			if !ok {
				continue
			}
			if m == b.Primary || m.SHA256 == b.Primary.SHA256 {
				ref.Hidden, ref.BurstOf = false, ""
			} else {
				ref.Hidden, ref.BurstOf = true, b.Primary.SHA256
			}
		}
	}
}

// Clone returns a deep copy.
func (p *Project) Clone() *Project {
	data, err := json.Marshal(p)
	if err != nil {
		panic(err) // Project contains only JSON-safe types
	}
	var c Project
	if err := json.Unmarshal(data, &c); err != nil {
		panic(err)
	}
	return &c
}

// Marshal renders the project as indented, human-readable JSON.
func (p *Project) Marshal() ([]byte, error) {
	return json.MarshalIndent(p, "", "  ")
}

// Unmarshal parses and validates the schema version.
func Unmarshal(data []byte) (*Project, error) {
	var p Project
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, fmt.Errorf("project: %w", err)
	}
	if p.Version < 1 {
		return nil, errors.New("project: missing or invalid version")
	}
	if p.Version > CurrentVersion {
		return nil, fmt.Errorf("project: file version %d is newer than supported %d", p.Version, CurrentVersion)
	}
	return &p, nil
}

// Save writes the project atomically. Photo paths below the project's
// directory are stored relative (slash-separated) so folders can be moved.
func Save(path string, p *Project) error {
	dir, err := filepath.Abs(filepath.Dir(path))
	if err != nil {
		return err
	}
	out := p.Clone()
	out.Modified = time.Now().UTC().Truncate(time.Second)
	for i := range out.Photos {
		out.Photos[i].Path = relativize(dir, out.Photos[i].Path)
	}
	data, err := out.Marshal()
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, ".fpress-*.tmp")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(data)
	cerr := tmp.Close()
	if err := errors.Join(werr, cerr); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	p.Modified = out.Modified
	return nil
}

func relativize(dir, p string) string {
	if !filepath.IsAbs(p) {
		// A relative in-memory path is relative to the working directory, not
		// to the project file: resolve it first.
		abs, err := filepath.Abs(p)
		if err != nil {
			return filepath.ToSlash(p)
		}
		p = abs
	}
	rel, err := filepath.Rel(dir, p)
	if err != nil || rel == ".." || len(rel) >= 3 && rel[:3] == ".."+string(filepath.Separator) {
		return filepath.ToSlash(p)
	}
	return filepath.ToSlash(rel)
}

// Load reads a project and resolves relative photo paths against the file's
// directory.
func Load(path string) (*Project, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	p, err := Unmarshal(data)
	if err != nil {
		return nil, err
	}
	dir, err := filepath.Abs(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	for i := range p.Photos {
		fp := filepath.FromSlash(p.Photos[i].Path)
		if !filepath.IsAbs(fp) {
			fp = filepath.Join(dir, fp)
		}
		p.Photos[i].Path = fp
	}
	return p, nil
}

// PhotoState is the result of verifying one referenced file.
type PhotoState int

const (
	PhotoOK PhotoState = iota
	PhotoMissing
	PhotoChanged
)

func (s PhotoState) String() string {
	return [...]string{"ok", "missing", "changed"}[s]
}

// FileSHA256 returns the hex SHA-256 of a file.
func FileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// VerifyPhotos recomputes fingerprints of all referenced files.
func (p *Project) VerifyPhotos() map[string]PhotoState {
	out := make(map[string]PhotoState, len(p.Photos))
	for _, ph := range p.Photos {
		sum, err := FileSHA256(ph.Path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			out[ph.SHA256] = PhotoMissing
		case err != nil || sum != ph.SHA256:
			out[ph.SHA256] = PhotoChanged
		default:
			out[ph.SHA256] = PhotoOK
		}
	}
	return out
}

// Relink searches dir (recursively) for files matching the fingerprints of
// missing photos and updates their paths. It returns the number relinked.
func (p *Project) Relink(dir string) (int, error) {
	missing := map[string]*PhotoRef{}
	for i := range p.Photos {
		if _, err := os.Stat(p.Photos[i].Path); err != nil {
			missing[p.Photos[i].SHA256] = &p.Photos[i]
		}
	}
	if len(missing) == 0 {
		return 0, nil
	}
	n := 0
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || len(missing) == 0 {
			return nil
		}
		sum, err := FileSHA256(path)
		if err != nil {
			return nil
		}
		if ref, ok := missing[sum]; ok {
			ref.Path = path
			delete(missing, sum)
			n++
		}
		return nil
	})
	return n, err
}

// Equal reports whether two projects serialise identically.
func Equal(a, b *Project) bool {
	x, err1 := json.Marshal(a)
	y, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && bytes.Equal(x, y)
}
