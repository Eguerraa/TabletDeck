// Package hub serves the tablet UI, pairs devices, enrolls agents and routes button presses
// to the right machine.
package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"tabletdeck/internal/agent"
	"tabletdeck/internal/alerts"
	"tabletdeck/internal/config"
	"tabletdeck/internal/integrations"
	"tabletdeck/internal/netguard"
	"tabletdeck/internal/protocol"
	"tabletdeck/internal/store"
	"tabletdeck/internal/vars"
)

const LocalID = "local"
const historyLen = 60

// Machine is one controlled computer: the hub's own (local) or a connected agent.
type Machine struct {
	Info  protocol.MachineInfo
	stats *protocol.Stats
	hist  protocol.History

	// remote only
	send    func([]byte) bool
	close   func()
	done    chan struct{} // closed when this connection's handler ends
	pending map[string]chan protocol.Envelope
	callSeq atomic.Uint64
}

type Hub struct {
	Cfg         *config.Watcher
	Store       *store.Store
	Guard       *netguard.Guard
	DataDir     string
	Local       *agent.Agent
	Fingerprint string
	AdminToken  string // the admin page's secret (store.AdminToken); "" turns the check off, for tests

	adminSessions adminSessions

	mu       sync.RWMutex
	machines map[string]*Machine
	surfaces map[*surface]bool

	pairing pairState
	enroll  enrollState
	fails   failCounter
	icons   sync.Map // button id -> PNG bytes

	Vars         *vars.Store
	Integrations *integrations.Manager
	Secrets      *integrations.Secrets
	statesMu     sync.Mutex
	states       map[string]protocol.ButtonState // last computed look of dynamic buttons
	Alerts       *alerts.Engine
	Dashboards   *store.Dashboards // each tablet's Dashboard layout
	home         homeState
}

func New(cfg *config.Watcher, st *store.Store, guard *netguard.Guard, dataDir, fingerprint string) *Hub {
	c := cfg.Get()
	h := &Hub{
		Cfg: cfg, Store: st, Guard: guard, DataDir: dataDir, Fingerprint: fingerprint,
		Local:    agent.New(c.LocalAgent, dataDir),
		machines: map[string]*Machine{},
		surfaces: map[*surface]bool{},
	}
	h.home.covers = bgCache{timeout: 8 * time.Second, failFor: 5 * time.Minute, max: 16} // a few machines' covers
	h.home.icons = bgCache{timeout: 5 * time.Second, failFor: time.Minute, max: 200}
	h.machines[LocalID] = &Machine{Info: protocol.MachineInfo{ID: LocalID, Name: h.Local.Name(), OS: h.Local.Hello().OS, Online: true, Local: true}}
	h.Vars = vars.New(func() { h.recomputeStates(); h.pushValues() })
	if d, err := store.OpenDashboards(dataDir); err == nil {
		h.Dashboards = d
		// Tablets removed while the hub was off, or by an older version, keep their layout for
		// a while too; then old ones go.
		known := map[string]bool{}
		for _, dev := range st.Devices() {
			known[dev.ID] = true
		}
		for _, i := range d.List() {
			if !known[i.ID] && !i.Removed {
				d.MarkRemoved(i.ID)
			}
		}
		d.Prune(removedLayoutKeep)
	} else {
		log.Printf("dashboards.json unreadable (%v); tablets use their default Dashboard", err)
	}
	if sec, err := integrations.OpenSecrets(dataDir); err == nil {
		h.Secrets = sec
	} else {
		log.Printf("secrets.json unreadable (%v); integrations start without secrets", err)
		h.Secrets, _ = integrations.OpenSecrets(filepath.Join(dataDir, "secrets-recovery"))
	}
	h.Integrations = integrations.NewManager(h.Secrets,
		func(id string, v map[string]any) { h.Vars.SetAll(id, v) },
		func(id string) { h.Vars.RemovePrefix(id) },
		func(ctx context.Context, machine string, a protocol.Action) error {
			_, err := h.Call(ctx, h.resolveMachine(machine), protocol.MethodAction, protocol.ActionParams{Action: a})
			return err
		})
	h.applyIntegrations(c)
	h.Alerts = alerts.New(dataDir, h.Vars, h.Secrets, func() *config.Alerts { return h.Cfg.Get().Alerts }, func(ev alerts.Event) {
		if b, err := protocol.Marshal(protocol.TypeAlert, "", "", ev); err == nil {
			h.broadcast(b)
		}
	})
	cfg.OnChange(func(c *config.Hub) {
		h.Local.SetSettings(c.LocalAgent)
		h.icons.Range(func(k, _ any) bool { h.icons.Delete(k); return true })
		if p, err := policyFor(c); err == nil {
			guard.Set(p)
			log.Printf("config reloaded; allowed networks: %s", p)
		}
		h.applyIntegrations(c)
		h.broadcastConfig()
		h.recomputeStates()
	})
	return h
}

