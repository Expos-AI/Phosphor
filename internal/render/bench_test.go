package render

import (
	"os"
	"testing"
	"time"

	"github.com/Expos-AI/phosphor/internal/sensors"
)

func BenchmarkPreset(b *testing.B) {
	name := os.Getenv("FP_THEME")
	var th *Theme
	for _, t := range Presets() {
		if t.Name == name {
			th = t
		}
	}
	if th == nil {
		b.Skip("set FP_THEME")
	}
	vals := map[string]sensors.Reading{}
	for _, r := range sensors.NewFake().Poll() {
		vals[r.Key] = r
	}
	r := NewRenderer(NewFonts())
	ctx := Context{Now: time.Now(), Value: func(k string) (sensors.Reading, bool) { v, ok := vals[k]; return v, ok }}
	for i := 0; i < b.N; i++ {
		ctx.Now = ctx.Now.Add(40 * time.Millisecond)
		r.Render(th, 480, 480, ctx)
	}
}
