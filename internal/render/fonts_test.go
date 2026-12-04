package render

import (
	"sync"
	"testing"
	"time"
)

// The app runs several renderers (panel, editor preview, gallery thumbnails)
// on different goroutines, all sharing one Fonts, and the editor hit-tests
// the panel renderer with Boxes while it draws. Font faces aren't safe for
// concurrent use, so sharing them crashed the render loop with
// "slice bounds out of range" in vector.fixedLineTo. Run with -race.
func TestConcurrentRenderersShareFonts(t *testing.T) {
	fonts := NewFonts()
	th := &Theme{Name: "race", Width: 320, Height: 240, Widgets: []Widget{
		{ID: "a", Kind: "text", Text: "Phosphor 1234567890", Font: "Orbitron", Size: 40, X: 160, Y: 60, Align: "center", Shadow: true, Chroma: 2},
		{ID: "b", Kind: "text", Text: "glow", Font: "Go Medium", Size: 40, X: 160, Y: 120, Align: "center", Glow: 4},
		{ID: "c", Kind: "clock", Font: "Go Medium", Size: 40, X: 160, Y: 180, Align: "center", Gradient: GradientPresets["Synthwave"]},
	}}
	panel := NewRenderer(fonts)
	renderers := []*Renderer{panel, NewRenderer(fonts), NewRenderer(fonts)}
	iters := 40
	if testing.Short() {
		iters = 10
	}
	var wg sync.WaitGroup
	for _, r := range renderers {
		wg.Add(1)
		go func(r *Renderer) {
			defer wg.Done()
			for i := 0; i < iters; i++ {
				r.Render(th, 320, 240, Context{Now: time.Now(), NoSmooth: true})
			}
		}(r)
	}
	wg.Add(2)
	go func() { // editor hit-testing against the panel renderer
		defer wg.Done()
		for i := 0; i < iters; i++ {
			panel.Boxes(th, Context{Now: time.Now()})
		}
	}()
	go func() { // boot splash on the panel renderer
		defer wg.Done()
		for i := 0; i < iters/4; i++ {
			panel.Splash(320, 240, 0.9, "test")
		}
	}()
	wg.Wait()
}
