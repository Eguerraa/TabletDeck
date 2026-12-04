package integrations

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"tabletdeck/internal/protocol"
)

// Weather from Open-Meteo (https://open-meteo.com): free, no account or API key.
func init() {
	register(Spec{
		Type:        "weather",
		Name:        "Weather (Open-Meteo)",
		Description: "Current weather and today's forecast from Open-Meteo, which is free and needs no account. Type a city, or give coordinates. Only the location is sent.",
		Internet:    true,
		Settings: []Field{
			{Key: "location", Label: "City", Type: "string", Placeholder: "London", Help: "Looked up once with Open-Meteo's geocoding. Leave empty if you give coordinates."},
			{Key: "latitude", Label: "Latitude", Type: "number", Placeholder: "38.72"},
			{Key: "longitude", Label: "Longitude", Type: "number", Placeholder: "-9.14"},
			{Key: "units", Label: "Units", Type: "select", Options: []Opt{{"metric", "°C, km/h"}, {"imperial", "°F, mph"}}},
			{Key: "intervalMin", Label: "Refresh every (minutes)", Type: "number", Placeholder: "15"},
		},
		Actions:   []ActionSpec{{Name: "refresh", Label: "Refresh now"}},
		Variables: []string{"temp", "feels", "high", "low", "humidity", "wind", "rain_chance", "summary", "icon", "code", "is_day", "sunrise", "sunset", "place"},
		New:       func() Integration { return &weather{p: newPoller()} },
	})
}

type weather struct {
	p         poller
	mu        sync.Mutex
	last      *protocol.Weather
	geoBase   string // overridable in tests
	meteoBase string
}

// WMO weather interpretation codes, as used by Open-Meteo.
var wmo = map[int][2]string{
	0: {"Clear", "☀️"}, 1: {"Mostly clear", "🌤️"}, 2: {"Partly cloudy", "⛅"}, 3: {"Overcast", "☁️"},
	45: {"Fog", "🌫️"}, 48: {"Freezing fog", "🌫️"},
	51: {"Light drizzle", "🌦️"}, 53: {"Drizzle", "🌦️"}, 55: {"Heavy drizzle", "🌧️"}, 56: {"Freezing drizzle", "🌧️"}, 57: {"Freezing drizzle", "🌧️"},
	61: {"Light rain", "🌦️"}, 63: {"Rain", "🌧️"}, 65: {"Heavy rain", "🌧️"}, 66: {"Freezing rain", "🌧️"}, 67: {"Freezing rain", "🌧️"},
	71: {"Light snow", "🌨️"}, 73: {"Snow", "🌨️"}, 75: {"Heavy snow", "❄️"}, 77: {"Snow grains", "🌨️"},
	80: {"Light showers", "🌦️"}, 81: {"Showers", "🌧️"}, 82: {"Violent showers", "⛈️"}, 85: {"Snow showers", "🌨️"}, 86: {"Snow showers", "❄️"},
	95: {"Thunderstorm", "⛈️"}, 96: {"Thunderstorm, hail", "⛈️"}, 99: {"Thunderstorm, hail", "⛈️"},
}

