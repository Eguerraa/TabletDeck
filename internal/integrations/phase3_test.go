package integrations

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"tabletdeck/internal/protocol"
)

// harness runs an integration and collects what it publishes.
type harness struct {
	t      *testing.T
	mu     sync.Mutex
	vars   map[string]any
	err    error
	runs   []protocol.Action
	cancel context.CancelFunc
}

func start(t *testing.T, impl Integration, settings map[string]any, secrets map[string]string) *harness {
	t.Helper()
	h := &harness{t: t, vars: map[string]any{}}
	raw, _ := json.Marshal(settings)
	env := &Env{ID: "x", Settings: raw, Secrets: secrets,
		SetVars:  func(v map[string]any) { h.mu.Lock(); h.vars = v; h.mu.Unlock() },
		Logf:     func(string, ...any) {},
		SetError: func(err error) { h.mu.Lock(); h.err = err; h.mu.Unlock() },
		RunAction: func(_ context.Context, _ string, a protocol.Action) error {
			h.mu.Lock()
			h.runs = append(h.runs, a)
			h.mu.Unlock()
			return nil
		}}
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	go impl.Run(ctx, env)
	t.Cleanup(cancel)
	return h
}

// wait polls until cond holds on the published variables.
func (h *harness) wait(what string, cond func(v map[string]any) bool) map[string]any {
	h.t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		h.mu.Lock()
		v, err := h.vars, h.err
		h.mu.Unlock()
		if cond(v) {
			return v
		}
		_ = err
		time.Sleep(20 * time.Millisecond)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.t.Fatalf("%s: vars %v, error %v", what, h.vars, h.err)
	return nil
}

func (h *harness) waitErr(contains string) {
	h.t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		h.mu.Lock()
		err := h.err
		h.mu.Unlock()
		if err != nil && strings.Contains(err.Error(), contains) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.t.Fatalf("expected error containing %q, got %v", contains, h.err)
}

func act(t *testing.T, i Integration, action string, p map[string]any) error {
	t.Helper()
	raw, _ := json.Marshal(p)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return i.Act(ctx, action, raw)
}

// ---------- timer ----------

func TestTimer(t *testing.T) {
	now := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	var got map[string]any
	tm := &timer{now: func() time.Time { return now }, cfg: timerCfg{WorkMin: 25, BreakMin: 5, LongBreakMin: 15, Rounds: 2},
		env: &Env{SetVars: func(v map[string]any) { got = v }}}
	tm.step()
	if got["phase"] != "" || got["running"] != false || got["remaining"] != "" {
		t.Fatalf("idle: %v", got)
	}
	tm.Act(context.Background(), "pomodoro", nil)
	tm.step()
	if got["phase"] != "work" || got["remaining"] != "25:00" || got["running"] != true {
		t.Fatalf("started: %v", got)
	}
	now = now.Add(10 * time.Minute)
	tm.Act(context.Background(), "pause", nil)
	now = now.Add(time.Hour) // paused: no time passes
	tm.step()
	if got["remaining"] != "15:00" || got["paused"] != true || got["progress"] != 40.0 {
		t.Fatalf("paused: %v", got)
	}
	tm.Act(context.Background(), "pomodoro", nil) // resume
	now = now.Add(15 * time.Minute)
	tm.step()
	if got["phase"] != "break" || got["done"] != true || got["round"] != 1.0 || got["running"] != false || got["completed"] != 1.0 {
		t.Fatalf("after work: %v", got)
	}
	tm.Act(context.Background(), "pause", nil) // start the break
	now = now.Add(5 * time.Minute)
	tm.step()
	if got["phase"] != "work" {
		t.Fatalf("after break: %v", got)
	}
	tm.Act(context.Background(), "skip", nil) // second work session counts, then long break
	tm.step()
	if got["phase"] != "long break" || got["remaining"] != "15:00" || got["running"] != true || got["done"] != false {
		t.Fatalf("skip to long break: %v", got)
	}
	tm.Act(context.Background(), "start", json.RawMessage(`{"minutes":"3","label":"Tea"}`))
	now = now.Add(time.Minute)
	tm.step()
	if got["phase"] != "timer" || got["label"] != "Tea" || got["remaining"] != "02:00" {
		t.Fatalf("plain timer: %v", got)
	}
	now = now.Add(2 * time.Minute)
	tm.step()
	if got["phase"] != "" || got["done"] != true {
		t.Fatalf("plain timer done: %v", got)
	}
	if err := tm.Act(context.Background(), "start", json.RawMessage(`{"minutes":"0"}`)); err == nil {
		t.Error("0 minutes should fail")
	}
}

