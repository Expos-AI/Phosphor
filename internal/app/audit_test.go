package app

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Expos-AI/phosphor/internal/panel"
	"github.com/Expos-AI/phosphor/internal/render"
	"github.com/Expos-AI/phosphor/internal/sensors"
)

func newTestApp(t *testing.T) *App {
	t.Helper()
	a, err := New(t.TempDir(), panel.NewLink(panel.NewFake(), panel.Options{}), sensors.NewHub(0, sensors.NewFake()), render.NewFonts(), testPlat{})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func newTestServer(t *testing.T, a *App) (*Server, string) {
	t.Helper()
	s, err := NewServer(a, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.ln.Close() })
	_, port, _ := net.SplitHostPort(s.ln.Addr().String())
	return s, "127.0.0.1:" + port
}

// A damaged config.json is kept as .bad and the app starts on defaults.
func TestConfigDamagedFileIsKept(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(p, []byte(`{"brightness": 40, "fps": `), 0o644); err != nil {
		t.Fatal(err)
	}
	s := loadConfig(p)
	if got, want := s.Get(), defaultConfig(); got.Brightness != want.Brightness || got.ActiveTheme != want.ActiveTheme {
		t.Errorf("damaged file: got brightness %d theme %q, want the defaults", got.Brightness, got.ActiveTheme)
	}
	if b, err := os.ReadFile(p + ".bad"); err != nil || !strings.Contains(string(b), `"brightness": 40`) {
		t.Errorf("config.json.bad: %q, %v", b, err)
	}
	// A wrong type in one field keeps the fields that could be read.
	if err := os.WriteFile(p, []byte(`{"brightness": 40, "fps": "fast"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if c := loadConfig(p).Get(); c.Brightness != 40 || c.FPS != defaultConfig().FPS {
		t.Errorf("wrong type: brightness %d fps %d", c.Brightness, c.FPS)
	}
}

// A config.json that can't be read is never replaced by defaults, and a
// failed save leaves the settings in memory as they were.
func TestConfigUnreadableIsNotOverwritten(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")
	if err := os.Mkdir(p, 0o755); err != nil { // reading a folder fails, and not with "not found"
		t.Fatal(err)
	}
	s := loadConfig(p)
	before := s.Get()
	if _, err := s.Update(func(c *Config) { c.Brightness = 7 }); err == nil {
		t.Fatal("Update overwrote a config.json it could not read")
	}
	if got := s.Get(); got.Brightness != before.Brightness {
		t.Errorf("failed save changed the settings in memory: %d", got.Brightness)
	}
	if st, err := os.Stat(p); err != nil || !st.IsDir() {
		t.Fatal("the unreadable config.json was replaced")
	}
	// Readable again: the file's settings are picked up before the change.
	os.Remove(p)
	if err := os.WriteFile(p, []byte(`{"quality": 55}`), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := s.Update(func(c *Config) { c.Brightness = 7 })
	if err != nil || c.Brightness != 7 || c.Quality != 55 {
		t.Fatalf("after the file became readable: %+v, %v", c, err)
	}
	if _, err := os.Stat(p + ".tmp"); err == nil {
		t.Error("temp file left behind")
	}
}

// Update hands out its own slices, like Get.
func TestConfigUpdateReturnsCopy(t *testing.T) {
	s := loadConfig(filepath.Join(t.TempDir(), "config.json"))
	mine := []string{"a", "b"}
	c, err := s.Update(func(c *Config) { c.CarouselThemes = mine })
	if err != nil {
		t.Fatal(err)
	}
	c.CarouselThemes[0], mine[1] = "x", "y"
	if got := s.Get().CarouselThemes; got[0] != "a" || got[1] != "b" {
		t.Errorf("the store shares its slice with a caller: %v", got)
	}
	// A save that fails keeps the old settings.
	s.path = filepath.Join(s.path, "sub", "config.json") // under a file: can't be created
	if _, err := s.Update(func(c *Config) { c.Brightness = 3 }); err == nil {
		t.Fatal("no error from a save that can't work")
	}
	if s.Get().Brightness == 3 {
		t.Error("failed save changed the settings in memory")
	}
}

func TestServerHeadersOriginAndMethods(t *testing.T) {
	a := newTestApp(t)
	s, host := newTestServer(t, a)
	h := s.handler()
	do := func(method, path, origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://"+host+path, nil)
		r.Header.Set("X-Token", s.Token)
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	for _, path := range []string{"/", "/app.js", "/api/state", "/api/nope", "/missing.txt"} {
		w := do(http.MethodGet, path, "")
		hd := w.Header()
		if hd.Get("X-Content-Type-Options") != "nosniff" || hd.Get("X-Frame-Options") != "DENY" ||
			hd.Get("Referrer-Policy") != "no-referrer" || !strings.Contains(hd.Get("Content-Security-Policy"), "script-src 'self'") {
			t.Errorf("%s: security headers missing: %v", path, hd)
		}
	}
	for _, path := range []string{"panel/reconnect", "panel/pause?on=1", "panel/restart", "conflicts/close", "panel/splash", "open", "report",
		"themes/Dual%20Rings/activate", "themes/Dual%20Rings/rename?to=X", "autostart?on=1", "themes-restore", "crash/dismiss"} {
		if w := do(http.MethodGet, "/api/"+path, ""); w.Code != http.StatusMethodNotAllowed {
			t.Errorf("GET %s: %d, want 405", path, w.Code)
		}
	}
	if a.Config().ActiveTheme == "X" || a.Link.Status().State == panel.StatePaused {
		t.Error("a GET changed something")
	}
	if w := do(http.MethodGet, "/api/show", ""); w.Code != 200 {
		t.Errorf("GET show: %d", w.Code)
	}
	own := "http://" + host
	for origin, want := range map[string]int{
		"": 200, own: 200, "http://localhost:" + strings.TrimPrefix(host, "127.0.0.1:"): 200,
		"http://127.0.0.1:1": 403, own + ".evil.example": 403, "http://127.0.0.1:" + "80@evil.example": 403, "null": 403,
	} {
		if w := do(http.MethodPost, "/api/panel/splash", origin); w.Code != want {
			t.Errorf("POST with Origin %q: %d, want %d", origin, w.Code, want)
		}
	}
}

func TestRecoverPanics(t *testing.T) {
	h := secHeaders(recoverPanics(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("boom") })))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/x?t=secret", nil))
	var out map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != 500 || out["error"] == "" {
		t.Fatalf("panic answer: %d %q", w.Code, w.Body.String())
	}
	if w.Header().Get("X-Frame-Options") != "DENY" {
		t.Error("no security headers on the 500")
	}
}

func TestThumbSize(t *testing.T) {
	for _, c := range []struct {
		size   int
		ar     float64
		w, h   int
		reason string
	}{
		{240, 1, 240, 240, "square"},
		{240, 0.25, 240, 60, "wide"},
		{480, 2048, 8, 1024, "1 x 2048 theme"},
		{480, 4, 256, 1024, "tall keeps its shape"},
		{240, 0.001, 240, 8, "very wide"},
	} {
		if w, h := thumbSize(c.size, c.ar); w != c.w || h != c.h {
			t.Errorf("%s: thumbSize(%d, %v) = %dx%d, want %dx%d", c.reason, c.size, c.ar, w, h, c.w, c.h)
		}
	}
}

// A theme that makes the renderer panic is skipped, not fatal.
func TestBrokenThemeIsSkipped(t *testing.T) {
	a := newTestApp(t)
	cfg := a.Config()
	th := a.currentTheme(cfg)
	if a.drawFrame(nil, th, a.renderCtx(cfg)) { // a nil canvas panics inside the renderer
		t.Fatal("drawFrame reported success after a panic")
	}
	if a.ThemeError() == "" || !strings.Contains(a.ThemeError(), th.Name) {
		t.Errorf("ThemeError = %q", a.ThemeError())
	}
	next := a.currentTheme(cfg)
	if next.Name == th.Name {
		t.Fatalf("the broken theme %q is still picked", th.Name)
	}
	if again := a.currentTheme(cfg); again.Name != next.Name {
		t.Errorf("fallback changes between frames: %q then %q", next.Name, again.Name)
	}
	// The renderer still works (its lock was released).
	if !a.drawFrame(ensure(nil, 64, 64), next, a.renderCtx(cfg)) {
		t.Fatal("renderer unusable after the panic")
	}
	// Every theme broken: the built-in empty one.
	for _, n := range a.ThemeNames() {
		a.markBroken(n, "x", nil)
	}
	if e := a.currentTheme(cfg); e.Name != "(empty)" {
		t.Errorf("with all themes broken got %q", e.Name)
	}
	// Saving a theme gives it another try.
	fixed, _ := a.Theme(th.Name)
	if err := a.SaveTheme(th.Name, fixed); err != nil {
		t.Fatal(err)
	}
	if got := a.currentTheme(cfg); got.Name != th.Name {
		t.Errorf("after saving: %q", got.Name)
	}
}

func TestDeleteThemeDownToLast(t *testing.T) {
	a := newTestApp(t)
	names := a.ThemeNames()
	for _, n := range names[:len(names)-1] {
		if err := a.DeleteTheme(n); err != nil {
			t.Fatalf("delete %q: %v", n, err)
		}
		if _, ok := a.Theme(a.Config().ActiveTheme); !ok {
			t.Fatalf("active theme %q doesn't exist after deleting %q", a.Config().ActiveTheme, n)
		}
	}
	last := names[len(names)-1]
	if err := a.DeleteTheme(last); err == nil {
		t.Fatal("deleted the last theme")
	}
	if _, err := os.Stat(filepath.Join(a.ThemesDir, last, "theme.json")); err != nil {
		t.Errorf("last theme's file: %v", err)
	}
}

// A copy that fails leaves no half-made folder.
func TestCopyThemeCleansUp(t *testing.T) {
	a := newTestApp(t)
	src := a.ThemeNames()[0]
	a.mu.Lock()
	a.themes[src].Dir = filepath.Join(a.ThemesDir, "gone") // source vanished
	a.mu.Unlock()
	if _, err := a.CopyTheme(src, "Copy"); err == nil {
		t.Fatal("copy of a missing folder worked")
	}
	if _, err := os.Stat(filepath.Join(a.ThemesDir, "Copy")); !os.IsNotExist(err) {
		t.Errorf("half-made folder left behind: %v", err)
	}
	if _, ok := a.Theme("Copy"); ok {
		t.Error("failed copy is listed")
	}
}

func TestUploadAndExport(t *testing.T) {
	a := newTestApp(t)
	s, host := newTestServer(t, a)
	h := s.handler()
	name := a.ThemeNames()[0]
	th, _ := a.Theme(name)
	upload := func(filename string, data []byte) (int, string) {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		fw, _ := mw.CreateFormFile("file", filename)
		fw.Write(data)
		mw.Close()
		r := httptest.NewRequest(http.MethodPost, "http://"+host+"/api/themes/"+strings.ReplaceAll(name, " ", "%20")+"/media", &body)
		r.Header.Set("X-Token", s.Token)
		r.Header.Set("Content-Type", mw.FormDataContentType())
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var out string
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	if code, got := upload("pic.png", []byte("first")); code != 200 || got != "pic.png" {
		t.Fatalf("upload: %d %q", code, got)
	}
	if code, got := upload("pic.png", []byte("second")); code != 200 || got != "pic.png" {
		t.Fatalf("replace: %d %q", code, got)
	}
	if b, _ := os.ReadFile(filepath.Join(th.Dir, "pic.png")); string(b) != "second" {
		t.Errorf("pic.png = %q", b)
	}
	for _, bad := range []string{"CON.png", "nul.txt.png", "com1.png"} {
		if code, got := upload(bad, []byte("x")); code != 200 || got != "media.png" {
			t.Errorf("upload %q: %d saved as %q, want media.png", bad, code, got)
		}
	}
	entries, _ := os.ReadDir(th.Dir)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("temp file left: %s", e.Name())
		}
	}

	r := httptest.NewRequest(http.MethodGet, "http://"+host+"/api/themes/"+strings.ReplaceAll(name, " ", "%20")+"/export", nil)
	r.Header.Set("X-Token", s.Token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("export: %d %s", w.Code, w.Body.String())
	}
	zr, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, f := range zr.File {
		got[f.Name] = true
	}
	if !got["theme.json"] || !got["pic.png"] {
		t.Errorf("zip holds %v", got)
	}

	// A theme whose folder is gone: an error, not an empty zip.
	a.mu.Lock()
	a.themes[name].Dir = filepath.Join(a.ThemesDir, "gone")
	a.mu.Unlock()
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 500 || strings.Contains(w.Header().Get("Content-Type"), "zip") {
		t.Errorf("export of a missing folder: %d %s", w.Code, w.Header().Get("Content-Type"))
	}
}

func TestUSBIDDropsSerial(t *testing.T) {
	if got := usbID(`USB\VID_87AD&PID_70DB\SN1234567`); got != `USB\VID_87AD&PID_70DB` {
		t.Errorf("usbID = %q", got)
	}
	if got := usbID("something else SN1234567"); got != "" {
		t.Errorf("usbID of an unknown id = %q", got)
	}
}

type repairPlat struct{ testPlat }

func (p *repairPlat) RestartPresent() (string, error) { return "done", nil }

// The USB repair leaves a link the user had paused paused.
func TestRestartKeepsPause(t *testing.T) {
	link := panel.NewLink(panel.NewFake(), panel.Options{})
	a, err := New(t.TempDir(), link, sensors.NewHub(0, sensors.NewFake()), render.NewFonts(), &repairPlat{})
	if err != nil {
		t.Fatal(err)
	}
	s, host := newTestServer(t, a)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go link.Run(ctx)
	wait := func(want panel.State) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			if link.Status().State == want {
				return
			}
		}
		t.Fatalf("state %q, want %q", link.Status().State, want)
	}
	restart := func() {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "http://"+host+"/api/panel/restart", nil)
		r.Header.Set("X-Token", s.Token)
		w := httptest.NewRecorder()
		s.handler().ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatalf("restart: %d %s", w.Code, w.Body.String())
		}
	}
	wait(panel.StateStreaming)
	restart()
	wait(panel.StateStreaming)

	link.SetPaused(true)
	wait(panel.StatePaused)
	restart()
	time.Sleep(300 * time.Millisecond)
	if st := link.Status().State; st != panel.StatePaused {
		t.Errorf("after the repair a paused link is %q", st)
	}
}

// The browser address carries a code, not the token; the code buys the
// token once, from the page's own origin, and is then spent.
func TestBrowserURLCode(t *testing.T) {
	a := newTestApp(t)
	s, host := newTestServer(t, a)
	h := s.handler()
	u := s.BrowserURL()
	if strings.Contains(u, s.Token) {
		t.Fatal("the browser address carries the token")
	}
	code := u[strings.Index(u, "?c=")+3:]
	redeem := func(method, origin, c string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://"+host+"/api/redeem?c="+c, nil)
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	own := "http://" + host
	if w := redeem(http.MethodPost, "https://evil.example", code); w.Code != http.StatusForbidden {
		t.Fatalf("another origin got %d", w.Code)
	}
	if w := redeem(http.MethodGet, own, code); w.Code != http.StatusForbidden {
		t.Fatalf("GET got %d", w.Code)
	}
	wrong := []byte(code)
	wrong[0] = "01"[map[bool]int{true: 1}[wrong[0] == '0']]
	if w := redeem(http.MethodPost, own, string(wrong)); w.Code != http.StatusForbidden {
		t.Fatalf("a wrong code got %d", w.Code)
	}
	w := redeem(http.MethodPost, own, code)
	if w.Code != 200 || !strings.Contains(w.Body.String(), s.Token) {
		t.Fatalf("the right code got %d %q", w.Code, w.Body.String())
	}
	if w := redeem(http.MethodPost, own, code); w.Code != http.StatusForbidden {
		t.Fatalf("a spent code got %d", w.Code)
	}
}
