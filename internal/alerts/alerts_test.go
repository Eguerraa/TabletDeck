package alerts

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"tabletdeck/internal/config"
	"tabletdeck/internal/integrations"
	"tabletdeck/internal/vars"
)

func TestFiringDurationCooldownResolve(t *testing.T) {
	var mu sync.Mutex
	var got []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		mu.Lock()
		got = append(got, m)
		mu.Unlock()
	}))
	defer srv.Close()

	dir := t.TempDir()
	sec, _ := integrations.OpenSecrets(dir)
	_ = sec.Set(SecretsID, "hook.url", srv.URL)
	v := vars.New(nil)
	cfg := &config.Alerts{
		Destinations: []config.AlertDestination{{ID: "hook", Type: "webhook"}, {ID: "tab", Type: "tablet"}},
		Rules:        []config.AlertRule{{ID: "hot", Name: "CPU hot", When: "local.cpu > 90", ForSec: 1, Resolved: true, Message: "CPU at {local.cpu}%"}},
	}
	var tablet []Event
	e := New(dir, v, sec, func() *config.Alerts { return cfg }, func(ev Event) { mu.Lock(); tablet = append(tablet, ev); mu.Unlock() })

	v.SetAll("local", map[string]any{"cpu": 95.0})
	e.Evaluate() // starts the timer, not firing yet
	if len(e.Firing()) != 0 {
		t.Fatal("should wait ForSec before firing")
	}
	time.Sleep(1100 * time.Millisecond)
	e.Evaluate()
	if len(e.Firing()) != 1 {
		t.Fatal("should fire after ForSec")
	}
	e.Evaluate() // still true: no second notification (cooldown)
	v.SetAll("local", map[string]any{"cpu": 10.0})
	e.Evaluate() // resolves
	time.Sleep(300 * time.Millisecond)

	mu.Lock()
	defer mu.Unlock()
	if len(got) != 2 || got[0]["state"] != "firing" || got[1]["state"] != "resolved" {
		t.Fatalf("webhook calls: %v", got)
	}
	if got[0]["message"] != "CPU at 95%" {
		t.Errorf("message: %v", got[0]["message"])
	}
	if len(tablet) != 2 {
		t.Errorf("tablet events: %d", len(tablet))
	}
	if h := e.History(); len(h) != 2 || h[0].State != "resolved" {
		t.Errorf("history: %+v", h)
	}
}
