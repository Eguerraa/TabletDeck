// Package config loads the hub and agent JSON config files and reloads them when they change.
package config

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"tabletdeck/internal/protocol"
	"tabletdeck/internal/vars"
)

// Hub is the hub's config file (config.json). Until the admin app exists (milestone 3)
// buttons and pages are edited here by hand.
type Hub struct {
	Title           string          `json:"title"`
	Port            int             `json:"port"`      // surfaces (tablet UI), HTTP
	AgentPort       int             `json:"agentPort"` // agents, TLS with a pinned self-signed cert
	Host            string          `json:"host"`
	Layout          string          `json:"layout"`
	AllowedNetworks json.RawMessage `json:"allowedNetworks"` // "auto" or ["auto", "10.0.0.0/24", ...]
	ExtraNetworks   []string        `json:"extraNetworks"`
	AllowPublic     bool            `json:"allowPublic"`
	LocalAgent      Agent           `json:"localAgent"` // settings for the agent built into the hub
	Widgets         []string        `json:"widgets"`
	Pages           []Page          `json:"pages"`
	Integrations    []Integration   `json:"integrations,omitempty"`
	Alerts          *Alerts         `json:"alerts,omitempty"`
	Panel           *Panel          `json:"panel,omitempty"`
	AutoPages       bool            `json:"autoPages,omitempty"`       // switch tablet pages to match the app in front
	CalendarMachine string          `json:"calendarMachine,omitempty"` // machine whose Calendar app feeds the Dashboard; "" = this one, else the first Mac
	Layouts         []Layout        `json:"layouts,omitempty"`
}

// Layout is a saved arrangement of windows on one machine's screens.
type Layout struct {
	Name    string            `json:"name"`
	Machine string            `json:"machine,omitempty"` // "local" (default) or an agent name
	Windows []protocol.Window `json:"windows"`
}

// FindLayout returns a layout by name (case-insensitive).
func (h *Hub) FindLayout(name string) (Layout, bool) {
	for _, l := range h.Layouts {
		if strings.EqualFold(l.Name, name) {
			return l, true
		}
	}
	return Layout{}, false
}

// Panel is wall-panel behaviour for tablets that sit on the desk all day.
type Panel struct {
	Screensaver string `json:"screensaver,omitempty"` // "clock" (default), "dim" or "off"
	IdleSec     int    `json:"idleSec,omitempty"`     // seconds without a touch before it starts (default 300)
}

// Alerts are rules on variables that notify when they stay true for a while.
type Alerts struct {
	Rules        []AlertRule        `json:"rules,omitempty"`
	Destinations []AlertDestination `json:"destinations,omitempty"`
}

type AlertRule struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	When        string   `json:"when"`                  // condition, e.g. "local.cpu > 90"
	ForSec      int      `json:"forSec,omitempty"`      // must stay true this long (0 = at once)
	CooldownSec int      `json:"cooldownSec,omitempty"` // minimum time between two notifications (default 900)
	Message     string   `json:"message,omitempty"`     // may contain {variables}
	Notify      []string `json:"notify,omitempty"`      // destination ids; empty = all
	Resolved    bool     `json:"resolved,omitempty"`    // also notify when it clears
	Disabled    bool     `json:"disabled,omitempty"`
}

// AlertDestination is where alerts go. Sensitive parts (webhook URL, ntfy topic and token)
// are kept in secrets.json under "alerts", not here.
type AlertDestination struct {
	ID     string `json:"id"`
	Name   string `json:"name,omitempty"`
	Type   string `json:"type"`             // "tablet", "ntfy" or "webhook"
	Server string `json:"server,omitempty"` // ntfy: server URL (default https://ntfy.sh)
	Format string `json:"format,omitempty"` // webhook: "json" (default), "discord", "slack" (also Teams workflows), "text"
}

