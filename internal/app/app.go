// Package app wires the panel link, sensors, renderer and UI together.
package app

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Expos-AI/phosphor/internal/logx"
	"github.com/Expos-AI/phosphor/internal/panel"
	"github.com/Expos-AI/phosphor/internal/render"
	"github.com/Expos-AI/phosphor/internal/sensors"
)

const Version = "1.6.0"

// Platform is the OS-specific glue the app needs.
type Platform interface {
	IsAdmin() bool
	ConflictingProcesses() []string // e.g. TRCC.exe still running
	CloseConflicting() error
	Autostart() bool
	SetAutostart(on bool) error
	OpenPath(path string) error
}

type App struct {
	DataDir   string
	ThemesDir string

	Link     *panel.Link
	Sensors  *sensors.Hub
	Renderer *render.Renderer // the panel
	editR    *render.Renderer // the editor's live preview
	thumbR   *render.Renderer // gallery thumbnails (no video decoding)
	Fonts    *render.Fonts
	Plat     Platform
	cfg      *configStore
	// Weather is refreshed when its settings change (nil = no weather).
	Weather interface{ Refresh() }

	mu         sync.Mutex
	themes     map[string]*render.Theme
	carIdx     int
	carSince   time.Time
	shownName  string
	splashAt   time.Time // when the panel (re)connected: play the boot animation
	splashMan  bool      // started from the "Play it" button (ignores the setting)
	lastSplash time.Time
	wake       chan struct{}

	ffMu   sync.Mutex
	ffPath string
	ffHint string
	ffAt   time.Time

	blocking  string // vendor app holding the screen, if any
	suspects  string // RGB suites running that might hold the screen
	lastCrash string // trace from a crash in the previous run ("" = none)

	// Power and session state, set from the Windows message loop.
	displayOff bool // monitors are off (or Modern Standby)
	locked     bool // the session is locked
	suspending bool // the PC is about to sleep
	suspendAt  time.Time
	previewAt  time.Time // when the UI last asked for the preview
	previewBuf *image.RGBA

	loopStats LoopStats
	wakes     atomic.Uint64 // counts Wake calls: any change the loop must draw
}

// LoopStats describe the render loop, for Diagnostics.
type LoopStats struct {
	Frames    uint64  `json:"frames"`    // frames drawn since start
	Skipped   uint64  `json:"skipped"`   // frames not drawn because nothing changed
	LastMs    float64 `json:"lastMs"`    // draw + encode time of the last frame
	AvgMs     float64 `json:"avgMs"`     // moving average
	MaxMs     float64 `json:"maxMs"`     // worst since start
	TargetFPS int     `json:"targetFps"` // rate the loop is aiming for now
	Mode      string  `json:"mode"`      // "normal", "locked (1 fps)", "screen off", ...
	PayloadKB float64 `json:"payloadKb"` // last encoded frame size
}

// SetLastCrash records that the previous run crashed.
func (a *App) SetLastCrash(trace string) {
	a.mu.Lock()
	a.lastCrash = trace
	if a.lastCrash == "" {
		a.lastCrash = "(no trace was captured)"
	}
	a.mu.Unlock()
}

// LastCrash returns the previous run's crash trace, if any.
func (a *App) LastCrash() string { a.mu.Lock(); defer a.mu.Unlock(); return a.lastCrash }

// DismissCrash forgets the previous crash.
func (a *App) DismissCrash() { a.mu.Lock(); a.lastCrash = ""; a.mu.Unlock() }

func New(dataDir string, link *panel.Link, hub *sensors.Hub, fonts *render.Fonts, plat Platform) (*App, error) {
	a := &App{
		DataDir: dataDir, ThemesDir: filepath.Join(dataDir, "themes"),
		Link: link, Sensors: hub, Fonts: fonts, Renderer: render.NewRenderer(fonts), Plat: plat,
		editR: render.NewRenderer(fonts), thumbR: render.NewRenderer(fonts),
		cfg:  loadConfig(filepath.Join(dataDir, "config.json")),
		wake: make(chan struct{}, 1),
	}
	if err := a.installPresets(); err != nil {
		return nil, err
	}
	if err := a.reloadThemes(); err != nil {
		return nil, err
	}
	a.applyLinkOptions(a.cfg.Get())
	link.SetBlocked(a.blocker)
	link.SetSuspects(a.Suspects)
	link.OnConnect(func(p panel.Profile) {
		a.mu.Lock()
		// Play the boot animation on the first connect, not on every quick
		// automatic reconnect.
		if a.lastSplash.IsZero() || time.Since(a.lastSplash) > 10*time.Minute {
			a.splashAt, a.splashMan = time.Now(), false
			a.lastSplash = time.Now()
		}
		a.mu.Unlock()
		a.Wake()
	})
	return a, nil
}

