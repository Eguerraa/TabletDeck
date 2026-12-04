package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
)

// Home Assistant over its WebSocket API:
// https://developers.home-assistant.io/docs/api/websocket
func init() {
	register(Spec{
		Type:        "homeassistant",
		Name:        "Home Assistant",
		Description: "Shows entity states (lights, sensors, switches…) and calls Home Assistant services. Through Home Assistant you also reach Hue, Sonos, Chromecast, Spotify and the rest. Create a long-lived access token in Home Assistant (your profile → Security), preferably for a user with only the access it needs.",
		Settings: []Field{
			{Key: "url", Label: "Home Assistant address", Type: "string", Placeholder: "http://homeassistant.local:8123", Required: true},
			{Key: "token", Label: "Long-lived access token", Type: "secret"},
			{Key: "entities", Label: "Entities to show", Type: "list", Fields: []Field{
				{Key: "entity", Label: "Entity id", Type: "string", Placeholder: "light.kitchen", Required: true, Help: "Variable: <id>.<entity id>, e.g. ha.light.kitchen"},
			}},
		},
		Actions: []ActionSpec{
			{Name: "toggle", Label: "Toggle", Params: []Field{{Key: "entity", Label: "Entity", Type: "select", OptionsFrom: "entities.entity", Required: true}}},
			{Name: "turn_on", Label: "Turn on", Params: []Field{{Key: "entity", Label: "Entity", Type: "select", OptionsFrom: "entities.entity", Required: true}}},
			{Name: "turn_off", Label: "Turn off", Params: []Field{{Key: "entity", Label: "Entity", Type: "select", OptionsFrom: "entities.entity", Required: true}}},
			{Name: "service", Label: "Call a service", Params: []Field{
				{Key: "service", Label: "Service", Type: "string", Placeholder: "scene.turn_on", Required: true},
				{Key: "entity", Label: "Entity (optional)", Type: "string", Placeholder: "scene.movie_night"},
				{Key: "data", Label: "Extra data as JSON (optional)", Type: "string", Placeholder: `{"brightness_pct": 40}`},
			}},
		},
		Variables: []string{"<entity id> (state)", "<entity id>.name", "<entity id>.brightness (lights, %)"},
		New:       func() Integration { return &homeAssistant{} },
	})
}

type homeAssistant struct {
	mu       sync.Mutex
	conn     *wsConn
	env      *Env
	entities map[string]bool
	vals     map[string]any
}

type haState struct {
	EntityID   string         `json:"entity_id"`
	State      string         `json:"state"`
	Attributes map[string]any `json:"attributes"`
}

func haWebSocketURL(u string) (string, error) {
	u = strings.TrimRight(strings.TrimSpace(u), "/")
	switch {
	case strings.HasPrefix(u, "https://"):
		return "wss://" + u[len("https://"):] + "/api/websocket", nil
	case strings.HasPrefix(u, "http://"):
		return "ws://" + u[len("http://"):] + "/api/websocket", nil
	}
	return "", errors.New("the address must start with http:// or https://")
}

func (h *homeAssistant) Run(ctx context.Context, env *Env) error {
	var cfg struct {
		URL      string `json:"url"`
		Entities []struct {
			Entity string `json:"entity"`
		} `json:"entities"`
	}
	_ = json.Unmarshal(env.Settings, &cfg)
	wsURL, err := haWebSocketURL(cfg.URL)
	if err != nil {
		env.SetError(err)
		return err
	}
	token := env.Secrets["token"]
	if token == "" {
		err := errors.New("no access token set")
		env.SetError(err)
		return err
	}
	ents := map[string]bool{}
	for _, e := range cfg.Entities {
		if e.Entity = strings.TrimSpace(e.Entity); e.Entity != "" {
			ents[e.Entity] = true
		}
	}
	h.mu.Lock()
	h.env, h.entities, h.vals = env, ents, map[string]any{}
	h.mu.Unlock()

	return reconnect(ctx, env, func(ctx context.Context) error { return h.session(ctx, wsURL, token) })
}

