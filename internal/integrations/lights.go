package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Elgato Key Light / Light Strip (local HTTP API on port 9123) and WLED (JSON API).
func init() {
	lightParam := func(key string) Field {
		return Field{Key: key, Label: "Which", Type: "select", OptionsFrom: "lights.name", Help: "Empty: all of them"}
	}
	register(Spec{
		Type:        "keylight",
		Name:        "Elgato Key Light",
		Description: "Turns Elgato Key Lights, Key Light Airs and Light Strips on and off and sets brightness and colour temperature, over their local API. Find each light's address in Control Center (Light Settings).",
		Settings: []Field{
			{Key: "lights", Label: "Lights", Type: "list", Fields: []Field{
				{Key: "name", Label: "Name", Type: "string", Placeholder: "key-left", Required: true},
				{Key: "address", Label: "Address", Type: "string", Placeholder: "192.168.1.40", Required: true},
			}},
			{Key: "intervalSec", Label: "Refresh every (seconds)", Type: "number", Placeholder: "10"},
		},
		Actions: []ActionSpec{
			{Name: "toggle", Label: "Toggle", Params: []Field{lightParam("light")}},
			{Name: "on", Label: "Turn on", Params: []Field{lightParam("light")}},
			{Name: "off", Label: "Turn off", Params: []Field{lightParam("light")}},
			{Name: "brightness", Label: "Set brightness", Params: []Field{lightParam("light"), {Key: "value", Label: "Brightness %", Type: "string", Placeholder: "50, +10 or -10", Required: true}}},
			{Name: "temperature", Label: "Set colour temperature", Params: []Field{lightParam("light"), {Key: "kelvin", Label: "Kelvin (2900–7000)", Type: "string", Placeholder: "4500, +200 or -200", Required: true}}},
		},
		Variables: []string{"<name>.on", "<name>.brightness", "<name>.kelvin", "<name>.reachable", "any_on"},
		New:       func() Integration { return &lights{kind: "keylight", p: newPoller()} },
	})
	register(Spec{
		Type:        "wled",
		Name:        "WLED",
		Description: "Controls WLED LED strips: on/off, brightness and presets.",
		Settings: []Field{
			{Key: "lights", Label: "Devices", Type: "list", Fields: []Field{
				{Key: "name", Label: "Name", Type: "string", Placeholder: "desk-strip", Required: true},
				{Key: "address", Label: "Address", Type: "string", Placeholder: "192.168.1.41", Required: true},
			}},
			{Key: "intervalSec", Label: "Refresh every (seconds)", Type: "number", Placeholder: "10"},
		},
		Actions: []ActionSpec{
			{Name: "toggle", Label: "Toggle", Params: []Field{lightParam("light")}},
			{Name: "on", Label: "Turn on", Params: []Field{lightParam("light")}},
			{Name: "off", Label: "Turn off", Params: []Field{lightParam("light")}},
			{Name: "brightness", Label: "Set brightness", Params: []Field{lightParam("light"), {Key: "value", Label: "Brightness %", Type: "string", Placeholder: "50, +10 or -10", Required: true}}},
			{Name: "preset", Label: "Apply a preset", Params: []Field{lightParam("light"), {Key: "preset", Label: "Preset number or name", Type: "string", Placeholder: "1 or Movie", Required: true}}},
		},
		Variables: []string{"<name>.on", "<name>.brightness", "<name>.preset", "<name>.reachable", "any_on"},
		New:       func() Integration { return &lights{kind: "wled", p: newPoller()} },
	})
}

type lightCfg struct {
	Name    string `json:"name"`
	Address string `json:"address"`
}

type lightState struct {
	On         bool
	Brightness int // percent
	Kelvin     int // keylight
	Preset     int // wled
	Presets    map[string]int
}

type lights struct {
	kind string
	p    poller

	mu    sync.Mutex
	list  []lightCfg
	state map[string]lightState // by varName
}

func (l *lights) port() int {
	if l.kind == "keylight" {
		return 9123
	}
	return 80
}

func (l *lights) api(addr string) *jsonAPI { return newJSONAPI(addrURL(addr, l.port()), nil, nil) }

func (l *lights) Run(ctx context.Context, env *Env) error {
	var cfg struct {
		Lights      []lightCfg `json:"lights"`
		IntervalSec int        `json:"intervalSec"`
	}
	if err := settings(env, &cfg); err != nil {
		return fail(env, "%v", err)
	}
	if len(cfg.Lights) == 0 {
		return fail(env, "add at least one light")
	}
	if cfg.IntervalSec < 2 {
		cfg.IntervalSec = 10
	}
	l.mu.Lock()
	l.list, l.state = cfg.Lights, map[string]lightState{}
	l.mu.Unlock()
	return l.p.loop(ctx, env, time.Duration(cfg.IntervalSec)*time.Second, func(ctx context.Context) (map[string]any, error) {
		v := map[string]any{}
		anyOn := false
		var errs []string
		var mu sync.Mutex
		var wg sync.WaitGroup
		for _, lc := range cfg.Lights {
			k := varName(lc.Name)
			if k == "" {
				continue
			}
			wg.Add(1)
			go func(lc lightCfg) {
				defer wg.Done()
				st, err := l.read(ctx, lc.Address)
				mu.Lock()
				defer mu.Unlock()
				v[k+".reachable"] = err == nil
				if err != nil {
					errs = append(errs, lc.Name+": "+err.Error())
					return
				}
				l.mu.Lock()
				l.state[k] = st
				l.mu.Unlock()
				v[k+".on"] = st.On
				v[k+".brightness"] = float64(st.Brightness)
				if l.kind == "keylight" {
					v[k+".kelvin"] = float64(st.Kelvin)
				} else {
					v[k+".preset"] = float64(st.Preset)
				}
				if st.On {
					anyOn = true
				}
			}(lc)
		}
		wg.Wait()
		v["any_on"] = anyOn
		if len(errs) > 0 {
			return v, errors.New(strings.Join(errs, "; "))
		}
		return v, nil
	})
}

