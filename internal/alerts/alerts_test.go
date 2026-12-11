package alerts

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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

// A restart remembers which alerts were firing: one that is still true isn't sent again, and
// one that cleared while the hub was down sends "back to normal" (#63).
func TestStateSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	sec, _ := integrations.OpenSecrets(dir)
	cfg := &config.Alerts{
		Destinations: []config.AlertDestination{{ID: "tab", Type: "tablet"}},
		Rules: []config.AlertRule{
			{ID: "hot", Name: "CPU hot", When: "local.cpu > 90", Resolved: true, Message: "hot"},
			{ID: "full", Name: "Disk full", When: "local.disk > 90", Resolved: true, Message: "full"},
		},
	}
	var mu sync.Mutex
	var got []Event
	tablet := func(ev Event) { mu.Lock(); got = append(got, ev); mu.Unlock() }
	wait := func(n int) []Event {
		t.Helper()
		for i := 0; i < 100; i++ {
			mu.Lock()
			c := len(got)
			mu.Unlock()
			if c >= n {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		time.Sleep(50 * time.Millisecond) // and nothing more after that
		mu.Lock()
		defer mu.Unlock()
		return append([]Event(nil), got...)
	}

	v := vars.New(nil)
	v.SetAll("local", map[string]any{"cpu": 95.0, "disk": 95.0})
	e := New(dir, v, sec, func() *config.Alerts { return cfg }, tablet)
	e.Evaluate()
	if ev := wait(2); len(ev) != 2 {
		t.Fatalf("first run sent %d events, want 2", len(ev))
	}

	// Restart: the CPU is still hot, the disk was cleaned up meanwhile.
	mu.Lock()
	got = nil
	mu.Unlock()
	v2 := vars.New(nil)
	v2.SetAll("local", map[string]any{"cpu": 95.0, "disk": 10.0})
	e2 := New(dir, v2, sec, func() *config.Alerts { return cfg }, tablet)
	if f := e2.Firing(); len(f) != 2 {
		t.Fatalf("firing after restart: %v", f)
	}
	e2.Evaluate()
	ev := wait(1)
	if len(ev) != 1 || ev[0].Rule != "full" || ev[0].State != "resolved" {
		t.Fatalf("after restart: %+v", ev)
	}
	if f := e2.Firing(); len(f) != 1 || f[0] != "hot" {
		t.Errorf("still firing: %v", f)
	}
}

// A damaged state file is ignored rather than stopping the hub.
func TestBadStateFileIgnored(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "alerts-state.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	sec, _ := integrations.OpenSecrets(dir)
	e := New(dir, vars.New(nil), sec, func() *config.Alerts { return nil }, func(Event) {})
	if f := e.Firing(); len(f) != 0 {
		t.Fatalf("firing: %v", f)
	}
}

// After a restart the variables aren't there until the integrations publish them. An alert
// that was firing waits longer for them before it counts as over, so a slow network after a
// reboot doesn't send a false "back to normal" (#63).
func TestRestoredAlertWaitsLongerForItsVariable(t *testing.T) {
	oldMissing, oldStartup := missingGrace, startupGrace
	missingGrace, startupGrace = 20*time.Millisecond, 200*time.Millisecond
	defer func() { missingGrace, startupGrace = oldMissing, oldStartup }()
	dir := t.TempDir()
	sec, _ := integrations.OpenSecrets(dir)
	cfg := &config.Alerts{
		Destinations: []config.AlertDestination{{ID: "tab", Type: "tablet"}},
		Rules:        []config.AlertRule{{ID: "nas", Name: "NAS down", When: "checks.nas.up == false", Resolved: true, Message: "down"}},
	}
	v := vars.New(nil)
	v.SetAll("checks.nas", map[string]any{"up": false})
	New(dir, v, sec, func() *config.Alerts { return cfg }, func(Event) {}).Evaluate()

	var mu sync.Mutex
	var got []Event
	e := New(dir, vars.New(nil), sec, func() *config.Alerts { return cfg }, func(ev Event) { mu.Lock(); got = append(got, ev); mu.Unlock() })
	e.Evaluate()
	time.Sleep(60 * time.Millisecond) // past missingGrace, within startupGrace
	e.Evaluate()
	if len(e.Firing()) != 1 {
		t.Fatal("a restored alert ended before its variable had a chance to come back")
	}
	time.Sleep(200 * time.Millisecond)
	e.Evaluate()
	if len(e.Firing()) != 0 {
		t.Fatal("a restored alert whose variable never returns should still end")
	}
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 || got[0].State != "resolved" {
		t.Fatalf("events: %+v", got)
	}
}
