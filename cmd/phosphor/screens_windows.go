//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/windows"

	"github.com/Expos-AI/phosphor/internal/app"
	"github.com/Expos-AI/phosphor/internal/logx"
	"github.com/Expos-AI/phosphor/internal/lowpriv"
	"github.com/Expos-AI/phosphor/internal/panel"
	"github.com/Expos-AI/phosphor/internal/render"
	"github.com/Expos-AI/phosphor/internal/sensors"
)

// screenManager runs the screens Phosphor drives besides the main one. Each
// extra screen is a full app.App with its own link, render loop, settings
// and themes, kept in the folder a -device instance for that screen uses
// (%APPDATA%\Phosphor-VVVV-PPPP), so a screen set up that way carries over.
// Sensors and fonts are shared with the main screen.
type screenManager struct {
	ctx   context.Context
	raw   panel.Backend // every supported device, unfiltered
	hub   *sensors.Hub
	fonts *render.Fonts
	auto  *autostartCache
	setup *sensorSetup

	main     *app.App
	mainLink *panel.Link
	srv      *app.Server

	mu     sync.Mutex
	extras []*extraScreen
	candAt time.Time
	cands  []app.ScreenCandidate
}

type extraScreen struct {
	id     string
	model  *panel.Model
	cancel context.CancelFunc
	lock   windows.Handle // the screen's single-instance mutex (0 = not held yet)
	gone   bool           // dropped: a start still in flight must not bring it back
	url    string         // the address file written for the old -device shortcut
	app    *app.App       // nil until the screen is running
	link   *panel.Link
}

// errScreenGone ends a start that lost a race with the screen's removal.
var errScreenGone = errors.New("the screen was removed while it was starting")

func screenID(vid, pid uint16) string { return fmt.Sprintf("%04X:%04X", vid, pid) }

// parseScreenID reads "VVVV:PPPP".
func parseScreenID(id string) (vid, pid uint16, ok bool) {
	id = strings.ToUpper(strings.TrimSpace(id))
	if len(id) != 9 || id[4] != ':' {
		return 0, 0, false
	}
	return panel.ParseUSBID("VID_" + id[:4] + "&PID_" + id[5:])
}

// claimed reports whether an extra screen drives this model, so the main
// link leaves it alone.
func (m *screenManager) claimed(model *panel.Model) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.extras {
		if e.model == model {
			return true
		}
	}
	return false
}

// each calls f for every extra screen that is running.
func (m *screenManager) each(f func(a *app.App, l *panel.Link)) {
	m.mu.Lock()
	running := make([]*extraScreen, 0, len(m.extras))
	for _, e := range m.extras {
		if e.app != nil {
			running = append(running, e)
		}
	}
	m.mu.Unlock()
	for _, e := range running {
		f(e.app, e.link)
	}
}

