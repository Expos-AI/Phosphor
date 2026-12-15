package render

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/Expos-AI/phosphor/internal/sensors"
)

// FuzzThemeRender treats theme.json as what it is, a file from anyone (theme
// zips are shared): whatever it holds, loading and drawing it must not
// panic, and Normalize must leave nothing the renderer can't bound.
func FuzzThemeRender(f *testing.F) {
	for _, t := range Presets() {
		if b, err := json.Marshal(t); err == nil {
			f.Add(b, uint16(240), uint16(240))
		}
	}
	f.Add([]byte(`{"width":1,"height":99999,"widgets":[{"kind":"graph","w":-5,"h":1e308,"history":-1}]}`), uint16(320), uint16(64))
	f.Add([]byte(`{"widgets":[{"kind":"calendar","format":"week","size":0},{"kind":"weather","format":"icon"}]}`), uint16(100), uint16(100))
	fonts := NewFonts()
	vals := map[string]sensors.Reading{"cpu.temp": {Value: 1e300}, "weather.code": {Value: -7}, "weather.temp": {Value: -1e9}}
	f.Fuzz(func(t *testing.T, b []byte, w, h uint16) {
		if len(b) > MaxThemeJSON {
			return
		}
		var th Theme
		if json.Unmarshal(b, &th) != nil {
			return
		}
		th.Dir = t.TempDir()
		th.Normalize()
		cw, ch := int(w%640)+16, int(h%640)+16
		r := NewRenderer(fonts)
		defer r.Close()
		img := r.Render(&th, cw, ch, Context{Now: time.Date(2026, 2, 28, 23, 59, 59, 0, time.UTC),
			Value: func(k string) (sensors.Reading, bool) { v, ok := vals[k]; return v, ok }})
		if img == nil || img.Rect.Dx() != cw || img.Rect.Dy() != ch {
			t.Fatalf("rendered %v, want %dx%d", img.Rect, cw, ch)
		}
		_ = r.Boxes(&th, Context{})
	})
}
