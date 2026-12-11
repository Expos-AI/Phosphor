package render

import (
	"testing"
	"time"

	"github.com/Expos-AI/phosphor/internal/sensors"
)

func TestSkyAndWeatherText(t *testing.T) {
	for code, want := range map[int]sky{0: skyClear, 2: skyPartly, 3: skyCloudy, 45: skyFog, 53: skyDrizzle, 63: skyRain, 81: skyRain, 73: skySnow, 86: skySnow, 95: skyStorm} {
		if got := skyFor(code); got != want {
			t.Errorf("code %d: sky %d, want %d", code, got, want)
		}
	}
	if WeatherText(0) != "Clear" || WeatherText(95) != "Thunderstorm" || WeatherText(65) != "Heavy rain" {
		t.Error("weather text")
	}
}

// Every calendar and weather style draws without trouble on square, round
// and wide screens, with and without weather data, across month shapes and
// both week starts.
func TestCalendarAndWeatherDraw(t *testing.T) {
	r := NewRenderer(NewFonts())
	th := &Theme{Name: "info", Width: 480, Height: 480, Background: Background{Kind: "color", Color: "#000"}}
	th.Widgets = []Widget{
		{Kind: "calendar", X: 10, Y: 10, W: 300, H: 260, Size: 20},
		{Kind: "calendar", X: 10, Y: 300, W: 460, H: 80, Format: "week", Gradient: []string{"#f00", "#00f"}, Glow: 4},
		{Kind: "calendar", X: 320, Y: 10, W: 150, H: 150, Text: "-"},
		{Kind: "weather", X: 10, Y: 390, W: 300, H: 80},
		{Kind: "weather", X: 320, Y: 170, W: 150, H: 60, Format: "compact"},
		{Kind: "weather", X: 320, Y: 240, W: 60, H: 60, Format: "icon", Glow: 3},
	}
	th.Normalize()
	with := map[string]sensors.Reading{"weather.temp": {Value: -3, Unit: "°C"}, "weather.code": {Value: 71}, "weather.isDay": {Value: 0},
		"weather.high": {Value: 1, Unit: "°C"}, "weather.low": {Value: -8, Unit: "°C"}}
	days := []time.Time{
		time.Date(2026, 2, 1, 9, 0, 0, 0, time.UTC),   // February starting on a Sunday
		time.Date(2026, 8, 31, 23, 0, 0, 0, time.UTC), // a six-week month, last day
		time.Date(2024, 2, 29, 12, 0, 0, 0, time.UTC), // leap day
	}
	for _, now := range days {
		for _, clock := range []string{"24h", "12h"} {
			for _, vals := range []map[string]sensors.Reading{nil, with} {
				for _, size := range [][2]int{{480, 480}, {1280, 480}, {640, 640}} {
					v := vals
					img := r.Render(th, size[0], size[1], Context{Now: now, Clock: clock, Fahrenheit: clock == "12h", Round: size[0] == 640,
						Value: func(k string) (sensors.Reading, bool) { x, ok := v[k]; return x, ok }})
					if img.Rect.Dx() != size[0] {
						t.Fatal("bad size")
					}
				}
			}
		}
	}
	if b := r.Boxes(th, Context{Now: days[0]}); len(b) != len(th.Widgets) || b[0].W != 300 || b[0].H != 260 {
		t.Fatalf("editor boxes %+v", b)
	}
}
