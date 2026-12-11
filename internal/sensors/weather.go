package sensors

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Expos-AI/phosphor/internal/logx"
)

// Weather reads current conditions from Open-Meteo (open-meteo.com): free,
// no account, no API key. It is off unless the user turns it on and names a
// place; then it makes one request every 15 minutes, sending only the place
// name (once, to look up its coordinates) and the coordinates.
type Weather struct {
	// Settings returns whether weather is on and the place the user typed.
	Settings func() (on bool, place string)
	// UserAgent identifies Phosphor to Open-Meteo.
	UserAgent string

	geoURL, forecastURL string // overridable in tests
	client              *http.Client

	mu       sync.Mutex
	status   string
	readings []Reading
	updated  time.Time
	place    string // place the coordinates below belong to
	lat, lon float64
	label    string // "Berlin, Germany"
	kick     chan struct{}
}

func NewWeather(settings func() (bool, string), userAgent string) *Weather {
	return &Weather{
		Settings:    settings,
		UserAgent:   userAgent,
		geoURL:      "https://geocoding-api.open-meteo.com/v1/search",
		forecastURL: "https://api.open-meteo.com/v1/forecast",
		client:      &http.Client{Timeout: 15 * time.Second},
		status:      "off",
		kick:        make(chan struct{}, 1),
	}
}

func (w *Weather) Name() string { return "Weather" }

func (w *Weather) Status() string { w.mu.Lock(); defer w.mu.Unlock(); return w.status }

// Refresh fetches now (after the settings changed).
func (w *Weather) Refresh() {
	select {
	case w.kick <- struct{}{}:
	default:
	}
}

const weatherEvery = 15 * time.Minute

func (w *Weather) Start(ctx context.Context) error {
	go func() {
		for {
			wait := weatherEvery
			if err := w.update(ctx); err != nil {
				if ctx.Err() != nil {
					return
				}
				wait = 2 * time.Minute
			}
			t := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				t.Stop()
				return
			case <-w.kick:
				t.Stop()
			case <-t.C:
			}
		}
	}()
	return nil
}

func (w *Weather) setStatus(s string) {
	w.mu.Lock()
	w.status = s
	w.mu.Unlock()
}

// update fetches the weather once if it is on.
func (w *Weather) update(ctx context.Context) error {
	on, place := false, ""
	if w.Settings != nil {
		on, place = w.Settings()
	}
	place = strings.TrimSpace(place)
	if !on {
		w.mu.Lock()
		w.status, w.readings = "off", nil
		w.mu.Unlock()
		return nil
	}
	if place == "" {
		w.mu.Lock()
		w.status, w.readings = "on, but no place set (Settings > Weather)", nil
		w.mu.Unlock()
		return nil
	}
	w.mu.Lock()
	known := strings.EqualFold(place, w.place)
	lat, lon, label := w.lat, w.lon, w.label
	w.mu.Unlock()
	if !known {
		var err error
		lat, lon, label, err = w.geocode(ctx, place)
		if err != nil {
			w.setStatus("can't find " + place + ": " + err.Error())
			return err
		}
		w.mu.Lock()
		w.place, w.lat, w.lon, w.label = place, lat, lon, label
		w.mu.Unlock()
	}
	rs, err := w.forecast(ctx, lat, lon, label)
	if err != nil {
		w.setStatus("couldn't get the weather: " + err.Error())
		logx.Debug("weather: %v", err)
		return err
	}
	w.mu.Lock()
	w.readings, w.updated = rs, time.Now()
	w.status = "ok (" + label + ")"
	w.mu.Unlock()
	return nil
}

func (w *Weather) get(ctx context.Context, u string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", w.UserAgent)
	resp, err := w.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out)
}