// ---------- clocks ----------

func TestClocks(t *testing.T) {
	ny, _ := time.LoadLocation("America/New_York")
	kol, _ := time.LoadLocation("Asia/Kolkata")
	lis, _ := time.LoadLocation("Europe/London")
	now := time.Date(2026, 12, 3, 15, 5, 0, 0, lis)
	v := clockVars([]clock{{"ny", ny}, {"india", kol}, {"home", lis}}, now, "15:04")
	if v["ny.time"] != "10:05" || v["ny.hour"] != 10.0 || v["india.time"] != "20:35" || v["india.offset"] != "+5.5h" || v["home.offset"] != "same time" || v["ny.day"] != "Thu" {
		t.Errorf("%v", v)
	}
	h := start(t, &clocks{}, map[string]any{"clocks": []map[string]string{{"name": "X", "timezone": "Mars/Base"}}}, nil)
	h.waitErr("unknown time zone")
}

// ---------- weather ----------

func TestWeather(t *testing.T) {
	var q string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/search":
			if r.URL.Query().Get("name") == "Nowhere" {
				w.Write([]byte(`{"generationtime_ms":0.1}`))
				return
			}
			w.Write([]byte(`{"results":[{"name":"London","country":"United Kingdom","latitude":51.50853,"longitude":-0.12574}]}`))
		case "/v1/forecast":
			q = r.URL.RawQuery
			w.Write([]byte(`{"current":{"temperature_2m":17.26,"apparent_temperature":15.9,"relative_humidity_2m":72,"weather_code":61,"wind_speed_10m":14.4,"is_day":1},
				"daily":{"temperature_2m_max":[18.3],"temperature_2m_min":[11.1],"precipitation_probability_max":[80],"sunrise":["2026-12-03T07:39"],"sunset":["2026-12-03T17:14"]},
				"utc_offset_seconds":0,
				"hourly":{"time":["2000-01-01T00:00","2999-01-01T10:00","2999-01-01T11:00"],"temperature_2m":[1,15.04,16],"weather_code":[0,3,61],"precipitation_probability":[0,10,null],"is_day":[0,1,1]}}`))
		}
	}))
	defer srv.Close()
	wx := &weather{p: newPoller(), geoBase: srv.URL, meteoBase: srv.URL}
	h := start(t, wx, map[string]any{"location": "london"}, nil)
	v := h.wait("weather", func(v map[string]any) bool { return v["temp"] != nil })
	// The home screen's forecast: past hours dropped, missing rain chance is zero.
	if snap := wx.Weather(); snap == nil || snap.Place != "London" || snap.High != 18.3 || len(snap.Hours) != 2 || snap.Hours[0].Temp != 15 || snap.Hours[1].Code != 61 || snap.Hours[1].Rain != 0 || !snap.Hours[0].IsDay {
		t.Errorf("forecast: %+v", snap)
	}
	if v["temp"] != 17.3 || v["summary"] != "Light rain" || v["high"] != 18.3 || v["rain_chance"] != 80.0 || v["sunrise"] != "07:39" || v["place"] != "London" {
		t.Errorf("vars: %v", v)
	}
	if !strings.Contains(q, "latitude=51.5085") || strings.Contains(q, "fahrenheit") {
		t.Errorf("query: %s", q)
	}
	h2 := start(t, &weather{p: newPoller(), geoBase: srv.URL, meteoBase: srv.URL}, map[string]any{"location": "Nowhere"}, nil)
	h2.waitErr("doesn't know a place")
	h3 := start(t, &weather{p: newPoller(), geoBase: srv.URL, meteoBase: srv.URL}, map[string]any{"latitude": 40.7, "longitude": -74, "units": "imperial"}, nil)
	h3.wait("coords", func(v map[string]any) bool { return v["temp"] != nil })
	if !strings.Contains(q, "temperature_unit=fahrenheit") || !strings.Contains(q, "latitude=40.7000") {
		t.Errorf("imperial query: %s", q)
	}
}

// ---------- Pi-hole and AdGuard ----------

