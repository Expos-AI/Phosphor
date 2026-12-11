package sensors

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWeatherOffMakesNoRequests(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++ }))
	defer srv.Close()
	w := NewWeather(func() (bool, string) { return false, "Berlin" }, "test")
	w.geoURL, w.forecastURL = srv.URL+"/geo", srv.URL+"/fc"
	if err := w.update(context.Background()); err != nil {
		t.Fatal(err)
	}
	if hits != 0 || w.Poll() != nil || w.Status() != "off" {
		t.Fatalf("weather off: %d requests, status %q", hits, w.Status())
	}
}

func TestWeatherFetch(t *testing.T) {
	var geo, fc int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != "Phosphor/test" {
			t.Errorf("user agent %q", r.Header.Get("User-Agent"))
		}
		switch r.URL.Path {
		case "/geo":
			geo++
			if r.URL.Query().Get("name") != "Paris" {
				t.Errorf("geocoded %q", r.URL.Query().Get("name"))
			}
			w.Write([]byte(`{"results":[{"name":"Paris","latitude":48.85,"longitude":2.35,"country":"France","admin1":"Île-de-France"},
				{"name":"Paris","latitude":33.66,"longitude":-95.55,"country":"United States","admin1":"Texas"}]}`))
		case "/fc":
			fc++
			if !strings.HasPrefix(r.URL.Query().Get("latitude"), "33.66") {
				t.Errorf("wrong place: %s", r.URL.RawQuery)
			}
			w.Write([]byte(`{"current":{"temperature_2m":21.4,"apparent_temperature":20,"relative_humidity_2m":40,"is_day":1,"weather_code":2,"wind_speed_10m":11},
				"daily":{"temperature_2m_max":[25.1],"temperature_2m_min":[12.9],"precipitation_probability_max":[10]}}`))
		}
	}))
	defer srv.Close()
	w := NewWeather(func() (bool, string) { return true, "Paris, Texas" }, "Phosphor/test")
	w.geoURL, w.forecastURL = srv.URL+"/geo", srv.URL+"/fc"
	for i := 0; i < 2; i++ {
		if err := w.update(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if geo != 1 || fc != 2 {
		t.Fatalf("geocode %d times, forecast %d times; the place should be looked up once", geo, fc)
	}
	got := map[string]float64{}
	for _, r := range w.Poll() {
		got[r.Key] = r.Value
	}
	if got["weather.temp"] != 21.4 || got["weather.code"] != 2 || got["weather.high"] != 25.1 || got["weather.isDay"] != 1 {
		t.Fatalf("readings %v", got)
	}
	if !strings.Contains(w.Status(), "Paris, United States") {
		t.Fatalf("status %q", w.Status())
	}
}

func TestWeatherUnknownPlace(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{}`)) }))
	defer srv.Close()
	w := NewWeather(func() (bool, string) { return true, "Nowhereville" }, "test")
	w.geoURL, w.forecastURL = srv.URL+"/geo", srv.URL+"/fc"
	if err := w.update(context.Background()); err == nil || !strings.Contains(w.Status(), "can't find") {
		t.Fatalf("status %q", w.Status())
	}
}
