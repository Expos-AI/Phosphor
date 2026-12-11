//go:build !windows

// Development harness: runs the full app against a simulated panel and
// simulated sensors so the UI and renderer can be exercised off Windows.
package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/Expos-AI/phosphor/internal/app"
	"github.com/Expos-AI/phosphor/internal/logx"
	"github.com/Expos-AI/phosphor/internal/panel"
	"github.com/Expos-AI/phosphor/internal/render"
	"github.com/Expos-AI/phosphor/internal/sensors"
)

type devPlatform struct{ auto bool }

func (devPlatform) IsAdmin() bool                  { return true }
func (devPlatform) ConflictingProcesses() []string { return nil }
func (devPlatform) CloseConflicting() error        { return nil }
func (d *devPlatform) Autostart() bool             { return d.auto }
func (d *devPlatform) SetAutostart(on bool) error  { d.auto = on; return nil }
func (devPlatform) OpenPath(string) error          { return nil }

func main() {
	port := flag.Int("port", 8790, "UI port")
	data := flag.String("data", filepath.Join(os.TempDir(), "phosphor-dev"), "data dir")
	noPanel := flag.Bool("nopanel", false, "start with no simulated screen plugged in")
	crashAfter := flag.Duration("crash", 0, "panic after this long (tests crash capture)")
	chaos := flag.Duration("chaos", 0, "after this long, make the simulated screen fail so the recovery can be watched")
	soakFor := flag.Duration("soak", 0, "run headless for this long, printing memory/CPU/GC samples, then exit")
	soakTheme := flag.String("theme", "", "theme to show (for -soak)")
	powerEvery := flag.Duration("power", 0, "toggle a simulated monitor off/on this often (with -soak)")
	noSmooth := flag.Bool("nosmooth", false, "turn off value gliding (with -soak)")
	flag.Parse()
	_ = logx.Init(filepath.Join(*data, "logs"), true)
	crashed, crashTrace := logx.CrashSetup()

	fake := panel.NewFake()
	fake.Present = !*noPanel
	link := panel.NewLink(fake, panel.Options{AllowDeviceReset: true})
	var a *app.App
	weather := sensors.NewWeather(func() (bool, string) {
		if a == nil {
			return false, ""
		}
		c := a.Config()
		return c.WeatherOn, c.WeatherPlace
	}, "Phosphor/"+app.Version+" (+https://github.com/Expos-AI/Phosphor)")
	hub := sensors.NewHub(time.Second, sensors.NewFake(), weather)
	a, err := app.New(*data, link, hub, render.NewFonts("/usr/share/fonts/truetype"), &devPlatform{})
	if a != nil {
		a.Weather = weather
	}
	if err == nil && crashed {
		a.SetLastCrash(crashTrace)
	}
	if *crashAfter > 0 {
		go func() { time.Sleep(*crashAfter); panic("dev: deliberate crash to test crash capture") }()
	}
	if err != nil {
		panic(err)
	}
	srv, err := app.NewServer(a, *port)
	if err != nil {
		panic(err)
	}
	ctx := context.Background()
	if *soakTheme != "" || *noSmooth {
		_, _ = a.UpdateConfig(func(c *app.Config) {
			if *soakTheme != "" {
				c.ActiveTheme = *soakTheme
			}
			c.SmoothValues = !*noSmooth
		})
	}
	go hub.Run(ctx)
	go link.Run(ctx)
	go a.Run(ctx)
	if *soakFor > 0 {
		soak(a, link, *soakFor, *powerEvery)
		return
	}
	if *chaos > 0 {
		go func() {
			time.Sleep(*chaos)
			logx.Warn("dev: simulating a screen that stops taking frames")
			fake.SetFailWrites(6)
			fake.SetVetoRestart(true) // like a stuck controller: the restart is refused
		}()
	}
	// What the simulated panel last received (already wire-rotated).
	go http.ListenAndServe(fmt.Sprintf("127.0.0.1:%d", *port+1), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, n := fake.Snapshot()
		w.Header().Set("X-Frames", fmt.Sprint(n))
		w.Header().Set("Content-Type", "image/jpeg")
		w.Write(p)
	}))
	fmt.Println(srv.URL)
	if err := srv.Serve(); err != nil {
		panic(err)
	}
}