// refreshNetworks works out the "auto" networks again every 30 s, so a hub that started before
// Wi-Fi was up, or a laptop that moved to another network, lets its tablets in (#31).
func (h *Hub) refreshNetworks(ctx context.Context) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		c := h.Cfg.Get()
		p, err := policyFor(c)
		if err != nil || p.String() == h.Guard.Policy().String() {
			continue
		}
		if h.Cfg.Get() != c {
			continue // the config was just reloaded and set its own policy; the next tick checks again
		}
		h.Guard.Set(p)
		log.Printf("networks changed; allowed networks: %s", p)
	}
}

func policyFor(c *config.Hub) (*netguard.Policy, error) {
	nets, err := c.Networks()
	if err != nil {
		return nil, err
	}
	return netguard.NewPolicy(nets, c.AllowPublic)
}

// Run starts the local agent's sampling loop.
func (h *Hub) Run(ctx context.Context) {
	go h.Local.Run(ctx, func(s protocol.Stats) { h.onStats(LocalID, s) })
	go h.Alerts.Run(ctx)
	go h.refreshNetworks(ctx)
}

func push(xs []float64, v float64) []float64 {
	xs = append(xs, v)
	if len(xs) > historyLen {
		xs = xs[len(xs)-historyLen:]
	}
	return xs
}

func (h *Hub) onStats(id string, s protocol.Stats) {
	h.mu.Lock()
	m := h.machines[id]
	if m == nil {
		h.mu.Unlock()
		return
	}
	m.hist.CPU = push(m.hist.CPU, s.CPU.Percent)
	m.hist.NetIn = push(m.hist.NetIn, s.Net.Rx)
	m.hist.NetOut = push(m.hist.NetOut, s.Net.Tx)
	hist := protocol.History{CPU: append([]float64(nil), m.hist.CPU...), NetIn: append([]float64(nil), m.hist.NetIn...), NetOut: append([]float64(nil), m.hist.NetOut...)}
	s.History = &hist
	m.stats = &s
	key := machineKey(m.Info)
	h.mu.Unlock()
	h.Vars.SetAll(key, statsVars(s))
	if b, err := protocol.Marshal(protocol.TypeStats, "", id, s); err == nil {
		h.broadcast(b)
	}
}