func (w *weather) Run(ctx context.Context, env *Env) error {
	var cfg struct {
		Location    string   `json:"location"`
		Latitude    *float64 `json:"latitude"`
		Longitude   *float64 `json:"longitude"`
		Units       string   `json:"units"`
		IntervalMin float64  `json:"intervalMin"`
	}
	if err := settings(env, &cfg); err != nil {
		return fail(env, "%v", err)
	}
	if w.geoBase == "" {
		w.geoBase = "https://geocoding-api.open-meteo.com"
	}
	if w.meteoBase == "" {
		w.meteoBase = "https://api.open-meteo.com"
	}
	if cfg.IntervalMin < 5 {
		cfg.IntervalMin = 15
	}
	var lat, lon float64
	place := strings.TrimSpace(cfg.Location)
	geo := newJSONAPI(w.geoBase, nil, nil)
	resolved := cfg.Latitude != nil && cfg.Longitude != nil
	if resolved {
		lat, lon = *cfg.Latitude, *cfg.Longitude
	} else if place == "" {
		return fail(env, "type a city, or give latitude and longitude")
	}
	api := newJSONAPI(w.meteoBase, nil, nil)
	return w.p.loop(ctx, env, time.Duration(cfg.IntervalMin*float64(time.Minute)), func(ctx context.Context) (map[string]any, error) {
		if !resolved {
			var g struct {
				Results []struct {
					Name      string  `json:"name"`
					Country   string  `json:"country"`
					Latitude  float64 `json:"latitude"`
					Longitude float64 `json:"longitude"`
				} `json:"results"`
			}
			if err := geo.do(ctx, "GET", "/v1/search?count=1&format=json&name="+url.QueryEscape(place), nil, &g); err != nil {
				return nil, fmt.Errorf("looking up %q: %w", place, err)
			}
			if len(g.Results) == 0 {
				return nil, fmt.Errorf("Open-Meteo doesn't know a place called %q", place)
			}
			r := g.Results[0]
			lat, lon, place, resolved = r.Latitude, r.Longitude, r.Name, true
		}
		q := url.Values{}
		q.Set("latitude", strconv.FormatFloat(lat, 'f', 4, 64))
		q.Set("longitude", strconv.FormatFloat(lon, 'f', 4, 64))
		q.Set("current", "temperature_2m,apparent_temperature,relative_humidity_2m,weather_code,wind_speed_10m,is_day")
		q.Set("daily", "temperature_2m_max,temperature_2m_min,precipitation_probability_max,sunrise,sunset")
		q.Set("timezone", "auto")
		q.Set("hourly", "temperature_2m,weather_code,precipitation_probability,is_day")
		q.Set("forecast_days", "2")
		if cfg.Units == "imperial" {
			q.Set("temperature_unit", "fahrenheit")
			q.Set("wind_speed_unit", "mph")
		}
		var f struct {
			Current struct {
				Temp     float64 `json:"temperature_2m"`
				Feels    float64 `json:"apparent_temperature"`
				Humidity float64 `json:"relative_humidity_2m"`
				Code     int     `json:"weather_code"`
				Wind     float64 `json:"wind_speed_10m"`
				IsDay    int     `json:"is_day"`
			} `json:"current"`
			Daily struct {
				Max     []float64  `json:"temperature_2m_max"`
				Min     []float64  `json:"temperature_2m_min"`
				Rain    []*float64 `json:"precipitation_probability_max"`
				Sunrise []string   `json:"sunrise"`
				Sunset  []string   `json:"sunset"`
			} `json:"daily"`
			Hourly struct {
				Time []string   `json:"time"`
				Temp []float64  `json:"temperature_2m"`
				Code []int      `json:"weather_code"`
				Rain []*float64 `json:"precipitation_probability"`
				Day  []int      `json:"is_day"`
			} `json:"hourly"`
			Offset int `json:"utc_offset_seconds"`
		}
		if err := api.do(ctx, "GET", "/v1/forecast?"+q.Encode(), nil, &f); err != nil {
			return nil, fmt.Errorf("Open-Meteo: %w", err)
		}
		c := f.Current
		desc, ok := wmo[c.Code]
		if !ok {
			desc = [2]string{"Unknown", "🌡️"}
		}
		icon := desc[1]
		if c.IsDay == 0 && (c.Code == 0 || c.Code == 1) {
			icon = "🌙"
		}
		v := map[string]any{
			"temp": round1(c.Temp), "feels": round1(c.Feels), "humidity": c.Humidity, "wind": round1(c.Wind),
			"code": float64(c.Code), "summary": desc[0], "icon": icon, "is_day": c.IsDay == 1, "place": place,
		}
		if len(f.Daily.Max) > 0 && len(f.Daily.Min) > 0 {
			v["high"], v["low"] = round1(f.Daily.Max[0]), round1(f.Daily.Min[0])
		}
		if len(f.Daily.Rain) > 0 && f.Daily.Rain[0] != nil {
			v["rain_chance"] = *f.Daily.Rain[0]
		}
		hm := func(s []string) string { // "2026-12-03T07:42" -> "07:42"
			if len(s) == 0 || len(s[0]) < 16 {
				return ""
			}
			return s[0][11:16]
		}
		v["sunrise"], v["sunset"] = hm(f.Daily.Sunrise), hm(f.Daily.Sunset)

		units := "metric"
		if cfg.Units == "imperial" {
			units = "imperial"
		}
		snap := &protocol.Weather{Place: place, Units: units, Temp: round1(c.Temp), Feels: round1(c.Feels), Code: c.Code,
			IsDay: c.IsDay == 1, Summary: desc[0], Wind: round1(c.Wind), Humidity: c.Humidity,
			Sunrise: v["sunrise"].(string), Sunset: v["sunset"].(string)}
		if h, ok := v["high"].(float64); ok {
			snap.High, snap.Low = h, v["low"].(float64)
		}
		if r, ok := v["rain_chance"].(float64); ok {
			snap.RainChance = r
		}
		zone := time.FixedZone("", f.Offset)
		now := time.Now().Add(-time.Hour)
		hr := f.Hourly
		for i, ts := range hr.Time {
			t, err := time.ParseInLocation("2006-01-02T15:04", ts, zone)
			if err != nil || t.Before(now) || i >= len(hr.Temp) || i >= len(hr.Code) {
				continue
			}
			wh := protocol.WeatherHour{T: t.Unix(), Temp: round1(hr.Temp[i]), Code: hr.Code[i]}
			if i < len(hr.Rain) && hr.Rain[i] != nil {
				wh.Rain = *hr.Rain[i]
			}
			if i < len(hr.Day) {
				wh.IsDay = hr.Day[i] == 1
			}
			snap.Hours = append(snap.Hours, wh)
			if len(snap.Hours) == 13 {
				break
			}
		}
		w.mu.Lock()
		w.last = snap
		w.mu.Unlock()
		return v, nil
	})
}

// Weather returns the last forecast, for the home screen.
func (w *weather) Weather() *protocol.Weather {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.last
}

func (w *weather) Act(_ context.Context, action string, _ json.RawMessage) error {
	if action != "refresh" {
		return ErrUnknownAction
	}
	w.p.Kick()
	return nil
}
