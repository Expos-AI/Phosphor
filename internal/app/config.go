package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Expos-AI/phosphor/internal/logx"
	"github.com/Expos-AI/phosphor/internal/lowpriv"
)

// Config is everything the user can set. Saved as config.json.
type Config struct {
	ActiveTheme string `json:"activeTheme"`
	Orientation int    `json:"orientation"` // 0 / 90 / 180 / 270, as the user sees it
	Brightness  int    `json:"brightness"`  // 1..100
	FPS         int    `json:"fps"`         // render rate for sensor themes
	VideoFPS    int    `json:"videoFps"`    // render rate when the background moves
	Quality     int    `json:"quality"`     // JPEG quality
	Fahrenheit  bool   `json:"fahrenheit"`
	Vivid       int    `json:"vivid"`       // 0..100 mid-tone + colour boost
	Transition  string `json:"transition"`  // theme-change effect
	ClockFormat string `json:"clockFormat"` // "24h", "12h" or "12h-ampm"

	// Weather is off unless turned on: it is the one feature that goes
	// online regularly (Open-Meteo, every 15 minutes, no account).
	WeatherOn    bool   `json:"weatherOn"`
	WeatherPlace string `json:"weatherPlace"` // city as typed, e.g. "Austin, Texas"
	Splash       bool   `json:"splash"`       // boot animation when the panel connects
	SmoothValues bool   `json:"smoothValues"` // glide between sensor readings (costs CPU)

	Carousel        bool     `json:"carousel"`
	CarouselThemes  []string `json:"carouselThemes"`
	CarouselSeconds int      `json:"carouselSeconds"`

	NightMode       bool   `json:"nightMode"`
	NightStart      string `json:"nightStart"` // "23:00"
	NightEnd        string `json:"nightEnd"`   // "07:00"
	NightBrightness int    `json:"nightBrightness"`

	// Brand and Screen come from the first-run picker ("" = not picked yet).
	// They set the preview size and shape and the help text; a connected
	// screen always uses what it reports.
	Brand  string `json:"brand"`
	Screen string `json:"screen"`

	// CloseTRCC closes TRCC whenever it starts: two programs driving the
	// same screen make it reject commands and drop out.
	CloseTRCC bool `json:"closeTRCC"`

	// ScreenOffWithDisplay blanks the cooler screen (black frame, rendering
	// paused) while Windows has the monitors off, and before sleep.
	ScreenOffWithDisplay bool `json:"screenOffWithDisplay"`

	// LightSync makes the motherboard's lights (ASUS Aura) take the colour
	// of what this screen shows.
	LightSync bool `json:"lightSync"`

	// ExtraScreens are the screens driven besides the main one, as "VVVV:PPPP"
	// USB ids. Each has its own settings and themes; only the main screen's
	// config uses this list. ExtraScreensAdopted records that the folders of
	// earlier -device instances were looked at once.
	ExtraScreens        []string `json:"extraScreens"`
	ExtraScreensAdopted bool     `json:"extraScreensAdopted"`

	AllowDeviceReset bool   `json:"allowDeviceReset"`
	HealthCheck      bool   `json:"healthCheck"`
	LHMPath          string `json:"lhmPath"`
	FFmpegPath       string `json:"ffmpegPath"`
	Verbose          bool   `json:"verbose"`
}

func defaultConfig() Config {
	return Config{
		ActiveTheme: "Dual Rings", Brightness: 100, FPS: 10, VideoFPS: 24, Quality: 90,
		CarouselSeconds: 30, NightStart: "23:00", NightEnd: "07:00", NightBrightness: 25,
		AllowDeviceReset: true, HealthCheck: true, CloseTRCC: true, ScreenOffWithDisplay: true, SmoothValues: true,
		Vivid: 30, Transition: "glitch", Splash: true, ClockFormat: "24h",
	}
}

func (c *Config) sanitize() {
	d := defaultConfig()
	switch c.Orientation {
	case 0, 90, 180, 270:
	default:
		c.Orientation = 0
	}
	c.Brightness = clamp(c.Brightness, 1, 100, d.Brightness)
	c.FPS = clamp(c.FPS, 1, 30, d.FPS)
	c.VideoFPS = clamp(c.VideoFPS, 5, 30, d.VideoFPS)
	c.Quality = clamp(c.Quality, 40, 100, d.Quality)
	c.CarouselSeconds = clamp(c.CarouselSeconds, 5, 3600, d.CarouselSeconds)
	c.NightBrightness = clamp(c.NightBrightness, 0, 100, d.NightBrightness)
	c.Vivid = max(0, min(c.Vivid, 100))
	ok := false
	for _, t := range []string{"glitch", "fade", "slide", "wipe", "none"} {
		ok = ok || c.Transition == t
	}
	if !ok {
		c.Transition = d.Transition
	}
	c.WeatherPlace = strings.TrimSpace(c.WeatherPlace)
	if len(c.WeatherPlace) > 100 {
		// Cut at a character boundary: half a letter is invalid UTF-8.
		cut := 100
		for cut > 0 && !utf8.RuneStart(c.WeatherPlace[cut]) {
			cut--
		}
		c.WeatherPlace = c.WeatherPlace[:cut]
	}
	c.WeatherPlace = strings.ToValidUTF8(c.WeatherPlace, "")
	if c.ClockFormat != "12h" && c.ClockFormat != "12h-ampm" {
		c.ClockFormat = "24h"
	}
	if c.NightStart == "" {
		c.NightStart = d.NightStart
	}
	if c.NightEnd == "" {
		c.NightEnd = d.NightEnd
	}
}