func (a *App) Config() Config { return a.cfg.Get() }

func (a *App) UpdateConfig(f func(*Config)) (Config, error) {
	old := a.cfg.Get()
	c, err := a.cfg.Update(f)
	if a.Weather != nil && (old.WeatherOn != c.WeatherOn || old.WeatherPlace != c.WeatherPlace) {
		a.Weather.Refresh()
	}
	a.applyLinkOptions(c)
	a.Wake()
	return c, err
}

func (a *App) applyLinkOptions(c Config) {
	a.Link.SetAllowDeviceReset(c.AllowDeviceReset && a.Plat.IsAdmin())
	if c.HealthCheck {
		a.Link.SetHealthInterval(5 * time.Minute)
	} else {
		a.Link.SetHealthInterval(0)
	}
}

// PlaySplash replays the boot animation on the panel.
func (a *App) PlaySplash() {
	a.mu.Lock()
	a.splashAt, a.splashMan = time.Now(), true
	a.mu.Unlock()
	a.Wake()
}

// Wake makes the render loop draw a frame now.
func (a *App) Wake() {
	a.wakes.Add(1)
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

func (a *App) installPresets() error {
	if err := os.MkdirAll(a.ThemesDir, 0o755); err != nil {
		return err
	}
	// Install any built-in theme the user doesn't have yet (new ones arrive
	// with updates); existing folders are never overwritten here.
	marker := filepath.Join(a.DataDir, ".presets-installed")
	if b, err := os.ReadFile(marker); err == nil && string(b) == Version {
		return nil
	}
	for _, t := range render.Presets() {
		t.Dir = filepath.Join(a.ThemesDir, t.Name)
		if _, err := os.Stat(t.Dir); err == nil {
			continue
		}
		if err := t.Save(); err != nil {
			return err
		}
	}
	return os.WriteFile(marker, []byte(Version), 0o644)
}

// RestorePresets rewrites every built-in theme to its original state (user
// themes with other names are untouched).
func (a *App) RestorePresets() error {
	for _, t := range render.Presets() {
		t.Dir = filepath.Join(a.ThemesDir, t.Name)
		if err := t.Save(); err != nil {
			return err
		}
	}
	logx.Info("built-in themes restored")
	return a.reloadThemes()
}

func (a *App) reloadThemes() error {
	entries, err := os.ReadDir(a.ThemesDir)
	if err != nil {
		return err
	}
	m := map[string]*render.Theme{}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		t, err := render.Load(filepath.Join(a.ThemesDir, e.Name()))
		if err != nil {
			logx.Warn("theme %q skipped: %v", e.Name(), err)
			continue
		}
		t.Name = e.Name() // the folder name is the identity
		m[e.Name()] = t
	}
	a.mu.Lock()
	a.themes = m
	a.mu.Unlock()
	return nil
}

