package render

import (
	"embed"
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
	fh, err := os.Open(path)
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
	defer f.mu.Unlock()
	if ft := f.loadLocked(name); ft != nil {
		return ft
	}
	return f.parsed[DefaultFont]
}

// faceCache holds font faces for one Renderer. It is not safe for concurrent
// use; the owning Renderer guards it with its own mutex.
type faceCache struct {
	fonts *Fonts
	faces map[faceKey]font.Face
}

// face returns a cached face for name at size px, falling back to the default.
func (fc *faceCache) face(name string, size float64) font.Face {
	if size < 4 {
		size = 4
	}
	k := faceKey{name, size}
	if face, ok := fc.faces[k]; ok {
		return face
	}
	face, err := opentype.NewFace(fc.fonts.font(name), &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingNone})
	if err != nil {
		face, _ = opentype.NewFace(fc.fonts.font(DefaultFont), &opentype.FaceOptions{Size: size, DPI: 72})
	}
	if fc.faces == nil || len(fc.faces) > 256 {
		fc.faces = map[faceKey]font.Face{}
	}
	fc.faces[k] = face
	return face
}

func (f *Fonts) loadLocked(name string) *opentype.Font {
	if ft, ok := f.parsed[name]; ok {
		return ft
	}
	p, ok := f.files[name]
	if !ok {
		return nil
	}
	data, err := os.ReadFile(p)
	if err != nil {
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
	if ft != nil {
		f.parsed[name] = ft
	}
	return ft
}