type Page struct {
	Name    string   `json:"name"`
	Columns int      `json:"columns"`
	Machine string   `json:"machine,omitempty"` // default machine for buttons on this page
	Hidden  bool     `json:"hidden,omitempty"`  // a folder: not in the page bar, opened by a "Go to page" button
	Apps    []string `json:"apps,omitempty"`    // with autoPages: show this page while one of these apps is in front
	Buttons []Button `json:"buttons"`
}

type Button struct {
	ID      string          `json:"id"`
	Label   string          `json:"label"` // may contain {variables}, e.g. "CPU {local.cpu}%"
	Icon    string          `json:"icon,omitempty"`
	Color   string          `json:"color,omitempty"`
	Toggle  string          `json:"toggle,omitempty"` // "muted" / "micMuted": lights up while that state is on
	Confirm bool            `json:"confirm,omitempty"`
	Machine string          `json:"machine,omitempty"` // "local" (default) or an agent name
	Action  protocol.Action `json:"action"`            // tap
	Steps   []Step          `json:"steps,omitempty"`   // more actions after the tap action
	Hold    *Gesture        `json:"hold,omitempty"`    // press and hold
	Double  *Gesture        `json:"double,omitempty"`  // double tap
	States  []StateRule     `json:"states,omitempty"`  // first matching rule changes the look
}

// Step is one more action in a sequence, optionally after a pause and on another machine.
type Step struct {
	Action  protocol.Action `json:"action"`
	Machine string          `json:"machine,omitempty"`
	DelayMs int             `json:"delayMs,omitempty"`
}

// Gesture is what a hold or double tap does.
type Gesture struct {
	Action protocol.Action `json:"action"`
	Steps  []Step          `json:"steps,omitempty"`
}

// StateRule changes a button's look while its condition is true, e.g. {"when": "local.cpu > 90", "color": "#e5484d"}.
type StateRule struct {
	When  string `json:"when"`
	Label string `json:"label,omitempty"`
	Color string `json:"color,omitempty"`
	Icon  string `json:"icon,omitempty"`
	On    bool   `json:"on,omitempty"`
}

// Integration is one configured integration instance. Secrets (tokens, passwords) are not
// stored here but in secrets.json in the hub's data folder.
type Integration struct {
	ID       string          `json:"id"`   // instance id, prefix of its variables: "<id>.<name>"
	Type     string          `json:"type"` // catalog type, e.g. "checks", "wol"
	Name     string          `json:"name,omitempty"`
	Disabled bool            `json:"disabled,omitempty"`
	Settings json.RawMessage `json:"settings,omitempty"`
}

// Agent holds settings an agent enforces itself, whatever the hub asks for.
type Agent struct {
	Name         string            `json:"name,omitempty"`
	AllowShell   bool              `json:"allowShell"`            // shell actions (argv from the hub config)
	AllowScripts bool              `json:"allowScripts"`          // script actions (files in the scripts folder)
	AllowDocker  bool              `json:"allowDocker,omitempty"` // start/stop/restart Docker containers
	AllowMirror  bool              `json:"allowMirror,omitempty"` // stream windows to tablets and accept their touch input
	ScriptsDir   string            `json:"scriptsDir,omitempty"`
	DisplayNames map[string]string `json:"displayNames,omitempty"`
}

// AgentFile is the config file of a standalone agent (agent.json in its data folder).
type AgentFile struct {
	Agent
	Hub         string `json:"hub"`         // host:port of the hub's agent port
	Fingerprint string `json:"fingerprint"` // sha256 of the hub's certificate, pinned at enrollment
	ID          string `json:"id"`
	Key         string `json:"key"`
	AllowPublic bool   `json:"allowPublic"`
}

func (h *Hub) applyDefaults() {
	if h.Title == "" {
		h.Title = "TabletDeck"
	}
	if h.Port == 0 {
		h.Port = 4787
	}
	if h.AgentPort == 0 {
		h.AgentPort = h.Port + 1
	}
	if h.Layout == "" {
		h.Layout = "split"
	}
	for i := range h.Pages {
		if h.Pages[i].Columns == 0 {
			h.Pages[i].Columns = 4
		}
	}
}

