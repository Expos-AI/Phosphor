//go:build windows

// Phosphor drives Thermalright cooler LCDs (87AD:70DB) on Windows.
package main

import (
	"context"
	"flag"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/jchv/go-webview2"
	"golang.org/x/sys/windows"

	"github.com/Expos-AI/phosphor/internal/app"
	"github.com/Expos-AI/phosphor/internal/logx"
	"github.com/Expos-AI/phosphor/internal/panel"
	"github.com/Expos-AI/phosphor/internal/render"
	"github.com/Expos-AI/phosphor/internal/sensors"
)

func main() {
	tray := flag.Bool("tray", false, "start in the notification area")
	flag.Parse()

	pSetDpiAwarenessCtx.Call(^uintptr(3)) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 (-4)

	dataDir := filepath.Join(os.Getenv("APPDATA"), "Phosphor")
	migrated := migrateDataDir(dataDir) // carries over a FrostPanel install
	_ = os.MkdirAll(dataDir, 0o755)
	urlFile := filepath.Join(dataDir, "ui.url")

	// One instance only; a second launch just opens the first one's window.
	mutex, err := windows.CreateMutex(nil, false, u16(`Local\Phosphor.SingleInstance`))
	if err == windows.ERROR_ALREADY_EXISTS {
		if b, rerr := os.ReadFile(urlFile); rerr == nil {
			u := strings.TrimSpace(string(b))
			if i := strings.Index(u, "/?t="); i > 0 {
				c := http.Client{Timeout: 3 * time.Second} // the first instance may be busy or hung
				if resp, err := c.Get(u[:i] + "/api/show?t=" + u[i+4:]); err == nil {
					resp.Body.Close()
				}
			}
		}
		return
	}
	defer windows.CloseHandle(mutex)

	if err := logx.Init(filepath.Join(dataDir, "logs"), false); err != nil {
		messageBox("Phosphor", "Can't write logs: "+err.Error())
	}
	crashed, crashTrace := logx.CrashSetup()
	logx.Info("Phosphor %s starting (admin=%v, %s)", app.Version, windows.GetCurrentProcessToken().IsElevated(), runtime.Version())
	if crashed {
		logx.Warn("Phosphor closed unexpectedly last time; the crash details are in crash.log")
	}
	if migrated {
		logx.Info("carried over settings and themes from FrostPanel")
	} else {
		stopLegacyInstance() // an old FrostPanel.exe would fight over the panel
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	backend := panel.NewBackend()
	var a *app.App
	setup := &sensorSetup{dir: filepath.Join(dataDir, "lhm"), setLHMDir: func(d string) {
		if a != nil {
			_, _ = a.UpdateConfig(func(c *app.Config) { c.LHMPath = d })
		}
	}}
	plat := winPlatform{backend: backend, auto: &autostartCache{}, setup: setup}
	link := panel.NewLink(backend, panel.Options{})

	lhmHint := func() string {
		if a == nil {
			return ""
		}
		return a.Config().LHMPath
	}
	lhm := sensors.NewLHM(lhmHint)
	// LHM's "controllers" group opens NZXT and Corsair devices over HID; keep
	// it away from a screen Phosphor is driving itself.
	lhm.Controllers = func() bool {
		if a == nil {
			return true
		}
		vendor := a.Config().Brand
		if p, _, ok := link.Profile(); ok && p.Vendor != "" {
			vendor = p.Vendor
		}
		return vendor != "NZXT" && vendor != "Corsair"
	}
	setup.restart = lhm.Restart
	setup.pause = lhm.SetPaused
	// NVML (NVIDIA's user-mode library) gives GPU readings without admin or
	// a kernel driver; LHM, listed last, overrides it when it runs.
	weather := sensors.NewWeather(func() (bool, string) {
		if a == nil {
			return false, ""
		}
		c := a.Config()
		return c.WeatherOn, c.WeatherPlace
	}, "Phosphor/"+app.Version+" (+https://github.com/Expos-AI/Phosphor)")
	hub := sensors.NewHub(time.Second, sensors.NewBuiltin(), sensors.NewNVML(), lhm, weather)
	fontDirs := []string{filepath.Join(os.Getenv("WINDIR"), "Fonts"), filepath.Join(os.Getenv("LOCALAPPDATA"), `Microsoft\Windows\Fonts`)}
	fonts := render.NewFonts(fontDirs...)

	a, err = app.New(dataDir, link, hub, fonts, plat)
	if a != nil {
		a.Weather = weather
	}
	if err == nil && crashed {
		a.SetLastCrash(crashTrace)
	}
	if err != nil {
		logx.Error("startup: %v", err)
		messageBox("Phosphor", "Startup failed: "+err.Error())
		return
	}
	if a.Config().Verbose {
		_ = logx.Init(filepath.Join(dataDir, "logs"), true)
	}
	app.SetLHMLocator(sensors.FindLHM)
	go migrateSettings(a, plat)

	if names := plat.ConflictingProcesses(); len(names) > 0 {
		logx.Warn("%s is running and may hold the screen; close it from the Phosphor window", strings.Join(names, ", "))
	}

	srv, err := app.NewServer(a, 0)
	if err != nil {
		logx.Error("ui server: %v", err)
		messageBox("Phosphor", "Can't start the UI: "+err.Error())
		return
	}
	_ = os.WriteFile(urlFile, []byte(srv.URL), 0o600)

	t := &Tray{Tip: "Phosphor"}
	// A panic in one of these would kill the process; remove the tray icon
	// first so no ghost icon is left, then let it crash (the trace goes to
	// crash.log and the next start offers to report it).
	safeGo := func(name string, f func()) {
		go func() {
			defer func() {
				if r := recover(); r != nil {
					logx.Error("%s crashed: %v", name, r)
					t.RemoveIcon()
					panic(r)
				}
			}()
			f()
		}()
	}
	safeGo("sensors", func() { hub.Run(ctx) })
	safeGo("panel link", func() { link.Run(ctx) })
	safeGo("render loop", func() { a.Run(ctx) })
	win := &window{url: srv.URL, dataDir: dataDir}
	var hintOnce sync.Once
	win.onClosed = func() {
		hintOnce.Do(func() {
			t.Notify("Phosphor is still running", "The screen keeps updating. Use the tray icon to reopen or exit.")
		})
	}
	srv.OnShow = func() { go win.open() }
	go func() {
		if err := srv.Serve(); err != nil {
			logx.Error("ui server stopped: %v", err)
		}
	}()

	quit := sync.OnceFunc(func() {
		logx.Info("exiting")
		logx.CleanExit()
		cancel()
		t.Quit()
	})
	t.OnOpen = win.open
	t.OnSuspend = func() {
		logx.Info("system is going to sleep; blanking the screen")
		a.BlankForSleep(1200 * time.Millisecond)
	}
	t.OnResume = func() {
		logx.Info("system resumed from sleep; reconnecting the panel")
		a.Resumed()
		a.SetDisplayOff(false)
		time.Sleep(2 * time.Second)
		link.Kick()
	}
	t.OnDisplay = func(on bool) { a.SetDisplayOff(!on) }
	t.OnLock = func(locked bool) {
		logx.Debug("session %s", map[bool]string{true: "locked", false: "unlocked"}[locked])
		a.SetLocked(locked)
	}
	t.OnDevice = func(path string, removed bool) {
		if removed {
			link.DeviceRemoved(path)
		} else {
			link.Nudge() // a device arrived: look for the screen now
		}
	}
	t.OnExit = quit
	t.Items = []trayItem{
		{label: func() string { return "Open Phosphor" }, onClick: win.open},
		{label: func() string {
			if link.Status().State == panel.StatePaused {
				return "Resume screen"
			}
			return "Pause screen"
		}, onClick: func() { link.SetPaused(link.Status().State != panel.StatePaused) }},
		{label: func() string { return "Reconnect panel" }, onClick: link.Kick},
		{},
		{label: func() string { return "Exit" }, onClick: quit},
	}
	if !*tray { // started from the logon task with --tray: stay in the tray
		go win.open()
	}
	t.Run()
	t.RemoveIcon()
	cancel()
	win.close()
	time.Sleep(300 * time.Millisecond) // let the sidecar and decoders exit
}

// window hosts the UI in an Edge WebView2 window (built into Windows 11),
// falling back to the default browser.
type window struct {
	url, dataDir string
	onClosed     func()
	mu           sync.Mutex
	wv           webview2.WebView
}

func (w *window) open() {
	w.mu.Lock()
	if w.wv != nil {
		h := uintptr(w.wv.Window())
		w.mu.Unlock()
		if r, _, _ := pIsIconic.Call(h); r != 0 {
			pShowWindow.Call(h, 9) // SW_RESTORE
		}
		pSetForegroundWindow.Call(h)
		return
	}
	done := make(chan bool, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		wv := webview2.NewWithOptions(webview2.WebViewOptions{
			AutoFocus: true,
			DataPath:  filepath.Join(w.dataDir, "webview"),
			WindowOptions: webview2.WindowOptions{
				Title: "Phosphor", Width: 1280, Height: 820, IconId: appIconID, Center: true,
			},
		})
		if wv == nil {
			done <- false
			return
		}
		w.wv = wv
		done <- true
		wv.Navigate(w.url)
		wv.Run()
		w.mu.Lock()
		w.wv = nil
		w.mu.Unlock()
		if w.onClosed != nil {
			w.onClosed()
		}
	}()
	ok := <-done
	w.mu.Unlock()
	if !ok {
		logx.Warn("WebView2 runtime unavailable; opening the UI in the default browser")
		_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", w.url).Start()
	}
}

func (w *window) close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.wv != nil {
		w.wv.Destroy()
	}
}
