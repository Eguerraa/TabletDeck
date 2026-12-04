package integrations

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// fakeHA speaks the Home Assistant WebSocket protocol for the parts the integration uses.
func fakeHA(t *testing.T, token string, calls chan map[string]any) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/websocket" {
			http.NotFound(w, r)
			return
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		ctx := r.Context()
		send := func(v any) { b, _ := json.Marshal(v); _ = c.Write(ctx, websocket.MessageText, b) }
		read := func() map[string]any {
			_, b, err := c.Read(ctx)
			if err != nil {
				return nil
			}
			var m map[string]any
			_ = json.Unmarshal(b, &m)
			return m
		}
		send(map[string]any{"type": "auth_required", "ha_version": "2026.12.0"})
		if m := read(); m == nil || m["access_token"] != token {
			send(map[string]any{"type": "auth_invalid", "message": "Invalid access token"})
			return
		}
		send(map[string]any{"type": "auth_ok"})
		for {
			m := read()
			if m == nil {
				return
			}
			id := m["id"]
			switch m["type"] {
			case "subscribe_events":
				send(map[string]any{"id": id, "type": "result", "success": true, "result": nil})
				go func() {
					time.Sleep(150 * time.Millisecond)
					send(map[string]any{"id": id, "type": "event", "event": map[string]any{"event_type": "state_changed", "data": map[string]any{
						"entity_id": "light.kitchen", "new_state": map[string]any{"entity_id": "light.kitchen", "state": "off", "attributes": map[string]any{"friendly_name": "Kitchen"}}}}})
				}()
			case "get_states":
				send(map[string]any{"id": id, "type": "result", "success": true, "result": []any{
					map[string]any{"entity_id": "light.kitchen", "state": "on", "attributes": map[string]any{"friendly_name": "Kitchen", "brightness": 128.0}},
					map[string]any{"entity_id": "sensor.outside", "state": "12.5", "attributes": map[string]any{"friendly_name": "Outside"}},
					map[string]any{"entity_id": "switch.not_listed", "state": "on", "attributes": map[string]any{}},
				}})
			case "call_service":
				calls <- m
				if m["domain"] == "bad" {
					send(map[string]any{"id": id, "type": "result", "success": false, "error": map[string]any{"code": "not_found", "message": "Service not found."}})
				} else {
					send(map[string]any{"id": id, "type": "result", "success": true, "result": map[string]any{}})
				}
			}
		}
	}))
}

func TestHomeAssistant(t *testing.T) {
	calls := make(chan map[string]any, 4)
	srv := fakeHA(t, "good-token", calls)
	defer srv.Close()

	var mu sync.Mutex
	var last map[string]any
	var lastErr error
	env := &Env{
		ID:       "ha",
		Settings: json.RawMessage(`{"url":"` + srv.URL + `","entities":[{"entity":"light.kitchen"},{"entity":"sensor.outside"}]}`),
		Secrets:  map[string]string{"token": "good-token"},
		SetVars:  func(v map[string]any) { mu.Lock(); last = v; mu.Unlock() },
		Logf:     func(string, ...any) {},
		SetError: func(err error) { mu.Lock(); lastErr = err; mu.Unlock() },
	}
	ha := &homeAssistant{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go ha.Run(ctx, env)

	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	if last["light.kitchen"] != "on" || last["light.kitchen.brightness"] != 50.0 || last["sensor.outside"] != 12.5 || last["light.kitchen.name"] != "Kitchen" {
		t.Errorf("initial vars: %v", last)
	}
	if _, ok := last["switch.not_listed"]; ok {
		t.Error("entities not in the list must not become variables")
	}
	mu.Unlock()

	time.Sleep(250 * time.Millisecond) // state_changed event arrives
	mu.Lock()
	if last["light.kitchen"] != "off" {
		t.Errorf("after event: %v", last)
	}
	if _, ok := last["light.kitchen.brightness"]; ok {
		t.Error("brightness should be cleared when the light is off")
	}
	mu.Unlock()

	if err := ha.Act(ctx, "toggle", json.RawMessage(`{"entity":"light.kitchen"}`)); err != nil {
		t.Fatal(err)
	}
	c := <-calls
	if c["domain"] != "homeassistant" || c["service"] != "toggle" || c["target"].(map[string]any)["entity_id"] != "light.kitchen" {
		t.Errorf("toggle call: %v", c)
	}
	if err := ha.Act(ctx, "service", json.RawMessage(`{"service":"light.turn_on","entity":"light.kitchen","data":"{\"brightness_pct\":40}"}`)); err != nil {
		t.Fatal(err)
	}
	c = <-calls
	if c["domain"] != "light" || c["service_data"].(map[string]any)["brightness_pct"] != 40.0 {
		t.Errorf("service call: %v", c)
	}
	if err := ha.Act(ctx, "service", json.RawMessage(`{"service":"bad.thing"}`)); err == nil {
		t.Error("a failed service call should return an error")
	}
	<-calls
	mu.Lock()
	if lastErr != nil {
		t.Errorf("unexpected error: %v", lastErr)
	}
	mu.Unlock()
}

func TestHomeAssistantBadToken(t *testing.T) {
	srv := fakeHA(t, "good-token", make(chan map[string]any, 1))
	defer srv.Close()
	errs := make(chan error, 4)
	env := &Env{
		ID: "ha", Settings: json.RawMessage(`{"url":"` + srv.URL + `"}`), Secrets: map[string]string{"token": "wrong"},
		SetVars: func(map[string]any) {}, Logf: func(string, ...any) {}, SetError: func(err error) { errs <- err },
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	go (&homeAssistant{}).Run(ctx, env)
	select {
	case err := <-errs:
		if err == nil || !contains(err.Error(), "refused the token") {
			t.Errorf("error: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("expected a token error")
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || len(sub) == 0 || indexOf(s, sub) >= 0)
}
func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