// Validate checks things a typo could break.
func (h *Hub) Validate() error {
	ids := map[string]bool{}
	if h.Port < 1 || h.Port > 65535 || h.AgentPort < 1 || h.AgentPort > 65535 || h.Port == h.AgentPort {
		return fmt.Errorf("port and agentPort must be different numbers between 1 and 65535")
	}
	for _, p := range h.Pages {
		if strings.TrimSpace(p.Name) == "" {
			return fmt.Errorf("every page needs a name")
		}
		if p.Columns < 1 || p.Columns > 8 {
			return fmt.Errorf("page %q: columns must be between 1 and 8", p.Name)
		}
		for _, b := range p.Buttons {
			if b.ID == "" {
				return fmt.Errorf("button %q has no id", b.Label)
			}
			if ids[b.ID] {
				return fmt.Errorf("duplicate button id %q", b.ID)
			}
			ids[b.ID] = true
			if !idRe.MatchString(b.ID) {
				return fmt.Errorf("button id %q: use letters, digits, - or _", b.ID)
			}
			if err := validateAction(b.Label, b.Action); err != nil {
				return err
			}
			for _, st := range b.Steps {
				if err := validateAction(b.Label+" (next step)", st.Action); err != nil {
					return err
				}
			}
			for name, g := range map[string]*Gesture{"hold": b.Hold, "double tap": b.Double} {
				if g == nil {
					continue
				}
				if err := validateAction(b.Label+" ("+name+")", g.Action); err != nil {
					return err
				}
				for _, st := range g.Steps {
					if err := validateAction(b.Label+" ("+name+", next step)", st.Action); err != nil {
						return err
					}
				}
			}
			for _, r := range b.States {
				if !vars.ValidCondition(r.When) || strings.TrimSpace(r.When) == "" {
					return fmt.Errorf("button %q: state condition %q should look like \"local.cpu > 90\" or \"checks.nas.up\"", b.Label, r.When)
				}
			}
		}
	}
	if a := h.Alerts; a != nil {
		dids := map[string]bool{}
		for _, d := range a.Destinations {
			if !idRe.MatchString(d.ID) || dids[d.ID] {
				return fmt.Errorf("alert destination id %q is missing, invalid or used twice", d.ID)
			}
			dids[d.ID] = true
			switch d.Type {
			case "tablet", "ntfy", "webhook":
			default:
				return fmt.Errorf("alert destination %q: unknown type %q", d.ID, d.Type)
			}
			if d.Server != "" && !strings.HasPrefix(d.Server, "http://") && !strings.HasPrefix(d.Server, "https://") {
				return fmt.Errorf("alert destination %q: server must start with http:// or https://", d.ID)
			}
		}
		rids := map[string]bool{}
		for _, r := range a.Rules {
			if !idRe.MatchString(r.ID) || rids[r.ID] {
				return fmt.Errorf("alert id %q is missing, invalid or used twice", r.ID)
			}
			rids[r.ID] = true
			if !vars.ValidCondition(r.When) || strings.TrimSpace(r.When) == "" {
				return fmt.Errorf("alert %q: condition %q should look like \"local.cpu > 90\"", r.Name, r.When)
			}
			for _, d := range r.Notify {
				if !dids[d] {
					return fmt.Errorf("alert %q sends to %q, which is not a destination", r.Name, d)
				}
			}
		}
	}
	if p := h.Panel; p != nil {
		switch p.Screensaver {
		case "", "clock", "dim", "off":
		default:
			return fmt.Errorf("panel screensaver must be clock, dim or off")
		}
	}
	lnames := map[string]bool{}
	for _, l := range h.Layouts {
		k := strings.ToLower(strings.TrimSpace(l.Name))
		if k == "" || lnames[k] {
			return fmt.Errorf("every window layout needs a unique name")
		}
		lnames[k] = true
	}
	iids := map[string]bool{}
	for _, in := range h.Integrations {
		if !idRe.MatchString(in.ID) || strings.Contains(in.ID, ".") {
			return fmt.Errorf("integration id %q: use letters, digits, - or _", in.ID)
		}
		if iids[in.ID] || in.ID == "local" {
			return fmt.Errorf("integration id %q is used twice (or clashes with a machine)", in.ID)
		}
		iids[in.ID] = true
	}
	nets, err := h.Networks()
	if err != nil {
		return err
	}
	for _, n := range nets {
		if n == "auto" {
			continue
		}
		if _, _, err := net.ParseCIDR(n); err != nil && net.ParseIP(n) == nil {
			return fmt.Errorf("bad network %q in allowedNetworks/extraNetworks", n)
		}
	}
	return nil
}

