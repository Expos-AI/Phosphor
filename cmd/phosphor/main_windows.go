//go:build windows

// Phosphor drives Thermalright cooler LCDs (87AD:70DB) on Windows.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/url"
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
	"github.com/Expos-AI/phosphor/internal/lowpriv"
	"github.com/Expos-AI/phosphor/internal/panel"
	"github.com/Expos-AI/phosphor/internal/render"
	"github.com/Expos-AI/phosphor/internal/secdir"
	"github.com/Expos-AI/phosphor/internal/sensors"
)

func main() {
	// DLLs asked for by name come from System32 only, never from the exe's
	// folder, the current folder or PATH, which any program can write (the
	// WebView2 binding asks for WebView2Loader.dll by name before using its
	// built-in copy).
	if err := windows.SetDefaultDllDirectories(windows.LOAD_LIBRARY_SEARCH_SYSTEM32); err != nil {
		messageBox("Phosphor", "Can't restrict where Windows loads DLLs from: "+err.Error())
		return
	}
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

	roaming, err := roamingDir()
	if err != nil {
		messageBox("Phosphor", "Can't find your AppData folder: "+err.Error())
		return
	}
	dataDir := filepath.Join(roaming, "Phosphor"+suffix)

	// One instance only; a second launch just opens the first one's window.
	mutex, err := windows.CreateMutex(nil, false, u16(`Local\Phosphor.SingleInstance`+suffix))
	if err == windows.ERROR_ALREADY_EXISTS {
		// Start with Windows runs its own copy of the exe. If that is what
		// is running and this is another version, showing its window would
		// leave the user on the old one without a word.
		if copy, err := taskExe(taskName); err == nil {
			if _, err := os.Stat(copy); err == nil && !sameAsSelf(copy) {
				messageBox("Phosphor", "Another version of Phosphor is already running (the one Start with Windows starts).\n\nTo switch to this one: right-click the Phosphor icon near the clock, choose Exit, then start this file again.")
				return
			}
		}
		// The first one may still be starting: give it a few seconds.
		for until := time.Now().Add(4 * time.Second); ; time.Sleep(500 * time.Millisecond) {
			if err = showRunning(suffix); err == nil {
				return
			}
			if time.Now().After(until) {
				break
			}
		}
		messageBox("Phosphor", "Phosphor is already running, but it isn't answering ("+err.Error()+").\n\nEnd Phosphor.exe in Task Manager (Ctrl+Shift+Esc), then start it again.")
		return
	}
	defer windows.CloseHandle(mutex)
	if f, err := uiURLFile(suffix); err == nil {
		_ = os.Remove(f) // the previous run's address
	}

	var migrated bool
	var migrateErr error
	// %APPDATA% is the user's to change, so everything Phosphor does in it
	// is done with the user's rights (see lowpriv.AsUser).
	if suffix == "" {
		migrated, migrateErr = migrateDataDir(dataDir) // carries over a FrostPanel install
	}
	if err := lowpriv.AsUser(func() error {
		_ = os.MkdirAll(dataDir, 0o755)
		_ = os.Remove(filepath.Join(dataDir, "ui.url")) // older builds left the address where any program could read it
		return nil
	}); err != nil {
		messageBox("Phosphor", "Phosphor can't drop its administrator rights to use your settings folder, so it won't touch it: "+err.Error())
		return
	}

	if err := logx.Init(filepath.Join(dataDir, "logs"), false); err != nil {
		messageBox("Phosphor", "Can't write logs: "+err.Error())
	}
	render.ExtraFFmpegDir = originDir()
	crashed, crashTrace := logx.CrashSetup()
	logx.Info("Phosphor %s starting (admin=%v, %s)", app.Version, windows.GetCurrentProcessToken().IsElevated(), runtime.Version())
	if crashed {
		logx.Warn("Phosphor closed unexpectedly last time; the crash details are in crash.log")
	}
	if migrateErr != nil {
		logx.Error("couldn't carry over the FrostPanel settings (its folder is untouched): %v", migrateErr)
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
	// Every instance shares the main one's sensor download. It goes in the
	// protected folder: the sidecar loads these DLLs with admin rights.
	setup := &sensorSetup{oldDir: filepath.Join(roaming, "Phosphor", "lhm"), setLHMDir: func(d string) {
		if a != nil {
			_, _ = a.UpdateConfig(func(c *app.Config) { c.LHMPath = d })
		}
		mgr.each(func(x *app.App, _ *panel.Link) {
			_, _ = x.UpdateConfig(func(c *app.Config) { c.LHMPath = d })
		})
	}}
	if d, err := secdir.Dir(); err != nil {
		logx.Error("protected folder: %v", err)
		setup.dirErr = err
	} else {
		setup.dir = filepath.Join(d, "lhm")
	}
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
	weather := sensors.NewWeather(func() (bool, string) {
		if a == nil {
			return false, ""
		}
		c := a.Config()
		return c.WeatherOn, c.WeatherPlace
	}, "Phosphor/"+app.Version+" (+https://github.com/Expos-AI/Phosphor)")
	hub := sensors.NewHub(time.Second, sensors.NewBuiltin(), sensors.NewNVML(), lhm, weather)
	fonts := render.NewFonts(fontDirs()...)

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
	safeGo("startup checks", func() { // schtasks can be slow; don't hold up the tray and window
		if suffix == "" {
			migrateSettings(a, plat) // FrostPanel leftovers belong to the main instance
		}
		plat.checkAutostart()
	})

	if names := plat.ConflictingProcesses(); len(names) > 0 {
		logx.Warn("%s is running and may hold the screen; close it from the Phosphor window", strings.Join(names, ", "))
	}

	srv, err := app.NewServer(a, 0)
	if err != nil {
		logx.Error("ui server: %v", err)
		messageBox("Phosphor", "Can't start the UI: "+err.Error())
		return
	}
	if f := writeUIURL(suffix, srv.URL); f != "" {
		defer os.Remove(f)
	}

	title := "Phosphor"
	if suffix != "" {
		title = fmt.Sprintf("Phosphor (%04X:%04X)", devVID, devPID)
	}
	t := &Tray{Tip: title}
	crashTray.Store(t)
	if suffix == "" {
		// Before the main link starts, so it never grabs a screen that
		// belongs to an extra one.
		mgr.ctx, mgr.hub, mgr.fonts, mgr.auto, mgr.setup = ctx, hub, fonts, plat.auto, setup
		mgr.main, mgr.mainLink, mgr.srv = a, link, srv
		srv.Screens = mgr
		mgr.load()
		defer mgr.forgetURLs()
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
	safeGo("lights", func() { runLights(ctx, apps) })
	win := &window{url: srv.URL, browserURL: srv.BrowserURL, dataDir: dataDir, title: title}
	var hintOnce sync.Once
	win.onClosed = func() {
		hintOnce.Do(func() {
			t.Notify("Phosphor is still running", "The screen keeps updating. Use the tray icon to reopen or exit.")
		})
	}
	open := func() { safeGo("window", win.open) }
	srv.OnShow = open
	safeGo("ui server", func() {
		if err := srv.Serve(); err != nil {
			logx.Error("ui server stopped: %v", err)
		}
	})

	quit := sync.OnceFunc(func() {
		logx.Info("exiting")
		logx.CleanExit()
		cancel()
		t.Quit()
	})
	t.OnOpen = win.open // the tray runs its callbacks through safeGo
	t.OnSuspend = func() {
		logx.Info("system is going to sleep; blanking the screen")
		var wg sync.WaitGroup
		for _, x := range apps() {
			wg.Add(1)
			safeGo("blank for sleep", func() { defer wg.Done(); x.BlankForSleep(1200 * time.Millisecond) })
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
		open()
	}
	t.Run()
	t.RemoveIcon()
	cancel()
	win.close()
	time.Sleep(300 * time.Millisecond) // let the sidecar and decoders exit
}

// window hosts the UI in an Edge WebView2 window (built into Windows 11),
// falling back to the default browser. There is never more than one window.
type window struct {
	url, dataDir string
	browserURL   func() string // the address for a browser: a one-time code instead of the token
	title        string
	onClosed     func()

	mu      sync.Mutex
	wv      webview2.WebView
	opening bool // a window is being created; open has nothing to add
	stuck   bool // creating one didn't finish in time and still hasn't returned
	closed  bool // Phosphor is exiting: no new window
}

// openTimeout is how long WebView2 gets to come up before the browser is
// used instead.
const openTimeout = 20 * time.Second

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
	if w.opening || w.closed {
		w.mu.Unlock()
		return
	}
	if w.stuck { // don't stack a second attempt on one that hangs
		w.mu.Unlock()
		w.browser()
		return
	}
	w.opening = true
	w.mu.Unlock()

	// The mutex is never held across the wait: close and later opens must
	// not hang with a WebView2 that does.
	done := make(chan bool, 1)
	safeGo("window thread", func() { w.host(done) })
	var ok bool
	select {
	case ok = <-done:
	case <-time.After(openTimeout):
		w.mu.Lock()
		if w.opening {
			w.opening, w.stuck = false, true
			w.mu.Unlock()
			logx.Warn("the Phosphor window didn't open in %s; opening the UI in the default browser", openTimeout)
			w.browser()
			return
		}
		w.mu.Unlock()
		ok = <-done // it finished just now
	}
	if !ok {
		logx.Warn("WebView2 runtime unavailable; opening the UI in the default browser")
		w.browser()
	}
}

// host creates the window and runs it on this thread until it is closed.
func (w *window) host(done chan<- bool) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	// WebView2's browser process doesn't get Phosphor's admin rights, so its
	// profile has to be a folder the user can write, and other programs can
	// read it too. The token is therefore never part of an address (the
	// profile's history would keep it): the page is opened without it and
	// gets it from a script instead.
	if d, err := secdir.Dir(); err == nil {
		_ = os.RemoveAll(filepath.Join(d, "webview"+strings.TrimPrefix(filepath.Base(w.dataDir), "Phosphor"))) // an earlier build's attempt
	}
	var wv webview2.WebView
	func() {
		// The binding dereferences a nil controller when WebView2 fails to
		// start (profile not writable, runtime broken).
		defer func() {
			if r := recover(); r != nil {
				logx.Warn("WebView2 couldn't start: %v", r)
				wv = nil
			}
		}()
		wv = webview2.NewWithOptions(webview2.WebViewOptions{
			AutoFocus: true,
			DataPath:  filepath.Join(w.dataDir, "webview"),
			WindowOptions: webview2.WindowOptions{
				Title: w.title, Width: 1280, Height: 820, IconId: appIconID, Center: true,
			},
		})
	}()
	w.mu.Lock()
	late := w.stuck || w.closed // nobody wants this window any more
	w.opening, w.stuck = false, false
	if wv != nil && !late {
		w.wv = wv
	}
	w.mu.Unlock()
	done <- wv != nil
	if wv == nil {
		return
	}
	if late {
		wv.Destroy()
	} else {
		setWindowIcons(uintptr(wv.Window()))
		page := w.url
		if u, err := url.Parse(w.url); err == nil {
			origin := u.Scheme + "://" + u.Host
			tok, _ := json.Marshal(u.Query().Get("t"))
			org, _ := json.Marshal(origin)
			wv.Init(fmt.Sprintf("if(location.origin===%s)sessionStorage.setItem('fp_t',%s);", org, tok))
			page = origin + "/"
		}
		wv.Navigate(page)
	}
	wv.Run()
	if late {
		return
	}
	w.mu.Lock()
	w.wv = nil
	w.mu.Unlock()
	if w.onClosed != nil {
		w.onClosed()
	}
}

// browser opens the UI in the default browser, without admin rights: the
// browser and whatever handles http links for this user must not inherit
// them.
func (w *window) browser() {
	w.mu.Lock()
	closed := w.closed
	w.mu.Unlock()
	if closed {
		return
	}
	// Not w.url: the browser's history would keep the token. The address
	// carries a code that works once, for a minute.
	cmd := exec.Command(secdir.System("rundll32.exe"), "url.dll,FileProtocolHandler", w.browserURL())
	err := lowpriv.Apply(cmd)
	if err == nil {
		if err = cmd.Start(); err == nil {
			_ = cmd.Process.Release()
			return
		}
	}
	logx.Error("opening the UI in the browser: %v", err)
	messageBox("Phosphor", "The Phosphor window couldn't be opened, and neither could your browser:\n\n"+err.Error()+"\n\nPhosphor keeps driving the screen. See the log in %APPDATA%\\Phosphor\\logs.")
}

// close never waits: Destroy only posts a message to the window's thread,
// and a window still being created closes itself when it sees closed.
func (w *window) close() {
	w.mu.Lock()
	w.closed = true
	wv := w.wv
	w.mu.Unlock()
	if wv != nil {
		wv.Destroy()
	}
}
