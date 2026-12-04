package render

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/Expos-AI/phosphor/internal/sensors"
)

// TestSteadyStateAllocations checks that drawing the same theme frame after
// frame into a reused canvas allocates far less than one canvas per frame:
// glow layers, gradients and scratch images come from the frame arena.
func TestSteadyStateAllocations(t *testing.T) {
	vals := map[string]sensors.Reading{}
	for _, r := range sensors.NewFake().Poll() {
		vals[r.Key] = r
	}
	value := func(k string) (sensors.Reading, bool) { v, ok := vals[k]; return v, ok }
	canvas := image.NewRGBA(image.Rect(0, 0, 480, 480))
	const canvasBytes = 480 * 480 * 4
	for _, th := range Presets() {
		if th.Background.Kind != "color" && th.Background.Kind != "gradient" {
			continue // media backgrounds need files
		}
		r := NewRenderer(NewFonts())
		ctx := Context{Now: time.Unix(1_700_000_000, 0), Value: value}
		for i := 0; i < 5; i++ { // warm up: arena, caches, motion state
			ctx.Now = ctx.Now.Add(40 * time.Millisecond)
			r.RenderTo(canvas, th, ctx)
		}
		var m0, m1 runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&m0)
		const frames = 20
		for i := 0; i < frames; i++ {
			ctx.Now = ctx.Now.Add(40 * time.Millisecond)
			r.RenderTo(canvas, th, ctx)
		}
		runtime.ReadMemStats(&m1)
		per := (m1.TotalAlloc - m0.TotalAlloc) / frames
		t.Logf("%-24s %7d bytes/frame", th.Name, per)
		if per > 128<<10 { // was 0.3-3.4 MB per frame before the arena
			t.Errorf("%s allocates %d bytes per frame (canvas is %d); scratch layers aren't being reused", th.Name, per, canvasBytes)
		}
	}
}

func TestEncodersReuseBuffers(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 320, 240))
	for i := range img.Pix {
		img.Pix[i] = byte(i * 7)
	}
	b1 := EncodeRGB565Into(nil, img, false)
	b2 := EncodeRGB565Into(b1, img, false)
	if &b1[0] != &b2[0] || !bytes.Equal(b2, EncodeRGB565(img, false)) {
		t.Fatal("RGB565 didn't reuse its buffer or changed output")
	}
	q1 := EncodeQ565Into(nil, img)
	q2 := EncodeQ565Into(q1, img)
	if &q1[0] != &q2[0] || !bytes.Equal(q2, EncodeQ565(img)) {
		t.Fatal("Q565 didn't reuse its buffer or changed output")
	}
	r1 := RotateInto(nil, img, 90)
	r2 := RotateInto(r1, img, 90)
	if r1 != r2 || !bytes.Equal(r2.Pix, Rotate(img, 90).Pix) {
		t.Fatal("RotateInto didn't reuse its buffer or changed output")
	}
	if c := RotateInto(nil, img, 0); !bytes.Equal(c.Pix, img.Pix) || c == img {
		t.Fatal("RotateInto at 0 degrees should be a copy")
	}
}

func TestOversizedImageRejected(t *testing.T) {
	dir := t.TempDir()
	// A tiny PNG file that declares 20000x20000 pixels: decoding it would
	// allocate 1.6 GB.
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	b := buf.Bytes()
	// IHDR width/height live at bytes 16..23.
	for i, v := range []byte{0, 0, 0x4E, 0x20, 0, 0, 0x4E, 0x20} {
		b[16+i] = v
	}
	p := filepath.Join(dir, "huge.png")
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	var c imageCache
	if _, err := c.get(p, 480, 480, "cover"); err == nil {
		t.Fatal("a 20000x20000 image was accepted")
	}
}

func TestNormalizeClampsHostileThemes(t *testing.T) {
	th := &Theme{Width: 1 << 30, Height: 1 << 30}
	th.Widgets = make([]Widget, 10000)
	for i := range th.Widgets {
		th.Widgets[i] = Widget{Kind: "text", Size: 1e12, Glow: 1e9, Count: 1 << 30}
	}
	th.Normalize()
	if th.Width > maxThemeSide || th.Height > maxThemeSide || len(th.Widgets) > maxWidgets {
		t.Fatalf("theme not clamped: %dx%d, %d widgets", th.Width, th.Height, len(th.Widgets))
	}
	if w := th.Widgets[0]; w.Size > maxWidgetValue || w.Glow > maxWidgetValue || w.Count > maxCount {
		t.Fatalf("widget not clamped: %+v", w)
	}
}