// Networks returns the allowedNetworks entries ("auto" and/or CIDRs) plus extraNetworks.
func (h *Hub) Networks() ([]string, error) {
	var entries []string
	raw := h.AllowedNetworks
	if len(raw) == 0 || string(raw) == "null" {
		entries = []string{"auto"}
	} else {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			entries = []string{s}
		} else if err := json.Unmarshal(raw, &entries); err != nil {
			return nil, fmt.Errorf(`allowedNetworks must be "auto" or a list`)
		}
	}
	return append(entries, h.ExtraNetworks...), nil
}

// FindButton returns the button and the machine it targets.
func (h *Hub) FindButton(id string) (Button, string, bool) {
	for _, p := range h.Pages {
		for _, b := range p.Buttons {
			if b.ID == id {
				m := b.Machine
				if m == "" {
					m = p.Machine
				}
				if m == "" {
					m = "local"
				}
				return b, m, true
			}
		}
	}
	return Button{}, "", false
}

//go:embed starter.json
var starter []byte

// StripBOM drops a UTF-8 byte order mark. Windows Notepad and PowerShell 5 write one, and
// encoding/json refuses it.
func StripBOM(b []byte) []byte { return bytes.TrimPrefix(b, []byte("\xef\xbb\xbf")) }

// LoadHub reads and validates a hub config file.
// A missing file is created from the starter config (sample deck pages, Home as the default view).
func LoadHub(path string) (*Hub, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		_ = os.MkdirAll(filepath.Dir(path), 0o700)
		if err = os.WriteFile(path, starter, 0o644); err == nil {
			b = starter
		}
	}
	if err != nil {
		return nil, err
	}
	h, err := ParseHub(StripBOM(b), false)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return h, nil
}

// ParseHub decodes, fills defaults and validates. strict rejects unknown fields
// (used for config sent by the admin app, where a typo should be an error).
func ParseHub(b []byte, strict bool) (*Hub, error) {
	var h Hub
	dec := json.NewDecoder(bytes.NewReader(b))
	if strict {
		dec.DisallowUnknownFields()
	}
	if err := dec.Decode(&h); err != nil {
		return nil, err
	}
	h.applyDefaults()
	if err := h.Validate(); err != nil {
		return nil, err
	}
	return &h, nil
}

// Watcher reloads a file when its modification time changes. Polling works the same on
// every OS and survives editors that replace the file instead of writing it in place.
type Watcher struct {
	mu   sync.RWMutex
	path string
	cur  *Hub
	mod  time.Time
	subs []func(*Hub)
}

// lastGood is a copy of the last config that loaded, used when hub.json is broken at startup.
func lastGood(path string) string {
	return filepath.Join(filepath.Dir(path), "."+filepath.Base(path)+".last-good")
}

func saveLastGood(path string) {
	if b, err := os.ReadFile(path); err == nil {
		_ = os.WriteFile(lastGood(path), b, 0o644)
	}
}

