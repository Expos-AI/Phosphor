package render

import (
	"fmt"
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Expos-AI/phosphor/internal/sensors"
)

// TestShowreel renders a frame sequence (splash, transitions, animated
// themes) for a preview animation. Set FP_SHOWREEL=dir to run it.
func TestShowreel(t *testing.T) {
	out := os.Getenv("FP_SHOWREEL")
	if out == "" {
		t.Skip("set FP_SHOWREEL")
	}
	byName := map[string]*Theme{}
	for _, th := range Presets() {
		byName[th.Name] = th
	}
	order := []string{"Reactor Core", "Hyperdrive", "Matrix - Digital Rain", "Spectrum - Core", "Cyber Red - Rain", "Vaporwave - Outrun"}
	r := NewRenderer(NewFonts())
	fk := sensors.NewFake()
	start := time.Now()
	now := start
	const fps = 15
	step := time.Second / fps
	frame := 0
	save := func(img *image.RGBA) {
		img2 := image.NewRGBA(img.Rect)
		copy(img2.Pix, img.Pix)
		Vivid(img2, 30)
		f, _ := os.Create(filepath.Join(out, fmt.Sprintf("f%04d.png", frame)))
		png.Encode(f, img2)
		f.Close()
		frame++
	}
	vals := func() func(string) (sensors.Reading, bool) {
		m := map[string]sensors.Reading{}
		for _, rd := range fk.Poll() {
			m[rd.Key] = rd
		}
		// push load up over time so reactive widgets visibly speed up
		el := now.Sub(start).Seconds()
		u := m["gpu.usage"]
		u.Value = 30 + 60*math.Abs(math.Sin(el/4))
		m["gpu.usage"] = u
		return func(k string) (sensors.Reading, bool) { v, ok := m[k]; return v, ok }
	}
	// splash
	for p := 0.0; p < 1; p += float64(step) / float64(SplashDuration) {
		save(r.Splash(480, 480, p, "1.3.1"))
		now = now.Add(step)
	}
	prev := r.Splash(480, 480, 1, "1.3.1")
	for i, name := range order {
		th := byName[name]
		style := []string{"fade", "glitch", "wipe", "slide", "glitch", "glitch"}[i]
		for f := 0; f < fps*3; f++ {
			img := r.Render(th, 480, 480, Context{Now: now, Value: vals()})
			if p := float64(f) / (0.75 * fps); p < 1 {
				img = Transition(style, prev, img, p, int64(i))
			}
			save(img)
			if f == fps*3-1 {
				prev = img
			}
			now = now.Add(step)
		}
	}
}
