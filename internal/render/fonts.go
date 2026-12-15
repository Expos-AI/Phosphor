package render

import (
	"embed"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/gomedium"
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/gofont/gomonobold"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
)

// Fonts resolves font names to parsed fonts. Built-in Go fonts are always
// present; installed system fonts (Segoe UI, Bahnschrift, ...) are discovered
// at start.
//
// A Fonts is shared by every Renderer, but the font.Face values made from it
// are not: an opentype.Face keeps a scratch rasterizer and buffer, so two
// goroutines drawing with one face corrupt each other's glyphs (seen as
// "slice bounds out of range" panics in vector.fixedLineTo). Each Renderer
// therefore keeps its own faceCache; parsed fonts are safe to share.
type Fonts struct {
	mu     sync.Mutex
	files  map[string]string // display name -> file path
	parsed map[string]*opentype.Font
}

type faceKey struct {
	name string
	size float64
}

var builtinFonts = map[string][]byte{
	"Go":           goregular.TTF,
	"Go Medium":    gomedium.TTF,
	"Go Bold":      gobold.TTF,
	"Go Mono":      gomono.TTF,
	"Go Mono Bold": gomonobold.TTF,
}

// Display fonts bundled for the themed presets (SIL Open Font License 1.1,
// see fontdata/OFL-LICENSES.txt).
//
//go:embed fontdata/*.ttf
var fontData embed.FS

var bundledFonts = []struct{ name, file string }{
	{"Orbitron", "Orbitron.ttf"},
	{"Orbitron Black", "Orbitron-Black.ttf"},
	{"Rajdhani", "Rajdhani.ttf"},
	{"Rajdhani Bold", "Rajdhani-Bold.ttf"},
	{"Share Tech Mono", "ShareTechMono.ttf"},
	{"Audiowide", "Audiowide.ttf"},
	{"Monoton", "Monoton.ttf"},
	{"VT323", "VT323.ttf"},
}

func init() {
	for _, b := range bundledFonts {
		if data, err := fontData.ReadFile("fontdata/" + b.file); err == nil {
			builtinFonts[b.name] = data
		}
	}
}

const DefaultFont = "Go Medium"

func NewFonts(dirs ...string) *Fonts {
	f := &Fonts{files: map[string]string{}, parsed: map[string]*opentype.Font{}}
	for name, data := range builtinFonts {
		if ft, err := opentype.Parse(data); err == nil {
			f.parsed[name] = ft
		}
	}
	for _, d := range dirs {
		f.scan(d)
	}
	return f
}

func (f *Fonts) scan(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		ext := strings.ToLower(filepath.Ext(e.Name()))
		if ext != ".ttf" && ext != ".otf" && ext != ".ttc" {
			continue
		}
		p := filepath.Join(dir, e.Name())
		if name := fontName(p, ext); name != "" {
			if _, dup := f.files[name]; !dup {
				f.files[name] = p
			}
		}
	}
}

// fontName reads just the name table of a font file. Reading whole files
// here meant loading all of C:\Windows\Fonts (often hundreds of MB) into
// memory at every start, just to list names.
func fontName(path, ext string) string {
	fh, err := openAsUser(path) // the user's own fonts folder is theirs to change
	if err != nil {
		return ""
	}
	defer fh.Close()
	var ft *sfnt.Font
	if ext == ".ttc" {
		if c, err := sfnt.ParseCollectionReaderAt(fh); err == nil && c.NumFonts() > 0 {
			ft, _ = c.Font(0)
		}
	} else {
		ft, _ = sfnt.ParseReaderAt(fh)
	}
	if ft == nil {
		return ""
	}
	name, err := ft.Name(nil, sfnt.NameIDFull)
	if err != nil {
		return ""
	}
	return name
}

// Names lists every available font, built-ins first.
func (f *Fonts) Names() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []string{"Go", "Go Medium", "Go Bold", "Go Mono", "Go Mono Bold"}
	for _, b := range bundledFonts {
		out = append(out, b.name)
	}
	var sys []string
	for n := range f.files {
		if _, dup := builtinFonts[n]; !dup {
			sys = append(sys, n)
		}
	}
	sort.Strings(sys)
	return append(out, sys...)
}

// font returns the parsed font for name, falling back to the default.
func (f *Fonts) font(name string) *opentype.Font {
	f.mu.Lock()
	ft, ok := f.parsed[name]
	path := f.files[name]
	def := f.parsed[DefaultFont]
	f.mu.Unlock()
	if ok {
		return ft
	}
	if path == "" {
		return def
	}
	// Read and parse without the lock: a big .ttc takes a while, and every
	// renderer shares this Fonts. Two renderers may parse the same file at
	// once; the first result is kept.
	ft = parseFontFile(path)
	if ft == nil {
		return def
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if first, ok := f.parsed[name]; ok {
		return first
	}
	f.parsed[name] = ft
	return ft
}

// faceCache holds font faces for one Renderer. It is not safe for concurrent
// use; the owning Renderer guards it with its own mutex.
type faceCache struct {
	fonts *Fonts
	faces map[faceKey]font.Face
	area  float64 // sum of size² over faces, see faceBudget
	maxPx float64 // largest size handed out (0 = maxFacePx); set per frame
}

// A face keeps a rasterizer and a mask as large as its biggest glyph, about
// 5 bytes per size² pixel. maxFacePx bounds one face (the largest preset text
// is 150 design units, 1250 px on a 4K screen); faceBudget bounds the cache,
// so a theme with a hundred huge sizes can't hold a hundred huge buffers.
const (
	maxFacePx  = 2048
	faceBudget = 16 << 20 // size² pixels, ~80 MB of glyph buffers at worst
)

// face returns a cached face for name at size px, falling back to the default.
func (fc *faceCache) face(name string, size float64) font.Face {
	if !(size >= 4) { // also NaN
		size = 4
	}
	size = min(size, maxFacePx)
	if fc.maxPx >= 4 {
		size = min(size, fc.maxPx)
	}
	k := faceKey{name, size}
	if face, ok := fc.faces[k]; ok {
		return face
	}
	face, err := opentype.NewFace(fc.fonts.font(name), &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingNone})
	if err != nil {
		face, _ = opentype.NewFace(fc.fonts.font(DefaultFont), &opentype.FaceOptions{Size: size, DPI: 72})
	}
	if fc.faces == nil || len(fc.faces) > 256 || fc.area+size*size > faceBudget {
		fc.faces, fc.area = map[faceKey]font.Face{}, 0
	}
	fc.faces[k] = face
	fc.area += size * size
	return face
}

// maxFontFile is far above any real font (the largest CJK ones are ~30 MB).
const maxFontFile = 128 << 20

func parseFontFile(p string) *opentype.Font {
	f, err := openAsUser(p)
	if err != nil {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(f, maxFontFile+1))
	f.Close()
	if err != nil || len(data) > maxFontFile {
		return nil
	}
	var ft *opentype.Font
	if strings.EqualFold(filepath.Ext(p), ".ttc") {
		if c, err := opentype.ParseCollection(data); err == nil {
			ft, _ = c.Font(0)
		}
	} else {
		ft, _ = opentype.Parse(data)
	}
	return ft
}