func WatchHub(path string, onError func(error)) (*Watcher, error) {
	h, err := LoadHub(path)
	if err != nil {
		// Don't stay down because of a typo: start with the last config that worked.
		prev, perr := LoadHub(lastGood(path))
		if perr != nil {
			return nil, err
		}
		onError(fmt.Errorf("%v; STARTED WITH THE LAST WORKING CONFIG. Fix %s and save it again", err, path))
		h = prev
	} else {
		saveLastGood(path)
	}
	st, _ := os.Stat(path)
	w := &Watcher{path: path, cur: h, mod: st.ModTime()}
	go func() {
		for range time.Tick(time.Second) {
			st, err := os.Stat(path)
			if err != nil || st.ModTime().Equal(w.mod) {
				continue
			}
			w.mod = st.ModTime()
			h, err := LoadHub(path)
			if err != nil {
				onError(fmt.Errorf("config not reloaded: %w", err))
				continue
			}
			saveLastGood(path)
			w.mu.Lock()
			w.cur = h
			subs := append([]func(*Hub){}, w.subs...)
			w.mu.Unlock()
			for _, f := range subs {
				f(h)
			}
		}
	}()
	return w, nil
}

func (w *Watcher) Get() *Hub {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.cur
}

// OnChange registers a callback run after every successful reload.
func (w *Watcher) OnChange(f func(*Hub)) {
	w.mu.Lock()
	w.subs = append(w.subs, f)
	w.mu.Unlock()
}

// Save writes the config file atomically and applies it at once (no wait for the poll).
func (w *Watcher) Save(h *Hub) error {
	b, err := json.MarshalIndent(h, "", "  ")
	if err != nil {
		return err
	}
	tmp := w.path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, w.path); err != nil {
		return err
	}
	saveLastGood(w.path)
	st, _ := os.Stat(w.path)
	w.mu.Lock()
	w.cur = h
	if st != nil {
		w.mod = st.ModTime()
	}
	subs := append([]func(*Hub){}, w.subs...)
	w.mu.Unlock()
	for _, f := range subs {
		f(h)
	}
	return nil
}

var idRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func validateAction(label string, a protocol.Action) error {
	need := func(ok bool, what string) error {
		if !ok {
			return fmt.Errorf("button %q (%s) needs %s", label, a.Type, what)
		}
		return nil
	}
	switch a.Type {
	case "open_app":
		return need(a.App != "", "an app")
	case "open_url":
		return need(strings.HasPrefix(a.URL, "http://") || strings.HasPrefix(a.URL, "https://"), "an http(s) URL")
	case "open_path":
		return need(a.Path != "", "a path")
	case "builtin":
		return need(a.Name != "", "a builtin name")
	case "hotkey":
		return need(a.Key != "", "a key")
	case "shell":
		return need(len(a.Argv) > 0 && a.Argv[0] != "", "a command")
	case "script":
		return need(a.Path != "", "a script file")
	case "applescript":
		return need(a.Script != "", "a script")
	case "shortcut":
		return need(a.Name != "", "a shortcut name")
	case "snippet":
		return need(a.Text != "" && len(a.Text) <= 10000 && (a.Mode == "" || a.Mode == "paste" || a.Mode == "type"), "some text (up to 10,000 characters) and paste or type")
	case "integration":
		return need(a.Integration != "" && a.Name != "", "an integration and an action")
	case "page":
		return need(a.Page != "", "a page name")
	case "docker":
		return need((a.Name == "start" || a.Name == "stop" || a.Name == "restart") && a.Container != "", "start/stop/restart and a container")
	case "layout":
		return need(a.Layout != "", "a window layout")
	case "mirror":
		return need(a.App != "", "the app to mirror")
	case "browser":
		return nil // an empty address opens the browser's start page
	case "":
		return fmt.Errorf("button %q has no action type", label)
	}
	return fmt.Errorf("button %q: unknown action type %q", label, a.Type)
}
