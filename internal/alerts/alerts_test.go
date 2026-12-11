package alerts

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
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

// A value flapping around the limit sends one alert and one "back to normal", not a "back to
// normal" every time it dips while the cooldown holds the next alert back (#61).
func TestFlappingSendsOneResolve(t *testing.T) {
	v := vars.New(nil)
	sec, _ := integrations.OpenSecrets(t.TempDir())
	cfg := &config.Alerts{
		Destinations: []config.AlertDestination{{ID: "tab", Type: "tablet"}},
		Rules:        []config.AlertRule{{ID: "hot", Name: "CPU hot", When: "local.cpu > 90", Resolved: true, Message: "hot"}},
	}
	var mu sync.Mutex
	var states []string
	e := New(t.TempDir(), v, sec, func() *config.Alerts { return cfg }, func(ev Event) { mu.Lock(); states = append(states, ev.State); mu.Unlock() })
	for i := 0; i < 5; i++ {
		v.SetAll("local", map[string]any{"cpu": 95.0})
		e.Evaluate()
		v.SetAll("local", map[string]any{"cpu": 10.0})
		e.Evaluate()
	}
	time.Sleep(300 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(states, ",") != "firing,resolved" {
		t.Fatalf("sent %v, want one firing and one resolved", states)
	}
}

// A variable that's missing for a moment doesn't count as "back to normal" (#62).
func TestMissingVariableIsNotResolved(t *testing.T) {
	v := vars.New(nil)
	sec, _ := integrations.OpenSecrets(t.TempDir())
	cfg := &config.Alerts{
		Destinations: []config.AlertDestination{{ID: "tab", Type: "tablet"}},
		Rules:        []config.AlertRule{{ID: "nas", Name: "NAS down", When: "checks.nas.up == false", Resolved: true, Message: "down"}},
	}
	var mu sync.Mutex
	var states []string
	e := New(t.TempDir(), v, sec, func() *config.Alerts { return cfg }, func(ev Event) { mu.Lock(); states = append(states, ev.State); mu.Unlock() })
	v.SetAll("checks.nas", map[string]any{"up": false})
	e.Evaluate()
	v.SetAll("checks.nas", nil) // the integration restarts after a settings change
	e.Evaluate()
	v.SetAll("checks.nas", map[string]any{"up": false})
	e.Evaluate()
	time.Sleep(300 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(states, ",") != "firing" {
		t.Fatalf("sent %v, want only the first firing", states)
	}
	if len(e.Firing()) != 1 {
		t.Fatal("the alert stopped firing while its variable was missing")
	}
}

// A firing alert whose variable stays missing (its integration was removed, say) ends after the
// grace period instead of firing forever; a rule that wasn't firing yet restarts its timer.
func TestMissingVariableEndsAfterGrace(t *testing.T) {
	old := missingGrace
	missingGrace = 50 * time.Millisecond
	defer func() { missingGrace = old }()
	v := vars.New(nil)
	sec, _ := integrations.OpenSecrets(t.TempDir())
	cfg := &config.Alerts{
		Destinations: []config.AlertDestination{{ID: "tab", Type: "tablet"}},
		Rules: []config.AlertRule{
			{ID: "nas", Name: "NAS down", When: "checks.nas.up == false", Resolved: true, Message: "down"},
			{ID: "slow", Name: "Slow", When: "checks.web.ms > 500", ForSec: 1, Message: "slow"},
		},
	}
	e := New(t.TempDir(), v, sec, func() *config.Alerts { return cfg }, func(Event) {})
	v.SetAll("checks.nas", map[string]any{"up": false})
	v.SetAll("checks.web", map[string]any{"ms": 900.0})
	e.Evaluate()
	if len(e.Firing()) != 1 {
		t.Fatalf("firing %v, want the NAS alert only", e.Firing())
	}
	v.SetAll("checks.nas", nil)
	v.SetAll("checks.web", nil)
	e.Evaluate() // missing: still firing, within the grace period
	if len(e.Firing()) != 1 {
		t.Fatal("ended before the grace period")
	}
	time.Sleep(80 * time.Millisecond)
	e.Evaluate()
	if len(e.Firing()) != 0 {
		t.Fatal("still firing after the grace period")
	}
	// The slow rule's 1 s didn't keep running while its variable was missing.
	time.Sleep(1 * time.Second)
	v.SetAll("checks.web", map[string]any{"ms": 900.0})
	e.Evaluate()
	if len(e.Firing()) != 0 {
		t.Fatal("time with the variable missing counted towards ForSec")
	}
}

// A failed webhook delivery must not quote the webhook's URL, which carries its token.
func TestFailedDeliveryHidesTheWebhookToken(t *testing.T) {
	hangUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, _, _ := w.(http.Hijacker).Hijack()
		c.Close()
	}))
	defer hangUp.Close()
	e := &Engine{client: http.DefaultClient}
	req, _ := http.NewRequest("POST", hangUp.URL+"/api/webhooks/123/S3CR3T-TOKEN", nil)
	err := e.do(req)
	if err == nil || strings.Contains(err.Error(), "S3CR3T") {
		t.Fatalf("got %v", err)
	}
}
