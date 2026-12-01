package render

import (
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Expos-AI/phosphor/internal/sensors"
)

// TestShapes renders every preset on each screen shape for a visual check.
// Set FP_SHAPES=dir to run it.
func TestShapes(t *testing.T) {
	out := os.Getenv("FP_SHAPES")
	if out == "" {
		t.Skip("set FP_SHAPES")
	}
	fk := sensors.NewFake()
	m := map[string]sensors.Reading{}
	for _, rd := range fk.Poll() {
		m[rd.Key] = rd
	}
	c := Context{Now: time.Date(2026, 12, 1, 20, 8, 0, 0, time.Local),
		Value: func(k string) (sensors.Reading, bool) { v, ok := m[k]; return v, ok }}
	shapes := []struct {
		name  string
		w, h  int
		round bool
	}{{"round480", 480, 480, true}, {"wide1920", 1920, 462, false}, {"wide1280", 1280, 480, false}, {"r320x240", 320, 240, false}}
	for _, sh := range shapes {
		r := NewRenderer(NewFonts())
		for i, th := range Presets() {
			cc := c
			cc.Round = sh.round
			img := r.Render(th, sh.w, sh.h, cc)
			if sh.round {
				maskRound(img)
			}
			f, _ := os.Create(filepath.Join(out, fmt.Sprintf("%s_%02d.png", sh.name, i)))
			png.Encode(f, img)
			f.Close()
		}
	}
}

func maskRound(img *image.RGBA) {
	b := img.Bounds()
	cx, cy, r := float64(b.Dx())/2, float64(b.Dy())/2, float64(b.Dx())/2
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			dx, dy := float64(x)+0.5-cx, float64(y)+0.5-cy
			if dx*dx+dy*dy > r*r {
				i := y*img.Stride + x*4
				img.Pix[i], img.Pix[i+1], img.Pix[i+2] = 40, 40, 48
			}
		}
	}
}
