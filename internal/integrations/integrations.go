// Package integrations runs built-in integrations: each one publishes variables
// ("<id>.<name>") and offers actions that buttons can call. Settings come from the hub
// config; secrets (tokens, passwords) come from secrets.json and never leave the hub.
package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sort"
	"sync"
	"time"

	"tabletdeck/internal/protocol"
	"tabletdeck/internal/redact"
)

// Field describes one setting or action parameter, so the admin app can draw a form.
type Field struct {
	Key         string  `json:"key"`
	Label       string  `json:"label"`
	Type        string  `json:"type"` // string, number, bool, secret, select, list
	Placeholder string  `json:"placeholder,omitempty"`
	Help        string  `json:"help,omitempty"`
	Options     []Opt   `json:"options,omitempty"` // select
	Fields      []Field `json:"fields,omitempty"`  // list: fields of each item
	Required    bool    `json:"required,omitempty"`
	OptionsFrom string  `json:"optionsFrom,omitempty"` // action param: take options from a settings list, e.g. "devices.name"
}

type Opt struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

type ActionSpec struct {
	Name   string  `json:"name"`
	Label  string  `json:"label"`
	Params []Field `json:"params,omitempty"`
}

// Spec is a catalog entry.
type Spec struct {
	Type        string             `json:"type"`
	Name        string             `json:"name"`
	Description string             `json:"description"`
	Internet    bool               `json:"internet,omitempty"` // talks to something outside the LAN
	Settings    []Field            `json:"settings"`
	Actions     []ActionSpec       `json:"actions"`
	Variables   []string           `json:"variables"` // documentation: "<item>.up", ...
	New         func() Integration `json:"-"`
	// Check, if set, rejects settings that would misbehave once running, such as two items
	// that would publish the same variables. The admin page shows the error when saving.
	Check func(settings json.RawMessage) error `json:"-"`
}

// Env is what an integration gets from the hub.
type Env struct {
	ID       string
	Settings json.RawMessage
	Secrets  map[string]string
	SetVars  func(map[string]any) // replaces all of this integration's variables
	Logf     func(format string, args ...any)
	// RunAction runs a regular button action (open_url, …) on a machine ("local" or an agent name).
	RunAction func(ctx context.Context, machine string, a protocol.Action) error
	// SetError shows a problem in the admin app (nil clears it).
	SetError func(error)
}

// Integration is implemented by each built-in integration.
type Integration interface {
	// Run publishes variables until ctx ends. Returning early is fine for action-only integrations.
	Run(ctx context.Context, env *Env) error
	Act(ctx context.Context, action string, params json.RawMessage) error
}

var (
	catalogMu sync.RWMutex
	catalog   = map[string]Spec{}
)

func register(s Spec) {
	catalogMu.Lock()
	catalog[s.Type] = s
	catalogMu.Unlock()
}

