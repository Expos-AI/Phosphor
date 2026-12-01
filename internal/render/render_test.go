package render

import (
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Expos-AI/phosphor/internal/sensors"
)

func TestRenderPresets(t *testing.T) {
	fk := sensors.NewFake()
	vals := map[string]sensors.Reading{}
	baseVals := map[string]float64{}
	for _, r := range fk.Poll() {
		vals[r.Key] = r
		baseVals[r.Key] = r.Value
	}
	r := NewRenderer(NewFonts())
	out := os.Getenv("FP_RENDER_OUT")
	base := time.Date(2026, 11, 27, 21, 42, 7, 0, time.Local)
	for _, th := range Presets() {
		ctx := Context{Value: func(k string) (sensors.Reading, bool) {
			v, ok := vals[k]
			return v, ok
		}}
		// Feed graphs some history with a wobbling value.
		for i := 0; i < 60; i++ {
			for k, v := range vals {
				if k == "cpu.temp" || k == "gpu.temp" {
					v.Value = baseVals[k] + 6*math.Sin(float64(i)/5+float64(len(k)))
					vals[k] = v
				}
			}
			ctx.Now = base.Add(time.Duration(i) * time.Second)
			r.Render(th, 480, 480, ctx)
		}
		start := time.Now()
		const n = 10
		var img = r.Render(th, 480, 480, ctx)
		for i := 1; i < n; i++ {
			ctx.Now = ctx.Now.Add(40 * time.Millisecond)
			img = r.Render(th, 480, 480, ctx)
		}
		per := time.Since(start) / n
		t.Logf("%-26s %6.1f ms/frame", th.Name, float64(per.Microseconds())/1000)
		if b, err := EncodeJPEG(Rotate(img, 180), 90, 450000); err != nil || len(b) < 1000 {
			t.Fatalf("encode: %v", err)
		}
		if out != "" {
			f, _ := os.Create(filepath.Join(out, th.Name+".png"))
			png.Encode(f, img)
			f.Close()
		}
	}
}

func TestClock(t *testing.T) {
	tm := time.Date(2026, 1, 5, 9, 7, 3, 0, time.UTC)
	if got := FormatClock("dddd d MMM yyyy 'at' hh:mm:ss tt", tm); got != "Monday 5 Jan 2026 at 09:07:03 AM" {
		t.Fatal(got)
	}
}
