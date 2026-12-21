package app

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"io/fs"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Expos-AI/phosphor/internal/logx"
	"github.com/Expos-AI/phosphor/internal/lowpriv"
	"github.com/Expos-AI/phosphor/internal/panel"
	"github.com/Expos-AI/phosphor/internal/render"
)

//go:embed web
var webFS embed.FS

// Server is the local UI backend. It listens on 127.0.0.1 only and every API
// call must carry the per-run token, so other programs and web pages can't
// drive it.
type Server struct {
	App   *App // the main screen
	Token string
	URL   string
	ln    net.Listener

	// OnShow is called when a second Phosphor launch asks to show the UI.
	OnShow func()

	// Screens adds and removes extra screens (nil: one screen only).
	Screens ScreenManager

	mu    sync.Mutex
	extra []display            // screens driven besides the main one
	codes map[string]time.Time // one-time codes for BrowserURL, and when each expires

	clipMu sync.Mutex // one clip cut at a time, from picking its name to putting it in place
}

// BrowserURL is the UI's address for a web browser. Unlike URL it doesn't
// carry the token, which the browser's history would keep for any program
// to read: it carries a code the page trades for the token once, within a
// minute.
func (s *Server) BrowserURL() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return s.URL // can't happen on a working system; the token then
	}
	code := hex.EncodeToString(b)
	s.mu.Lock()
	if s.codes == nil {
		s.codes = map[string]time.Time{}
	}
	for c, exp := range s.codes {
		if time.Now().After(exp) {
			delete(s.codes, c)
		}
	}
	s.codes[code] = time.Now().Add(time.Minute)
	s.mu.Unlock()
	return fmt.Sprintf("http://%s/?c=%s", s.ln.Addr().String(), code)
}

// redeem trades a one-time code for the token. The code is spent whether
// or not it was still valid.
func (s *Server) redeem(code string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for c, exp := range s.codes {
		if subtle.ConstantTimeCompare([]byte(c), []byte(code)) == 1 {
			delete(s.codes, c)
			return time.Now().Before(exp)
		}
	}
	return false
}

func NewServer(a *App, port int) (*Server, error) {
	tok := make([]byte, 16)
	if _, err := rand.Read(tok); err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return nil, err
	}
	s := &Server{App: a, Token: hex.EncodeToString(tok), ln: ln}
	s.URL = fmt.Sprintf("http://%s/?t=%s", ln.Addr().String(), s.Token)
	return s, nil
}

func (s *Server) Serve() error {
	// No ReadTimeout/WriteTimeout: they would cut off large theme imports,
	// media uploads and exports, and the USB repair call, which runs long.
	srv := &http.Server{Handler: s.handler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: time.Minute,
		ErrorLog: log.New(httpLog{}, "", 0)}
	return srv.Serve(s.ln)
}

// handler is everything the server answers: the page and the API, behind
// the Host check, the panic guard and the security headers.
func (s *Server) handler() http.Handler {
	mux := http.NewServeMux()
	sub, _ := fs.Sub(webFS, "web")
	static := http.FileServer(http.FS(sub))
	mux.Handle("/", noCache(pageTypes(static)))
	mux.HandleFunc("/api/", s.api)
	return secHeaders(recoverPanics(s.hostCheck(mux)))
}

// httpLog sends net/http's own messages to the log file: a GUI program has
// no stderr for them to land on.
type httpLog struct{}

func (httpLog) Write(p []byte) (int, error) {
	logx.Warn("http: %s", strings.TrimSpace(string(p)))
	return len(p), nil
}

// csp lets the page load only its own files. Styles also allow inline
// because app.js builds elements with style="" attributes; scripts don't.
const csp = "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; media-src blob:; " +
	"connect-src 'self'; font-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

// secHeaders puts the security headers on every response, errors included.
func secHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hd := w.Header()
		hd.Set("X-Content-Type-Options", "nosniff")
		hd.Set("X-Frame-Options", "DENY")
		hd.Set("Referrer-Policy", "no-referrer")
		hd.Set("Content-Security-Policy", csp)
		h.ServeHTTP(w, r)
	})
}

// recoverPanics turns a panic in a handler into a logged 500, so a bug hit
// from the UI (a theme the renderer chokes on, say) costs one request and
// leaves a trace instead of vanishing.
func recoverPanics(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			v := recover()
			if v == nil {
				return
			}
			if v == http.ErrAbortHandler {
				panic(v) // net/http's own "drop this connection"
			}
			// The path only: the query carries the token. Once per problem:
			// the page asks for a broken theme's preview several times a
			// second, and the stacks would push everything else out of the log.
			if firstPanic(r.URL.Path + "\x00" + fmt.Sprint(v)) {
				logx.Error("http %s %q: panic: %v\n%s", r.Method, r.URL.Path, v, debug.Stack())
			}
			httpErr(w, http.StatusInternalServerError, fmt.Errorf("internal error (see the log)"))
		}()
		h.ServeHTTP(w, r)
	})
}