type elgatoLights struct {
	NumberOfLights int `json:"numberOfLights,omitempty"`
	Lights         []struct {
		On          int `json:"on"`
		Brightness  int `json:"brightness"`
		Temperature int `json:"temperature"`
	} `json:"lights"`
}

type wledState struct {
	On  bool `json:"on"`
	Bri int  `json:"bri"`
	PS  int  `json:"ps"`
}

func (l *lights) read(ctx context.Context, addr string) (lightState, error) {
	var st lightState
	if l.kind == "keylight" {
		var e elgatoLights
		if err := l.api(addr).do(ctx, "GET", "/elgato/lights", nil, &e); err != nil {
			return st, err
		}
		if len(e.Lights) == 0 {
			return st, errors.New("no light in the answer")
		}
		x := e.Lights[0]
		st.On, st.Brightness = x.On == 1, x.Brightness
		if x.Temperature > 0 {
			st.Kelvin = int(1e6/float64(x.Temperature)/50+0.5) * 50
		}
		return st, nil
	}
	var w wledState
	if err := l.api(addr).do(ctx, "GET", "/json/state", nil, &w); err != nil {
		return st, err
	}
	st.On, st.Brightness, st.Preset = w.On, int(float64(w.Bri)*100/255+0.5), w.PS
	return st, nil
}

func (l *lights) Act(ctx context.Context, action string, raw json.RawMessage) error {
	p := params(raw)
	l.mu.Lock()
	targets, err := named(l.list, p["light"], func(c lightCfg) string { return c.Name })
	l.mu.Unlock()
	if err != nil {
		return err
	}
	// "toggle" on several lights: all off if any is on, else all on.
	anyOn := false
	for _, t := range targets {
		st, err := l.read(ctx, t.Address)
		if err == nil && st.On {
			anyOn = true
		}
	}
	var errs []string
	for _, t := range targets {
		if err := l.actOne(ctx, t, action, p, anyOn); err != nil {
			if errors.Is(err, ErrUnknownAction) {
				return err
			}
			errs = append(errs, t.Name+": "+err.Error())
		}
	}
	l.p.Kick()
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

func (l *lights) actOne(ctx context.Context, t lightCfg, action string, p map[string]string, anyOn bool) error {
	cur, err := l.read(ctx, t.Address)
	if err != nil {
		return err
	}
	api := l.api(t.Address)
	if l.kind == "keylight" {
		type one struct {
			On          *int `json:"on,omitempty"`
			Brightness  *int `json:"brightness,omitempty"`
			Temperature *int `json:"temperature,omitempty"`
		}
		var o one
		i := func(v int) *int { return &v }
		switch action {
		case "toggle":
			o.On = i(map[bool]int{true: 0, false: 1}[anyOn])
		case "on":
			o.On = i(1)
		case "off":
			o.On = i(0)
		case "brightness":
			b, err := relative(p["value"], cur.Brightness)
			if err != nil {
				return err
			}
			o.Brightness, o.On = i(clampInt(b, 3, 100)), i(1)
		case "temperature":
			k, err := relative(p["kelvin"], cur.Kelvin)
			if err != nil {
				return err
			}
			k = clampInt(k, 2900, 7000)
			o.Temperature = i(clampInt(int(1e6/float64(k)+0.5), 143, 344))
		default:
			return ErrUnknownAction
		}
		return api.do(ctx, "PUT", "/elgato/lights", map[string]any{"numberOfLights": 1, "lights": []one{o}}, nil)
	}
	body := map[string]any{}
	switch action {
	case "toggle":
		body["on"] = !anyOn
	case "on":
		body["on"] = true
	case "off":
		body["on"] = false
	case "brightness":
		b, err := relative(p["value"], cur.Brightness)
		if err != nil {
			return err
		}
		body["on"], body["bri"] = true, clampInt(int(float64(clampInt(b, 1, 100))*255/100+0.5), 1, 255)
	case "preset":
		id, err := l.wledPreset(ctx, api, p["preset"])
		if err != nil {
			return err
		}
		body["ps"] = id
	default:
		return ErrUnknownAction
	}
	return api.do(ctx, "POST", "/json/state", body, nil)
}

// wledPreset accepts a preset number or its name (looked up in /presets.json).
func (l *lights) wledPreset(ctx context.Context, api *jsonAPI, s string) (int, error) {
	s = strings.TrimSpace(s)
	if n, err := strconv.Atoi(s); err == nil && n > 0 && n <= 250 {
		return n, nil
	}
	var presets map[string]struct {
		N string `json:"n"`
	}
	if err := api.do(ctx, "GET", "/presets.json", nil, &presets); err != nil {
		return 0, fmt.Errorf("reading presets: %w", err)
	}
	for id, p := range presets {
		if strings.EqualFold(p.N, s) {
			return strconv.Atoi(id)
		}
	}
	return 0, fmt.Errorf("no preset called %q", s)
}
