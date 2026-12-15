package hub

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"tabletdeck/internal/protocol"
)

// The tablet's Dashboard is a grid of widgets chosen by whoever uses the tablet, saved per
// device. The hub checks a layout against the same kind/size table the tablet uses (web/surface
// app.js KINDS), so a broken or hostile tablet can't store something the others choke on.

const (
	maxWidgets     = 40
	maxLayoutBytes = 64 << 10
	maxOptString   = 200
	maxButtonsCard = 4
	// removedLayoutKeep is how long a removed tablet's layout stays available to copy.
	removedLayoutKeep = 90 * 24 * time.Hour
)

type widgetKind struct {
	sizes     []string
	singleton bool   // the Dashboard's own cards drive one set of elements each
	opts      string // "", "machine", "value" or "buttons"
}

var widgetKinds = map[string]widgetKind{
	"clock":           {sizes: []string{"2x1", "3x1", "4x1", "2x2"}, singleton: true},
	"weather":         {sizes: []string{"2x2", "1x1", "2x1"}, singleton: true},
	"next":            {sizes: []string{"2x1", "3x1", "4x1"}, singleton: true},
	"agenda":          {sizes: []string{"2x2", "2x3", "3x2", "4x2"}, singleton: true},
	"music":           {sizes: []string{"2x3", "2x2", "3x2", "4x2"}, singleton: true},
	"machine.panel":   {sizes: []string{"2x2", "2x3", "3x3"}, opts: "machine"},
	"machine.cpu":     {sizes: []string{"1x1", "2x1"}, opts: "machine"},
	"machine.memory":  {sizes: []string{"1x1", "2x1"}, opts: "machine"},
	"machine.disk":    {sizes: []string{"1x1", "2x1"}, opts: "machine"},
	"machine.battery": {sizes: []string{"1x1", "2x1"}, opts: "machine"},
	"machine.volume":  {sizes: []string{"1x1", "2x1"}, opts: "machine"},
	"machine.network": {sizes: []string{"2x1", "2x2", "4x1"}, opts: "machine"},
	"machine.top":     {sizes: []string{"2x1", "2x2", "4x1"}, opts: "machine"},
	"value":           {sizes: []string{"1x1", "2x1"}, opts: "value"},
	"buttons":         {sizes: []string{"2x1", "1x1", "4x1", "2x2"}, opts: "buttons"},
}

type layout struct {
	Version int      `json:"version"`
	Widgets []widget `json:"widgets"`
}

type widget struct {
	ID   string         `json:"id"`
	Kind string         `json:"kind"`
	Size string         `json:"size"`
	Opts map[string]any `json:"opts,omitempty"`
}

// validateLayout checks a layout and returns it in a normal form. Buttons that no longer exist
// are dropped rather than refused, so a deleted deck button doesn't block saving.
func validateLayout(raw json.RawMessage, buttonExists func(string) bool) (json.RawMessage, error) {
	if len(raw) > maxLayoutBytes {
		return nil, errors.New("the layout is too large")
	}
	var l layout
	if err := json.Unmarshal(raw, &l); err != nil {
		return nil, errors.New("the layout isn't valid")
	}
	if len(l.Widgets) > maxWidgets {
		return nil, fmt.Errorf("at most %d widgets", maxWidgets)
	}
	ids, singles := map[string]bool{}, map[string]bool{}
	for i := range l.Widgets {
		w := &l.Widgets[i]
		k, ok := widgetKinds[w.Kind]
		if !ok {
			return nil, fmt.Errorf("unknown widget %q", w.Kind)
		}
		if w.ID == "" || len(w.ID) > maxOptString || ids[w.ID] {
			return nil, errors.New("each widget needs its own id")
		}
		ids[w.ID] = true
		if !slices.Contains(k.sizes, w.Size) {
			return nil, fmt.Errorf("%s can't be %s", w.Kind, w.Size)
		}
		if k.singleton {
			if singles[w.Kind] {
				return nil, fmt.Errorf("only one %s widget", w.Kind)
			}
			singles[w.Kind] = true
		}
		opts, err := checkOpts(k.opts, w.Opts, buttonExists)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", w.Kind, err)
		}
		w.Opts = opts
	}
	l.Version = 1
	if l.Widgets == nil {
		l.Widgets = []widget{}
	}
	return json.Marshal(l)
}