// ThemeNames lists themes alphabetically.
func (a *App) ThemeNames() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]string, 0, len(a.themes))
	for n := range a.themes {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func (a *App) Theme(name string) (*render.Theme, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	t, ok := a.themes[name]
	if !ok {
		return nil, false
	}
	return t.Clone(), true
}

var badName = regexp.MustCompile(`[<>:"/\\|?*\x00-\x1f]`)

func cleanName(n string) (string, error) {
	n = strings.TrimSpace(badName.ReplaceAllString(n, ""))
	n = strings.Trim(n, ". ")
	if n == "" || len(n) > 60 {
		return "", fmt.Errorf("invalid theme name")
	}
	return n, nil
}

// SaveTheme stores t under name (creating it if new).
func (a *App) SaveTheme(name string, t *render.Theme) error {
	name, err := cleanName(name)
	if err != nil {
		return err
	}
	t.Name = name
	t.Dir = filepath.Join(a.ThemesDir, name)
	t.Normalize()
	if err := t.Save(); err != nil {
		return err
	}
	a.mu.Lock()
	a.themes[name] = t.Clone()
	a.mu.Unlock()
	a.Wake()
	return nil
}

// CopyTheme duplicates from into a new theme called name (media included).
func (a *App) CopyTheme(from, name string) (string, error) {
	name, err := cleanName(name)
	if err != nil {
		return "", err
	}
	if _, exists := a.Theme(name); exists {
		return "", fmt.Errorf("a theme called %q already exists", name)
	}
	var t *render.Theme
	if src, ok := a.Theme(from); ok {
		t = src
		if err := copyDir(src.Dir, filepath.Join(a.ThemesDir, name)); err != nil {
			return "", err
		}
	} else {
		t = &render.Theme{Width: 480, Height: 480}
	}
	return name, a.SaveTheme(name, t)
}

func (a *App) DeleteTheme(name string) error {
	t, ok := a.Theme(name)
	if !ok {
		return fmt.Errorf("no such theme")
	}
	if len(a.ThemeNames()) <= 1 {
		return fmt.Errorf("can't delete the last theme")
	}
	if err := os.RemoveAll(t.Dir); err != nil {
		return err
	}
	a.mu.Lock()
	delete(a.themes, name)
	a.mu.Unlock()
	if a.Config().ActiveTheme == name {
		_, _ = a.UpdateConfig(func(c *Config) { c.ActiveTheme = a.ThemeNames()[0] })
	}
	return nil
}

func (a *App) RenameTheme(from, to string) error {
	to, err := cleanName(to)
	if err != nil {
		return err
	}
	t, ok := a.Theme(from)
	if !ok {
		return fmt.Errorf("no such theme")
	}
	if _, exists := a.Theme(to); exists {
		return fmt.Errorf("a theme called %q already exists", to)
	}
	if err := os.Rename(t.Dir, filepath.Join(a.ThemesDir, to)); err != nil {
		return err
	}
	if err := a.reloadThemes(); err != nil {
		return err
	}
	_, err = a.UpdateConfig(func(c *Config) {
		if c.ActiveTheme == from {
			c.ActiveTheme = to
		}
		for i, n := range c.CarouselThemes {
			if n == from {
				c.CarouselThemes[i] = to
			}
		}
	})
	return err
}

// currentTheme picks the theme to show now (active, or the carousel's turn).
func (a *App) currentTheme(cfg Config) *render.Theme {
	a.mu.Lock()
	defer a.mu.Unlock()
	name := cfg.ActiveTheme
	if cfg.Carousel {
		var list []string
		for _, n := range cfg.CarouselThemes {
			if _, ok := a.themes[n]; ok {
				list = append(list, n)
			}
		}
		if len(list) > 0 {
			if time.Since(a.carSince) >= time.Duration(cfg.CarouselSeconds)*time.Second {
				a.carIdx = (a.carIdx + 1) % len(list)
				a.carSince = time.Now()
			}
			name = list[a.carIdx%len(list)]
		}
	}
	t, ok := a.themes[name]
	if !ok {
		for _, n := range []string{"Dual Rings"} {
			if t, ok = a.themes[n]; ok {
				break
			}
		}
		if !ok {
			for _, x := range a.themes {
				t = x
				break
			}
		}
	}
	if t == nil {
		t = &render.Theme{Name: "(empty)", Width: 480, Height: 480}
		t.Normalize()
	}
	a.shownName = t.Name
	return t
}

// ShownTheme is the name currently on the panel (differs from the active
// theme while the carousel runs).
func (a *App) ShownTheme() string { a.mu.Lock(); defer a.mu.Unlock(); return a.shownName }

// previewProfile is the size and shape to draw at when no screen is
// connected, from the brand/screen the user picked.
func previewProfile(cfg Config) panel.Profile {
	if sc, ok := panel.ScreenByID(cfg.Screen); ok {
		return sc.Profile()
	}
	if cfg.Brand != "" && cfg.Brand != "Thermalright" {
		return panel.DefaultScreen(cfg.Brand).Profile()
	}
	return panel.ProfileFor(6, 0)
}

// ScreenProfile is what the app draws for: the connected screen, or the
// picked one.
func (a *App) ScreenProfile() (panel.Profile, bool) {
	if p, _, ok := a.Link.Profile(); ok {
		return p, true
	}
	return previewProfile(a.Config()), false
}

func (a *App) renderCtx(cfg Config) render.Context {
	return render.Context{
		Value:      a.Sensors.Get,
		Fahrenheit: cfg.Fahrenheit,
		VideoFPS:   cfg.VideoFPS,
		FFmpeg:     a.ffmpeg(cfg.FFmpegPath),
		Clock:      cfg.ClockFormat,
		NoSmooth:   !cfg.SmoothValues,
	}
}

// ffmpeg caches the ffmpeg lookup (it scans PATH) for a few seconds.
func (a *App) ffmpeg(hint string) string {
	a.ffMu.Lock()
	defer a.ffMu.Unlock()
	if hint != a.ffHint || time.Since(a.ffAt) > 10*time.Second {
		a.ffPath, a.ffHint, a.ffAt = render.FFmpegPath(hint), hint, time.Now()
	}
	return a.ffPath
}

// RenderThumb draws a theme for the gallery (videos show a placeholder).
func (a *App) RenderThumb(t *render.Theme, w, h int) *image.RGBA {
	c := a.renderCtx(a.Config())
	c.FFmpeg = ""
	if p, _ := a.ScreenProfile(); p.Round {
		c.Round = true
	}
	return a.thumbR.Render(t, w, h, c)
}

// RenderEdit draws the theme being edited, at the panel's canvas size.
func (a *App) RenderEdit(t *render.Theme) (*image.RGBA, string) {
	cfg := a.Config()
	// The editor works in the theme's own design space so the drag handles
	// line up; the shape adaptation shows on the live preview.
	c := a.renderCtx(cfg)
	c.Raw = true
	img := a.editR.Render(t, t.Width, t.Height, c)
	return img, a.editR.MediaError()
}

// StopEditPreview releases the editor renderer's video decoder.
func (a *App) StopEditPreview() { a.editR.Close() }

// Boxes measures a theme's widgets for the editor.
func (a *App) Boxes(t *render.Theme) []render.Box {
	return a.Renderer.Boxes(t, a.renderCtx(a.Config()))
}

// Preview returns a copy of the latest frame as the user sees it (before
// wire rotation). While nobody asks for it (UI closed) the loop stops
// keeping it up to date.
func (a *App) Preview() *image.RGBA {
	a.mu.Lock()
	defer a.mu.Unlock()
	stale := time.Since(a.previewAt) > 3*time.Second
	a.previewAt = time.Now()
	if stale {
		a.Wake() // the copy below may be old; the next frame refreshes it
	}
	if a.previewBuf == nil {
		return nil
	}
	return cloneRGBA(a.previewBuf)
}

// previewWanted reports whether the UI has looked at the preview recently.
func (a *App) previewWanted() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return time.Since(a.previewAt) < 3*time.Second
}