// Catalog lists the available integration types.
func Catalog() []Spec {
	catalogMu.RLock()
	defer catalogMu.RUnlock()
	out := make([]Spec, 0, len(catalog))
	for _, s := range catalog {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// CheckSettings runs the Check of an integration type on its settings. Unknown types and
// types without a Check pass.
func CheckSettings(typ string, settings json.RawMessage) error {
	s, ok := lookup(typ)
	if !ok || s.Check == nil {
		return nil
	}
	return s.Check(settings)
}

func lookup(t string) (Spec, bool) {
	catalogMu.RLock()
	defer catalogMu.RUnlock()
	s, ok := catalog[t]
	return s, ok
}

// Instance is the config of one running integration.
type Instance struct {
	ID, Type string
	Disabled bool
	Settings json.RawMessage
}

type running struct {
	inst   Instance
	secret string // fingerprint of the secrets used, to restart when they change
	impl   Integration
	cancel context.CancelFunc
	err    string
}

// Manager starts, restarts and stops integrations to match the config.
type Manager struct {
	mu        sync.Mutex
	run       map[string]*running
	secrets   *Secrets
	setVars   func(id string, v map[string]any)
	clear     func(id string)
	runAction func(ctx context.Context, machine string, a protocol.Action) error
}

func NewManager(secrets *Secrets, setVars func(id string, v map[string]any), clear func(id string),
	runAction func(ctx context.Context, machine string, a protocol.Action) error) *Manager {
	return &Manager{run: map[string]*running{}, secrets: secrets, setVars: setVars, clear: clear, runAction: runAction}
}

// Apply brings the running set in line with the config.
func (m *Manager) Apply(list []Instance) {
	m.mu.Lock()
	defer m.mu.Unlock()
	want := map[string]Instance{}
	for _, in := range list {
		if !in.Disabled {
			want[in.ID] = in
		}
	}
	for id, r := range m.run {
		w, ok := want[id]
		if !ok || w.Type != r.inst.Type || string(w.Settings) != string(r.inst.Settings) || m.secrets.Fingerprint(id) != r.secret {
			r.cancel()
			delete(m.run, id)
			m.clear(id)
		}
	}
	for id, in := range want {
		if _, ok := m.run[id]; ok {
			continue
		}
		spec, ok := lookup(in.Type)
		if !ok {
			log.Printf("integration %s: unknown type %q", id, in.Type)
			continue
		}
		ctx, cancel := context.WithCancel(context.Background())
		r := &running{inst: in, secret: m.secrets.Fingerprint(id), impl: spec.New(), cancel: cancel}
		m.run[id] = r
		env := &Env{
			ID: id, Settings: in.Settings, Secrets: m.secrets.Get(id),
			SetVars: func(v map[string]any) { m.setVars(id, v) },
			Logf: func(f string, a ...any) {
				log.Printf("integration %s: %s", id, redact.URLs(fmt.Sprintf(f, a...)))
			},
			RunAction: m.runAction,
			SetError: func(err error) {
				m.mu.Lock()
				if err == nil {
					r.err = ""
				} else {
					// Shown in the admin page and on the tablet: no secret links (GHSA-xmfw-j8w4-rc89).
					r.err = redact.URLs(err.Error())
				}
				m.mu.Unlock()
			},
		}
		go func() {
			defer func() {
				if p := recover(); p != nil {
					log.Printf("integration %s crashed: %v", id, p)
				}
			}()
			if err := r.impl.Run(ctx, env); err != nil && ctx.Err() == nil {
				msg := redact.URLs(err.Error())
				m.mu.Lock()
				r.err = msg
				m.mu.Unlock()
				log.Printf("integration %s stopped: %s", id, msg)
			}
		}()
		log.Printf("integration %s (%s) started", id, in.Type)
	}
}

// Act runs an integration action with a timeout.
func (m *Manager) Act(ctx context.Context, id, action string, params json.RawMessage) error {
	m.mu.Lock()
	r := m.run[id]
	m.mu.Unlock()
	if r == nil {
		return fmt.Errorf("integration %q is not running (disabled or not configured)", id)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return r.impl.Act(ctx, action, params)
}

// Status reports errors per integration for the admin app.
func (m *Manager) Status() map[string]string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]string{}
	for id, r := range m.run {
		out[id] = r.err
	}
	return out
}

// EventSource is an integration that has calendar events for the home screen.
type EventSource interface {
	Events() []protocol.CalEvent
}

// Events collects the events of every running calendar integration, and the errors of
// those that can't read their feeds.
func (m *Manager) Events() (evs []protocol.CalEvent, problems []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, r := range m.run {
		src, ok := r.impl.(EventSource)
		if !ok {
			continue
		}
		evs = append(evs, src.Events()...)
		if r.err != "" {
			problems = append(problems, id+": "+r.err)
		}
	}
	return evs, problems
}

// WeatherSource is an integration with a forecast for the home screen.
type WeatherSource interface {
	Weather() *protocol.Weather
}

// Weather returns the forecast of the first running weather integration (by id), or nil.
func (m *Manager) Weather() *protocol.Weather {
	m.mu.Lock()
	defer m.mu.Unlock()
	ids := make([]string, 0, len(m.run))
	for id := range m.run {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if src, ok := m.run[id].impl.(WeatherSource); ok {
			if w := src.Weather(); w != nil {
				return w
			}
		}
	}
	return nil
}

var ErrUnknownAction = errors.New("unknown action")
