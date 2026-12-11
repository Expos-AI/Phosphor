package app

import (
	"fmt"
	"net/http"
)

// MainDisplay is the id of the screen every Phosphor has. Extra screens are
// identified by their USB id ("345F:9132").
const MainDisplay = "main"

// ScreenCandidate is a plugged-in screen Phosphor could drive but doesn't yet.
type ScreenCandidate struct {
	ID   string `json:"id"` // "VVVV:PPPP"
	Name string `json:"name"`
}

// ScreenManager starts and stops extra screens. The platform provides it;
// without one the app drives a single screen.
type ScreenManager interface {
	// Candidates lists supported screens that are plugged in and not driven.
	Candidates() []ScreenCandidate
	// Add starts driving the screen with this USB id and remembers it.
	Add(id string) error
	// Remove stops driving it and forgets it. Its settings and themes stay
	// on disk.
	Remove(id string) error
}

// display is one extra screen: its own App (settings, themes, render loop
// and link) sharing the main one's sensors and fonts.
type display struct {
	id, name string
	app      *App
}

// AddDisplay makes an extra screen reachable from the UI.
func (s *Server) AddDisplay(id, name string, a *App) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, d := range s.extra {
		if d.id == id {
			s.extra[i] = display{id, name, a}
			return
		}
	}
	s.extra = append(s.extra, display{id, name, a})
}

// RemoveDisplay takes an extra screen out of the UI.
func (s *Server) RemoveDisplay(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, d := range s.extra {
		if d.id == id {
			s.extra = append(s.extra[:i:i], s.extra[i+1:]...)
			return
		}
	}
}

// pick returns the App a request is about: the screen named in the X-Screen
// header (or the "sc" query parameter, for <img> tags), else the main one.
// A screen that was removed meanwhile also falls back to the main one.
func (s *Server) pick(r *http.Request) (*App, string) {
	id := r.Header.Get("X-Screen")
	if id == "" {
		id = r.URL.Query().Get("sc")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, d := range s.extra {
		if d.id == id {
			return d.app, d.id
		}
	}
	return s.App, MainDisplay
}

// displayList describes every driven screen for the UI's switcher.
func (s *Server) displayList() []map[string]any {
	s.mu.Lock()
	all := append([]display{{MainDisplay, "", s.App}}, s.extra...)
	s.mu.Unlock()
	out := make([]map[string]any, 0, len(all))
	for _, d := range all {
		p, connected := d.app.ScreenProfile()
		name := d.name
		if name == "" {
			name = "Main screen"
			if connected {
				vendor := p.Vendor
				if vendor == "" {
					vendor = "Thermalright"
				}
				name = vendor + " screen"
			}
		}
		size := ""
		if connected {
			size = fmt.Sprintf("%d×%d", p.Width, p.Height)
		}
		out = append(out, map[string]any{
			"id": d.id, "name": name, "size": size,
			"state": d.app.Link.Status().State, "connected": connected,
		})
	}
	return out
}

// candidates lists screens that could be added.
func (s *Server) candidates() []ScreenCandidate {
	if s.Screens == nil {
		return nil
	}
	return s.Screens.Candidates()
}
