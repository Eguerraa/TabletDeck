// Package alerts watches variables and notifies when a rule's condition stays true for a
// while: "local.cpu > 90 for 5 minutes", "checks.nas.up == false".
package alerts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"tabletdeck/internal/config"
	"tabletdeck/internal/integrations"
	"tabletdeck/internal/redact"
	"tabletdeck/internal/vars"
)

// SecretsID is the secrets.json section holding destination URLs, topics and tokens.
const SecretsID = "alerts"

const historyMax = 200

type Event struct {
	Time    time.Time `json:"time"`
	Rule    string    `json:"rule"`
	Name    string    `json:"name"`
	Message string    `json:"message"`
	State   string    `json:"state"` // firing, resolved, test
	Sent    []string  `json:"sent,omitempty"`
	Errors  []string  `json:"errors,omitempty"`
}

type ruleState struct {
	since    time.Time
	firing   bool
	notified bool // the firing message for this episode went out (the cooldown may hold it back)
	lastSent time.Time
	missing  time.Time // when the condition's variable went missing, zero while it's there
	restored bool      // loaded from alerts-state.json and its variable not seen since
}

// startupGrace is added to missingGrace for an alert that was firing before a restart and whose
// variable hasn't been published yet: after a reboot the network, and so the integration, may
// take a while, and a "back to normal" then would be false (#63).
var startupGrace = 10 * time.Minute

// savedState is the part of a rule's state kept in alerts-state.json, so a restart doesn't send
// every alert that is still true again (#63). The ForSec timer isn't kept: a rule that wasn't
// firing yet starts counting again, as it would have before.
type savedState struct {
	Firing   bool      `json:"firing,omitempty"`
	Notified bool      `json:"notified,omitempty"`
	LastSent time.Time `json:"lastSent"`
}

// missingGrace is how long a firing alert waits, on top of its ForSec, for a missing variable to
// come back before it counts as over: long enough for an integration to restart after a settings
// change, short enough that an alert whose integration was removed doesn't fire forever.
var missingGrace = 2 * time.Minute

type Engine struct {
	vars    *vars.Store
	secrets *integrations.Secrets
	cfg     func() *config.Alerts
	tablet  func(Event)
	path    string
	stPath  string

	mu      sync.Mutex
	saved   []byte // alerts-state.json as last written
	saveMu  sync.Mutex
	state   map[string]*ruleState
	history []Event
	client  *http.Client
	queue   chan Event // delivered one at a time, so "resolved" never overtakes "firing"
}

func New(dataDir string, v *vars.Store, sec *integrations.Secrets, cfg func() *config.Alerts, tablet func(Event)) *Engine {
	e := &Engine{vars: v, secrets: sec, cfg: cfg, tablet: tablet, path: filepath.Join(dataDir, "alerts-history.json"),
		stPath: filepath.Join(dataDir, "alerts-state.json"),
		state:  map[string]*ruleState{}, client: &http.Client{Timeout: 10 * time.Second}, queue: make(chan Event, 100)}
	if b, err := os.ReadFile(e.path); err == nil {
		_ = json.Unmarshal(b, &e.history)
	}
	if b, err := os.ReadFile(e.stPath); err == nil {
		var saved map[string]savedState
		if err := json.Unmarshal(b, &saved); err != nil {
			log.Printf("alerts: ignoring %s: %v", e.stPath, err)
		}
		for id, s := range saved {
			e.state[id] = &ruleState{firing: s.Firing, notified: s.Notified, lastSent: s.LastSent, restored: true}
		}
		e.saved = b
	}
	go func() {
		for ev := range e.queue {
			e.send(ev)
		}
	}()
	return e
}

func (e *Engine) Run(ctx context.Context) {
	t := time.NewTicker(3 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			e.Evaluate()
		}
	}
}