var panicsSeen = struct {
	sync.Mutex
	m map[string]bool
}{m: map[string]bool{}}

// firstPanic reports whether this panic hasn't been logged yet.
func firstPanic(key string) bool {
	panicsSeen.Lock()
	defer panicsSeen.Unlock()
	if panicsSeen.m[key] {
		return false
	}
	if len(panicsSeen.m) >= 256 {
		clear(panicsSeen.m)
	}
	panicsSeen.m[key] = true
	return true
}

// hostCheck refuses requests whose Host header isn't this server's own
// loopback address. A web page can't read the token, but this also shuts
// out DNS-rebinding tricks against the static files.
func (s *Server) hostCheck(h http.Handler) http.Handler {
	port := ""
	if _, p, err := net.SplitHostPort(s.ln.Addr().String()); err == nil {
		port = p
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "127.0.0.1:"+port && r.Host != "localhost:"+port {
			http.Error(w, "bad host", http.StatusForbidden)
			return
		}
		h.ServeHTTP(w, r)
	})
}

// pageTypes names the page's content types itself. The file server would
// take them from the Windows registry, and with nosniff a PC where another
// program rewrote the .css entry would refuse the stylesheet.
func pageTypes(h http.Handler) http.Handler {
	types := map[string]string{"": "text/html; charset=utf-8", ".html": "text/html; charset=utf-8",
		".js": "text/javascript; charset=utf-8", ".css": "text/css; charset=utf-8"}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ct, ok := types[strings.ToLower(filepath.Ext(r.URL.Path))]; ok {
			w.Header().Set("Content-Type", ct)
		}
		h.ServeHTTP(w, r)
	})
}

func noCache(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		h.ServeHTTP(w, r)
	})
}

func (s *Server) authorized(r *http.Request) bool {
	t := r.Header.Get("X-Token")
	if t == "" {
		t = r.URL.Query().Get("t") // <img> tags can't set headers
	}
	return subtle.ConstantTimeCompare([]byte(t), []byte(s.Token)) == 1
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

// httpErr answers with the error as JSON. The text ends up in a toast, so
// the user name and profile path are taken out of it.
func httpErr(w http.ResponseWriter, code int, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": logx.Sanitize(err.Error())})
}

// ownOrigin reports whether an Origin header names this server itself.
func (s *Server) ownOrigin(o string) bool {
	_, port, err := net.SplitHostPort(s.ln.Addr().String())
	return err == nil && (o == "http://127.0.0.1:"+port || o == "http://localhost:"+port)
}

// postOnly are the endpoints that change something: a link, an image tag or
// a prefetch (all GETs) must not be able to trigger them.
var postOnly = map[string]bool{
	"displays/add": true, "displays/remove": true, "panel/splash": true, "panel/reconnect": true,
	"panel/pause": true, "panel/restart": true, "sensors/setup": true, "themes-restore": true,
	"conflicts/close": true, "autostart": true, "crash/dismiss": true, "report": true, "open": true,
}

func badMethod(w http.ResponseWriter, want string) {
	w.Header().Set("Allow", want)
	httpErr(w, http.StatusMethodNotAllowed, fmt.Errorf("this needs %s", want))
}

func writeJPEG(w http.ResponseWriter, img image.Image) {
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 88})
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(buf.Bytes())
}