// SetDisplayOff records whether Windows turned the monitors off (also what
// Modern Standby looks like from here).
func (a *App) SetDisplayOff(off bool) {
	a.mu.Lock()
	changed := a.displayOff != off
	a.displayOff = off
	a.mu.Unlock()
	if changed {
		logx.Info("display %s", map[bool]string{true: "off: blanking the cooler screen", false: "on: resuming"}[off && a.Config().ScreenOffWithDisplay])
		a.Wake()
	}
}

// SetLocked records whether the session is locked. Locked, the screen keeps
// showing the theme but at 1 frame per second.
func (a *App) SetLocked(locked bool) {
	a.mu.Lock()
	a.locked = locked
	a.mu.Unlock()
	a.Wake()
}

// BlankForSleep draws a black frame and waits (up to timeout) until the
// screen has received it, so the cooler doesn't sit on a frozen frame while
// the PC sleeps. Resume clears it.
func (a *App) BlankForSleep(timeout time.Duration) {
	if !a.Config().ScreenOffWithDisplay {
		return
	}
	before := a.Link.Stats().FramesSent
	a.mu.Lock()
	a.suspending, a.suspendAt = true, time.Now()
	a.mu.Unlock()
	if _, _, connected := a.Link.Profile(); !connected {
		return
	}
	a.Wake()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if a.Link.Stats().FramesSent > before+1 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Resumed clears the sleep blanking.
func (a *App) Resumed() {
	a.mu.Lock()
	a.suspending = false
	a.mu.Unlock()
	a.Wake()
}

// Stats returns the render loop numbers.
func (a *App) LoopStats() LoopStats { a.mu.Lock(); defer a.mu.Unlock(); return a.loopStats }

// Suspects names RGB programs that are running and might hold the screen.
func (a *App) Suspects() string { a.mu.Lock(); defer a.mu.Unlock(); return a.suspects }

// effectiveBrightness applies night mode.
func effectiveBrightness(c Config, now time.Time) int {
	if !c.NightMode {
		return c.Brightness
	}
	s, e := parseHM(c.NightStart), parseHM(c.NightEnd)
	m := now.Hour()*60 + now.Minute()
	in := false
	if s <= e {
		in = m >= s && m < e
	} else {
		in = m >= s || m < e
	}
	if in {
		return min(c.Brightness, c.NightBrightness)
	}
	return c.Brightness
}

func parseHM(s string) int {
	var h, m int
	fmt.Sscanf(s, "%d:%d", &h, &m)
	return (h%24)*60 + m%60
}

// Run is the render loop: draw, encode for the connected panel, submit.
// blocker names the program holding the screen, as last seen by
// watchConflicts ("" when none).
func (a *App) blocker() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.blocking
}