// Evaluate checks every rule once.
func (e *Engine) Evaluate() {
	a := e.cfg()
	now := time.Now()
	e.mu.Lock()
	seen := map[string]bool{}
	var toSend []Event
	if a != nil {
		for _, r := range a.Rules {
			if r.Disabled {
				continue
			}
			seen[r.ID] = true
			st := e.state[r.ID]
			if st == nil {
				st = &ruleState{}
				e.state[r.ID] = st
			}
			res, known := e.vars.EvalKnown(r.When)
			if !known {
				// The variable is missing, for example while its integration restarts after a
				// settings change: that's neither firing nor back to normal (#62). A rule that
				// wasn't firing yet starts its ForSec again when the value returns; a firing
				// one ends after a grace period, since the value may never come back.
				if st.missing.IsZero() {
					st.missing = now
				}
				grace := missingGrace
				if st.restored {
					grace += startupGrace
				}
				if !st.firing {
					st.since = time.Time{}
				} else if now.Sub(st.missing) >= time.Duration(r.ForSec)*time.Second+grace {
					st.firing, st.since = false, time.Time{}
					if r.Resolved && st.notified {
						toSend = append(toSend, e.event(r, "resolved", now))
					}
					st.notified = false
				}
				continue
			}
			st.missing, st.restored = time.Time{}, false
			if res {
				if st.since.IsZero() {
					st.since = now
				}
				if !st.firing && now.Sub(st.since) >= time.Duration(r.ForSec)*time.Second {
					st.firing = true
					cool := time.Duration(r.CooldownSec) * time.Second
					if r.CooldownSec == 0 {
						cool = 15 * time.Minute
					}
					if st.lastSent.IsZero() || now.Sub(st.lastSent) >= cool {
						st.lastSent = now
						st.notified = true
						toSend = append(toSend, e.event(r, "firing", now))
					}
				}
			} else {
				st.since = time.Time{}
				if st.firing {
					st.firing = false
					// "Back to normal" only follows a firing message that was sent: when the
					// cooldown held the firing back, a flapping value would otherwise send
					// "back to normal" every few seconds (#61).
					if r.Resolved && st.notified {
						toSend = append(toSend, e.event(r, "resolved", now))
					}
					st.notified = false
				}
			}
		}
	}
	for id := range e.state {
		if !seen[id] {
			delete(e.state, id)
		}
	}
	snap := e.snapshot()
	e.mu.Unlock()
	// Saved before the messages go out: if the hub stops in between, a message can be lost,
	// but none is sent twice.
	e.saveState(snap)
	for _, ev := range toSend {
		select {
		case e.queue <- ev:
		default:
			log.Printf("alert queue full; dropped %s %s", ev.Rule, ev.State)
		}
	}
}

// snapshot encodes the state worth keeping across a restart. Called with e.mu held.
func (e *Engine) snapshot() []byte {
	out := map[string]savedState{}
	for id, st := range e.state {
		if st.firing || st.notified || !st.lastSent.IsZero() {
			out[id] = savedState{Firing: st.firing, Notified: st.notified, LastSent: st.lastSent}
		}
	}
	b, _ := json.Marshal(out) // map keys are sorted, so equal states encode the same
	return b
}

// saveState writes alerts-state.json when it changed. It's written to a temporary file and
// renamed, so a crash mid-write leaves the previous state rather than half a file.
func (e *Engine) saveState(b []byte) {
	e.saveMu.Lock()
	defer e.saveMu.Unlock()
	if bytes.Equal(b, e.saved) {
		return
	}
	tmp := e.stPath + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		log.Printf("alerts: saving state: %v", err)
		return
	}
	if err := os.Rename(tmp, e.stPath); err != nil {
		log.Printf("alerts: saving state: %v", err)
		return
	}
	e.saved = b
}

// Firing lists the ids of rules that are firing now.
func (e *Engine) Firing() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []string
	for id, st := range e.state {
		if st.firing {
			out = append(out, id)
		}
	}
	return out
}

func (e *Engine) History() []Event {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]Event, len(e.history))
	for i, ev := range e.history { // newest first
		out[len(e.history)-1-i] = ev
	}
	return out
}

func (e *Engine) record(ev Event) {
	e.mu.Lock()
	e.history = append(e.history, ev)
	if len(e.history) > historyMax {
		e.history = e.history[len(e.history)-historyMax:]
	}
	b, _ := json.Marshal(e.history)
	e.mu.Unlock()
	_ = os.WriteFile(e.path, b, 0o600)
}