// Machines lists machines with the local one first.
func (h *Hub) Machines() []protocol.MachineInfo {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]protocol.MachineInfo, 0, len(h.machines))
	for _, m := range h.machines {
		out = append(out, m.Info)
	}
	// include enrolled agents that are offline
	for _, a := range h.Store.Agents() {
		if _, ok := h.machines[a.ID]; !ok {
			out = append(out, protocol.MachineInfo{ID: a.ID, Name: a.Name, OS: a.OS, Online: false})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Local != out[j].Local {
			return out[i].Local
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// resolveMachine maps a config value ("local", an agent name or id) to a machine id.
func (h *Hub) resolveMachine(ref string) string {
	if ref == "" || ref == LocalID {
		return LocalID
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	if _, ok := h.machines[ref]; ok {
		return ref
	}
	for id, m := range h.machines {
		if m.Info.Name == ref {
			return id
		}
	}
	for _, a := range h.Store.Agents() {
		if a.Name == ref || a.ID == ref {
			return a.ID
		}
	}
	return ref
}

// callTimeout is how long Call waits for an agent when the caller sets no deadline. A test
// shortens it, so hub tests that change it must not run in parallel.
var callTimeout = 30 * time.Second

// Call runs a method on a machine and returns the raw JSON result.
func (h *Hub) Call(ctx context.Context, machineID, method string, params any) (json.RawMessage, error) {
	pb, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	if machineID == LocalID {
		// No default deadline here: the hub's own agent enforces each action's own limit
		// (a script's or a shortcut's can be minutes), so only the caller's ctx applies.
		return h.callLocal(ctx, method, pb)
	}
	h.mu.Lock()
	m := h.machines[machineID]
	if m == nil || m.send == nil {
		h.mu.Unlock()
		return nil, errors.New("that machine is offline")
	}
	id := fmt.Sprintf("c%d", m.callSeq.Add(1))
	ch := make(chan protocol.Envelope, 1)
	m.pending[id] = ch
	send := m.send
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(m.pending, id)
		h.mu.Unlock()
	}()

	b, _ := protocol.Marshal(protocol.TypeCall, id, "", protocol.CallData{Method: method, Params: pb})
	if !send(b) {
		return nil, errors.New("that machine is not responding")
	}
	// 30 s unless the caller set its own deadline (the first calendar read waits on a
	// permission prompt and asks for longer).
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, callTimeout)
		defer cancel()
	}
	select {
	case env := <-ch:
		if env.Error != "" {
			return nil, errors.New(env.Error)
		}
		return env.Data, nil
	case <-m.done:
		// The connection closed: no answer will come, so say so now instead of after the timeout.
		return nil, errors.New("that machine went offline")
	case <-ctx.Done():
		return nil, errors.New("the machine did not answer in time")
	}
}

// callLocal runs a method on the hub's own agent. The platform code it calls takes no context,
// so a cancelled or late call keeps running to its own timeout, but the caller stops waiting
// for it as soon as ctx ends, the same as for a remote agent (#28).
func (h *Hub) callLocal(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, error) {
	type result struct {
		res json.RawMessage
		err error
	}
	done := make(chan result, 1)
	go func() {
		res, err := h.Local.Call(method, params)
		if err != nil || res == nil {
			done <- result{nil, err}
			return
		}
		b, err := json.Marshal(res)
		done <- result{b, err}
	}()
	select {
	case r := <-done:
		return r.res, r.err
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) { // a tablet leaving isn't worth a log line
			log.Printf("local %s timed out (it keeps running to its own time limit)", method)
		}
		return nil, errors.New("the machine did not answer in time")
	}
}

// Press runs a button's tap, hold or double-tap actions, in order.
func (h *Hub) Press(ctx context.Context, buttonID, display, gesture, who string) (protocol.PressResult, error) {
	var res protocol.PressResult
	b, machineRef, ok := h.Cfg.Get().FindButton(buttonID)
	if !ok {
		return res, errors.New("unknown button")
	}
	first, steps := b.Action, b.Steps
	switch gesture {
	case "hold":
		if b.Hold == nil {
			return res, errors.New("this button has no hold action")
		}
		first, steps, display = b.Hold.Action, b.Hold.Steps, ""
	case "double":
		if b.Double == nil {
			return res, errors.New("this button has no double-tap action")
		}
		first, steps, display = b.Double.Action, b.Double.Steps, ""
	}
	log.Printf("button %s (%s%s) on %s%s by %s", b.ID, ifs(gesture != "" && gesture != "tap", gesture+": "), first.Type, machineRef, ifs(display != "", " → "+display), who)

	run := func(a protocol.Action, machine, display string) error {
		switch a.Type {
		case "page":
			res.Page = a.Page
			return nil
		case "integration":
			return h.Integrations.Act(ctx, a.Integration, a.Name, a.Params)
		case "layout":
			return h.ApplyLayout(ctx, a.Layout)
		case "mirror":
			// The tablet starts the stream itself, so it can set up WebRTC.
			res.Mirror = &protocol.MirrorButton{Machine: h.resolveMachine(machine), App: a.App, Audio: a.Audio}
			return nil
		case "browser":
			res.Mirror = &protocol.MirrorButton{Machine: h.resolveMachine(machine), Browser: true, URL: a.URL, Audio: a.Audio}
			return nil
		}
		if a.Type != "open_app" {
			display = ""
		}
		_, err := h.Call(ctx, h.resolveMachine(machine), protocol.MethodAction, protocol.ActionParams{Action: a, Display: display})
		return err
	}
	if err := run(first, machineRef, display); err != nil {
		log.Printf("button %s failed: %v", b.ID, err)
		return res, err
	}
	for i, st := range steps {
		if st.DelayMs > 0 {
			select {
			case <-time.After(time.Duration(min(st.DelayMs, 60000)) * time.Millisecond):
			case <-ctx.Done():
				return res, ctx.Err()
			}
		}
		m := st.Machine
		if m == "" {
			m = machineRef
		}
		if err := run(st.Action, m, ""); err != nil {
			log.Printf("button %s step %d failed: %v", b.ID, i+2, err)
			return res, fmt.Errorf("step %d: %w", i+2, err)
		}
	}
	return res, nil
}