func (s *Server) api(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/redeem" {
		// The one request without the token: the page opened from
		// BrowserURL asks for it with its code. Its own page only.
		if r.Method != http.MethodPost || !s.ownOrigin(r.Header.Get("Origin")) || !s.redeem(r.URL.Query().Get("c")) {
			httpErr(w, http.StatusForbidden, fmt.Errorf("this link has expired: open Phosphor from its tray icon"))
			return
		}
		writeJSON(w, s.Token)
		return
	}
	if !s.authorized(r) {
		httpErr(w, http.StatusForbidden, fmt.Errorf("bad token"))
		return
	}
	// Reject cross-site posts even with a leaked token: only this server's
	// own page may send them. Requests without an Origin (a second Phosphor
	// launch, scripts) are fine.
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		if o := r.Header.Get("Origin"); o != "" && !s.ownOrigin(o) {
			httpErr(w, http.StatusForbidden, fmt.Errorf("bad origin"))
			return
		}
	}
	path := strings.TrimPrefix(r.URL.Path, "/api/")
	parts := strings.Split(path, "/")
	if postOnly[path] && r.Method != http.MethodPost {
		badMethod(w, http.MethodPost)
		return
	}
	a, id := s.pick(r)
	switch {
	case path == "state":
		s.state(w, a, id)
	case path == "displays/add" || path == "displays/remove":
		if s.Screens == nil {
			httpErr(w, 400, fmt.Errorf("this build drives one screen"))
			return
		}
		target := r.URL.Query().Get("id")
		var err error
		if path == "displays/add" {
			logx.Info("user: add screen %q", target)
			err = s.Screens.Add(target)
		} else {
			logx.Info("user: remove screen %q", target)
			err = s.Screens.Remove(target)
		}
		if err != nil {
			httpErr(w, 400, err)
			return
		}
		writeJSON(w, "ok")
	case path == "show":
		if s.OnShow != nil {
			s.OnShow()
		}
		writeJSON(w, "ok")
	case path == "sensors":
		writeJSON(w, map[string]any{"readings": a.Sensors.All(), "providers": a.Sensors.Statuses()})
	case path == "fonts":
		writeJSON(w, a.Fonts.Names())
	case path == "logs":
		writeJSON(w, map[string]any{"entries": logx.Recent(), "path": logx.Path()})
	case path == "preview.jpg":
		if img := a.Preview(); img != nil {
			writeJPEG(w, img)
		} else {
			http.Error(w, "no frame yet", http.StatusServiceUnavailable)
		}
	case path == "config":
		if r.Method != http.MethodPut {
			badMethod(w, http.MethodPut)
			return
		}
		var c Config
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&c); err != nil {
			httpErr(w, 400, err)
			return
		}
		nc, err := a.UpdateConfig(func(old *Config) {
			// The screen list changes through displays/add and /remove only;
			// a settings save from a stale page must not undo that.
			c.ExtraScreens, c.ExtraScreensAdopted = old.ExtraScreens, old.ExtraScreensAdopted
			*old = c
		})
		if err != nil {
			httpErr(w, 500, err)
			return
		}
		logx.Info("settings saved")
		writeJSON(w, nc)
	case path == "panel/splash":
		a.PlaySplash()
		writeJSON(w, "ok")
	case path == "panel/reconnect":
		logx.Info("user: reconnect")
		a.Link.Kick()
		writeJSON(w, "ok")
	case path == "panel/pause":
		on := r.URL.Query().Get("on") == "1"
		a.Link.SetPaused(on)
		writeJSON(w, "ok")
	case path == "panel/restart":
		if !a.Plat.IsAdmin() {
			httpErr(w, 400, fmt.Errorf("restarting the USB device needs Phosphor to run as administrator"))
			return
		}
		// A second click while one repair runs would see the link paused by
		// the first and leave it that way.
		if !a.repairMu.TryLock() {
			httpErr(w, http.StatusConflict, fmt.Errorf("a repair is already running"))
			return
		}
		defer a.repairMu.Unlock()
		logx.Info("user: restart USB device")
		msg, err := func() (string, error) {
			// Let go of the screen for the repair, then go back to how it
			// was (a link the user had paused stays paused), whatever the
			// repair does.
			wasPaused := a.Link.Status().State == panel.StatePaused
			a.Link.SetPaused(true)
			defer a.Link.SetPaused(wasPaused)
			time.Sleep(500 * time.Millisecond)
			return restartPresent(a)
		}()
		if err != nil {
			logx.Warn("device restart: %v", err)
			httpErr(w, 500, err)
			return
		}
		writeJSON(w, msg)
	case path == "sensors/setup":
		ss, ok := a.Plat.(sensorSetup)
		if !ok {
			httpErr(w, 400, fmt.Errorf("automatic setup is only available on Windows"))
			return
		}
		logx.Info("user: start sensor setup")
		if err := ss.StartSensorSetup(); err != nil {
			httpErr(w, 400, err)
			return
		}
		writeJSON(w, "ok")
	case path == "themes-restore":
		if err := a.RestorePresets(); err != nil {
			httpErr(w, 500, err)
			return
		}
		writeJSON(w, a.ThemeNames())
	case path == "conflicts/close":
		if err := a.Plat.CloseConflicting(); err != nil {
			httpErr(w, 500, err)
			return
		}
		a.Link.Kick()
		writeJSON(w, "ok")
	case path == "autostart":
		if err := a.Plat.SetAutostart(r.URL.Query().Get("on") == "1"); err != nil {
			httpErr(w, 500, err)
			return
		}
		writeJSON(w, a.Plat.Autostart())
	case path == "crash/dismiss":
		s.App.DismissCrash()
		writeJSON(w, true)
	case path == "diagnostics" && r.Method == http.MethodGet:
		writeJSON(w, a.Diagnose())
	case path == "diagnostics.txt" && r.Method == http.MethodGet:
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="phosphor-diagnostics-%s.txt"`, time.Now().Format("20060102-150405")))
		_, _ = io.WriteString(w, a.DiagnosticsText())
	case path == "support-log" && r.Method == http.MethodGet:
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, supportLog(a, 300))
	case path == "report":
		u := reportURL(a)
		logx.Info("user: opening a device report")
		if err := a.Plat.OpenPath(u); err != nil {
			logx.Warn("opening %q: %v", u, err)
		}
		writeJSON(w, u)
	case path == "open":
		target := a.DataDir
		switch r.URL.Query().Get("what") {
		case "logs":
			target = filepath.Dir(logx.Path())
		case "themes":
			target = a.ThemesDir
		}
		if err := a.Plat.OpenPath(target); err != nil {
			logx.Warn("opening %q: %v", target, err)
		}
		writeJSON(w, "ok")
	case parts[0] == "themes":
		s.themes(w, r, a, parts[1:])
	default:
		httpErr(w, 404, fmt.Errorf("unknown endpoint"))
	}
}

// sensorSetup is implemented by platforms that can fetch the sensor library.
type sensorSetup interface {
	StartSensorSetup() error
	SensorSetupStatus() any
}

func restartPresent(a *App) (string, error) {
	type restarter interface{ RestartPresent() (string, error) }
	if rs, ok := a.Plat.(restarter); ok {
		return rs.RestartPresent()
	}
	return "", fmt.Errorf("repairing the USB device is only available on Windows")
}

func (s *Server) state(w http.ResponseWriter, a *App, id string) {
	writeJSON(w, map[string]any{
		"version":    Version,
		"panel":      a.Link.Status(),
		"config":     a.Config(),
		"themes":     a.ThemeNames(),
		"shown":      a.ShownTheme(),
		"mediaError": a.Renderer.MediaError(),
		"themeError": a.ThemeError(),
		"providers":  a.Sensors.Statuses(),
		"admin":      a.Plat.IsAdmin(),
		"conflicts":  a.Plat.ConflictingProcesses(),
		"autostart":  a.Plat.Autostart(),
		"ffmpeg":     a.ffmpeg(a.Config().FFmpegPath),
		"lhm":        lhmLocation(a.Config().LHMPath),
		"logPath":    logx.Path(),
		"setup":      setupStatus(a),
		"dataDir":    a.DataDir,
		"screen":     screenInfo(a),
		"crashed":    s.App.LastCrash() != "",
		"display":    id,
		"displays":   s.displayList(),
		"candidates": s.candidates(),
		"brands":     panel.Brands,
		"screens":    panel.ScreenChoices,
	})
}

func setupStatus(a *App) any {
	if ss, ok := a.Plat.(sensorSetup); ok {
		return ss.SensorSetupStatus()
	}
	return nil
}

// lhmLocation reports where LibreHardwareMonitorLib.dll was found.
var lhmLocation = func(string) string { return "" }

// SetLHMLocator installs the platform's DLL finder.
func SetLHMLocator(f func(string) string) { lhmLocation = f }

func (s *Server) themes(w http.ResponseWriter, r *http.Request, a *App, parts []string) {
	if len(parts) == 0 || parts[0] == "" {
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, a.ThemeNames())
		case http.MethodPost: // {"name": "...", "from": "..."}
			var req struct{ Name, From string }
			if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil {
				httpErr(w, 400, err)
				return
			}
			name, err := a.CopyTheme(req.From, req.Name)
			if err != nil {
				httpErr(w, 400, err)
				return
			}
			writeJSON(w, name)
		default:
			badMethod(w, "GET, POST")
		}
		return
	}
	// POST only: with any other method "import" is a theme's name.
	if parts[0] == "import" && len(parts) == 1 && r.Method == http.MethodPost {
		name, err := s.importTheme(r, a)
		if err != nil {
			httpErr(w, 400, err)
			return
		}
		writeJSON(w, name)
		return
	}
	name := parts[0]
	sub := ""
	if len(parts) > 1 {
		sub = parts[1]
	}
	if (sub == "activate" || sub == "rename") && r.Method != http.MethodPost {
		badMethod(w, http.MethodPost)
		return
	}
	t, ok := a.Theme(name)
	if !ok && !(sub == "" && r.Method == http.MethodPut) {
		httpErr(w, 404, fmt.Errorf("no theme %q", name))
		return
	}
	switch {
	case sub == "" && r.Method == http.MethodGet:
		writeJSON(w, t)
	case sub == "" && r.Method == http.MethodPut:
		var nt render.Theme
		if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&nt); err != nil {
			httpErr(w, 400, err)
			return
		}
		if err := a.SaveTheme(name, &nt); err != nil {
			httpErr(w, 400, err)
			return
		}
		writeJSON(w, "ok")
	case sub == "" && r.Method == http.MethodDelete:
		if err := a.DeleteTheme(name); err != nil {
			httpErr(w, 400, err)
			return
		}
		logx.Info("theme deleted: %q", name)
		writeJSON(w, "ok")
	case sub == "activate":
		_, err := a.UpdateConfig(func(c *Config) { c.ActiveTheme = name })
		if err != nil {
			httpErr(w, 500, err)
			return
		}
		logx.Info("theme activated: %q", name)
		writeJSON(w, "ok")
	case sub == "rename":
		if err := a.RenameTheme(name, r.URL.Query().Get("to")); err != nil {
			httpErr(w, 400, err)
			return
		}
		writeJSON(w, "ok")
	case sub == "thumb.jpg":
		size, _ := strconv.Atoi(r.URL.Query().Get("s"))
		if size < 60 || size > 480 {
			size = 240
		}
		ar := float64(t.Height) / float64(max(t.Width, 1))
		if v, err := strconv.ParseFloat(r.URL.Query().Get("ar"), 64); err == nil && v > 0.1 && v < 10 {
			ar = v // draw at the screen's shape
		}
		tw, th := thumbSize(size, ar)
		writeJPEG(w, a.RenderThumb(t, tw, th))
	case sub == "edit.jpg":
		img, _ := a.RenderEdit(t)
		var buf bytes.Buffer
		_ = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 96})
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(buf.Bytes())
	case sub == "boxes":
		_, merr := a.RenderEdit(t)
		writeJSON(w, map[string]any{"boxes": a.Boxes(t), "mediaError": merr})
	case sub == "media" && r.Method == http.MethodPost:
		fname, err := s.upload(r, a, t)
		if err != nil {
			httpErr(w, 400, err)
			return
		}
		writeJSON(w, fname)
	case sub == "clip" && r.Method == http.MethodGet:
		cw, ch, fps := clipTarget(a)
		writeJSON(w, map[string]any{"width": cw, "height": ch, "fps": fps, "ffmpeg": a.ffmpeg(a.Config().FFmpegPath) != "",
			"maxSeconds": render.MaxClipSeconds})
	case sub == "clip" && r.Method == http.MethodPost:
		fname, err := s.makeClip(r, a, t)
		if err != nil {
			httpErr(w, 400, err)
			return
		}
		writeJSON(w, fname)
	case sub == "media" && r.Method == http.MethodGet:
		var entries []os.DirEntry
		_ = lowpriv.AsUser(func() error { entries, _ = os.ReadDir(t.Dir); return nil })
		var files []string
		for _, e := range entries {
			if !e.IsDir() && e.Name() != "theme.json" && !strings.HasSuffix(e.Name(), ".tmp") {
				files = append(files, e.Name())
			}
		}
		writeJSON(w, files)
	case sub == "export":
		s.exportTheme(w, t)
	default:
		httpErr(w, 404, fmt.Errorf("unknown theme action"))
	}
}

// thumbSize is the thumbnail canvas for a width and a height/width ratio.
// Both sides stay within 8..1024: a 1 x 2048 theme must not ask for a
// canvas hundreds of megabytes large. A too-tall one shrinks, keeping its
// shape as far as the limits allow.
func thumbSize(width int, ar float64) (w, h int) {
	const lo, hi = 8, 1024
	fw, fh := float64(width), float64(width)*ar
	if fh > hi {
		fw, fh = fw*hi/fh, hi
	}
	return max(lo, min(int(fw), hi)), max(lo, min(int(fh), hi))
}

var mediaExt = map[string]bool{".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".bmp": false,
	".mp4": true, ".mov": true, ".webm": true, ".mkv": true, ".avi": true}

func (s *Server) upload(r *http.Request, a *App, t *render.Theme) (string, error) {
	r.Body = http.MaxBytesReader(nil, r.Body, maxImportFile+1<<20)
	if err := parseForm(r); err != nil {
		return "", err
	}
	f, hdr, err := r.FormFile("file")
	if err != nil {
		return "", err
	}
	defer f.Close()
	base := filepath.Base(strings.ReplaceAll(hdr.Filename, "\\", "/"))
	ext := strings.ToLower(filepath.Ext(base))
	if !mediaExt[ext] {
		return "", fmt.Errorf("unsupported file type %q", ext)
	}
	name := strings.TrimSuffix(base, filepath.Ext(base))
	name = badName.ReplaceAllString(name, "_")
	// Same rules as files from a theme zip: no device names (CON, NUL,
	// COM1...), no trailing dots or spaces.
	if name == "" || strings.Contains(name, "..") || safeZipName(name+ext) != name+ext {
		name = "media"
	}
	fname := name + ext
	dst, ok := t.SafeMediaPath(fname)
	if !ok {
		return "", fmt.Errorf("bad file name")
	}
	tooBig := fmt.Errorf("%s is larger than %d MB", fname, maxImportFile>>20)
	if hdr.Size > maxImportFile {
		return "", tooBig
	}
	// Into a temp file first: a failed or oversized upload must not leave a
	// cut-off file, or destroy the one it was replacing. The theme folder is
	// the user's to change, so this runs with the user's rights.
	err = lowpriv.AsUser(func() error {
		out, err := os.CreateTemp(t.Dir, "upload-*.tmp")
		if err != nil {
			return err
		}
		tmp := out.Name()
		n, err := io.Copy(out, io.LimitReader(f, maxImportFile+1))
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err == nil && n > maxImportFile {
			err = tooBig
		}
		if err == nil {
			// Windows won't replace a file that is open, and the one being
			// replaced is often playing: stop the decoders and try again.
			for i := 0; ; i++ {
				if err = os.Rename(tmp, dst); err == nil || i == 10 {
					break
				}
				a.Renderer.Close()
				a.editR.Close()
				time.Sleep(150 * time.Millisecond)
			}
		}
		if err != nil {
			os.Remove(tmp)
		}
		return err
	})
	if err != nil {
		return "", err
	}
	logx.Info("media uploaded to %q: %q", t.Name, fname)
	a.Wake()
	return fname, nil
}

// clipTarget is what a video clip is cut to: the screen's canvas in its
// current orientation, at the video frame rate.
func clipTarget(a *App) (w, h, fps int) {
	cfg := a.Config()
	p, _ := a.ScreenProfile()
	w, h = p.CanvasSize(cfg.Orientation)
	if w < 8 || h < 8 {
		w, h = 480, 480
	}
	fps = cfg.VideoFPS
	if fps <= 0 {
		fps = 24
	}
	return w, h, fps
}

var videoExt = map[string]bool{".mp4": true, ".mov": true, ".webm": true, ".mkv": true, ".avi": true}

// makeClip cuts an uploaded video (already in the theme folder) to the part
// the user picked, framed for the screen, and returns the new file's name.
// The full-length upload is removed unless asked to keep it.
func (s *Server) makeClip(r *http.Request, a *App, t *render.Theme) (string, error) {
	var req struct {
		Src        string  `json:"src"`
		Start      float64 `json:"start"`
		End        float64 `json:"end"`
		Fit        string  `json:"fit"`
		PanX       float64 `json:"panX"`
		PanY       float64 `json:"panY"`
		Zoom       float64 `json:"zoom"`
		KeepSource bool    `json:"keepSource"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil {
		return "", err
	}
	if !videoExt[strings.ToLower(filepath.Ext(req.Src))] {
		return "", fmt.Errorf("%q is not a video", req.Src)
	}
	src, ok := t.SafeMediaPath(req.Src)
	if !ok {
		return "", fmt.Errorf("bad file name")
	}
	stem := badName.ReplaceAllString(strings.TrimSuffix(req.Src, filepath.Ext(req.Src)), "_")
	stem = strings.TrimSuffix(stem, "-full")
	if len(stem) > 40 {
		stem = stem[:40]
	}
	// A new name each time: the player keys on the file name, so reusing one
	// would keep showing the old clip. The lock is held until the clip is in
	// place, so two cuts can't pick the same name.
	s.clipMu.Lock()
	defer s.clipMu.Unlock()
	var fname, dst string
	_ = lowpriv.AsUser(func() error {
		for i := 1; i < 1000; i++ {
			n := fmt.Sprintf("%s-clip%d.mp4", stem, i)
			if p, ok := t.SafeMediaPath(n); ok {
				if _, err := os.Stat(p); os.IsNotExist(err) {
					fname, dst = n, p
					return nil
				}
			}
		}
		return nil
	})
	if dst == "" {
		return "", fmt.Errorf("could not pick a name for the clip")
	}
	w, h, fps := clipTarget(a)
	spec := render.ClipSpec{Start: req.Start, End: req.End, W: w, H: h, FPS: fps, Fit: req.Fit,
		PanX: req.PanX, PanY: req.PanY, Zoom: req.Zoom}
	tmp := dst + ".tmp"
	logx.Info("clip: %q %.2f-%.2fs -> %q (%dx%d@%d, %s)", req.Src, req.Start, req.End, fname, w, h, fps, req.Fit)
	if err := render.MakeClip(r.Context(), a.ffmpeg(a.Config().FFmpegPath), src, tmp, spec); err != nil {
		_ = lowpriv.AsUser(func() error { return os.Remove(tmp) })
		logx.Warn("clip failed: %v", err)
		return "", err
	}
	err := lowpriv.AsUser(func() error {
		if err := os.Rename(tmp, dst); err != nil {
			os.Remove(tmp)
			return err
		}
		if !req.KeepSource {
			// The full-length upload was only the clip's source. Nothing plays
			// it yet, so a failed remove just leaves an extra file.
			if err := os.Remove(src); err != nil && !os.IsNotExist(err) {
				logx.Warn("clip: source not removed: %v", err)
			}
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	a.Wake()
	return fname, nil
}

// exportTheme sends the theme folder as a zip. The zip is built completely
// (in a temp file: a theme can hold large videos) before anything is sent,
// so a file that can't be read gives an error instead of a broken download.
//
// The theme folder and %TEMP% are the user's to change, so the zip is built
// with the user's rights: a link in the theme folder can't make Phosphor
// read a file the user couldn't read.
func (s *Server) exportTheme(w http.ResponseWriter, t *render.Theme) {
	var tmp *os.File
	err := lowpriv.AsUser(func() (err error) {
		if tmp, err = os.CreateTemp("", "phosphor-export-*.zip"); err != nil {
			return err
		}
		return zipDir(tmp, t.Dir)
	})
	if tmp != nil {
		defer lowpriv.AsUser(func() error { return os.Remove(tmp.Name()) })
		defer tmp.Close()
	}
	var size int64
	if err == nil {
		size, err = tmp.Seek(0, io.SeekCurrent)
	}
	if err == nil {
		_, err = tmp.Seek(0, io.SeekStart)
	}
	if err != nil {
		logx.Warn("export of theme %q failed: %v", t.Name, err)
		httpErr(w, 500, fmt.Errorf("export failed: %w", err))
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": t.Name + ".phosphor.zip"}))
	if _, err := io.Copy(w, tmp); err != nil {
		logx.Warn("export of theme %q: %v", t.Name, err)
	}
}

// zipDir writes the files of dir (not its subfolders or leftover temp
// files) to w as a zip.
func zipDir(w io.Writer, dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(w)
	for _, e := range entries {
		if e.IsDir() || strings.HasSuffix(e.Name(), ".tmp") {
			continue
		}
		fw, err := zw.Create(e.Name())
		if err != nil {
			return err
		}
		f, err := os.Open(filepath.Join(dir, e.Name()))
		if err != nil {
			return err
		}
		_, err = io.Copy(fw, f)
		f.Close()
		if err != nil {
			return err
		}
	}
	return zw.Close()
}

// parseForm reads a multipart upload. What doesn't fit in 8 MB of memory
// spills to %TEMP%, a folder the user can change, so it is written with the
// user's rights.
func parseForm(r *http.Request) error {
	return lowpriv.AsUser(func() error { return r.ParseMultipartForm(8 << 20) })
}

// Theme zip limits: the zip itself, everything unpacked, and one media file.
const (
	maxImportZip   = 256 << 20
	maxImportTotal = 512 << 20
	maxImportFile  = 256 << 20
	maxImportFiles = 64
)

// safeZipName returns the file name to unpack a zip entry as, or "" to skip
// it. Only flat names are kept: no folders, no "..", no drive letters or
// backslash tricks, and no Windows device names (CON, NUL, COM1...).
func safeZipName(name string) string {
	n := strings.ReplaceAll(name, `\`, "/")
	n = strings.TrimPrefix(n, "./")
	if i := strings.LastIndex(n, "/"); i >= 0 {
		n = n[i+1:] // themes exported from a folder keep it as a prefix
	}
	if n == "" || n == "." || n == ".." || strings.ContainsAny(n, `:<>"|?*`) || strings.ContainsRune(n, 0) {
		return ""
	}
	if strings.TrimRight(n, ". ") != n {
		return "" // Windows silently drops trailing dots and spaces
	}
	stem := strings.ToUpper(strings.TrimSuffix(n, filepath.Ext(n)))
	if i := strings.IndexByte(stem, '.'); i >= 0 {
		stem = stem[:i]
	}
	switch stem {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return ""
	}
	if len(stem) == 4 && (strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT")) && stem[3] >= '0' && stem[3] <= '9' {
		return ""
	}
	if badName.MatchString(n) {
		return ""
	}
	// Media names also go through the renderer's own rules (device names
	// with a space before the dot, "COM¹"...), so nothing a zip carries can
	// be written where the theme can't name it.
	if n != "theme.json" && !render.SafeMediaName(n) {
		return ""
	}
	return n
}

// readThemeZip unpacks the theme.json and media files of a theme zip into
// memory, enforcing the size limits (a zip bomb stops at the limit instead
// of filling RAM).
func readThemeZip(ra io.ReaderAt, size int64) (map[string][]byte, error) {
	if size > maxImportZip {
		return nil, fmt.Errorf("theme zip is larger than %d MB", maxImportZip>>20)
	}
	zr, err := zip.NewReader(ra, size)
	if err != nil {
		return nil, fmt.Errorf("not a theme zip: %w", err)
	}
	files := map[string][]byte{}
	total := int64(0)
	for _, zf := range zr.File {
		if zf.FileInfo().IsDir() {
			continue
		}
		base := safeZipName(zf.Name)
		if base == "" || !(base == "theme.json" || mediaExt[strings.ToLower(filepath.Ext(base))]) {
			continue
		}
		if _, dup := files[base]; dup {
			continue
		}
		if len(files) >= maxImportFiles {
			return nil, fmt.Errorf("theme zip has more than %d files", maxImportFiles)
		}
		limit := int64(maxImportFile)
		if base == "theme.json" {
			limit = render.MaxThemeJSON
		}
		rc, err := zf.Open()
		if err != nil {
			return nil, err
		}
		b, err := io.ReadAll(io.LimitReader(rc, limit+1))
		rc.Close()
		if err != nil {
			return nil, err
		}
		if int64(len(b)) > limit {
			return nil, fmt.Errorf("%s in the theme zip is larger than %d MB", base, limit>>20)
		}
		total += int64(len(b))
		if total > maxImportTotal {
			return nil, fmt.Errorf("theme zip unpacks to more than %d MB", maxImportTotal>>20)
		}
		files[base] = b
	}
	if _, ok := files["theme.json"]; !ok {
		return nil, fmt.Errorf("zip has no theme.json")
	}
	return files, nil
}

func (s *Server) importTheme(r *http.Request, a *App) (string, error) {
	r.Body = http.MaxBytesReader(nil, r.Body, maxImportZip+1<<20)
	// Small memory limit: the upload spills to a temp file (removed by
	// net/http when the request ends) instead of sitting in RAM.
	if err := parseForm(r); err != nil {
		return "", err
	}
	f, hdr, err := r.FormFile("file")
	if err != nil {
		return "", err
	}
	defer f.Close()
	files, err := readThemeZip(f, hdr.Size)
	if err != nil {
		return "", err
	}
	var theme render.Theme
	if err := json.Unmarshal(files["theme.json"], &theme); err != nil {
		return "", fmt.Errorf("theme.json: %w", err)
	}
	name := theme.Name
	if name == "" {
		name = strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(hdr.Filename, ".zip"), ".phosphor"), ".frostpanel")
	}
	name, err = cleanName(name)
	if err != nil {
		return "", err
	}
	// Under saveMu from picking the name to saving, so two imports at once
	// can't choose the same folder.
	a.saveMu.Lock()
	defer a.saveMu.Unlock()
	base := name
	for i := 2; ; i++ {
		if _, exists := a.Theme(name); !exists {
			break
		}
		name = fmt.Sprintf("%s (%d)", base, i)
	}
	dir, fresh := a.newThemeDir(name)
	err = lowpriv.AsUser(func() error {
		err := os.MkdirAll(dir, 0o755)
		for fn, b := range files {
			if err != nil {
				break
			}
			if fn != "theme.json" {
				err = os.WriteFile(filepath.Join(dir, fn), b, 0o644)
			}
		}
		return err
	})
	if err == nil {
		err = a.saveThemeLocked(name, &theme)
	}
	if err != nil {
		if fresh {
			_ = lowpriv.AsUser(func() error { return os.RemoveAll(dir) }) // don't leave half a theme behind
		}
		return "", err
	}
	logx.Info("theme imported: %q", name)
	return name, nil
}

// screenInfo describes the screen the app is drawing for.
func screenInfo(a *App) map[string]any {
	p, connected := a.ScreenProfile()
	vendor := p.Vendor
	if !connected && a.Config().Brand != "" {
		vendor = a.Config().Brand
	}
	if vendor == "" {
		vendor = "Thermalright"
	}
	return map[string]any{"width": p.Width, "height": p.Height, "round": p.Round,
		"vendor": vendor, "connected": connected, "label": p.String()}
}

// usbID cuts a device instance id or path down to "USB\VID_xxxx&PID_xxxx":
// what follows is the serial number, which must not leave the machine.
func usbID(device string) string {
	if vid, pid, ok := panel.ParseUSBID(device); ok {
		return fmt.Sprintf("USB\\VID_%04X&PID_%04X", vid, pid)
	}
	return ""
}

// reportURL builds a pre-filled GitHub device report. It carries the USB id
// (not the serial number), the panel line and the app version only.
func reportURL(a *App) string {
	st := a.Link.Status()
	hw := usbID(st.Device)
	cooler := a.Config().Brand
	notes := fmt.Sprintf("Phosphor %s\nState: %s\nAuto-recoveries: %d", Version, st.State, st.Recoveries)
	if st.LastError != "" {
		notes += "\nLast error: " + logx.Sanitize(st.LastError)
	}
	// Recent warnings/errors and any crash, trimmed to keep the URL short.
	var warn []string
	for _, l := range logx.Tail(400) {
		if strings.Contains(l, " WARN ") || strings.Contains(l, " ERROR ") {
			warn = append(warn, l)
		}
	}
	if len(warn) > 25 {
		warn = warn[len(warn)-25:]
	}
	extra := ""
	if c := a.LastCrash(); c != "" {
		extra += "\n\nCrash in the previous run:\n```\n" + logx.Sanitize(c) + "\n```"
	}
	if len(warn) > 0 {
		extra += "\n\nRecent warnings:\n```\n" + logx.Sanitize(strings.Join(warn, "\n")) + "\n```"
	}
	for len(url.QueryEscape(notes+extra)) > 6000 && len(extra) > 200 {
		extra = extra[:len(extra)*3/4] + "\n```"
	}
	notes += extra
	q := url.Values{}
	q.Set("template", "device_report.yml")
	q.Set("title", "Device report: "+strings.TrimSpace(cooler+" "+st.ProfileText))
	q.Set("cooler", cooler+" ")
	q.Set("hwid", hw)
	q.Set("profile", st.ProfileText)
	q.Set("notes", notes)
	return "https://github.com/Expos-AI/phosphor/issues/new?" + q.Encode()
}

// supportLog is the recent log with the user name removed, plus the last
// crash, for pasting into a bug report.
func supportLog(a *App, n int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Phosphor %s\n", Version)
	if p, ok := a.ScreenProfile(); ok {
		fmt.Fprintf(&b, "Screen: %s\n", p)
	}
	if c := a.LastCrash(); c != "" {
		b.WriteString("\nCrash in the previous run:\n" + logx.Sanitize(c) + "\n")
	}
	b.WriteString("\nRecent log:\n")
	b.WriteString(logx.Sanitize(strings.Join(logx.Tail(n), "\n")))
	return b.String()
}