// event fills in the message now, while the values that triggered it are current.
func (e *Engine) event(r config.AlertRule, state string, now time.Time) Event {
	msg := r.Message
	if msg == "" {
		msg = r.Name + " (" + r.When + ")"
	}
	ev := Event{Time: now, Rule: r.ID, Name: r.Name, Message: e.vars.Render(msg), State: state}
	if state == "resolved" {
		ev.Message = "Back to normal: " + ev.Message
	}
	return ev
}

func (e *Engine) send(ev Event) {
	var r config.AlertRule
	if a := e.cfg(); a != nil {
		for _, x := range a.Rules {
			if x.ID == ev.Rule {
				r = x
			}
		}
	}
	a := e.cfg()
	if a == nil {
		return
	}
	for _, d := range a.Destinations {
		if len(r.Notify) > 0 && !contains(r.Notify, d.ID) {
			continue
		}
		if err := e.deliver(d, ev); err != nil {
			ev.Errors = append(ev.Errors, d.ID+": "+err.Error())
			log.Printf("alert %s → %s failed: %v", r.ID, d.ID, err)
		} else {
			ev.Sent = append(ev.Sent, d.ID)
		}
	}
	log.Printf("alert %s %s: %s (sent to %v)", r.ID, ev.State, ev.Message, ev.Sent)
	e.record(ev)
}

// Test sends a test message to one destination.
func (e *Engine) Test(destID string) error {
	a := e.cfg()
	if a == nil {
		return errors.New("no destinations")
	}
	for _, d := range a.Destinations {
		if d.ID == destID {
			ev := Event{Time: time.Now(), Rule: "test", Name: "TabletDeck test", Message: "Test alert from TabletDeck. If you see this, the destination works.", State: "test"}
			err := e.deliver(d, ev)
			if err != nil {
				ev.Errors = []string{d.ID + ": " + err.Error()}
			} else {
				ev.Sent = []string{d.ID}
			}
			e.record(ev)
			return err
		}
	}
	return fmt.Errorf("no destination %q (save first)", destID)
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

func (e *Engine) deliver(d config.AlertDestination, ev Event) error {
	sec := e.secrets.Get(SecretsID)
	switch d.Type {
	case "tablet":
		e.tablet(ev)
		return nil
	case "ntfy":
		topic := sec[d.ID+".topic"]
		if topic == "" {
			return errors.New("no ntfy topic set")
		}
		server := strings.TrimRight(d.Server, "/")
		if server == "" {
			server = "https://ntfy.sh"
		}
		req, err := http.NewRequest("POST", server+"/"+topic, strings.NewReader(ev.Message))
		if err != nil { // a topic with a control character, say; req would be nil
			return errors.New("bad ntfy server or topic")
		}
		req.Header.Set("Title", ev.Name)
		switch ev.State {
		case "firing":
			req.Header.Set("Priority", "high")
			req.Header.Set("Tags", "warning")
		case "resolved":
			req.Header.Set("Tags", "white_check_mark")
		}
		if tok := sec[d.ID+".token"]; tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		return e.do(req)
	case "webhook":
		url := sec[d.ID+".url"]
		if url == "" {
			return errors.New("no webhook URL set")
		}
		text := ev.Name + ": " + ev.Message
		var body []byte
		ctype := "application/json"
		switch d.Format {
		case "discord":
			body, _ = json.Marshal(map[string]string{"content": text})
		case "slack":
			body, _ = json.Marshal(map[string]string{"text": text})
		case "text":
			body, ctype = []byte(text), "text/plain; charset=utf-8"
		default:
			body, _ = json.Marshal(ev)
		}
		req, err := http.NewRequest("POST", url, bytes.NewReader(body))
		if err != nil || (req.URL.Scheme != "http" && req.URL.Scheme != "https") {
			return errors.New("bad webhook URL: it should start with https://")
		}
		req.Header.Set("Content-Type", ctype)
		return e.do(req)
	}
	return fmt.Errorf("unknown destination type %q", d.Type)
}

func (e *Engine) do(req *http.Request) error {
	req.Header.Set("User-Agent", "TabletDeck")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	resp, err := e.client.Do(req.WithContext(ctx))
	if err != nil {
		// Webhook URLs and ntfy topics are secrets; the error would quote them in full.
		return redact.NetError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return nil
}