func TestPihole(t *testing.T) {
	var mu sync.Mutex
	blocking, timer, logins, logouts := "enabled", 0, 0, 0
	sid := "sid-1"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path == "/api/auth" {
			if r.Method == "DELETE" {
				logouts++
				w.WriteHeader(204)
				return
			}
			var b struct{ Password string }
			json.NewDecoder(r.Body).Decode(&b)
			if b.Password != "app-pw" {
				w.WriteHeader(401)
				w.Write([]byte(`{"session":{"valid":false,"sid":null}}`))
				return
			}
			logins++
			sid = fmt.Sprintf("sid-%d", logins)
			w.Write([]byte(`{"session":{"valid":true,"totp":false,"sid":"` + sid + `","validity":1800}}`))
			return
		}
		if r.Header.Get("X-FTL-SID") != sid {
			w.WriteHeader(401)
			w.Write([]byte(`{"error":{"key":"unauthorized"}}`))
			return
		}
		switch {
		case r.URL.Path == "/api/dns/blocking" && r.Method == "GET":
			if timer > 0 {
				fmt.Fprintf(w, `{"blocking":%q,"timer":%d}`, blocking, timer)
			} else {
				fmt.Fprintf(w, `{"blocking":%q,"timer":null}`, blocking)
			}
		case r.URL.Path == "/api/dns/blocking" && r.Method == "POST":
			var b struct {
				Blocking bool
				Timer    int
			}
			json.NewDecoder(r.Body).Decode(&b)
			blocking, timer = map[bool]string{true: "enabled", false: "disabled"}[b.Blocking], b.Timer
			w.Write([]byte(`{}`))
		case r.URL.Path == "/api/stats/summary":
			w.Write([]byte(`{"queries":{"total":2000,"blocked":250,"percent_blocked":12.5}}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	d := &dnsBlock{kind: "pihole", p: newPoller()}
	h := start(t, d, map[string]any{"url": srv.URL, "intervalSec": 5}, map[string]string{"password": "app-pw"})
	v := h.wait("stats", func(v map[string]any) bool { return v["queries"] == 2000.0 })
	if v["blocking"] != true || v["percent_blocked"] != 12.5 || v["paused_for"] != "" {
		t.Errorf("vars: %v", v)
	}
	if err := act(t, d, "pause", map[string]any{"minutes": "2"}); err != nil {
		t.Fatal(err)
	}
	v = h.wait("paused", func(v map[string]any) bool { return v["blocking"] == false })
	if v["paused_for"] != "02:00" {
		t.Errorf("paused: %v", v)
	}
	// Session expires: the next call logs in again.
	mu.Lock()
	sid = "expired"
	mu.Unlock()
	if err := act(t, d, "toggle", nil); err != nil { // paused -> resume
		t.Fatal(err)
	}
	h.wait("resumed", func(v map[string]any) bool { return v["blocking"] == true })
	mu.Lock()
	if logins < 2 || timer != 0 {
		t.Errorf("logins %d timer %d", logins, timer)
	}
	mu.Unlock()
	h.cancel()
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	if logouts != 1 {
		t.Errorf("logouts %d", logouts)
	}
	mu.Unlock()

	bad := start(t, &dnsBlock{kind: "pihole", p: newPoller()}, map[string]any{"url": srv.URL}, map[string]string{"password": "nope"})
	bad.waitErr("refused the password")
}

func TestAdGuard(t *testing.T) {
	var mu sync.Mutex
	enabled, duration := true, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok || u != "admin" || p != "pw" {
			w.WriteHeader(401)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/control/status":
			left := 0
			if !enabled {
				left = duration
			}
			fmt.Fprintf(w, `{"protection_enabled":%v,"protection_disabled_duration":%d,"running":true}`, enabled, left)
		case "/control/stats":
			w.Write([]byte(`{"num_dns_queries":400,"num_blocked_filtering":100}`))
		case "/control/protection":
			var b struct {
				Enabled  bool
				Duration int
			}
			json.NewDecoder(r.Body).Decode(&b)
			enabled, duration = b.Enabled, b.Duration
		}
	}))
	defer srv.Close()
	d := &dnsBlock{kind: "adguard", p: newPoller()}
	h := start(t, d, map[string]any{"url": srv.URL, "username": "admin"}, map[string]string{"password": "pw"})
	v := h.wait("stats", func(v map[string]any) bool { return v["queries"] == 400.0 })
	if v["percent_blocked"] != 25.0 || v["blocking"] != true {
		t.Errorf("vars: %v", v)
	}
	if err := act(t, d, "toggle", nil); err != nil {
		t.Fatal(err)
	}
	v = h.wait("paused", func(v map[string]any) bool { return v["blocking"] == false })
	if v["paused_for"] != "05:00" {
		t.Errorf("paused: %v", v)
	}
	bad := start(t, &dnsBlock{kind: "adguard", p: newPoller()}, map[string]any{"url": srv.URL, "username": "admin"}, map[string]string{"password": "x"})
	bad.waitErr("refused the username or password")
}

// ---------- NUT ----------

func fakeNUT(t *testing.T, status string) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				r := bufio.NewReader(c)
				for {
					l, err := r.ReadString('\n')
					if err != nil {
						return
					}
					switch strings.TrimSpace(l) {
					case "LIST UPS":
						io.WriteString(c, "BEGIN LIST UPS\nUPS myups \"Back-UPS ES 700\"\nEND LIST UPS\n")
					case "LIST VAR myups":
						io.WriteString(c, "BEGIN LIST VAR myups\nVAR myups battery.charge \"87\"\nVAR myups battery.runtime \"1830\"\n"+
							"VAR myups ups.status \""+status+"\"\nVAR myups ups.load \"23\"\nVAR myups ups.mfr \"APC\"\nVAR myups ups.model \"Back-UPS \\\"ES\\\" 700\"\n"+
							"VAR myups input.voltage \"229.0\"\nEND LIST VAR myups\n")
					case "LOGOUT":
						io.WriteString(c, "OK Goodbye\n")
						return
					default:
						io.WriteString(c, "ERR UNKNOWN-UPS\n")
					}
				}
			}(c)
		}
	}()
	return ln.Addr().String()
}

func TestNUT(t *testing.T) {
	addr := fakeNUT(t, "OB DISCHRG LB")
	h := start(t, &nut{p: newPoller()}, map[string]any{"address": addr}, nil)
	v := h.wait("ups", func(v map[string]any) bool { return v["charge"] != nil })
	if v["charge"] != 87.0 || v["runtime_min"] != 30.0 || v["on_battery"] != true || v["online"] != false || v["low_battery"] != true ||
		v["load"] != 23.0 || v["input_voltage"] != 229.0 || v["model"] != `APC Back-UPS "ES" 700` {
		t.Errorf("vars: %v", v)
	}
	bad := start(t, &nut{p: newPoller()}, map[string]any{"address": addr, "ups": "other"}, nil)
	bad.waitErr("no UPS with that name")
}

// ---------- Elgato and WLED ----------

func TestKeyLight(t *testing.T) {
	var mu sync.Mutex
	on, bri, temp := 0, 40, 200
	var puts []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path != "/elgato/lights" {
			w.WriteHeader(404)
			return
		}
		if r.Method == "PUT" {
			b, _ := io.ReadAll(r.Body)
			puts = append(puts, string(b))
			var x elgatoLights
			json.Unmarshal(b, &x)
			var raw struct {
				Lights []map[string]int `json:"lights"`
			}
			json.Unmarshal(b, &raw)
			if v, ok := raw.Lights[0]["on"]; ok {
				on = v
			}
			if v, ok := raw.Lights[0]["brightness"]; ok {
				bri = v
			}
			if v, ok := raw.Lights[0]["temperature"]; ok {
				temp = v
			}
		}
		fmt.Fprintf(w, `{"numberOfLights":1,"lights":[{"on":%d,"brightness":%d,"temperature":%d}]}`, on, bri, temp)
	}))
	defer srv.Close()
	l := &lights{kind: "keylight", p: newPoller()}
	h := start(t, l, map[string]any{"lights": []map[string]string{{"name": "Key Left", "address": srv.URL}}}, nil)
	v := h.wait("light", func(v map[string]any) bool { return v["key-left.reachable"] == true })
	if v["key-left.on"] != false || v["key-left.brightness"] != 40.0 || v["key-left.kelvin"] != 5000.0 || v["any_on"] != false {
		t.Errorf("vars: %v", v)
	}
	if err := act(t, l, "toggle", map[string]any{"light": ""}); err != nil {
		t.Fatal(err)
	}
	if err := act(t, l, "brightness", map[string]any{"light": "Key Left", "value": "+70"}); err != nil {
		t.Fatal(err)
	}
	if err := act(t, l, "temperature", map[string]any{"light": "key-left", "kelvin": "2900"}); err != nil {
		t.Fatal(err)
	}
	v = h.wait("after", func(v map[string]any) bool { return v["key-left.kelvin"] == 2900.0 })
	if v["key-left.on"] != true || v["key-left.brightness"] != 100.0 {
		t.Errorf("after: %v", v)
	}
	mu.Lock()
	if temp != 344 || len(puts) != 3 {
		t.Errorf("temp %d puts %v", temp, puts)
	}
	mu.Unlock()
	if err := act(t, l, "toggle", map[string]any{"light": "nope"}); err == nil {
		t.Error("unknown light should fail")
	}
}

func TestWLED(t *testing.T) {
	var mu sync.Mutex
	st := map[string]any{"on": true, "bri": 128, "ps": -1}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.URL.Path == "/json/state" && r.Method == "POST":
			var b map[string]any
			json.NewDecoder(r.Body).Decode(&b)
			for k, v := range b {
				st[k] = v
			}
			w.Write([]byte(`{"success":true}`))
		case r.URL.Path == "/json/state":
			json.NewEncoder(w).Encode(st)
		case r.URL.Path == "/presets.json":
			w.Write([]byte(`{"0":{},"1":{"n":"Warm"},"7":{"n":"Movie"}}`))
		}
	}))
	defer srv.Close()
	l := &lights{kind: "wled", p: newPoller()}
	h := start(t, l, map[string]any{"lights": []map[string]string{{"name": "strip", "address": srv.URL}}}, nil)
	v := h.wait("wled", func(v map[string]any) bool { return v["strip.reachable"] == true })
	if v["strip.on"] != true || v["strip.brightness"] != 50.0 {
		t.Errorf("vars: %v", v)
	}
	if err := act(t, l, "preset", map[string]any{"preset": "movie"}); err != nil {
		t.Fatal(err)
	}
	if err := act(t, l, "toggle", nil); err != nil {
		t.Fatal(err)
	}
	v = h.wait("after", func(v map[string]any) bool { return v["strip.preset"] == 7.0 && v["strip.on"] == false })
	if err := act(t, l, "preset", map[string]any{"preset": "Party"}); err == nil || !strings.Contains(err.Error(), "no preset") {
		t.Errorf("missing preset: %v", err)
	}
	// An unreachable device is reported, the other keeps working.
	h2 := start(t, &lights{kind: "wled", p: newPoller()}, map[string]any{"lights": []map[string]string{{"name": "strip", "address": srv.URL}, {"name": "gone", "address": "127.0.0.1:1"}}}, nil)
	h2.wait("partial", func(v map[string]any) bool { return v["strip.reachable"] == true && v["gone.reachable"] == false })
	h2.waitErr("gone: connection refused")
}

// ---------- VLC and mpv ----------

func TestVLC(t *testing.T) {
	var mu sync.Mutex
	var cmds []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, p, _ := r.BasicAuth(); p != "vlcpw" {
			w.WriteHeader(401)
			return
		}
		if c := r.URL.Query().Get("command"); c != "" {
			mu.Lock()
			cmds = append(cmds, c+" "+r.URL.Query().Get("val"))
			mu.Unlock()
		}
		w.Write([]byte(`{"state":"playing","volume":256,"time":90,"length":360,"information":{"category":{"meta":{"title":"Song","artist":"Band","filename":"song.mp3"}}}}`))
	}))
	defer srv.Close()
	p := &vlc{p: newPoller()}
	h := start(t, p, map[string]any{"url": srv.URL}, map[string]string{"password": "vlcpw"})
	v := h.wait("vlc", func(v map[string]any) bool { return v["running"] == true })
	if v["title"] != "Band – Song" || v["volume"] != 100.0 || v["progress"] != 25.0 || v["position"] != "01:30" || v["playing"] != true {
		t.Errorf("vars: %v", v)
	}
	act(t, p, "playpause", nil)
	act(t, p, "volume", map[string]any{"value": "-50"})
	mu.Lock()
	if strings.Join(cmds, "|") != "pl_pause |volume 128" {
		t.Errorf("cmds: %q", cmds)
	}
	mu.Unlock()
	closed := start(t, &vlc{p: newPoller()}, map[string]any{"url": "http://127.0.0.1:1"}, nil)
	closed.wait("closed", func(v map[string]any) bool { return v["running"] == false && v["state"] == "closed" })
}

func TestMPV(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("mpv control uses a Unix socket; macOS and Linux only")
	}
	dir, _ := os.MkdirTemp("/tmp", "mpv")
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	var mu sync.Mutex
	paused, volume := false, 70.0
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				c.Write([]byte(`{"event":"playback-restart"}` + "\n"))
				sc := bufio.NewScanner(c)
				for sc.Scan() {
					var req struct {
						Command []any `json:"command"`
						ID      int64 `json:"request_id"`
					}
					json.Unmarshal(sc.Bytes(), &req)
					mu.Lock()
					var data any
					res := "success"
					switch req.Command[0] {
					case "get_property":
						data = map[string]any{"pause": paused, "media-title": "Film", "volume": volume, "time-pos": 30.0, "duration": 120.0, "idle-active": false}[req.Command[1].(string)]
					case "cycle":
						paused = !paused
					case "set_property":
						volume = req.Command[2].(float64)
					default:
						res = "invalid parameter"
					}
					mu.Unlock()
					b, _ := json.Marshal(map[string]any{"request_id": req.ID, "error": res, "data": data})
					c.Write(append(b, '\n'))
				}
			}(c)
		}
	}()
	m := &mpv{p: newPoller()}
	h := start(t, m, map[string]any{"socket": sock}, nil)
	v := h.wait("mpv", func(v map[string]any) bool { return v["running"] == true })
	if v["title"] != "Film" || v["state"] != "playing" || v["progress"] != 25.0 || v["volume"] != 70.0 {
		t.Errorf("vars: %v", v)
	}
	if err := act(t, m, "playpause", nil); err != nil {
		t.Fatal(err)
	}
	if err := act(t, m, "volume", map[string]any{"value": "+20"}); err != nil {
		t.Fatal(err)
	}
	h.wait("after", func(v map[string]any) bool { return v["state"] == "paused" && v["volume"] == 90.0 })
}

// ---------- Uptime Kuma, Jellyfin, CI ----------

func TestUptimeKuma(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/status-page/home":
			w.Write([]byte(`{"config":{"slug":"home"},"publicGroupList":[{"name":"Services","monitorList":[{"id":1,"name":"NAS"},{"id":2,"name":"Plex Server"},{"id":3,"name":"Printer"}]}]}`))
		case "/api/status-page/heartbeat/home":
			w.Write([]byte(`{"heartbeatList":{"1":[{"status":0,"ping":null},{"status":1,"ping":12}],"2":[{"status":1,"ping":5},{"status":0,"ping":null}],"3":[]},
				"uptimeList":{"1_24":0.9993,"2_24":0.5}}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	h := start(t, &kuma{p: newPoller()}, map[string]any{"url": srv.URL, "slug": "home"}, nil)
	v := h.wait("kuma", func(v map[string]any) bool { return v["total"] == 3.0 })
	if v["nas.up"] != true || v["nas.ping"] != 12.0 || v["nas.uptime"] != 99.9 || v["plex-server.status"] != "down" || v["printer.status"] != "pending" ||
		v["down"] != 1.0 || v["all_up"] != false || v["down_names"] != "Plex Server" {
		t.Errorf("vars: %v", v)
	}
	bad := start(t, &kuma{p: newPoller()}, map[string]any{"url": srv.URL, "slug": "work"}, nil)
	bad.waitErr(`no status page "work"`)
}

func TestJellyfin(t *testing.T) {
	var mu sync.Mutex
	var posts []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Authorization"), `Token="jfkey"`) {
			w.WriteHeader(401)
			return
		}
		if r.Method == "POST" {
			mu.Lock()
			posts = append(posts, r.URL.Path)
			mu.Unlock()
			w.WriteHeader(204)
			return
		}
		w.Write([]byte(`[{"Id":"idle","UserName":"kid","DeviceName":"iPad"},
			{"Id":"s1","UserName":"kid","DeviceName":"TV","NowPlayingItem":{"Name":"Pilot","SeriesName":"Show","Type":"Episode","RunTimeTicks":1000},"PlayState":{"IsPaused":true,"PositionTicks":100}},
			{"Id":"s2","UserName":"me","DeviceName":"Living room","NowPlayingItem":{"Name":"Movie","Type":"Movie","RunTimeTicks":2000},"PlayState":{"IsPaused":false,"PositionTicks":500}}]`))
	}))
	defer srv.Close()
	j := &jellyfin{p: newPoller()}
	h := start(t, j, map[string]any{"url": srv.URL}, map[string]string{"apiKey": "jfkey"})
	v := h.wait("jf", func(v map[string]any) bool { return v["streams"] == 2.0 })
	if v["title"] != "Movie" || v["playing"] != true || v["device"] != "Living room" || v["progress"] != 25.0 {
		t.Errorf("vars: %v", v)
	}
	if err := act(t, j, "playpause", nil); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if len(posts) != 1 || posts[0] != "/Sessions/s2/Playing/PlayPause" {
		t.Errorf("posts: %v", posts)
	}
	mu.Unlock()
	kid := start(t, &jellyfin{p: newPoller()}, map[string]any{"url": srv.URL, "user": "kid"}, map[string]string{"apiKey": "jfkey"})
	v = kid.wait("kid", func(v map[string]any) bool { return v["streams"] == 1.0 })
	if v["title"] != "Show – Pilot" || v["paused"] != true {
		t.Errorf("kid: %v", v)
	}
	bad := start(t, &jellyfin{p: newPoller()}, map[string]any{"url": srv.URL}, map[string]string{"apiKey": "x"})
	bad.waitErr("refused the API key")
}

