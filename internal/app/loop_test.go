package app

import (
	"bytes"
	"context"
	"image/jpeg"
	"testing"
	"time"

	"github.com/Expos-AI/phosphor/internal/panel"
	"github.com/Expos-AI/phosphor/internal/render"
	"github.com/Expos-AI/phosphor/internal/sensors"
)

type testPlat struct{}

func (testPlat) IsAdmin() bool                  { return true }
func (testPlat) ConflictingProcesses() []string { return nil }
func (testPlat) CloseConflicting() error        { return nil }
func (testPlat) Autostart() bool                { return false }
func (testPlat) SetAutostart(bool) error        { return nil }
func (testPlat) OpenPath(string) error          { return nil }

// TestRenderLoopBlanksAndResumes runs the real render loop against the
// simulated screen while the UI-side calls hammer it (run with -race), and
// checks that "monitors off" stops drawing but keeps the black frame alive,
// and that "on" brings drawing back.
func TestRenderLoopBlanksAndResumes(t *testing.T) {
	f := panel.NewFake()
	link := panel.NewLink(f, panel.Options{Keepalive: 50 * time.Millisecond})
	hub := sensors.NewHub(100*time.Millisecond, sensors.NewFake())
	a, err := New(t.TempDir(), link, hub, render.NewFonts(), testPlat{})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = a.UpdateConfig(func(c *Config) { c.Splash = false })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go hub.Run(ctx)
	go link.Run(ctx)
	go a.Run(ctx)

	stop := make(chan struct{})
	go func() { // what the UI does while the loop runs
		for {
			select {
			case <-stop:
				return
			default:
			}
			a.Preview()
			a.Diagnose()
			time.Sleep(5 * time.Millisecond)
		}
	}()
	defer close(stop)

	wait := func(what string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if cond() {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s", what)
	}
	wait("frames", func() bool { _, n := f.Snapshot(); return n > 3 })

	a.SetDisplayOff(true)
	wait("blanking", func() bool { return a.LoopStats().Mode == "screen off (monitors asleep)" })
	time.Sleep(300 * time.Millisecond)
	drawn := a.LoopStats().Frames
	time.Sleep(500 * time.Millisecond)
	if d := a.LoopStats().Frames - drawn; d != 0 {
		t.Fatalf("drew %d frames with the monitors off", d)
	}
	p, n0 := f.Snapshot()
	img, err := jpeg.Decode(bytes.NewReader(p))
	if err != nil {
		t.Fatalf("blank frame isn't a JPEG: %v", err)
	}
	b := img.Bounds()
	for _, pt := range [][2]int{{b.Dx() / 2, b.Dy() / 2}, {5, 5}, {b.Dx() - 5, b.Dy() - 5}} {
		if r, g, bl, _ := img.At(pt[0], pt[1]).RGBA(); r > 0x0800 || g > 0x0800 || bl > 0x0800 {
			t.Fatalf("blank frame isn't black at %v", pt)
		}
	}
	time.Sleep(200 * time.Millisecond)
	if _, n1 := f.Snapshot(); n1 == n0 {
		t.Fatal("keepalive stopped while blanked (Thermalright screens would fall back to their logo)")
	}

	a.SetDisplayOff(false)
	wait("drawing again", func() bool { return a.LoopStats().Frames > drawn })
}
