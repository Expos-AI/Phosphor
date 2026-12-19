package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestClipEndpoint(t *testing.T) {
	a := newTestApp(t)
	s, host := newTestServer(t, a)
	h := s.handler()
	name := a.ThemeNames()[0]
	th, _ := a.Theme(name)
	url := "http://" + host + "/api/themes/" + strings.ReplaceAll(name, " ", "%20") + "/clip"
	call := func(method, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, url, strings.NewReader(body))
		r.Header.Set("X-Token", s.Token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	w := call(http.MethodGet, "")
	var info struct {
		Width, Height, FPS, MaxSeconds int
	}
	if err := json.Unmarshal(w.Body.Bytes(), &info); w.Code != 200 || err != nil {
		t.Fatalf("info: %d %s", w.Code, w.Body.String())
	}
	if wantW, wantH, _ := clipTarget(a); info.Width != wantW || info.Height != wantH || info.FPS <= 0 || info.MaxSeconds <= 0 {
		t.Errorf("info %+v", info)
	}

	for _, src := range []string{"pic.png", "../../outside.mp4", `..\x.mp4`, "theme.json", ""} {
		if w := call(http.MethodPost, `{"src":`+strconvQuote(src)+`,"start":0,"end":5}`); w.Code != 400 {
			t.Errorf("src %q: %d %s", src, w.Code, w.Body.String())
		}
	}
	if w := call(http.MethodPost, `{"src":`); w.Code != 400 {
		t.Errorf("broken JSON: %d", w.Code)
	}

	// A source ffmpeg cannot cut (or no ffmpeg at all) fails cleanly: the
	// upload stays and no half-written clip is left behind.
	if err := os.WriteFile(filepath.Join(th.Dir, "movie.mp4"), []byte("not a video"), 0o644); err != nil {
		t.Fatal(err)
	}
	if w := call(http.MethodPost, `{"src":"movie.mp4","start":1,"end":6}`); w.Code != 400 {
		t.Errorf("junk video: %d %s", w.Code, w.Body.String())
	}
	entries, _ := os.ReadDir(th.Dir)
	for _, e := range entries {
		if strings.Contains(e.Name(), "-clip") {
			t.Errorf("left behind: %s", e.Name())
		}
	}
	if _, err := os.Stat(filepath.Join(th.Dir, "movie.mp4")); err != nil {
		t.Errorf("source removed after a failed cut: %v", err)
	}
}

func strconvQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