func TestGitHubAndGitLab(t *testing.T) {
	recent := time.Now().Add(-5 * time.Minute).UTC().Format(time.RFC3339)
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/repos/me/app/actions/runs" && r.URL.Query().Get("branch") == "main":
			w.Write([]byte(`{"workflow_runs":[{"status":"completed","conclusion":"failure","display_title":"Fix login","html_url":"https://github.com/me/app/actions/runs/1","updated_at":"` + recent + `"}]}`))
		case r.URL.Path == "/repos/me/lib/actions/workflows/ci.yml/runs":
			w.Write([]byte(`{"workflow_runs":[{"status":"in_progress","conclusion":null,"display_title":"Bump","html_url":"https://github.com/me/lib/actions/runs/2","updated_at":"` + recent + `"}]}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer gh.Close()
	c := &ci{kind: "github", p: newPoller()}
	h := start(t, c, map[string]any{"url": gh.URL, "repos": []map[string]string{
		{"name": "app", "repo": "me/app", "branch": "main"}, {"name": "lib", "repo": "me/lib", "workflow": "ci.yml"}}}, nil)
	v := h.wait("gh", func(v map[string]any) bool { return v["app.status"] != nil && v["lib.status"] != nil })
	if v["app.status"] != "failure" || v["app.passing"] != false || v["app.ago"] != "5 min ago" || v["lib.running"] != true || v["failing"] != "app" || v["all_passing"] != false {
		t.Errorf("vars: %v", v)
	}
	if err := act(t, c, "open", map[string]any{"repo": "app"}); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	if len(h.runs) != 1 || h.runs[0].URL != "https://github.com/me/app/actions/runs/1" {
		t.Errorf("open: %v", h.runs)
	}
	h.mu.Unlock()
	missing := start(t, &ci{kind: "github", p: newPoller()}, map[string]any{"url": gh.URL, "repos": []map[string]string{{"name": "x", "repo": "me/private"}}}, nil)
	missing.waitErr("private? add a token")

	gl := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("PRIVATE-TOKEN") != "gltok" {
			w.WriteHeader(401)
			return
		}
		if r.URL.EscapedPath() == "/api/v4/projects/grp%2Fsite/pipelines" && r.URL.Query().Get("ref") == "main" {
			w.Write([]byte(`[{"id":9,"status":"success","ref":"main","web_url":"https://gitlab.example/grp/site/-/pipelines/9","updated_at":"` + recent + `"}]`))
			return
		}
		w.WriteHeader(404)
	}))
	defer gl.Close()
	h2 := start(t, &ci{kind: "gitlab", p: newPoller()}, map[string]any{"url": gl.URL, "repos": []map[string]string{{"name": "site", "repo": "grp/site", "branch": "main"}}}, map[string]string{"token": "gltok"})
	v = h2.wait("gl", func(v map[string]any) bool { return v["site.status"] != nil })
	if v["site.status"] != "success" || v["site.passing"] != true || v["all_passing"] != true {
		t.Errorf("gitlab: %v", v)
	}
}
