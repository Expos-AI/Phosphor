package render

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	xdraw "golang.org/x/image/draw"

	"github.com/Expos-AI/phosphor/internal/sensors"
)

// Context is what a frame depends on besides the theme.
type Context struct {
	Now        time.Time
	Value      func(key string) (sensors.Reading, bool)
	Fahrenheit bool
	VideoFPS   int
	FFmpeg     string
	// Round tells the layout the screen is a circle (NZXT, Corsair), so
	// widgets near the corners are pulled inside it.
	Round bool
	// Raw skips the shape adaptation (the editor works in design space).
	Raw bool
	// Clock is "24h" (default), "12h" or "12h-ampm"; it overrides the hour
	// format of every clock widget.
	Clock string
	// NoSmooth shows new sensor values straight away instead of gliding to
	// them. Gliding keeps the frame rate up for about a second after every
	// change; without it a sensor theme is redrawn about once a second.
	NoSmooth bool
}

// Renderer draws themes. It caches decoded media between frames.
type Renderer struct {
	Fonts *Fonts

	mu       sync.Mutex
	faces    faceCache // this renderer's own font faces (see Fonts)
	images   imageCache
	gifKey   string
	gif      *gifAnim
	gifErr   string // why gifKey's file could not be loaded
	gifStart time.Time
	video    *videoStream
	videoKey string
	hist     map[string]*history
	lastErr  string

	anim map[string]*animState // per theme+widget motion state
	busy bool                  // last frame had motion still settling

	ar               arena // per-frame scratch layers
	arenaTheme       string
	arenaW, arenaH   int
	usedHist         map[string]bool
	videoBuf, scrBuf *image.RGBA // reused video / screen-capture frames
}

func NewRenderer(f *Fonts) *Renderer {
	return &Renderer{Fonts: f, faces: faceCache{fonts: f}, hist: map[string]*history{}, gifStart: time.Now(), anim: map[string]*animState{}}
}

// Busy reports whether the last frame had values still easing or alerts
// pulsing, so the caller should keep the frame rate up.
func (r *Renderer) Busy() bool { r.mu.Lock(); defer r.mu.Unlock(); return r.busy }

// MediaError reports the last media problem (missing file, ffmpeg absent...).
func (r *Renderer) MediaError() string { r.mu.Lock(); defer r.mu.Unlock(); return r.lastErr }

func (r *Renderer) setErr(s string) { r.lastErr = s }

// Close stops background decoders.
func (r *Renderer) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.video != nil {
		r.video.stop()
		r.video, r.videoKey, r.videoBuf = nil, "", nil
	}
	r.scrBuf = nil
}

type geom struct{ x, y, w, h, s float64 }

func (r *Renderer) background(dst *image.RGBA, t *Theme, c Context) {
	b := t.Background
	w, h := dst.Bounds().Dx(), dst.Bounds().Dy()
	base := ParseColor(b.Color, color.NRGBA{11, 15, 23, 255})
	fillSolid(dst, base)
	var img *image.RGBA
	switch b.Kind {
	case "gradient":
		fillGradient(dst, base, ParseColor(b.Color2, color.NRGBA{0, 0, 0, 255}), b.Angle)
		return
	case "image":
		path, ok := t.SafeMediaPath(b.Media)
		if !ok {
			r.setErr("background image not set")
			return
		}
		var err error
		if img, err = r.images.get(path, w, h, b.Fit); err != nil {
			r.setErr("background image: " + err.Error())
			img = nil
		}
	case "gif":
		path, ok := t.SafeMediaPath(b.Media)
		if !ok {
			r.setErr("background GIF not set")
			return
		}
		st, err := os.Stat(path)
		if err != nil {
			r.setErr("background GIF: " + err.Error())
			return
		}
		key := fmt.Sprintf("%s|%d|%d|%d|%s", path, st.ModTime().UnixNano(), w, h, b.Fit)
		if key != r.gifKey {
			// The key is kept on failure too: a file that can't be loaded
			// is not read and decoded again for every frame.
			a, err := loadGIF(path, w, h, b.Fit)
			r.gif, r.gifKey, r.gifStart, r.gifErr = a, key, time.Now(), ""
			if err != nil {
				r.gif, r.gifErr = nil, err.Error()
			}
		}
		if r.gif == nil {
			r.setErr("background GIF: " + r.gifErr)
			return
		}
		img = r.gif.at(c.Now.Sub(r.gifStart))
	case "video":
		path, ok := t.SafeMediaPath(b.Media)
		if !ok {
			r.setErr("background video not set")
			return
		}
		if c.FFmpeg == "" {
			r.setErr("videos need ffmpeg.exe, set its location in Settings (TRCC's copy works)")
			img = placeholder(w, h)
			break
		}
		fps := c.VideoFPS
		if fps <= 0 {
			fps = 24
		}
		key := fmt.Sprintf("%s|%d|%d|%s|%d|%s", path, w, h, b.Fit, fps, c.FFmpeg)
		if key != r.videoKey {
			if r.video != nil {
				r.video.stop()
			}
			r.video, r.videoKey = startVideo(c.FFmpeg, path, w, h, b.Fit, fps), key
		}
		var err error
		img, err = r.video.latestInto(r.videoBuf)
		if img != nil {
			r.videoBuf = img
		}
		if err != nil {
			r.setErr(err.Error())
		}
	case "screen":
		if ScreenCapture == nil {
			r.setErr("screen mirroring is only available on Windows")
			return
		}
		src, err := ScreenCapture(b.Screen, r.scrBuf)
		if err != nil {
			r.setErr("screen capture: " + err.Error())
			return
		}
		r.scrBuf = src
		img = r.ar.rgba(image.Rect(0, 0, w, h))
		fitOnto(img, src, b.Fit, xdraw.ApproxBiLinear) // cheap enough to run on a 4K desktop every frame
	}
	if b.Kind != "video" && r.video != nil {
		r.video.stop()
		r.video, r.videoKey, r.videoBuf = nil, "", nil
	}
	if b.Kind != "screen" {
		r.scrBuf = nil
	}
	if img == nil {
		return
	}
	draw.Draw(dst, dst.Bounds(), img, image.Point{}, draw.Over)
	darken(dst, b.Dim)
}