func (w *Weather) geocode(ctx context.Context, place string) (lat, lon float64, label string, err error) {
	// "City, Country" works better as just the city plus a country filter,
	// but the search handles plain names well; keep it simple.
	name := place
	if i := strings.IndexByte(name, ','); i > 0 {
		name = strings.TrimSpace(name[:i])
	}
	q := url.Values{"name": {name}, "count": {"5"}, "language": {"en"}, "format": {"json"}}
	var res struct {
		Results []struct {
			Name      string  `json:"name"`
			Latitude  float64 `json:"latitude"`
			Longitude float64 `json:"longitude"`
			Country   string  `json:"country"`
			Admin1    string  `json:"admin1"`
		} `json:"results"`
	}
	if err := w.get(ctx, w.geoURL+"?"+q.Encode(), &res); err != nil {
		return 0, 0, "", err
	}
	if len(res.Results) == 0 {
		return 0, 0, "", errors.New("no such place")
	}
	best := res.Results[0]
	// "Paris, Texas": prefer a result whose region or country matches the
	// part after the comma.
	if i := strings.IndexByte(place, ','); i > 0 {
		hint := strings.ToLower(strings.TrimSpace(place[i+1:]))
		for _, r := range res.Results {
			if hint != "" && (strings.HasPrefix(strings.ToLower(r.Admin1), hint) || strings.HasPrefix(strings.ToLower(r.Country), hint)) {
				best = r
				break
			}
		}
	}
	label = best.Name
	if best.Country != "" {
		label += ", " + best.Country
	}
	return best.Latitude, best.Longitude, label, nil
}

func (w *Weather) forecast(ctx context.Context, lat, lon float64, label string) ([]Reading, error) {
	q := url.Values{
		"latitude":      {fmt.Sprintf("%.3f", lat)},
		"longitude":     {fmt.Sprintf("%.3f", lon)},
		"current":       {"temperature_2m,apparent_temperature,relative_humidity_2m,is_day,weather_code,wind_speed_10m"},
		"daily":         {"temperature_2m_max,temperature_2m_min,precipitation_probability_max"},
		"timezone":      {"auto"},
		"forecast_days": {"1"},
	}
	var res struct {
		Current struct {
			Temp     *float64 `json:"temperature_2m"`
			Feels    *float64 `json:"apparent_temperature"`
			Humidity *float64 `json:"relative_humidity_2m"`
			IsDay    *float64 `json:"is_day"`
			Code     *float64 `json:"weather_code"`
			Wind     *float64 `json:"wind_speed_10m"`
		} `json:"current"`
		Daily struct {
			Max  []float64 `json:"temperature_2m_max"`
			Min  []float64 `json:"temperature_2m_min"`
			Rain []float64 `json:"precipitation_probability_max"`
		} `json:"daily"`
	}
	if err := w.get(ctx, w.forecastURL+"?"+q.Encode(), &res); err != nil {
		return nil, err
	}
	if res.Current.Temp == nil || res.Current.Code == nil {
		return nil, errors.New("no current conditions in the reply")
	}
	var out []Reading
	add := func(key, lbl, unit string, v *float64) {
		if v != nil {
			out = append(out, Reading{Key: key, Label: lbl, Group: "Weather", Unit: unit, Value: *v})
		}
	}
	add("weather.temp", "Temperature ("+label+")", "°C", res.Current.Temp)
	add("weather.feels", "Feels like", "°C", res.Current.Feels)
	add("weather.humidity", "Humidity", "%", res.Current.Humidity)
	add("weather.wind", "Wind", "km/h", res.Current.Wind)
	add("weather.code", "Condition code (WMO)", "", res.Current.Code)
	add("weather.isDay", "Daytime (1 = day)", "", res.Current.IsDay)
	if len(res.Daily.Max) > 0 {
		add("weather.high", "Today's high", "°C", &res.Daily.Max[0])
	}
	if len(res.Daily.Min) > 0 {
		add("weather.low", "Today's low", "°C", &res.Daily.Min[0])
	}
	if len(res.Daily.Rain) > 0 {
		add("weather.rain", "Chance of rain today", "%", &res.Daily.Rain[0])
	}
	return out, nil
}

// Poll returns the last good reading, for up to 3 hours.
func (w *Weather) Poll() []Reading {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.readings) == 0 || time.Since(w.updated) > 3*time.Hour {
		return nil
	}
	out := make([]Reading, len(w.readings))
	copy(out, w.readings)
	return out
}
