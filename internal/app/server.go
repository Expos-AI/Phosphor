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
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Expos-AI/phosphor/internal/logx"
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
	extra []display // screens driven besides the main one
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
	mux := http.NewServeMux()
	sub, _ := fs.Sub(webFS, "web")
	static := http.FileServer(http.FS(sub))
	mux.Handle("/", noCache(static))
	mux.HandleFunc("/api/", s.api)
	srv := &http.Server{Handler: s.hostCheck(mux), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: time.Minute}
	return srv.Serve(s.ln)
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

func noCache(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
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

func httpErr(w http.ResponseWriter, code int, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}

func writeJPEG(w http.ResponseWriter, img image.Image) {
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 88})
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(buf.Bytes())
}

func (s *Server) api(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(r) {
		httpErr(w, http.StatusForbidden, fmt.Errorf("bad token"))
		return
	}
	// Reject cross-site form posts even with a leaked token.
	if r.Method != http.MethodGet {
		if o := r.Header.Get("Origin"); o != "" && !strings.HasPrefix(o, "http://127.0.0.1:") {
			httpErr(w, http.StatusForbidden, fmt.Errorf("bad origin"))
			return
		}
	}
	path := strings.TrimPrefix(r.URL.Path, "/api/")
	parts := strings.Split(path, "/")
	a, id := s.pick(r)
	switch {
	case path == "state":
		s.state(w, a, id)
	case (path == "displays/add" || path == "displays/remove") && r.Method == http.MethodPost:
		if s.Screens == nil {
			httpErr(w, 400, fmt.Errorf("this build drives one screen"))
			return
		}
		target := r.URL.Query().Get("id")
		var err error
		if path == "displays/add" {
			logx.Info("user: add screen %s", target)
			err = s.Screens.Add(target)
		} else {
			logx.Info("user: remove screen %s", target)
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
	case path == "config" && r.Method == http.MethodPut:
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
	case path == "panel/splash" && r.Method == http.MethodPost:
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
		logx.Info("user: restart USB device")
		a.Link.SetPaused(true)
		time.Sleep(500 * time.Millisecond)
		msg, err := restartPresent(a)
		a.Link.SetPaused(false)
		if err != nil {
			logx.Warn("device restart: %v", err)
			httpErr(w, 500, err)
			return
		}
		writeJSON(w, msg)
	case path == "sensors/setup" && r.Method == http.MethodPost:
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
	case path == "themes-restore" && r.Method == http.MethodPost:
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
	case path == "autostart" && r.Method == http.MethodPost:
		if err := a.Plat.SetAutostart(r.URL.Query().Get("on") == "1"); err != nil {
			httpErr(w, 500, err)
			return
		}
		writeJSON(w, a.Plat.Autostart())
	case path == "crash/dismiss" && r.Method == http.MethodPost:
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
	case path == "report" && r.Method == http.MethodPost:
		u := reportURL(a)
		logx.Info("user: opening a device report")
		_ = a.Plat.OpenPath(u)
		writeJSON(w, u)
	case path == "open" && r.Method == http.MethodPost:
		target := a.DataDir
		switch r.URL.Query().Get("what") {
		case "logs":
			target = filepath.Dir(logx.Path())
		case "themes":
			target = a.ThemesDir
		}
		_ = a.Plat.OpenPath(target)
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
		}
		return
	}
	if parts[0] == "import" && r.Method == http.MethodPost {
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
		logx.Info("theme deleted: %s", name)
		writeJSON(w, "ok")
	case sub == "activate":
		_, err := a.UpdateConfig(func(c *Config) { c.ActiveTheme = name })
		if err != nil {
			httpErr(w, 500, err)
			return
		}
		logx.Info("theme activated: %s", name)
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
		h := size * t.Height / max(t.Width, 1)
		if ar, err := strconv.ParseFloat(r.URL.Query().Get("ar"), 64); err == nil && ar > 0.1 && ar < 10 {
			h = int(float64(size) * ar) // draw at the screen's shape
		}
		writeJPEG(w, a.RenderThumb(t, size, max(h, 8)))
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
	case sub == "media" && r.Method == http.MethodGet:
		entries, _ := os.ReadDir(t.Dir)
		var files []string
		for _, e := range entries {
			if !e.IsDir() && e.Name() != "theme.json" {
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

var mediaExt = map[string]bool{".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".bmp": false,
	".mp4": true, ".mov": true, ".webm": true, ".mkv": true, ".avi": true}

func (s *Server) upload(r *http.Request, a *App, t *render.Theme) (string, error) {
	r.Body = http.MaxBytesReader(nil, r.Body, maxImportFile+1<<20)
	if err := r.ParseMultipartForm(8 << 20); err != nil {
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
	if name == "" || strings.Contains(name, "..") {
		name = "media"
	}
	fname := name + ext
	dst, ok := t.SafeMediaPath(fname)
	if !ok {
		return "", fmt.Errorf("bad file name")
	}
	out, err := os.Create(dst)
	if err != nil {
		return "", err
	}
	defer out.Close()
	if _, err := io.Copy(out, io.LimitReader(f, maxImportFile)); err != nil {
		out.Close()
		os.Remove(dst)
		return "", err
	}
	logx.Info("media uploaded to %s: %s", t.Name, fname)
	a.Wake()
	return fname, nil
}

func (s *Server) exportTheme(w http.ResponseWriter, t *render.Theme) {
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.phosphor.zip"`, t.Name))
	zw := zip.NewWriter(w)
	entries, _ := os.ReadDir(t.Dir)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(t.Dir, e.Name()))
		if err != nil {
			continue
		}
		fw, _ := zw.Create(e.Name())
		_, _ = fw.Write(b)
	}
	_ = zw.Close()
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
	if err := r.ParseMultipartForm(8 << 20); err != nil {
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
	base := name
	for i := 2; ; i++ {
		if _, exists := a.Theme(name); !exists {
			break
		}
		name = fmt.Sprintf("%s (%d)", base, i)
	}
	dir := filepath.Join(a.ThemesDir, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	for fn, b := range files {
		if fn == "theme.json" {
			continue
		}
		if err := os.WriteFile(filepath.Join(dir, fn), b, 0o644); err != nil {
			return "", err
		}
	}
	if err := a.SaveTheme(name, &theme); err != nil {
		return "", err
	}
	logx.Info("theme imported: %s", name)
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

// reportURL builds a pre-filled GitHub device report. It carries the USB id
// (not the serial number), the panel line and the app version only.
func reportURL(a *App) string {
	st := a.Link.Status()
	hw := ""
	if vid, pid, ok := panel.ParseUSBID(st.Device); ok {
		hw = fmt.Sprintf("USB\\VID_%04X&PID_%04X", vid, pid)
	}
	cooler := a.Config().Brand
	notes := fmt.Sprintf("Phosphor %s\nState: %s\nAuto-recoveries: %d", Version, st.State, st.Recoveries)
	if st.LastError != "" {
		notes += "\nLast error: " + st.LastError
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
		extra += "\n\nCrash in the previous run:\n```\n" + c + "\n```"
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
		b.WriteString("\nCrash in the previous run:\n" + c + "\n")
	}
	b.WriteString("\nRecent log:\n")
	b.WriteString(logx.Sanitize(strings.Join(logx.Tail(n), "\n")))
	return b.String()
}