var trccNames = map[string]bool{"trcc.exe": true, "usblcdnew.exe": true, "usblcd.exe": true}

// watchConflicts notices the vendor's own app holding the screen and, for
// TRCC, closes it (unless the user turned that off).
func (a *App) watchConflicts(ctx context.Context) {
	t := time.NewTicker(3 * time.Second)
	defer t.Stop()
	for {
		names := a.Plat.ConflictingProcesses()
		if len(names) > 0 && a.Config().CloseTRCC {
			allTRCC := true
			for _, n := range names {
				allTRCC = allTRCC && trccNames[strings.ToLower(n)]
			}
			if allTRCC {
				logx.Warn("%s started; closing it so it doesn't fight Phosphor for the screen", strings.Join(names, ", "))
				if err := a.Plat.CloseConflicting(); err != nil {
					logx.Warn("could not close TRCC: %v", err)
				} else {
					names = nil
				}
			}
		}
		var sus []string
		if rp, ok := a.Plat.(interface{ RGBSoftware() []string }); ok {
			sus = rp.RGBSoftware()
		}
		a.mu.Lock()
		a.blocking = strings.Join(names, ", ")
		a.suspects = strings.Join(sus, ", ")
		a.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// frameBufs are the render loop's reusable buffers. Steady-state streaming
// draws, rotates, encodes and hands off frames without allocating new
// images; only transitions and the boot animation allocate, and only while
// they play.
type frameBufs struct {
	canvas, last, trans, vivid, wire *image.RGBA
	payload                          []byte
	jpeg                             bytes.Buffer
}

// ensure returns img if it is w x h, else a new w x h image.
func ensure(img *image.RGBA, w, h int) *image.RGBA {
	if img != nil && img.Rect.Dx() == w && img.Rect.Dy() == h {
		return img
	}
	return image.NewRGBA(image.Rect(0, 0, w, h))
}

// copyInto copies src into dst (reallocated if the size differs).
func copyInto(dst, src *image.RGBA) *image.RGBA {
	dst = ensure(dst, src.Rect.Dx(), src.Rect.Dy())
	if src.Stride == dst.Stride {
		copy(dst.Pix, src.Pix)
		return dst
	}
	w := src.Rect.Dx() * 4
	for y := 0; y < src.Rect.Dy(); y++ {
		copy(dst.Pix[y*dst.Stride:y*dst.Stride+w], src.Pix[y*src.Stride:y*src.Stride+w])
	}
	return dst
}

// encode turns img into the panel's wire format, reusing fb's buffers.
func (fb *frameBufs) encode(img *image.RGBA, prof panel.Profile, quality int) ([]byte, error) {
	switch prof.Format {
	case panel.FormatJPEG:
		fb.jpeg.Reset()
		return render.EncodeJPEGInto(&fb.jpeg, img, quality, panel.MaxFrameBytes)
	case panel.FormatRGBX:
		fb.payload = render.EncodeRGBXInto(fb.payload, img)
	case panel.FormatQ565:
		fb.payload = render.EncodeQ565Into(fb.payload, img)
	default:
		fb.payload = render.EncodeRGB565Into(fb.payload, img, prof.BigEndian)
	}
	return fb.payload, nil
}

func (a *App) Run(ctx context.Context) {
	go a.watchConflicts(ctx)
	defer a.Renderer.Close()
	defer a.editR.Close()
	timer := time.NewTimer(0)
	defer timer.Stop()
	lastErr := ""
	var lastTheme string
	var fb frameBufs
	var transFrom *image.RGBA
	var haveLast bool
	var transAt time.Time
	const transDur = 750 * time.Millisecond
	blankGen := uint64(0) // connection generation the black frame was sent for
	blanked := false
	// When nothing on the screen can have changed (same theme, no new sensor
	// values, same second, no settings change, nothing animating), the frame
	// is not redrawn at all: a static theme costs about one draw per second
	// whatever the refresh rate is set to.
	type frameKey struct {
		theme         string
		sensors, wake uint64
		sec           int64
		gen           uint64
		w, h          int
	}
	var lastKey frameKey
	lastMoving := true
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-a.wake:
		}
		start := time.Now()
		cfg := a.Config()
		prof, gen, connected := a.Link.Profile()
		if !connected {
			prof = previewProfile(cfg)
		}
		w, h := prof.CanvasSize(cfg.Orientation)

		a.mu.Lock()
		if a.suspending && time.Since(a.suspendAt) > time.Minute {
			// Sleep was cancelled (no resume message comes then); don't stay black.
			a.suspending = false
		}
		off := (a.displayOff || a.suspending) && cfg.ScreenOffWithDisplay
		locked := a.locked
		a.mu.Unlock()

		// Monitors off, Modern Standby or about to sleep: send one black
		// frame and stop drawing. The link's keepalive keeps repeating it
		// (Thermalright controllers fall back to their logo without frames).
		if off {
			if !blanked {
				a.Renderer.Close() // stop video decoding while nobody can see it
				blanked = true
			}
			if connected && blankGen != gen {
				fb.canvas = ensure(fb.canvas, w, h)
				clear(fb.canvas.Pix)
				for i := 3; i < len(fb.canvas.Pix); i += 4 {
					fb.canvas.Pix[i] = 255 // opaque black
				}
				fb.wire = render.RotateInto(fb.wire, fb.canvas, prof.WireAngle(cfg.Orientation))
				if payload, err := fb.encode(fb.wire, prof, cfg.Quality); err == nil {
					a.Link.Submit(payload, gen)
					blankGen = gen
				}
			}
			a.setLoopStats(start, 0, "screen off (monitors asleep)", -1)
			timer.Reset(5 * time.Second)
			continue
		}
		if blanked {
			blanked, blankGen = false, 0
			haveLast, transFrom = false, nil
		}

		t := a.currentTheme(cfg)
		a.mu.Lock()
		splashing := !a.splashAt.IsZero() && (cfg.Splash || a.splashMan)
		a.mu.Unlock()
		key := frameKey{t.Name, a.Sensors.Version(), a.wakes.Load(), start.Unix(), gen, w, h}
		static := !lastMoving && !t.Animated() && transFrom == nil && !splashing && haveLast
		switch t.Background.Kind {
		case "gif", "video", "screen":
			static = false
		}
		if static && key == lastKey {
			fps := cfg.FPS
			if locked {
				fps = 1
			}
			a.setLoopStats(start, fps, "idle (nothing changed)", -1)
			timer.Reset(time.Second / time.Duration(fps))
			continue
		}
		lastKey = key
		rc := a.renderCtx(cfg)
		rc.Round = prof.Round
		fb.canvas = ensure(fb.canvas, w, h)
		a.Renderer.RenderTo(fb.canvas, t, rc)
		img := fb.canvas
		moving := a.Renderer.Busy()

		// Theme changes (manual or carousel) play a transition.
		if t.Name != lastTheme && haveLast && cfg.Transition != "none" {
			fb.trans = copyInto(fb.trans, fb.last)
			transFrom, transAt = fb.trans, start
		}
		lastTheme = t.Name
		if transFrom != nil {
			p := float64(start.Sub(transAt)) / float64(transDur)
			if p >= 1 || transFrom.Rect != img.Rect {
				transFrom = nil
			} else {
				img = render.Transition(cfg.Transition, transFrom, img, p, transAt.UnixNano())
				moving = true
			}
		}
		// Boot animation when the panel connects, then fade into the theme.
		a.mu.Lock()
		splashAt, splashMan := a.splashAt, a.splashMan
		a.mu.Unlock()
		if (cfg.Splash || splashMan) && !splashAt.IsZero() {
			sp := float64(start.Sub(splashAt)) / float64(render.SplashDuration)
			if sp < 1 {
				img = a.Renderer.Splash(w, h, sp, Version)
				moving = true
			} else {
				a.mu.Lock()
				a.splashAt, a.splashMan = time.Time{}, false
				a.mu.Unlock()
				transFrom, transAt = a.Renderer.Splash(w, h, 1, Version), start
				moving = true
			}
		}
		fb.last = copyInto(fb.last, img)
		haveLast = true
		if cfg.Vivid > 0 {
			fb.vivid = copyInto(fb.vivid, img)
			render.Vivid(fb.vivid, cfg.Vivid)
			img = fb.vivid
		}
		wanted := a.previewWanted()
		if wanted || !connected {
			a.mu.Lock()
			a.previewBuf = copyInto(a.previewBuf, img)
			a.mu.Unlock()
		}

		payloadKB := 0.0
		if connected {
			fb.wire = render.RotateInto(fb.wire, img, prof.WireAngle(cfg.Orientation))
			render.Brightness(fb.wire, effectiveBrightness(cfg, start))
			payload, err := fb.encode(fb.wire, prof, cfg.Quality)
			if err != nil {
				if e := err.Error(); e != lastErr {
					logx.Error("encode: %v", err)
					lastErr = e
				}
			} else {
				a.Link.Submit(payload, gen) // copies; fb's buffers are free again
				payloadKB = float64(len(payload)) / 1024
			}
		}

		fps := cfg.FPS
		switch t.Background.Kind {
		case "gif", "video", "screen":
			fps = max(fps, cfg.VideoFPS)
		}
		if t.Animated() { // flowing gradients, scrolling grids, seconds
			fps = max(fps, min(cfg.VideoFPS, 20))
		}
		if moving { // easing values, alerts pulsing, transitions, splash
			fps = max(fps, min(cfg.VideoFPS, 24))
		}
		mode := "normal"
		switch {
		case locked:
			// Locked: keep showing the theme, at 1 frame per second.
			fps, mode = 1, "locked (1 fps)"
		case !connected && !wanted:
			// No screen and no window open: nothing to show, idle along.
			fps, mode = 1, "idle (no screen, window closed)"
		}
		lastMoving = moving
		a.setLoopStats(start, fps, mode, payloadKB)
		next := time.Second/time.Duration(fps) - time.Since(start)
		if next < 5*time.Millisecond {
			next = 5 * time.Millisecond
		}
		timer.Reset(next)
	}
}

func (a *App) setLoopStats(start time.Time, fps int, mode string, kb float64) {
	ms := float64(time.Since(start).Microseconds()) / 1000
	a.mu.Lock()
	s := &a.loopStats
	s.TargetFPS, s.Mode = fps, mode
	if kb < 0 { // frame skipped: nothing was drawn
		s.Skipped++
		a.mu.Unlock()
		return
	}
	s.Frames++
	s.LastMs = ms
	if s.AvgMs == 0 {
		s.AvgMs = ms
	} else {
		s.AvgMs = s.AvgMs*0.95 + ms*0.05
	}
	s.MaxMs = max(s.MaxMs, ms)
	s.PayloadKB = kb
	a.mu.Unlock()
}

func cloneRGBA(src *image.RGBA) *image.RGBA {
	dst := image.NewRGBA(src.Rect)
	copy(dst.Pix, src.Pix)
	return dst
}

func copyDir(src, dst string) error {
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(src, e.Name()))
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dst, e.Name()), b, 0o644); err != nil {
			return err
		}
	}
	return nil
}