// load starts the screens saved in the main config. The first time, it also
// takes over the screens that were set up as separate -device instances.
func (m *screenManager) load() {
	cfg := m.main.Config()
	ids := cfg.ExtraScreens
	if !cfg.ExtraScreensAdopted {
		roaming, _ := roamingDir() // main checked it
		dirs, _ := filepath.Glob(filepath.Join(roaming, "Phosphor-????-????"))
		for _, d := range dirs {
			v, p, ok := parseScreenID(strings.Replace(strings.TrimPrefix(filepath.Base(d), "Phosphor-"), "-", ":", 1))
			if !ok || panel.Lookup(v, p) == nil {
				continue
			}
			id := screenID(v, p)
			if !contains(ids, id) {
				logx.Info("screen %s was set up as a separate -device instance; this window drives it from now on", id)
				ids = append(ids, id)
			}
			safeGo("legacy task", func() { dropLegacyTask(v, p) }) // schtasks can be slow; don't hold up the tray and window
		}
		if _, err := m.main.UpdateConfig(func(c *app.Config) { c.ExtraScreens, c.ExtraScreensAdopted = ids, true }); err != nil {
			logx.Warn("couldn't save the list of extra screens: %v", err)
		}
	}
	for _, id := range ids {
		if err := m.start(id, true); err != nil {
			logx.Warn("extra screen %s: %v", id, err)
		}
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// dropLegacyTask removes the logon task of a -device instance: left in
// place it would start a second Phosphor for a screen this one now drives.
func dropLegacyTask(vid, pid uint16) {
	name := fmt.Sprintf("Phosphor-%04X-%04X", vid, pid)
	if on, err := taskExists(name); !on {
		if err != nil {
			logx.Warn("couldn't look for the logon task %q: %v", name, err)
		}
		return
	}
	if _, err := schtasks("/Delete", "/TN", name, "/F"); err != nil {
		logx.Warn("couldn't remove the logon task %q: %v", name, err)
		return
	}
	if exe, err := taskExe(name); err == nil { // the copy that task ran
		_ = os.Remove(exe)
		_ = os.Remove(filepath.Dir(exe))
	}
	logx.Info("removed the logon task %q (this Phosphor drives that screen now)", name)
}

// start begins driving a screen. A -device instance may still hold it: with
// wait the screen starts once that instance exits, without it start fails.
func (m *screenManager) start(id string, wait bool) error {
	v, p, ok := parseScreenID(id)
	if !ok {
		return fmt.Errorf("%q isn't a USB id like 345F:9132", id)
	}
	model := panel.Lookup(v, p)
	if model == nil {
		return fmt.Errorf("%s isn't a screen Phosphor supports", id)
	}
	id = screenID(v, p)
	ctx, cancel := context.WithCancel(m.ctx)
	e := &extraScreen{id: id, model: model, cancel: cancel}
	m.mu.Lock()
	for _, x := range m.extras {
		if x.id == id {
			m.mu.Unlock()
			cancel()
			return fmt.Errorf("%s is already one of your screens", id)
		}
	}
	m.extras = append(m.extras, e)
	m.candAt = time.Time{}
	m.mu.Unlock()

	if m.acquire(e) {
		if err := m.run(ctx, e); err != nil {
			m.drop(e)
			return err
		}
		return nil
	}
	if !wait {
		m.drop(e)
		return fmt.Errorf("another Phosphor (started with -device %s) is driving this screen; exit it from its tray icon, then add the screen again", id)
	}
	logx.Warn("screen %s is held by a Phosphor started with -device; it joins this window when that one exits", id)
	safeGo("extra screen "+id, func() {
		t := time.NewTicker(3 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			if m.acquire(e) {
				if err := m.run(ctx, e); err != nil {
					if !errors.Is(err, errScreenGone) {
						logx.Error("extra screen %s: %v", id, err)
					}
					m.drop(e)
				}
				return
			}
		}
	})
	return nil
}

// acquire takes the single-instance mutex a -device instance for this
// screen would hold, so the two never drive the screen together.
func (m *screenManager) acquire(e *extraScreen) bool {
	name := fmt.Sprintf(`Local\Phosphor.SingleInstance-%04X-%04X`, e.model.VID, e.model.PID)
	h, err := windows.CreateMutex(nil, false, u16(name))
	if err == windows.ERROR_ALREADY_EXISTS {
		windows.CloseHandle(h)
		return false
	}
	if err != nil {
		logx.Warn("screen %s: single-instance lock: %v", e.id, err)
		return true // can't tell; drive it rather than leave it dark
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if e.gone {
		windows.CloseHandle(h)
		return false
	}
	e.lock = h
	return true
}

// run builds the screen's App and starts its link and render loop.
func (m *screenManager) run(ctx context.Context, e *extraScreen) error {
	suffix := fmt.Sprintf("-%04X-%04X", e.model.VID, e.model.PID)
	roaming, _ := roamingDir() // main checked it
	dir := filepath.Join(roaming, "Phosphor"+suffix)
	be := panel.Select(m.raw, e.model.VID, e.model.PID)
	plat := winPlatform{backend: be, auto: m.auto, setup: m.setup, conflicts: &conflictCache{}}
	link := panel.NewLink(be, panel.Options{})
	a, err := app.New(dir, link, m.hub, m.fonts, plat)
	if err != nil {
		return err
	}
	lhm := m.main.Config().LHMPath
	if c := a.Config(); c.Brand == "" || c.LHMPath != lhm {
		_, _ = a.UpdateConfig(func(c *app.Config) {
			if c.Brand == "" {
				c.Brand = e.model.Vendor // known already: skip the first-run picker
			}
			c.LHMPath = lhm
		})
	}
	_ = lowpriv.AsUser(func() error { return os.Remove(filepath.Join(dir, "ui.url")) }) // older builds left the address where any program could read it
	// Registered under the lock drop takes, so a removal that came in while
	// the App was loading can't be followed by a late AddDisplay.
	m.mu.Lock()
	if e.gone {
		m.mu.Unlock()
		return errScreenGone
	}
	e.app, e.link = a, link
	// Starting the old -device shortcut now brings up this window.
	e.url = writeUIURL(suffix, m.srv.URL)
	m.srv.AddDisplay(e.id, e.model.Name, a)
	m.mu.Unlock()
	safeGo("panel link "+e.id, func() { link.Run(ctx) })
	safeGo("render loop "+e.id, func() { a.Run(ctx) })
	logx.Info("driving extra screen %s (%s)", e.id, e.model)
	return nil
}

// drop stops a screen and forgets it for this run.
func (m *screenManager) drop(e *extraScreen) {
	e.cancel()
	m.mu.Lock()
	e.gone = true
	m.srv.RemoveDisplay(e.id)
	for i, x := range m.extras {
		if x == e {
			m.extras = append(m.extras[:i:i], m.extras[i+1:]...)
			break
		}
	}
	if e.lock != 0 {
		windows.CloseHandle(e.lock)
		e.lock = 0
	}
	if e.url != "" {
		_ = os.Remove(e.url)
		e.url = ""
	}
	m.candAt = time.Time{}
	m.mu.Unlock()
}

// forgetURLs removes the address files on exit: the token in them dies with
// this process.
func (m *screenManager) forgetURLs() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.extras {
		if e.url != "" {
			_ = os.Remove(e.url)
			e.url = ""
		}
	}
}

// remember adds (or, with keep false, removes) a screen in the saved list.
// The list is edited in place rather than rebuilt from the running screens,
// so one that failed to start this time is still there at the next launch.
func (m *screenManager) remember(id string, keep bool) error {
	_, err := m.main.UpdateConfig(func(c *app.Config) {
		ids := c.ExtraScreens[:0:0]
		for _, x := range c.ExtraScreens {
			if x != id {
				ids = append(ids, x)
			}
		}
		if keep {
			ids = append(ids, id)
		}
		c.ExtraScreens = ids
	})
	return err
}

// Add implements app.ScreenManager.
func (m *screenManager) Add(id string) error {
	if v, p, ok := parseScreenID(id); ok {
		if mv, mp, mok := panel.ParseUSBID(m.mainLink.Status().Device); mok && mv == v && mp == p {
			return fmt.Errorf("%s is the main screen already (two screens with the same USB id aren't supported yet)", screenID(v, p))
		}
	}
	if err := m.start(id, false); err != nil {
		return err
	}
	v, p, _ := parseScreenID(id) // start accepted it
	if err := m.remember(screenID(v, p), true); err != nil {
		m.stop(screenID(v, p))
		return fmt.Errorf("couldn't save the screen list, so the screen wasn't added: %w", err)
	}
	dropLegacyTask(v, p)
	return nil
}

// Remove implements app.ScreenManager.
func (m *screenManager) Remove(id string) error {
	id = strings.ToUpper(strings.TrimSpace(id))
	if !m.stop(id) {
		return fmt.Errorf("%s isn't one of your screens", id)
	}
	logx.Info("stopped driving extra screen %s (its settings and themes are kept)", id)
	if err := m.remember(id, false); err != nil {
		return fmt.Errorf("stopped the screen, but couldn't save the screen list (it will be back at the next start): %w", err)
	}
	return nil
}

// stop drops the screen with this id, if there is one.
func (m *screenManager) stop(id string) bool {
	m.mu.Lock()
	var found *extraScreen
	for _, e := range m.extras {
		if e.id == id {
			found = e
		}
	}
	m.mu.Unlock()
	if found == nil {
		return false
	}
	m.drop(found)
	return true
}

// Candidates implements app.ScreenManager: supported screens that are
// plugged in and that nothing here drives.
func (m *screenManager) Candidates() []app.ScreenCandidate {
	m.mu.Lock()
	if time.Since(m.candAt) < 3*time.Second {
		c := m.cands
		m.mu.Unlock()
		return c
	}
	m.mu.Unlock()

	refs, _ := m.raw.Find()
	mainV, mainP, mainKnown := panel.ParseUSBID(m.mainLink.Status().Device)
	_, _, mainConnected := m.mainLink.Profile()
	out := []app.ScreenCandidate{}
	seen := map[string]bool{}
	for _, r := range refs {
		if r.Model == nil || m.claimed(r.Model) {
			continue
		}
		id := screenID(r.Model.VID, r.Model.PID)
		if seen[id] {
			continue
		}
		seen[id] = true
		if !r.Model.OptIn {
			// The main screen takes the first such device it finds; only one
			// it has passed over is free to add.
			if !mainConnected || !mainKnown || (r.Model.VID == mainV && r.Model.PID == mainP) {
				continue
			}
		}
		out = append(out, app.ScreenCandidate{ID: id, Name: r.Model.String()})
	}
	m.mu.Lock()
	m.cands, m.candAt = out, time.Now()
	m.mu.Unlock()
	return out
}