func checkOpts(kind string, in map[string]any, buttonExists func(string) bool) (map[string]any, error) {
	allowed := map[string][]string{
		"":        nil,
		"machine": {"machine"},
		"value":   {"var", "title", "unit", "style"},
		"buttons": {"buttons"},
	}[kind]
	for k := range in {
		if !slices.Contains(allowed, k) {
			return nil, fmt.Errorf("unknown setting %q", k)
		}
	}
	out := map[string]any{}
	str := func(k string, required bool) (string, error) {
		v, ok := in[k]
		if !ok {
			if required {
				return "", fmt.Errorf("%s is missing", k)
			}
			return "", nil
		}
		s, ok := v.(string)
		if !ok || len(s) > maxOptString || (required && s == "") {
			return "", fmt.Errorf("%s isn't valid", k)
		}
		if s != "" {
			out[k] = s
		}
		return s, nil
	}
	switch kind {
	case "machine":
		if _, err := str("machine", true); err != nil {
			return nil, err
		}
	case "value":
		for _, k := range []string{"title", "unit"} {
			if _, err := str(k, false); err != nil {
				return nil, err
			}
		}
		if _, err := str("var", true); err != nil {
			return nil, err
		}
		st, err := str("style", false)
		if err != nil {
			return nil, err
		}
		if st != "" && st != "text" && st != "number" && st != "updown" {
			return nil, errors.New("style isn't valid")
		}
	case "buttons":
		// An empty list is allowed: it's what's left once a card's buttons are deleted from the
		// deck, and refusing it would stop the tablet saving anything else.
		list, ok := in["buttons"].([]any)
		if (!ok && in["buttons"] != nil) || len(list) > maxButtonsCard {
			return nil, fmt.Errorf("pick 1 to %d buttons", maxButtonsCard)
		}
		keep := []string{}
		for _, v := range list {
			s, ok := v.(string)
			if !ok || len(s) > maxOptString {
				return nil, errors.New("buttons isn't valid")
			}
			if buttonExists(s) && !slices.Contains(keep, s) {
				keep = append(keep, s)
			}
		}
		out["buttons"] = keep // may be empty: the card says its buttons are gone
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// layoutVars lists the variables a layout's value widgets show.
func layoutVars(raw json.RawMessage) []string {
	var l layout
	if json.Unmarshal(raw, &l) != nil {
		return nil
	}
	var out []string
	for _, w := range l.Widgets {
		if v, ok := w.Opts["var"].(string); ok && w.Kind == "value" && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

func (h *Hub) buttonExists(id string) bool {
	_, _, ok := h.Cfg.Get().FindButton(id)
	return ok
}

// dashboardFor returns a device's saved layout (nil: the tablet uses its default) and whether
// other tablets' layouts exist to copy from.
func (h *Hub) dashboardFor(deviceID string) (json.RawMessage, bool) {
	if h.Dashboards == nil {
		return nil, false
	}
	lay, _ := h.Dashboards.Get(deviceID)
	others := false
	for _, i := range h.Dashboards.List() {
		if i.ID != deviceID {
			others = true
			break
		}
	}
	return lay, others
}

// setSurfaceLayout records which variables a connection's layout shows and sends their values.
func (h *Hub) setSurfaceLayout(s *surface, lay json.RawMessage) {
	s.dashMu.Lock()
	s.dashVars = layoutVars(lay)
	s.lastValues = nil
	s.dashMu.Unlock()
	h.pushValuesTo(s)
}

// saveDashboard checks and saves a tablet's layout, then sends it to the device's other open
// connections (another tab of the same tablet). The last save wins.
func (h *Hub) saveDashboard(s *surface, raw json.RawMessage) (json.RawMessage, error) {
	if h.Dashboards == nil {
		return nil, errors.New("layouts can't be saved on this hub")
	}
	lay, err := validateLayout(raw, h.buttonExists)
	if err != nil {
		return nil, err
	}
	if err := h.Dashboards.Set(s.device.ID, s.device.Name, lay); err != nil {
		return nil, err
	}
	h.setSurfaceLayout(s, lay)
	b, _ := protocol.Marshal(protocol.TypeDashboard, "", "", lay)
	h.mu.RLock()
	var others []*surface
	for o := range h.surfaces {
		if o != s && o.device.ID == s.device.ID {
			others = append(others, o)
		}
	}
	h.mu.RUnlock()
	for _, o := range others {
		o.send(b)
		h.setSurfaceLayout(o, lay)
	}
	return lay, nil
}

// pushValues sends each tablet the values its layout shows that changed since the last push.
// It runs on every variable change (debounced in the variable store).
func (h *Hub) pushValues() {
	h.mu.RLock()
	list := make([]*surface, 0, len(h.surfaces))
	for s := range h.surfaces {
		list = append(list, s)
	}
	h.mu.RUnlock()
	for _, s := range list {
		h.pushValuesTo(s)
	}
}

func (h *Hub) pushValuesTo(s *surface) {
	s.dashMu.Lock()
	if len(s.dashVars) == 0 {
		s.dashMu.Unlock()
		return
	}
	cur := make(map[string]any, len(s.dashVars))
	changed := s.lastValues == nil
	for _, name := range s.dashVars {
		v, _ := h.Vars.Get(name) // a missing variable is sent as null
		cur[name] = v
		if old, ok := s.lastValues[name]; !ok || old != v {
			changed = true
		}
	}
	// Remembered only once queued: a push a slow tablet's full queue dropped goes again next time.
	if changed {
		if b, err := protocol.Marshal(protocol.TypeValues, "", "", cur); err == nil && s.send(b) {
			s.lastValues = cur
		}
	}
	s.dashMu.Unlock()
}

// dashboardGone keeps a removed tablet's layout for copying (see removedLayoutKeep).
func (h *Hub) dashboardGone(deviceID string) {
	if h.Dashboards != nil {
		h.Dashboards.MarkRemoved(deviceID)
	}
}
