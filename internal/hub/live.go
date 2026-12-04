package hub

import (
	"strings"

	"tabletdeck/internal/alerts"
	"tabletdeck/internal/config"
	"tabletdeck/internal/integrations"
	"tabletdeck/internal/protocol"
	"tabletdeck/internal/vars"
)

// machineKey is the variable prefix for a machine: "local" for the hub's own, otherwise
// the agent name made variable-safe ("Office PC" -> "office-pc").
func machineKey(m protocol.MachineInfo) string {
	if m.Local {
		return LocalID
	}
	return varKey(m.Name)
}

func varKey(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		ok := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_'
		if ok {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	return strings.TrimSuffix(b.String(), "-")
}

// statsVars turns a stats sample into variables like local.cpu, local.muted.
func statsVars(s protocol.Stats) map[string]any {
	v := map[string]any{
		"online":       true,
		"cpu":          s.CPU.Percent,
		"mem":          s.Mem.Percent,
		"disk":         s.Disk.Percent,
		"disk_free_gb": float64(s.Disk.Free) / (1 << 30),
		"rx_kbps":      s.Net.Rx / 1024,
		"tx_kbps":      s.Net.Tx / 1024,
		"uptime_h":     float64(s.Uptime) / 3600,
		"host":         s.Host,
	}
	if s.Battery != nil {
		v["battery"] = float64(s.Battery.Percent)
		v["on_power"] = s.Battery.AC
	}
	if s.Volume != nil {
		v["volume"] = float64(s.Volume.Output)
		v["mic"] = float64(s.Volume.Input)
		v["muted"] = s.Volume.Muted
		v["mic_muted"] = s.Volume.Input == 0
	}
	if s.Front != "" {
		v["front_app"] = s.Front
	}
	if s.Containers != nil {
		running := 0
		for _, c := range s.Containers {
			n := varKey(c.Name)
			v["docker."+n+".running"] = c.State == "running"
			v["docker."+n+".state"] = c.State
			if c.State == "running" {
				running++
			}
		}
		v["docker.running"] = float64(running)
		v["docker.total"] = float64(len(s.Containers))
	}
	if len(s.Top) > 0 {
		v["top_process"] = s.Top[0].Name
	}
	return v
}

func (h *Hub) applyIntegrations(c *config.Hub) {
	list := make([]integrations.Instance, 0, len(c.Integrations))
	keep := map[string]bool{}
	for _, in := range c.Integrations {
		list = append(list, integrations.Instance{ID: in.ID, Type: in.Type, Disabled: in.Disabled, Settings: in.Settings})
		keep[in.ID] = true
	}
	keep[alerts.SecretsID] = true
	h.Secrets.Prune(keep)
	h.Integrations.Apply(list)
}

// dynamic reports whether a button's look depends on variables.
func dynamic(b config.Button) bool {
	return vars.HasTemplate(b.Label) || len(b.States) > 0 || b.Toggle != ""
}

// buttonState computes one button's live look.
func (h *Hub) buttonState(b config.Button, machineRef string) protocol.ButtonState {
	st := protocol.ButtonState{Label: h.Vars.Render(b.Label), Color: b.Color, Icon: b.Icon}
	if b.Toggle != "" {
		key := LocalID
		if mid := h.resolveMachine(machineRef); mid != LocalID {
			h.mu.RLock()
			if m := h.machines[mid]; m != nil {
				key = machineKey(m.Info)
			} else {
				key = varKey(machineRef)
			}
			h.mu.RUnlock()
		}
		name := map[string]string{"muted": "muted", "micMuted": "mic_muted"}[b.Toggle]
		st.On = name != "" && h.Vars.Eval(key+"."+name)
	}
	for _, r := range b.States {
		if !h.Vars.Eval(r.When) {
			continue
		}
		if r.Label != "" {
			st.Label = h.Vars.Render(r.Label)
		}
		if r.Color != "" {
			st.Color = r.Color
		}
		if r.Icon != "" {
			st.Icon = r.Icon
		}
		if r.On {
			st.On = true
		}
		break
	}
	return st
}

// recomputeStates runs after variables or the config change; it pushes the new looks of
// dynamic buttons to every tablet when anything changed.
func (h *Hub) recomputeStates() {
	c := h.Cfg.Get()
	next := map[string]protocol.ButtonState{}
	for _, p := range c.Pages {
		for _, b := range p.Buttons {
			if dynamic(b) {
				_, m, _ := c.FindButton(b.ID)
				next[b.ID] = h.buttonState(b, m)
			}
		}
	}
	h.statesMu.Lock()
	same := len(next) == len(h.states)
	if same {
		for k, v := range next {
			if h.states[k] != v {
				same = false
				break
			}
		}
	}
	h.states = next
	h.statesMu.Unlock()
	if !same {
		if b, err := protocol.Marshal(protocol.TypeStates, "", "", next); err == nil {
			h.broadcast(b)
		}
	}
}

// States returns the current looks (sent to a tablet when it connects).
func (h *Hub) States() map[string]protocol.ButtonState {
	h.statesMu.Lock()
	defer h.statesMu.Unlock()
	out := make(map[string]protocol.ButtonState, len(h.states))
	for k, v := range h.states {
		out[k] = v
	}
	return out
}
