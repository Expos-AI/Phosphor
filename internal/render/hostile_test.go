package render

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Expos-AI/phosphor/internal/sensors"
)

// The test binary doubles as ffmpeg for the video tests. The mode is the
// input file's name: a child started with a user token (lowpriv, when the
// tests run elevated) gets that user's environment, not ours.
func TestMain(m *testing.M) {
	mode := ""
	for i, a := range os.Args {
		if a == "-i" && i+1 < len(os.Args) {
			mode = os.Args[i+1]
		}
	}
	switch mode {
	case "frames":
		buf := make([]byte, 8*8*4)
		for {
			if _, err := os.Stdout.Write(buf); err != nil {
				os.Exit(0)
			}
			time.Sleep(5 * time.Millisecond)
		}
	case "fail":
		fmt.Fprintln(os.Stderr, "[mov,mp4 @ 000001d2c3b4a5f6] moov atom not found")
		os.Exit(1)
	case "hang":
		time.Sleep(time.Hour)
	case "clipempty": // MakeClip: ffmpeg's warning when -ss is past the end
		fmt.Fprintln(os.Stderr, "Output file is empty, nothing was encoded")
		os.Exit(0)
	case "clipok", "clipnox264": // MakeClip: the output file gets the arguments
		args := os.Args[1:]
		if mode == "clipnox264" {
			for _, a := range args {
				if a == "libx264" {
					fmt.Fprintln(os.Stderr, "[vost#0:0 @ 000001d2c3b4a5f6] Unknown encoder 'libx264'")
					os.Exit(1)
				}
			}
		}
		if err := os.WriteFile(args[len(args)-1], []byte(strings.Join(args, "\n")), 0o644); err != nil {
			os.Exit(2)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func allocated(fn func()) uint64 {
	var m0, m1 runtime.MemStats
	runtime.ReadMemStats(&m0)
	fn()
	runtime.ReadMemStats(&m1)
	return m1.TotalAlloc - m0.TotalAlloc
}

// hostileTheme has one widget of every kind (and one of no kind), each with
// every field far out of range.
func hostileTheme() *Theme {
	huge := strings.Repeat("W", 100_000)
	th := &Theme{Name: huge, Width: 1, Height: 1,
		Background: Background{Kind: "nope", Color: huge, Media: huge, Angle: math.Inf(1), Dim: math.NaN(), Screen: Rect{W: 1 << 40, H: 1 << 40}}}
	kinds := []string{"bogus", ""}
	for k := range widgetKinds {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	for i, k := range kinds {
		sign := float64(1 - 2*(i%2))
		th.Widgets = append(th.Widgets, Widget{Kind: k, ID: huge, Name: huge, Text: huge, Suffix: huge, Format: huge, Font: huge,
			Color: huge, Sensor: "cpu", Media: huge, X: sign * 1e300, Y: math.Inf(-1), W: 1e300, H: 1e300, Opacity: math.NaN(),
			Size: 1e300, Min: -1e308, Max: 1e308, Warn: math.NaN(), Thickness: 1e300, StartAngle: 1e300, Sweep: sign * 1e300,
			Radius: 1e300, History: math.MaxInt, Gradient: append(make([]string, 500), "#ff0000", huge),
			Spin: 1e300, Glow: 1e300, Chroma: math.Inf(1), Segments: math.MaxInt, Gap: math.NaN(), Count: math.MaxInt,
			Rotate: -1e300, Speed: math.Inf(1), Decimals: math.MaxInt})
	}
	return th
}

func TestNormalizeBoundsEveryField(t *testing.T) {
	th := hostileTheme()
	th.Normalize()
	if th.Width != minThemeSide || th.Height != minThemeSide {
		t.Errorf("design size %dx%d", th.Width, th.Height)
	}
	if th.Background.Kind != "color" || th.Background.Angle != 0 || th.Background.Dim != 0 || th.Background.Screen.W > maxImageSide {
		t.Errorf("background not bounded: kind %q angle %v dim %v screen %+v", th.Background.Kind, th.Background.Angle, th.Background.Dim, th.Background.Screen)
	}
	if len(th.Widgets) != len(widgetKinds) {
		t.Fatalf("%d widgets left, want the %d known kinds", len(th.Widgets), len(widgetKinds))
	}
	// Every string and number, whatever fields are added later.
	var walk func(path string, v any)
	walk = func(path string, v any) {
		switch v := v.(type) {
		case string:
			if n := utf8.RuneCountInString(v); n > maxText {
				t.Errorf("%s is %d runes long", path, n)
			}
		case float64:
			if math.Abs(v) > maxSensorRange {
				t.Errorf("%s = %v", path, v)
			}
		case []any:
			if len(v) > maxWidgets {
				t.Errorf("%s has %d entries", path, len(v))
			}
			for i, e := range v {
				walk(fmt.Sprintf("%s[%d]", path, i), e)
			}
		case map[string]any:
			for k, e := range v {
				walk(path+"."+k, e)
			}
		}
	}
	b, err := json.Marshal(th) // fails on a NaN or Inf left anywhere
	if err != nil {
		t.Fatal(err)
	}
	var tree any
	json.Unmarshal(b, &tree)
	walk("theme", tree)
	for _, w := range th.Widgets {
		if math.Abs(w.Sweep) > maxSweep || w.Segments > maxSegments || w.Count > maxCount || w.History > maxCount ||
			math.Abs(w.W) > maxWidgetValue || w.Size > maxWidgetValue || len(w.Gradient) > maxStops || len(w.Name) > maxName ||
			(w.Kind == "grid" && w.Count > maxGridLines) {
			t.Errorf("%s not bounded: sweep %v segments %d count %d history %d w %v size %v stops %d",
				w.Kind, w.Sweep, w.Segments, w.Count, w.History, w.W, w.Size, len(w.Gradient))
		}
	}
	if w := (&Theme{Widgets: []Widget{{Kind: "ring"}}}); true {
		w.Normalize()
		if w.Widgets[0].Sweep != 270 || w.Widgets[0].StartAngle != -135 {
			t.Errorf("ring defaults changed: %+v", w.Widgets[0])
		}
	}
}

// The limits must be invisible to real themes.
func TestNormalizeLeavesPresetsAlone(t *testing.T) {
	for _, th := range Presets() {
		before, _ := json.Marshal(th)
		c := th.Clone()
		c.Normalize()
		after, _ := json.Marshal(c)
		if !bytes.Equal(before, after) {
			t.Errorf("%s is changed by Normalize", th.Name)
		}
	}
}

// TestHostileThemeRenders draws the worst a theme can still ask for after
// Normalize, on screen rather than far off it, and checks the frame neither
// takes gigabytes nor minutes.
func TestHostileThemeRenders(t *testing.T) {
	th := hostileTheme()
	th.Normalize()
	for i := range th.Widgets {
		th.Widgets[i].X, th.Widgets[i].Y = 32, 32
	}
	vals := []float64{math.NaN(), math.Inf(1), 50}
	r := NewRenderer(NewFonts())
	canvas := image.NewRGBA(image.Rect(0, 0, 480, 480))
	start := time.Now()
	got := allocated(func() {
		for i, v := range vals {
			ctx := Context{Now: time.Unix(1_700_000_000+int64(i), 0), Round: i == 1,
				Value: func(string) (sensors.Reading, bool) { return sensors.Reading{Value: v}, true }}
			r.RenderTo(canvas, th, ctx)
			r.Boxes(th, ctx)
		}
	})
	t.Logf("%d frames: %d MB allocated, %v, last error %q", len(vals), got>>20, time.Since(start).Round(time.Millisecond), r.MediaError())
	if got > 1<<30 {
		t.Errorf("hostile theme allocated %d MB", got>>20)
	}
	if d := time.Since(start); d > time.Duration(len(vals))*(frameTimeBudget+10*time.Second) {
		t.Errorf("hostile theme took %v", d)
	}
}

// Sizes are multiplied by the screen/design ratio after Normalize; nothing
// allocated per widget may follow that product past the canvas.
func TestScaledSizesStayNearCanvas(t *testing.T) {
	th := &Theme{Width: 1, Height: 1, Widgets: []Widget{
		{Kind: "rect", W: 4096, H: 4096, Gradient: []string{"Spectrum"}},
		{Kind: "text", Text: strings.Repeat("W", 512), Size: 4096, Gradient: []string{"Spectrum"}, Glow: 4096},
		{Kind: "rain", Size: 4096},
		{Kind: "ring", W: 4096, Thickness: 4096, Gradient: []string{"Spectrum"}, Segments: 360},
	}}
	th.Normalize()
	r := NewRenderer(NewFonts())
	canvas := image.NewRGBA(image.Rect(0, 0, 1920, 480))
	got := allocated(func() { r.RenderTo(canvas, th, Context{Now: time.Unix(1_700_000_000, 0)}) })
	t.Logf("%d MB allocated, arena %d MB", got>>20, r.ar.used>>20)
	if got > 400<<20 {
		t.Errorf("allocated %d MB for a %d MB canvas", got>>20, len(canvas.Pix)>>20)
	}
}

func TestFrameBudgetSkipsWidgets(t *testing.T) {
	th := &Theme{Width: 480, Height: 480}
	for i := 0; i < maxWidgets; i++ {
		th.Widgets = append(th.Widgets, Widget{Kind: "rect", W: 480, H: 480, Glow: 40, Gradient: []string{"Spectrum"}})
	}
	th.Normalize()
	r := NewRenderer(NewFonts())
	canvas := image.NewRGBA(image.Rect(0, 0, 480, 480))
	got := allocated(func() { r.RenderTo(canvas, th, Context{Now: time.Unix(1_700_000_000, 0)}) })
	if got > 2*frameBudgetMin || !strings.Contains(r.MediaError(), "too heavy") {
		t.Errorf("allocated %d MB, error %q", got>>20, r.MediaError())
	}
}

func TestArcPointsAreCapped(t *testing.T) {
	for _, a := range [][2]float64{{0, 1e300}, {-1e308, 1e308}, {0, math.NaN()}, {math.Inf(-1), 0}, {0, 1e9}} {
		if n := len(arcPoints(0, 0, 10, a[0], a[1])); n > maxArcPoints+1 {
			t.Errorf("arc %v..%v made %d points", a[0], a[1], n)
		}
	}
	if n := len(arcPoints(0, 0, 10, 0, 360)); n != 121 {
		t.Errorf("a full circle has %d points, want 121", n)
	}
	if f := fraction(&Widget{Max: 100}, math.NaN()); f != 0 {
		t.Errorf("fraction(NaN) = %v", f)
	}
}

func TestSafeMediaPath(t *testing.T) {
	th := &Theme{Dir: t.TempDir()}
	for _, name := range []string{"bg.png", "My Clip (1).MP4", "a.b.webm", "console.jpg", "com10.gif", "nul_.png", "λ.jpeg"} {
		if _, ok := th.SafeMediaPath(name); !ok {
			t.Errorf("%q refused", name)
		}
	}
	for _, name := range []string{"", "..", "../a.png", `..\a.png`, "a/b.png", `C:\a.png`, "C:a.png", "a.png:stream", "a.png::$DATA",
		"CON", "con.png", "NUL.png", "nul.tar.png", "PRN.jpg", "AUX.gif", "COM1.png", "com0.png", "LPT9.webp", "COM¹.png", "CONIN$.png",
		"con .png", "a.png.", "a.png ", "a.png. .", "a.exe", "a.dll", "a.m3u8", "a.txt", "a.bmp", "a", "png", ".png..", "a\x00.png", "a\n.png",
		"a*.png", "a?.png", strings.Repeat("a", 300) + ".png"} {
		if p, ok := th.SafeMediaPath(name); ok {
			t.Errorf("%q accepted as %s", name, p)
		}
	}
	if _, ok := (&Theme{}).SafeMediaPath("bg.png"); ok {
		t.Error("accepted without a theme folder")
	}
}

// Overlapping saves must each write a whole file and leave no temp files.
func TestSaveConcurrent(t *testing.T) {
	dir := t.TempDir()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		th := &Theme{Dir: dir, Name: strings.Repeat(string(rune('a'+i)), 20000)}
		th.Normalize()
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_ = th.Save() // a rename can lose to another on Windows; the file must still be whole
			}
		}()
	}
	wg.Wait()
	if _, err := Load(dir); err != nil {
		t.Fatalf("theme.json is not whole: %v", err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("%d files left in the theme folder, want only theme.json", len(entries))
	}
}

// gifFile builds a GIF by hand: a logical screen and n image descriptors of
// fw x fh with a token byte of data each. Nothing here could be decoded;
// the point is that it is refused before anyone tries.
func gifFile(t *testing.T, sw, sh, fw, fh, n int) string {
	le := func(v int) []byte { return []byte{byte(v), byte(v >> 8)} }
	var b bytes.Buffer
	b.WriteString("GIF89a")
	b.Write(le(sw))
	b.Write(le(sh))
	b.Write([]byte{0x80, 0, 0, 0, 0, 0, 255, 255, 255}) // 2-colour global table
	for i := 0; i < n; i++ {
		b.Write([]byte{0x21, 0xF9, 4, 0, 2, 0, 0, 0}) // graphic control
		b.Write([]byte{0x2C, 0, 0, 0, 0})
		b.Write(le(fw))
		b.Write(le(fh))
		b.Write([]byte{0, 2, 1, 0, 0}) // no local table, code size 2, one data byte, terminator
	}
	b.WriteByte(0x3B)
	p := filepath.Join(t.TempDir(), "bomb.gif")
	if err := os.WriteFile(p, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// An empty block right after "NETSCAPE2.0" ends that extension for the
// decoder. The scan must agree, or the comment after it can be shaped to
// swallow the trailer and hide every frame that follows.
func TestGIFScanEmptyLoopBlock(t *testing.T) {
	var b bytes.Buffer
	b.WriteString("GIF89a")
	b.Write([]byte{16, 0, 16, 0, 0x80, 0, 0, 0, 0, 0, 255, 255, 255})
	b.Write([]byte{0x21, 0xFF, 11})
	b.WriteString("NETSCAPE2.0")
	b.WriteByte(0)
	comment := bytes.Repeat([]byte{'x'}, 40)
	comment[31], comment[32] = 0, 0x3B
	b.Write([]byte{0x21, 0xFE, 40})
	b.Write(comment)
	b.WriteByte(0)
	for i := 0; i < 5; i++ {
		b.Write([]byte{0x2C, 0, 0, 0, 0, 16, 0, 16, 0, 0, 2, 1, 0, 0})
	}
	b.WriteByte(0x3B)
	if _, _, frames, _ := scanGIF(bytes.NewReader(b.Bytes())); frames != 5 {
		t.Errorf("the scan saw %d frames, want 5", frames)
	}
}

func TestGIFBombRejected(t *testing.T) {
	for _, c := range []struct {
		sw, sh, fw, fh, n int
		want              string
	}{
		{8192, 4096, 8192, 4096, 3000, "3000 frames at 8192x4096"}, // 100 GB decoded, 60 KB on disk
		{8192, 4096, 8192, 4096, 40, "40 frames at 8192x4096"},     // over the byte budget alone
		{16, 16, 1, 1, maxGIFFrames + 1, "4001 frames at 16x16"},   // over the frame count alone
	} {
		p := gifFile(t, c.sw, c.sh, c.fw, c.fh, c.n)
		var err error
		got := allocated(func() { _, err = loadGIF(p, 480, 480, "cover") })
		if err == nil || !strings.Contains(err.Error(), "GIF is too large to animate: "+c.want) {
			t.Errorf("%dx%d x%d: error %v", c.fw, c.fh, c.n, err)
		}
		if got > 4<<20 {
			t.Errorf("%dx%d x%d: allocated %d MB before refusing", c.fw, c.fh, c.n, got>>20)
		}
	}
}

// The scan must count what the decoder decodes, on a file with every kind
// of block the encoder writes (loop extension, graphic controls, local
// colour tables), and such a file must still load.
func TestGIFScanMatchesDecoder(t *testing.T) {
	g := &gif.GIF{LoopCount: 0}
	for i := 0; i < 12; i++ {
		pal := color.Palette{color.Black, color.RGBA{uint8(i * 20), 0, 0, 255}, color.White}
		fr := image.NewPaletted(image.Rect(i, i, 40+i, 30), pal)
		for j := range fr.Pix {
			fr.Pix[j] = uint8((j + i) % 3)
		}
		g.Image = append(g.Image, fr)
		g.Delay = append(g.Delay, 5)
		g.Disposal = append(g.Disposal, gif.DisposalNone)
	}
	g.Config = image.Config{Width: 64, Height: 32}
	var b bytes.Buffer
	if err := gif.EncodeAll(&b, g); err != nil {
		t.Fatal(err)
	}
	w, h, frames, total := scanGIF(bytes.NewReader(b.Bytes()))
	if w != 64 || h != 32 || frames != 12 || total < 12*40*18 {
		t.Errorf("scan saw %dx%d, %d frames, %d bytes", w, h, frames, total)
	}
	// A plain-text extension whose size byte lies: the decoder reads 13
	// bytes regardless, and so must the scan, or frames could hide in it.
	head := 13
	if f := b.Bytes()[10]; f&0x80 != 0 {
		head += 3 << (f&7 + 1) // global colour table
	}
	lie := append([]byte{}, b.Bytes()[:head]...)
	lie = append(lie, 0x21, 0x01, 200)
	lie = append(lie, make([]byte, 12)...)
	lie = append(lie, 0)
	lie = append(lie, b.Bytes()[head:]...)
	dec, err := gif.DecodeAll(bytes.NewReader(lie))
	if _, _, frames, _ := scanGIF(bytes.NewReader(lie)); err != nil || frames != len(dec.Image) {
		t.Errorf("scan saw %d frames, decoder: %v", frames, err)
	}
	p := filepath.Join(t.TempDir(), "ok.gif")
	os.WriteFile(p, b.Bytes(), 0o644)
	a, err := loadGIF(p, 48, 48, "cover")
	if err != nil || len(a.frames) != 12 {
		t.Fatalf("real GIF: %v", err)
	}
}

func fakeVideo(t *testing.T, mode string) *videoStream {
	exe, err := os.Executable()
	if err != nil {
		t.Skip(err)
	}
	return startVideo(exe, mode, 8, 8, "cover", 24)
}

func waitDone(t *testing.T, v *videoStream, within time.Duration, what string) {
	t.Helper()
	select {
	case <-v.done:
	case <-time.After(within):
		t.Fatalf("decoder still running %v after stop (%s)", within, what)
	}
}

func TestVideoFramesAndStop(t *testing.T) {
	v := fakeVideo(t, "frames")
	deadline := time.Now().Add(20 * time.Second)
	for {
		if img, _ := v.latestInto(nil); img != nil {
			break
		}
		if time.Now().After(deadline) {
			_, err := v.latestInto(nil)
			t.Fatalf("no frame arrived: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	v.stop()
	waitDone(t, v, 5*time.Second, "while decoding")
}

func TestVideoStopsWhileFFmpegHangs(t *testing.T) {
	v := fakeVideo(t, "hang")
	time.Sleep(300 * time.Millisecond)
	v.stop()
	waitDone(t, v, 5*time.Second, "ffmpeg silent")
}

func TestVideoBacksOffAndStopsPromptly(t *testing.T) {
	old := videoRetryMin
	videoRetryMin = time.Hour // the first retry would never come
	t.Cleanup(func() { videoRetryMin = old })
	v := fakeVideo(t, "fail")
	deadline := time.Now().Add(20 * time.Second)
	for {
		_, err := v.latestInto(nil)
		if err != nil {
			if err.Error() != "ffmpeg: [mov,mp4] moov atom not found" {
				t.Errorf("error %q", err)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("ffmpeg's failure was never reported")
		}
		time.Sleep(20 * time.Millisecond)
	}
	v.stop()
	waitDone(t, v, 2*time.Second, "during the retry wait")

	r := NewRenderer(NewFonts())
	r.video = startVideo(filepath.Join(t.TempDir(), "missing.exe"), "clip.mp4", 8, 8, "cover", 24)
	v = r.video
	time.Sleep(100 * time.Millisecond)
	start := time.Now()
	r.Close()
	waitDone(t, v, 2*time.Second, "ffmpeg missing")
	if d := time.Since(start); d > time.Second {
		t.Errorf("Close took %v", d)
	}
}

// The render-time limits must be out of reach of real themes too: on every
// screen shape no preset widget is moved, resized or given a smaller font,
// and none is skipped.
func TestRenderLimitsLeavePresetsAlone(t *testing.T) {
	for _, sz := range [][3]int{{480, 480, 0}, {1920, 480, 0}, {320, 320, 1}, {160, 160, 0}, {3840, 2160, 0}} {
		for _, th := range Presets() {
			if th.Background.Kind != "color" && th.Background.Kind != "gradient" {
				continue
			}
			r := NewRenderer(NewFonts())
			c := Context{Now: time.Unix(1_700_000_000, 0), Round: sz[2] == 1}
			lay := newLayout(th, sz[0], sz[1], c)
			if lay.round {
				lay.k = lay.circleScale(r, th, c)
			}
			for i := range th.Widgets {
				wd := &th.Widgets[i]
				g := lay.place(r, wd, c)
				free := lay.base(wd)
				if lay.fullLayer(wd) {
					free = geom{x: wd.X * lay.sx, y: wd.Y * lay.sy, w: wd.W * lay.sx, h: wd.H * lay.sy, s: lay.s}
				} else if lay.k > 0 && lay.k < 1 {
					free.w, free.h = free.w*lay.k, free.h*lay.k
				}
				if g.w != free.w || g.h != free.h || math.Abs(g.x) > 2*float64(sz[0]) || math.Abs(g.y) > 2*float64(sz[1]) {
					t.Errorf("%v %s/%s: geometry limited: %+v", sz, th.Name, wd.ID, g)
				}
				if px := wd.Size * g.s; px > float64(2*max(sz[0], sz[1])) || px > maxFacePx || wd.Glow*lay.s > maxGlowRadius ||
					(wd.Kind == "rain" && px > maxRainCell) {
					t.Errorf("%v %s/%s: size %v or glow %v limited", sz, th.Name, wd.ID, px, wd.Glow*lay.s)
				}
			}
			if sz[0] > 2000 {
				continue // checked above; drawing 4K frames is slow
			}
			r.RenderTo(image.NewRGBA(image.Rect(0, 0, sz[0], sz[1])), th, c)
			if e := r.MediaError(); e != "" {
				t.Errorf("%v %s: %s", sz, th.Name, e)
			}
		}
	}
}
