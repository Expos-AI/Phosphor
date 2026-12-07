package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
)

// Config is everything the user can set. Saved as config.json.
type Config struct {
	ActiveTheme  string `json:"activeTheme"`
	Orientation  int    `json:"orientation"` // 0 / 90 / 180 / 270, as the user sees it
	Brightness   int    `json:"brightness"`  // 1..100
	FPS          int    `json:"fps"`         // render rate for sensor themes
	VideoFPS     int    `json:"videoFps"`    // render rate when the background moves
	Quality      int    `json:"quality"`     // JPEG quality
	Fahrenheit   bool   `json:"fahrenheit"`
	Vivid        int    `json:"vivid"`        // 0..100 mid-tone + colour boost
	Transition   string `json:"transition"`   // theme-change effect
	ClockFormat  string `json:"clockFormat"`  // "24h", "12h" or "12h-ampm"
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
	mu   sync.Mutex
	path string
	cfg  Config
}

func loadConfig(path string) *configStore {
	s := &configStore{path: path, cfg: defaultConfig()}
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &s.cfg)
	}
	s.cfg.sanitize()
	return s
}

func (s *configStore) Get() Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.cfg
	c.CarouselThemes = append([]string(nil), s.cfg.CarouselThemes...)
	c.ExtraScreens = append([]string(nil), s.cfg.ExtraScreens...)
	return c
}

func (s *configStore) Update(f func(*Config)) (Config, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(&s.cfg)
	s.cfg.sanitize()
	b, err := json.MarshalIndent(s.cfg, "", "  ")
	if err != nil {
		return s.cfg, err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return s.cfg, err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return s.cfg, err
	}
	return s.cfg, os.Rename(tmp, s.path)
}
