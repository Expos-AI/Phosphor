//go:build windows

// Phosphor drives Thermalright cooler LCDs (87AD:70DB) on Windows.
package main

import (
	"context"
	"flag"
	"fmt"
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
	device := flag.String("device", "", "run a separate instance for only this screen (VID:PID, e.g. 345F:9132); normally extra screens are added in the window instead")
	flag.Parse()

	// An instance started for one screen gets its own settings, themes,
	// single-instance lock and logon task, so it runs beside the main one.
	var devVID, devPID uint16
	suffix := ""
	if *device != "" {
		v, p, ok := panel.ParseUSBID("VID_" + strings.Replace(strings.ToUpper(*device), ":", "&PID_", 1))
		if !ok {
			messageBox("Phosphor", "-device wants VID:PID, for example 345F:9132")
			return
		}
		if panel.Lookup(v, p) == nil {
			messageBox("Phosphor", fmt.Sprintf("%04X:%04X isn't a screen Phosphor supports (see Supported coolers in the README)", v, p))
			return
		}
		devVID, devPID = v, p
		suffix = fmt.Sprintf("-%04X-%04X", v, p)
		taskName += suffix
		taskArgs += fmt.Sprintf(" -device %04X:%04X", v, p)
	}

	pSetDpiAwarenessCtx.Call(^uintptr(3)) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 (-4)

	dataDir := filepath.Join(os.Getenv("APPDATA"), "Phosphor"+suffix)
	migrated := suffix == "" && migrateDataDir(dataDir) // carries over a FrostPanel install
	_ = os.MkdirAll(dataDir, 0o755)
	urlFile := filepath.Join(dataDir, "ui.url")

	// One instance only; a second launch just opens the first one's window.
	mutex, err := windows.CreateMutex(nil, false, u16(`Local\Phosphor.SingleInstance`+suffix))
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
	} else if suffix == "" {
		stopLegacyInstance() // an old FrostPanel.exe would fight over the panel
	}
	if suffix != "" {
		logx.Info("driving only %04X:%04X (-device)", devVID, devPID)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// The main screen is the first supported one that isn't opt-in and that
	// no extra screen drives; mgr runs the extra ones (none with -device).
	raw := panel.NewBackend()
	mgr := &screenManager{raw: raw}
	backend := panel.SelectFunc(raw, func(m *panel.Model) bool {
		if devVID != 0 {
			return m.VID == devVID && m.PID == devPID
		}
		return !m.OptIn && !mgr.claimed(m)
	})
	var a *app.App
	// Every instance shares the main one's sensor download.
	setup := &sensorSetup{dir: filepath.Join(os.Getenv("APPDATA"), "Phosphor", "lhm"), setLHMDir: func(d string) {
		if a != nil {
			_, _ = a.UpdateConfig(func(c *app.Config) { c.LHMPath = d })
		}
		mgr.each(func(x *app.App, _ *panel.Link) {
			_, _ = x.UpdateConfig(func(c *app.Config) { c.LHMPath = d })
		})
	}}
	plat := winPlatform{backend: backend, auto: &autostartCache{}, setup: setup, conflicts: &conflictCache{}}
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
		ok := vendor != "NZXT" && vendor != "Corsair"
		mgr.each(func(_ *app.App, l *panel.Link) {
			if p, _, connected := l.Profile(); connected && (p.Vendor == "NZXT" || p.Vendor == "Corsair") {
				ok = false
			}
		})
		return ok
	}
	setup.restart = lhm.Restart
	setup.pause = lhm.SetPaused
	// NVML (NVIDIA's user-mode library) gives GPU readings without admin or
	// a kernel driver; LHM, listed last, overrides it when it runs.
	hub := sensors.NewHub(time.Second, sensors.NewBuiltin(), sensors.NewNVML(), lhm)
	fontDirs := []string{filepath.Join(os.Getenv("WINDIR"), "Fonts"), filepath.Join(os.Getenv("LOCALAPPDATA"), `Microsoft\Windows\Fonts`)}
	fonts := render.NewFonts(fontDirs...)

	a, err = app.New(dataDir, link, hub, fonts, plat)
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
	if suffix == "" {
		go migrateSettings(a, plat) // FrostPanel leftovers belong to the main instance
	}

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

	title := "Phosphor"
	if suffix != "" {
		title = fmt.Sprintf("Phosphor (%04X:%04X)", devVID, devPID)
	}
	t := &Tray{Tip: title}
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
	if suffix == "" {
		// Before the main link starts, so it never grabs a screen that
		// belongs to an extra one.
		mgr.ctx, mgr.hub, mgr.fonts, mgr.auto, mgr.setup, mgr.goSafe = ctx, hub, fonts, plat.auto, setup, safeGo
		mgr.main, mgr.mainLink, mgr.srv = a, link, srv
		srv.Screens = mgr
		mgr.load()
	}
	// The tray and power events below apply to every screen.
	links := func() []*panel.Link {
		all := []*panel.Link{link}
		mgr.each(func(_ *app.App, l *panel.Link) { all = append(all, l) })
		return all
	}
	apps := func() []*app.App {
		all := []*app.App{a}
		mgr.each(func(x *app.App, _ *panel.Link) { all = append(all, x) })
		return all
	}
	safeGo("sensors", func() { hub.Run(ctx) })
	safeGo("panel link", func() { link.Run(ctx) })
	safeGo("render loop", func() { a.Run(ctx) })
	win := &window{url: srv.URL, dataDir: dataDir, title: title}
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
		var wg sync.WaitGroup
		for _, x := range apps() {
			wg.Add(1)
			go func() { defer wg.Done(); x.BlankForSleep(1200 * time.Millisecond) }()
		}
		wg.Wait()
	}
	t.OnResume = func() {
		logx.Info("system resumed from sleep; reconnecting the panel")
		for _, x := range apps() {
			x.Resumed()
			x.SetDisplayOff(false)
		}
		time.Sleep(2 * time.Second)
		for _, l := range links() {
			l.Kick()
		}
	}
	t.OnDisplay = func(on bool) {
		for _, x := range apps() {
			x.SetDisplayOff(!on)
		}
	}
	t.OnLock = func(locked bool) {
		logx.Debug("session %s", map[bool]string{true: "locked", false: "unlocked"}[locked])
		for _, x := range apps() {
			x.SetLocked(locked)
		}
	}
	t.OnDevice = func(path string, removed bool) {
		for _, l := range links() {
			if removed {
				l.DeviceRemoved(path)
			} else {
				l.Nudge() // a device arrived: look for the screen now
			}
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
		}, onClick: func() {
			pause := link.Status().State != panel.StatePaused
			for _, l := range links() {
				l.SetPaused(pause)
			}
		}},
		{label: func() string { return "Reconnect panel" }, onClick: func() {
			for _, l := range links() {
				l.Kick()
			}
		}},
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
	title        string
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
				Title: w.title, Width: 1280, Height: 820, IconId: appIconID, Center: true,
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
