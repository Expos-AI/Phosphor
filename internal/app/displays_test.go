package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Expos-AI/phosphor/internal/panel"
	"github.com/Expos-AI/phosphor/internal/render"
	"github.com/Expos-AI/phosphor/internal/sensors"
)

type fakeScreens struct {
	added, removed []string
	fail           error
}

func (f *fakeScreens) Candidates() []ScreenCandidate {
	return []ScreenCandidate{{ID: "0416:5408", Name: "Trofeo"}}
}
func (f *fakeScreens) Add(id string) error    { f.added = append(f.added, id); return f.fail }
func (f *fakeScreens) Remove(id string) error { f.removed = append(f.removed, id); return f.fail }

// TestServerRoutesPerScreen checks that each screen keeps its own settings
// and themes behind the one UI server, and that the X-Screen header (or the
// "sc" query, for image tags) picks which one a request is about.
func TestServerRoutesPerScreen(t *testing.T) {
	hub := sensors.NewHub(0, sensors.NewFake())
	fonts := render.NewFonts()
	newApp := func() *App {
		a, err := New(t.TempDir(), panel.NewLink(panel.NewFake(), panel.Options{}), hub, fonts, testPlat{})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	main, extra := newApp(), newApp()
	s, err := NewServer(main, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer s.ln.Close()
	mgr := &fakeScreens{}
	s.Screens = mgr
	s.AddDisplay("345F:9132", "Valkyrie", extra)

	call := func(method, path, screen, body string) (int, map[string]any) {
		t.Helper()
		r := httptest.NewRequest(method, "/api/"+path, strings.NewReader(body))
		r.Header.Set("X-Token", s.Token)
		if screen != "" {
			r.Header.Set("X-Screen", screen)
		}
		w := httptest.NewRecorder()
		s.api(w, r)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}

	// Settings saved on the extra screen stay off the main one.
	cfg := extra.Config()
	cfg.Orientation, cfg.Brightness = 180, 40
	cfg.ExtraScreens = []string{"DEAD:BEEF"} // a stale page must not rewrite the list
	b, _ := json.Marshal(cfg)
	if code, _ := call(http.MethodPut, "config", "345F:9132", string(b)); code != 200 {
		t.Fatalf("config PUT: %d", code)
	}
	if got := extra.Config(); got.Orientation != 180 || got.Brightness != 40 {
		t.Errorf("extra screen config not saved: %+v", got)
	}
	if got := extra.Config(); len(got.ExtraScreens) != 0 {
		t.Errorf("settings save changed the screen list: %v", got.ExtraScreens)
	}
	if got := main.Config(); got.Orientation != 0 || got.Brightness != 100 {
		t.Errorf("main screen config changed: orientation %d brightness %d", got.Orientation, got.Brightness)
	}

	// Themes too.
	other := extra.ThemeNames()[1]
	if code, _ := call(http.MethodPost, "themes/"+other+"/activate", "345F:9132", ""); code != 200 {
		t.Fatalf("activate: %d", code)
	}
	if extra.Config().ActiveTheme != other || main.Config().ActiveTheme == other {
		t.Errorf("activate hit the wrong screen: extra=%q main=%q", extra.Config().ActiveTheme, main.Config().ActiveTheme)
	}

	// state says which screen it describes and lists them all.
	_, st := call(http.MethodGet, "state", "345F:9132", "")
	if st["display"] != "345F:9132" || st["config"].(map[string]any)["orientation"].(float64) != 180 {
		t.Errorf("state for the extra screen: display=%v", st["display"])
	}
	if ds := st["displays"].([]any); len(ds) != 2 || ds[0].(map[string]any)["id"] != MainDisplay || ds[1].(map[string]any)["name"] != "Valkyrie" {
		t.Errorf("displays: %v", st["displays"])
	}
	if cs := st["candidates"].([]any); len(cs) != 1 {
		t.Errorf("candidates: %v", st["candidates"])
	}
	// No header, the "sc" query, and a screen that no longer exists.
	if _, st := call(http.MethodGet, "state", "", ""); st["display"] != MainDisplay {
		t.Errorf("default screen: %v", st["display"])
	}
	if _, st := call(http.MethodGet, "state?sc=345F:9132", "", ""); st["display"] != "345F:9132" {
		t.Errorf("sc query: %v", st["display"])
	}
	if _, st := call(http.MethodGet, "state", "1234:5678", ""); st["display"] != MainDisplay {
		t.Errorf("unknown screen should fall back to main: %v", st["display"])
	}

	// Adding and removing go through the platform's manager.
	if code, _ := call(http.MethodPost, "displays/add?id=0416:5408", "", ""); code != 200 || len(mgr.added) != 1 || mgr.added[0] != "0416:5408" {
		t.Errorf("add: code %d, manager got %v", code, mgr.added)
	}
	mgr.fail = fmt.Errorf("held by another instance")
	if code, out := call(http.MethodPost, "displays/remove?id=345F:9132", "", ""); code != 400 || out["error"] != "held by another instance" {
		t.Errorf("remove error not reported: %d %v", code, out)
	}
	s.RemoveDisplay("345F:9132")
	if _, st := call(http.MethodGet, "state", "345F:9132", ""); st["display"] != MainDisplay || len(st["displays"].([]any)) != 1 {
		t.Errorf("after removal: display=%v displays=%v", st["display"], st["displays"])
	}
	s.Screens = nil
	if code, _ := call(http.MethodPost, "displays/add?id=0416:5408", "", ""); code != 400 {
		t.Errorf("add without a manager: %d", code)
	}
}