func (h *homeAssistant) session(ctx context.Context, url, token string) error {
	c, err := dialWS(ctx, url)
	if err != nil {
		return err
	}
	defer c.close()

	// Handshake: auth_required -> auth -> auth_ok / auth_invalid.
	var msg struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	}
	b, err := c.read(ctx)
	if err != nil || json.Unmarshal(b, &msg) != nil || msg.Type != "auth_required" {
		return fmt.Errorf("unexpected first message from Home Assistant: %s", b)
	}
	if err := c.send(ctx, map[string]string{"type": "auth", "access_token": token}); err != nil {
		return err
	}
	b, err = c.read(ctx)
	if err != nil {
		return err
	}
	_ = json.Unmarshal(b, &msg)
	if msg.Type != "auth_ok" {
		return fmt.Errorf("Home Assistant refused the token (%s)", msg.Message)
	}

	go c.loop(ctx, func(b json.RawMessage) string {
		var m struct {
			ID   int    `json:"id"`
			Type string `json:"type"`
		}
		if json.Unmarshal(b, &m) == nil && m.Type == "result" {
			return strconv.Itoa(m.ID)
		}
		return ""
	})
	h.mu.Lock()
	h.conn = c
	h.mu.Unlock()
	defer func() { h.mu.Lock(); h.conn = nil; h.mu.Unlock() }()

	// Subscribe first so no change is missed between the snapshot and the stream.
	if _, err := h.command(ctx, c, map[string]any{"type": "subscribe_events", "event_type": "state_changed"}); err != nil {
		return err
	}
	res, err := h.command(ctx, c, map[string]any{"type": "get_states"})
	if err != nil {
		return err
	}
	var states []haState
	_ = json.Unmarshal(res, &states)
	for _, s := range states {
		h.apply(s)
	}
	h.publish()
	h.env.SetError(nil)
	h.env.Logf("connected (%d entities in Home Assistant)", len(states))

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-c.done:
			return c.err
		case b := <-c.events:
			var ev struct {
				Type  string `json:"type"`
				Event struct {
					Data struct {
						NewState *haState `json:"new_state"`
					} `json:"data"`
				} `json:"event"`
			}
			if json.Unmarshal(b, &ev) == nil && ev.Type == "event" && ev.Event.Data.NewState != nil {
				if h.apply(*ev.Event.Data.NewState) {
					h.publish()
				}
			}
		}
	}
}

// command sends a numbered command and returns its result, or Home Assistant's error.
func (h *homeAssistant) command(ctx context.Context, c *wsConn, m map[string]any) (json.RawMessage, error) {
	id := c.seq.Add(1)
	m["id"] = id
	b, err := c.request(ctx, strconv.FormatInt(id, 10), m)
	if err != nil {
		return nil, err
	}
	var r struct {
		Success bool            `json:"success"`
		Result  json.RawMessage `json:"result"`
		Error   struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(b, &r)
	if !r.Success {
		return nil, fmt.Errorf("Home Assistant: %s %s", r.Error.Code, r.Error.Message)
	}
	return r.Result, nil
}

// apply stores an entity's state as variables; it reports whether anything shown changed.
func (h *homeAssistant) apply(s haState) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.entities[s.EntityID] {
		return false
	}
	var v any = s.State
	if f, err := strconv.ParseFloat(s.State, 64); err == nil {
		v = f
	}
	changed := h.vals[s.EntityID] != v
	h.vals[s.EntityID] = v
	if n, ok := s.Attributes["friendly_name"].(string); ok {
		h.vals[s.EntityID+".name"] = n
	}
	if b, ok := s.Attributes["brightness"].(float64); ok {
		pct := float64(int(b/255*100 + 0.5))
		changed = changed || h.vals[s.EntityID+".brightness"] != pct
		h.vals[s.EntityID+".brightness"] = pct
	} else if s.State == "off" {
		delete(h.vals, s.EntityID+".brightness")
	}
	return changed
}

func (h *homeAssistant) publish() {
	h.mu.Lock()
	out := make(map[string]any, len(h.vals))
	for k, v := range h.vals {
		out[k] = v
	}
	env := h.env
	h.mu.Unlock()
	env.SetVars(out)
}

func (h *homeAssistant) Act(ctx context.Context, action string, params json.RawMessage) error {
	var p struct {
		Entity  string `json:"entity"`
		Service string `json:"service"`
		Data    string `json:"data"`
	}
	_ = json.Unmarshal(params, &p)
	h.mu.Lock()
	c := h.conn
	h.mu.Unlock()
	if c == nil {
		return errors.New("not connected to Home Assistant")
	}
	var domain, service string
	switch action {
	case "toggle", "turn_on", "turn_off":
		if p.Entity == "" {
			return errors.New("choose an entity")
		}
		domain, service = "homeassistant", action
	case "service":
		var ok bool
		domain, service, ok = strings.Cut(strings.TrimSpace(p.Service), ".")
		if !ok || domain == "" || service == "" {
			return errors.New(`service must look like "light.turn_on"`)
		}
	default:
		return ErrUnknownAction
	}
	cmd := map[string]any{"type": "call_service", "domain": domain, "service": service}
	if p.Entity != "" {
		cmd["target"] = map[string]any{"entity_id": p.Entity}
	}
	if strings.TrimSpace(p.Data) != "" {
		var data map[string]any
		if err := json.Unmarshal([]byte(p.Data), &data); err != nil {
			return errors.New("extra data is not valid JSON")
		}
		cmd["service_data"] = data
	}
	_, err := h.command(ctx, c, cmd)
	return err
}
