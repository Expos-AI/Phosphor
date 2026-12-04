// Package app wires the panel link, sensors, renderer and UI together.
package app

import (
	"context"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Expos-AI/phosphor/internal/logx"
	"github.com/Expos-AI/phosphor/internal/panel"
	"github.com/Expos-AI/phosphor/internal/render"
	"github.com/Expos-AI/phosphor/internal/sensors"
)

const Version = "1.4.4"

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

	mu         sync.Mutex
	themes     map[string]*render.Theme
	preview    *image.RGBA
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
	lastCrash string // trace from a crash in the previous run ("" = none)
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
	c, err := a.cfg.Update(f)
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

// Preview returns the latest frame as the user sees it (before wire rotation).
func (a *App) Preview() *image.RGBA { a.mu.Lock(); defer a.mu.Unlock(); return a.preview }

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
		a.mu.Lock()
		a.blocking = strings.Join(names, ", ")
		a.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (a *App) Run(ctx context.Context) {
	go a.watchConflicts(ctx)
	defer a.Renderer.Close()
	defer a.editR.Close()
	timer := time.NewTimer(0)
	defer timer.Stop()
	lastErr := ""
	var lastTheme string
	var lastFrame, transFrom *image.RGBA
	var transAt time.Time
	const transDur = 750 * time.Millisecond
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-a.wake:
		}
		start := time.Now()
		cfg := a.Config()
		t := a.currentTheme(cfg)
		prof, gen, connected := a.Link.Profile()
		if !connected {
			prof = previewProfile(cfg)
		}
		w, h := prof.CanvasSize(cfg.Orientation)
		rc := a.renderCtx(cfg)
		rc.Round = prof.Round
		img := a.Renderer.Render(t, w, h, rc)
		moving := a.Renderer.Busy()

		// Theme changes (manual or carousel) play a transition.
		if t.Name != lastTheme && lastFrame != nil && cfg.Transition != "none" {
			transFrom, transAt = lastFrame, start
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
		lastFrame = img
		if cfg.Vivid > 0 {
			img = cloneRGBA(img)
			render.Vivid(img, cfg.Vivid)
		}
		a.mu.Lock()
		a.preview = img
		a.mu.Unlock()

		if connected {
			out := render.Rotate(cloneRGBA(img), prof.WireAngle(cfg.Orientation))
			render.Brightness(out, effectiveBrightness(cfg, start))
			var payload []byte
			var err error
			switch prof.Format {
			case panel.FormatJPEG:
				payload, err = render.EncodeJPEG(out, cfg.Quality, panel.MaxFrameBytes)
			case panel.FormatRGBX:
				payload = render.EncodeRGBX(out)
			case panel.FormatQ565:
				payload = render.EncodeQ565(out)
			default:
				payload = render.EncodeRGB565(out, prof.BigEndian)
			}
			if err != nil {
				if e := err.Error(); e != lastErr {
					logx.Error("encode: %v", err)
					lastErr = e
				}
			} else {
				a.Link.Submit(payload, gen)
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
		next := time.Second/time.Duration(fps) - time.Since(start)
		if next < 5*time.Millisecond {
			next = 5 * time.Millisecond
		}
		timer.Reset(next)
	}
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