func clamp(v, lo, hi, def int) int {
	if v == 0 && lo > 0 {
		return def
	}
	return max(lo, min(v, hi))
}

type configStore struct {
	mu   sync.Mutex // guards cfg and unread; held only for a copy or a swap
	wmu  sync.Mutex // one Update at a time (it writes the file)
	path string
	cfg  Config
	// unread: config.json is there but could not be read at start. Update
	// must not replace it with defaults until a read has worked.
	unread bool
}

// readConfigFile reads config.json, retrying a few times when something
// (antivirus, a backup tool) holds the file for a moment.
func readConfigFile(path string, tries int) ([]byte, error) {
	var b []byte
	var err error
	for i := 0; i < tries; i++ {
		if i > 0 {
			time.Sleep(100 * time.Millisecond)
		}
		err = lowpriv.AsUser(func() (err error) { b, err = os.ReadFile(path); return err })
		if err == nil || errors.Is(err, fs.ErrNotExist) {
			break
		}
	}
	return b, err
}

// decodeConfig fills c from the bytes of config.json. A file that isn't
// valid JSON is kept as config.json.bad (so the settings can be rescued) and
// the fields that could not be read stay at what c had.
func decodeConfig(path string, b []byte, c *Config) {
	if err := json.Unmarshal(b, c); err != nil {
		bad := path + ".bad"
		logx.Warn("config.json is damaged (%v): using defaults for what could not be read; the damaged file is kept as %s", err, bad)
		if werr := lowpriv.AsUser(func() error { return os.WriteFile(bad, b, 0o644) }); werr != nil {
			logx.Warn("could not keep the damaged config.json: %v", werr)
		}
	}
	c.sanitize()
}

func loadConfig(path string) *configStore {
	s := &configStore{path: path, cfg: defaultConfig()}
	b, err := readConfigFile(path, 5)
	switch {
	case err == nil:
		decodeConfig(path, b, &s.cfg)
	case errors.Is(err, fs.ErrNotExist): // first run
	default:
		logx.Warn("config.json can't be read (%v): running with default settings; the file is left alone", err)
		s.unread = true
	}
	s.cfg.sanitize()
	return s
}

func (s *configStore) Get() Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg.clone()
}

// clone copies c with its own slices.
func (c Config) clone() Config {
	c.CarouselThemes = append([]string(nil), c.CarouselThemes...)
	c.ExtraScreens = append([]string(nil), c.ExtraScreens...)
	return c
}

// Update changes the settings and saves them. The new settings take effect
// only once they are on disk: if the save fails, the old ones stay, so the
// UI and the file agree. The file is written outside mu, which the render
// loop takes every frame.
func (s *configStore) Update(f func(*Config)) (Config, error) {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	s.mu.Lock()
	unread := s.unread
	s.mu.Unlock()
	if unread {
		b, err := readConfigFile(s.path, 1)
		switch {
		case err == nil:
			c := defaultConfig()
			decodeConfig(s.path, b, &c)
			s.mu.Lock()
			s.cfg, s.unread = c, false
			s.mu.Unlock()
		case errors.Is(err, fs.ErrNotExist):
			s.mu.Lock()
			s.unread = false
			s.mu.Unlock()
		default:
			return s.Get(), fmt.Errorf("settings not saved: config.json still can't be read: %w", err)
		}
	}
	next := s.Get()
	f(&next)
	next.sanitize()
	next = next.clone() // f may have put in slices it keeps using
	b, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return s.Get(), err
	}
	if err := writeFileSynced(s.path, b); err != nil {
		return s.Get(), fmt.Errorf("settings not saved: %w", err)
	}
	s.mu.Lock()
	s.cfg = next
	s.mu.Unlock()
	return next.clone(), nil
}

// writeFileSynced replaces path with b: a temp file next to it, flushed to
// disk, then renamed over it, so a crash or power cut leaves the old file or
// the new one, never half of one. The folder is the user's (%APPDATA%), so
// this runs with the user's rights.
func writeFileSynced(path string, b []byte) error {
	return lowpriv.AsUser(func() error { return writeFileSyncedAsUser(path, b) })
}

func writeFileSyncedAsUser(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}