// sensorText formats a sensor widget's string.
func (r *Renderer) sensorText(wd *Widget, c Context) string {
	val := "--"
	unit := wd.Unit
	if rd, ok := lookup(c, wd.Sensor); ok {
		v := rd.Value
		u := rd.Unit
		if u == "°C" && c.Fahrenheit {
			v, u = v*9/5+32, "°F"
		}
		if unit == "" {
			unit = u
		}
		val = strconv.FormatFloat(v, 'f', max(0, min(wd.Decimals, 3)), 64)
	}
	out := wd.Text + val
	if wd.ShowUnit && unit != "" {
		if unit == "°C" || unit == "°F" || unit == "%" {
			out += unit
		} else {
			out += " " + unit
		}
	}
	return out + wd.Suffix
}

func lookup(c Context, key string) (sensors.Reading, bool) {
	if c.Value == nil || key == "" {
		return sensors.Reading{}, false
	}
	return c.Value(key)
}

// FormatClock renders a .NET-style pattern: HH H hh h mm ss tt dddd ddd dd d
// MMMM MMM MM M yyyy yy. Text in 'single quotes' is literal.
func FormatClock(pattern string, t time.Time) string {
	var b strings.Builder
	tokens := []string{"dddd", "ddd", "dd", "d", "MMMM", "MMM", "MM", "M", "yyyy", "yy", "HH", "H", "hh", "h", "mm", "ss", "tt"}
	for i := 0; i < len(pattern); {
		if pattern[i] == '\'' {
			j := strings.IndexByte(pattern[i+1:], '\'')
			if j < 0 {
				b.WriteString(pattern[i+1:])
				break
			}
			b.WriteString(pattern[i+1 : i+1+j])
			i += j + 2
			continue
		}
		matched := false
		for _, tk := range tokens {
			if strings.HasPrefix(pattern[i:], tk) {
				b.WriteString(clockToken(tk, t))
				i += len(tk)
				matched = true
				break
			}
		}
		if !matched {
			b.WriteByte(pattern[i])
			i++
		}
	}
	return b.String()
}

// ClockPattern rewrites a pattern's hours for the chosen clock style.
func ClockPattern(pattern, style string) string {
	if style != "12h" && style != "12h-ampm" {
		return pattern
	}
	var b strings.Builder
	hasHour, hasTT := false, strings.Contains(pattern, "tt")
	for i := 0; i < len(pattern); {
		if pattern[i] == '\'' { // keep 'literal' text as is
			j := strings.IndexByte(pattern[i+1:], '\'')
			if j < 0 {
				b.WriteString(pattern[i:])
				break
			}
			b.WriteString(pattern[i : i+j+2])
			i += j + 2
			continue
		}
		switch {
		case strings.HasPrefix(pattern[i:], "HH"), strings.HasPrefix(pattern[i:], "hh"):
			b.WriteString("h")
			hasHour = true
			i += 2
		case pattern[i] == 'H' || pattern[i] == 'h':
			b.WriteString("h")
			hasHour = true
			i++
		default:
			b.WriteByte(pattern[i])
			i++
		}
	}
	out := b.String()
	if style == "12h-ampm" && hasHour && !hasTT {
		out += " tt"
	}
	return out
}

func clockToken(tk string, t time.Time) string {
	h12 := t.Hour() % 12
	if h12 == 0 {
		h12 = 12
	}
	switch tk {
	case "dddd":
		return t.Weekday().String()
	case "ddd":
		return t.Weekday().String()[:3]
	case "dd":
		return fmt.Sprintf("%02d", t.Day())
	case "d":
		return strconv.Itoa(t.Day())
	case "MMMM":
		return t.Month().String()
	case "MMM":
		return t.Month().String()[:3]
	case "MM":
		return fmt.Sprintf("%02d", int(t.Month()))
	case "M":
		return strconv.Itoa(int(t.Month()))
	case "yyyy":
		return strconv.Itoa(t.Year())
	case "yy":
		return fmt.Sprintf("%02d", t.Year()%100)
	case "HH":
		return fmt.Sprintf("%02d", t.Hour())
	case "H":
		return strconv.Itoa(t.Hour())
	case "hh":
		return fmt.Sprintf("%02d", h12)
	case "h":
		return strconv.Itoa(h12)
	case "mm":
		return fmt.Sprintf("%02d", t.Minute())
	case "ss":
		return fmt.Sprintf("%02d", t.Second())
	case "tt":
		if t.Hour() < 12 {
			return "AM"
		}
		return "PM"
	}
	return tk
}
