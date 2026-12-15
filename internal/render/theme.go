// Package render turns a Theme plus live sensor readings into panel frames.
package render

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
)

// Theme is a screen layout. Coordinates are in a Width x Height design space
// (480x480 for the Frozen Warframe Ultra) and are scaled to the panel.
type Theme struct {
	Name       string     `json:"name"`
	Width      int        `json:"width"`
	Height     int        `json:"height"`
	Background Background `json:"background"`
	Widgets    []Widget   `json:"widgets"`

	// Dir is where the theme's media lives (not serialised).
	Dir string `json:"-"`
}

type Background struct {
	Kind   string  `json:"kind"`             // color | gradient | image | gif | video | screen
	Color  string  `json:"color,omitempty"`  // solid colour / gradient start
	Color2 string  `json:"color2,omitempty"` // gradient end
	Angle  float64 `json:"angle,omitempty"`  // gradient direction, degrees
	Media  string  `json:"media,omitempty"`  // file name inside the theme folder
	Fit    string  `json:"fit,omitempty"`    // cover | contain | stretch
	Dim    float64 `json:"dim,omitempty"`    // 0..1 darken media so widgets stay readable
	Screen Rect    `json:"screen,omitempty"` // desktop region for kind=screen
}

type Rect struct {
	X int `json:"x"`
	Y int `json:"y"`
	W int `json:"w"`
	H int `json:"h"`
}

// Widget kinds: text, sensor, clock, bar, ring, graph, image, rect,
// calendar, weather (and the effect layers in widgets.go).
type Widget struct {
	ID      string  `json:"id"`
	Kind    string  `json:"kind"`
	Name    string  `json:"name,omitempty"`
	Hidden  bool    `json:"hidden,omitempty"`
	X       float64 `json:"x"`
	Y       float64 `json:"y"`
	W       float64 `json:"w,omitempty"`
	H       float64 `json:"h,omitempty"`
	Opacity float64 `json:"opacity,omitempty"` // 0 = fully opaque (default)

	// Text-ish widgets: text, sensor, clock
	Text     string  `json:"text,omitempty"`   // static text, or prefix template
	Suffix   string  `json:"suffix,omitempty"` // appended after the value
	Font     string  `json:"font,omitempty"`
	Size     float64 `json:"size,omitempty"`
	Color    string  `json:"color,omitempty"`
	Align    string  `json:"align,omitempty"` // left | center | right (x is the anchor)
	Shadow   bool    `json:"shadow,omitempty"`
	Format   string  `json:"format,omitempty"` // clock pattern, e.g. "HH:mm"
	Sensor   string  `json:"sensor,omitempty"`
	Decimals int     `json:"decimals,omitempty"`
	ShowUnit bool    `json:"showUnit,omitempty"`
	Unit     string  `json:"unit,omitempty"` // override the sensor's unit text

	// Gauges: bar, ring, graph
	Min        float64 `json:"min,omitempty"`
	Max        float64 `json:"max,omitempty"`
	Color2     string  `json:"color2,omitempty"` // track / background
	Color3     string  `json:"color3,omitempty"` // colour above Warn
	Warn       float64 `json:"warn,omitempty"`   // 0 = never
	Thickness  float64 `json:"thickness,omitempty"`
	StartAngle float64 `json:"startAngle,omitempty"` // ring: degrees, 0 = 12 o'clock, clockwise
	Sweep      float64 `json:"sweep,omitempty"`      // ring: arc length in degrees
	Radius     float64 `json:"radius,omitempty"`     // bar corner radius / rect corner radius
	Vertical   bool    `json:"vertical,omitempty"`   // bar fills bottom-up
	History    int     `json:"history,omitempty"`    // graph: seconds shown

	// Image widget
	Media string `json:"media,omitempty"`

	// Effects
	Gradient []string `json:"gradient,omitempty"` // colour stops or a preset name; replaces Color
	Spin     float64  `json:"spin,omitempty"`     // gradient flow / animation speed, cycles per second
	Glow     float64  `json:"glow,omitempty"`     // neon glow radius in px (0 = off)
	Chroma   float64  `json:"chroma,omitempty"`   // text: red/cyan split offset in px (glitch look)
	Segments int      `json:"segments,omitempty"` // ring/bar: draw as N separate blocks
	Gap      float64  `json:"gap,omitempty"`      // gap between segments (degrees for rings, px for bars)
	Count    int      `json:"count,omitempty"`    // grid: line count, sun: band count, warp: star count
	Rotate   float64  `json:"rotate,omitempty"`   // ring: spin the whole ring, degrees per second
	Speed    float64  `json:"speed,omitempty"`    // rain / warp: base speed
}

// Animated reports whether any widget moves on its own and so needs the
// higher refresh rate.
func (t *Theme) Animated() bool {
	for _, w := range t.Widgets {
		if w.Hidden {
			continue
		}
		if w.Spin != 0 || w.Rotate != 0 || w.Kind == "rain" || w.Kind == "warp" || (w.Kind == "clock" && strings.Contains(w.Format, "ss")) {
			return true
		}
	}
	return false
}