func ifs(c bool, s string) string {
	if c {
		return s
	}
	return ""
}

// Icon returns a PNG for an open_app button, cached in memory.
func (h *Hub) Icon(ctx context.Context, buttonID string) ([]byte, error) {
	if v, ok := h.icons.Load(buttonID); ok {
		return v.([]byte), nil
	}
	b, machineRef, ok := h.Cfg.Get().FindButton(buttonID)
	if !ok || b.Action.Type != "open_app" {
		return nil, errors.New("no icon")
	}
	raw, err := h.Call(ctx, h.resolveMachine(machineRef), protocol.MethodIcon, protocol.IconParams{App: b.Action.App})
	if err != nil {
		return nil, err
	}
	var png []byte
	if err := json.Unmarshal(raw, &png); err != nil {
		return nil, err
	}
	h.icons.Store(buttonID, png)
	return png, nil
}

// PublicConfig is what surfaces see: no action details, no secrets.
func (h *Hub) PublicConfig() any {
	c := h.Cfg.Get()
	type btn struct {
		ID      string `json:"id"`
		Label   string `json:"label"`
		Icon    string `json:"icon,omitempty"`
		Color   string `json:"color,omitempty"`
		Toggle  string `json:"toggle,omitempty"`
		Confirm bool   `json:"confirm,omitempty"`
		AppIcon bool   `json:"appIcon,omitempty"`
		Hold    bool   `json:"hold,omitempty"`
		Double  bool   `json:"double,omitempty"`
		Page    bool   `json:"page,omitempty"` // switches the deck page: left out of Dashboard button widgets
		Machine string `json:"machine"`
	}
	type page struct {
		Name    string   `json:"name"`
		Columns int      `json:"columns"`
		Hidden  bool     `json:"hidden,omitempty"`
		Apps    []string `json:"apps,omitempty"`
		Machine string   `json:"machine"`
		Buttons []btn    `json:"buttons"`
	}
	pages := make([]page, 0, len(c.Pages))
	for _, p := range c.Pages {
		pg := page{Name: p.Name, Columns: p.Columns, Hidden: p.Hidden, Apps: p.Apps, Machine: h.resolveMachine(p.Machine)}
		for _, b := range p.Buttons {
			_, m, _ := c.FindButton(b.ID)
			pg.Buttons = append(pg.Buttons, btn{ID: b.ID, Label: b.Label, Icon: b.Icon, Color: b.Color, Toggle: b.Toggle,
				Confirm: b.Confirm, AppIcon: b.Action.Type == "open_app", Machine: h.resolveMachine(m),
				Hold: b.Hold != nil, Double: b.Double != nil, Page: b.Action.Type == "page"})
		}
		pages = append(pages, pg)
	}
	panel := config.Panel{Screensaver: "clock", IdleSec: 300}
	if c.Panel != nil {
		if c.Panel.Screensaver != "" {
			panel.Screensaver = c.Panel.Screensaver
		}
		if c.Panel.IdleSec > 0 {
			panel.IdleSec = c.Panel.IdleSec
		}
	}
	return map[string]any{"title": c.Title, "layout": c.Layout, "widgets": c.Widgets, "pages": pages, "panel": panel, "autoPages": c.AutoPages}
}

// ApplyLayout restores a saved window layout on its machine.
func (h *Hub) ApplyLayout(ctx context.Context, name string) error {
	l, ok := h.Cfg.Get().FindLayout(name)
	if !ok {
		return fmt.Errorf("no window layout called %q", name)
	}
	_, err := h.Call(ctx, h.resolveMachine(l.Machine), protocol.MethodLayout, protocol.LayoutParams{Windows: l.Windows})
	return err
}