// Load reads theme.json from dir.
func Load(dir string) (*Theme, error) {
	p := filepath.Join(dir, "theme.json")
	if st, err := os.Stat(p); err == nil && st.Size() > MaxThemeJSON {
		return nil, fmt.Errorf("%s: theme.json is too large (%d KB)", dir, st.Size()>>10)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	var t Theme
	if err := json.Unmarshal(b, &t); err != nil {
		return nil, fmt.Errorf("%s: %w", dir, err)
	}
	t.Dir = dir
	t.Normalize()
	return &t, nil
}

// Save writes theme.json atomically. Each save gets its own temp file, so
// two overlapping saves can't interleave their bytes.
func (t *Theme) Save() error {
	if t.Dir == "" {
		return fmt.Errorf("theme has no folder")
	}
	if err := os.MkdirAll(t.Dir, 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(t, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(t.Dir, "theme.json.*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	_ = f.Chmod(0o644) // CreateTemp makes it 0600
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, filepath.Join(t.Dir, "theme.json"))
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

// Limits for themes, which can come from anyone (theme zips). They are far
// above anything a real theme uses; they stop a crafted file from making the
// renderer allocate gigabytes or spin on millions of widgets.
const (
	MaxThemeJSON   = 4 << 20
	minThemeSide   = 64 // a 1x1 design would scale every size by the panel width
	maxThemeSide   = 2048
	maxWidgets     = 256
	maxWidgetValue = 4096 // size, glow, thickness, radius, width, height
	maxCount       = 2000 // sun bands, warp stars, graph history
	maxGridLines   = 256  // every grid line is a fill over the whole layer
	maxSegments    = 360
	maxSweep       = 360
	maxAngle       = 1e6  // start angle, gradient direction
	maxRate        = 1000 // spin, rotate, speed
	maxSensorRange = 1e12 // min, max, warn
	maxText        = 512  // runes: text, suffix, clock format
	maxName        = 128  // runes: names, ids, fonts, colours, sensor keys
	maxStops       = 32
)

// The kinds the renderer draws (drawWidget, background). A widget of any
// other kind is dropped; it would draw nothing anyway.
var widgetKinds = map[string]bool{
	"text": true, "sensor": true, "clock": true, "bar": true, "ring": true, "graph": true, "rect": true,
	"image": true, "sun": true, "grid": true, "scanlines": true, "brackets": true, "rain": true, "warp": true, "calendar": true, "weather": true,
}

var backgroundKinds = map[string]bool{"color": true, "gradient": true, "image": true, "gif": true, "video": true, "screen": true}

// clampF also turns NaN and ±Inf into 0.
func clampF(v *float64, lo, hi float64) {
	if math.IsNaN(*v) || math.IsInf(*v, 0) {
		*v = 0
	}
	*v = max(lo, min(hi, *v))
}

func clampI(v *int, lo, hi int) { *v = max(lo, min(hi, *v)) }

// capStr cuts s to at most n runes.
func capStr(s *string, n int) {
	if len(*s) <= n {
		return
	}
	i := 0
	for j := range *s {
		if i == n {
			*s = (*s)[:j]
			return
		}
		i++
	}
}

// Normalize fills defaults so a hand-edited theme still renders, and brings
// every value into a range the renderer can draw.
func (t *Theme) Normalize() {
	if t.Width <= 0 {
		t.Width = 480
	}
	if t.Height <= 0 {
		t.Height = 480
	}
	clampI(&t.Width, minThemeSide, maxThemeSide)
	clampI(&t.Height, minThemeSide, maxThemeSide)
	capStr(&t.Name, maxName)
	keep := t.Widgets[:0]
	for i := range t.Widgets {
		if widgetKinds[t.Widgets[i].Kind] && len(keep) < maxWidgets {
			keep = append(keep, t.Widgets[i])
		}
	}
	clear(t.Widgets[len(keep):]) // dropped widgets may hold megabytes of text
	t.Widgets = keep
	b := &t.Background
	if !backgroundKinds[b.Kind] {
		b.Kind = "color"
	}
	if b.Color == "" {
		b.Color = "#0b0f17"
	}
	if b.Fit == "" {
		b.Fit = "cover"
	}
	for _, s := range []*string{&b.Color, &b.Color2, &b.Media, &b.Fit} {
		capStr(s, maxName)
	}
	clampF(&b.Angle, -maxAngle, maxAngle)
	clampF(&b.Dim, 0, 1)
	clampI(&b.Screen.X, -65536, 65536)
	clampI(&b.Screen.Y, -65536, 65536)
	clampI(&b.Screen.W, 0, maxImageSide)
	clampI(&b.Screen.H, 0, maxImageSide)
	seen := map[string]bool{}
	for i := range t.Widgets {
		w := &t.Widgets[i]
		for _, s := range []*string{&w.Text, &w.Suffix, &w.Format} {
			capStr(s, maxText)
		}
		for _, s := range []*string{&w.ID, &w.Name, &w.Font, &w.Color, &w.Color2, &w.Color3, &w.Align, &w.Sensor, &w.Unit, &w.Media} {
			capStr(s, maxName)
		}
		if len(w.Gradient) > maxStops {
			w.Gradient = w.Gradient[:maxStops]
		}
		for j := range w.Gradient {
			capStr(&w.Gradient[j], maxName)
		}
		// NaN and Inf go first, so the defaults below see plain numbers.
		for _, f := range []*float64{&w.X, &w.Y, &w.W, &w.H, &w.Size, &w.Glow, &w.Thickness, &w.Radius, &w.Chroma, &w.Gap} {
			clampF(f, -maxWidgetValue, maxWidgetValue)
		}
		for _, f := range []*float64{&w.Min, &w.Max, &w.Warn} {
			clampF(f, -maxSensorRange, maxSensorRange)
		}
		for _, f := range []*float64{&w.Spin, &w.Rotate, &w.Speed} {
			clampF(f, -maxRate, maxRate)
		}
		clampF(&w.Opacity, 0, 1)
		clampF(&w.StartAngle, -maxAngle, maxAngle)
		clampF(&w.Sweep, -maxSweep, maxSweep)
		if w.ID == "" || seen[w.ID] {
			w.ID = fmt.Sprintf("w%d", i+1)
			for seen[w.ID] {
				w.ID += "x"
			}
		}
		seen[w.ID] = true
		if w.Size <= 0 {
			w.Size = 28
		}
		if w.Color == "" {
			w.Color = "#ffffff"
		}
		if w.Align == "" {
			w.Align = "center"
		}
		if w.Kind == "ring" && w.Sweep == 0 {
			w.Sweep = 270
			if w.StartAngle == 0 {
				w.StartAngle = -135
			}
		}
		if (w.Kind == "bar" || w.Kind == "ring" || w.Kind == "graph") && w.Max == 0 {
			w.Max = 100
		}
		if w.Thickness == 0 {
			switch w.Kind {
			case "scanlines":
				w.Thickness = 3
			case "brackets", "grid":
				w.Thickness = 2
			default:
				w.Thickness = 14
			}
		}
		if w.Kind == "calendar" && (w.W == 0 || w.H == 0) {
			w.W, w.H = 300, 260
		}
		if w.Kind == "weather" && (w.W == 0 || w.H == 0) {
			w.W, w.H = 300, 120
		}
		if w.Kind == "sun" && w.W == 0 {
			w.W = 220
		}
		if (w.Kind == "rain" || w.Kind == "warp") && (w.W == 0 || w.H == 0) {
			w.X, w.Y, w.W, w.H = 0, 0, float64(t.Width), float64(t.Height)
		}
		if w.Kind == "graph" && w.History == 0 {
			w.History = 60
		}
		for _, f := range []*float64{&w.Size, &w.Glow, &w.Thickness, &w.Radius} {
			clampF(f, 0, maxWidgetValue)
		}
		clampI(&w.Count, 0, maxCount)
		if w.Kind == "grid" {
			clampI(&w.Count, 0, maxGridLines)
		}
		clampI(&w.History, 0, maxCount)
		clampI(&w.Segments, 0, maxSegments)
		clampI(&w.Decimals, 0, 3) // sensorText shows at most 3
	}
}

// Media a theme may name: what the image decoders and ffmpeg are given (the
// same list the upload and import handlers accept).
var mediaExts = map[string]bool{".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true,
	".mp4": true, ".mov": true, ".webm": true, ".mkv": true, ".avi": true}

// SafeMediaPath resolves a media name inside the theme dir. It refuses
// anything that isn't a plain media file name: paths, drive or stream
// colons, names Windows maps to devices (CON, NUL, COM1...) or silently
// rewrites (trailing dots and spaces), and other file types.
func (t *Theme) SafeMediaPath(name string) (string, bool) {
	if t.Dir == "" || !SafeMediaName(name) {
		return "", false
	}
	return filepath.Join(t.Dir, name), true
}

// SafeMediaName reports whether name is a plain media file name that stays
// in its folder and that Windows won't map to a device or rewrite.
func SafeMediaName(name string) bool {
	if name == "" || len(name) > 255 || strings.ContainsAny(name, `/\:*?"<>|`) || strings.Contains(name, "..") ||
		strings.TrimRight(name, ". ") != name || !mediaExts[strings.ToLower(filepath.Ext(name))] {
		return false
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return !DeviceName(name)
}

// DeviceName reports whether Windows maps name to a device (CON, NUL,
// COM1...) instead of a file, in any folder. It does so whatever follows the
// first dot and with spaces before it.
func DeviceName(name string) bool {
	stem, _, _ := strings.Cut(name, ".")
	stem = strings.ToUpper(strings.TrimRight(stem, " "))
	switch stem {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return true
	}
	r := []rune(stem)
	return len(r) == 4 && (stem[:3] == "COM" || stem[:3] == "LPT") && strings.ContainsRune("0123456789¹²³", r[3])
}

// Clone deep-copies a theme.
func (t *Theme) Clone() *Theme {
	c := *t
	c.Widgets = append([]Widget(nil), t.Widgets...)
	return &c
}
