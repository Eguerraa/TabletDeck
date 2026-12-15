package hub

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tabletdeck/internal/config"
	"tabletdeck/internal/protocol"
	"tabletdeck/internal/store"
)

const defaultLayoutJSON = `{"version":1,"widgets":[
 {"id":"w1","kind":"clock","size":"2x1"},{"id":"w2","kind":"next","size":"2x1"},
 {"id":"w3","kind":"music","size":"2x3"},{"id":"w4","kind":"weather","size":"2x2"},
 {"id":"w5","kind":"agenda","size":"2x2"}]}`

func TestValidateLayout(t *testing.T) {
	exists := func(id string) bool { return id == "b1" || id == "b2" }
	ok := func(raw string) json.RawMessage {
		t.Helper()
		out, err := validateLayout(json.RawMessage(raw), exists)
		if err != nil {
			t.Fatalf("refused %s: %v", raw, err)
		}
		return out
	}
	ok(defaultLayoutJSON)
	ok(`{"widgets":[{"id":"a","kind":"value","size":"1x1","opts":{"var":"nas.up","title":"NAS","style":"updown"}},
		{"id":"b","kind":"machine.cpu","size":"2x1","opts":{"machine":"selected"}}]}`)

	out := ok(`{"widgets":[{"id":"a","kind":"buttons","size":"2x1","opts":{"buttons":["b1","gone","b2"]}}]}`)
	if !strings.Contains(string(out), `"buttons":["b1","b2"]`) {
		t.Errorf("deleted button not dropped: %s", out)
	}

	many := make([]string, 41)
	for i := range many {
		many[i] = fmt.Sprintf(`{"id":"v%d","kind":"value","size":"1x1","opts":{"var":"x"}}`, i)
	}
	long := strings.Repeat("x", 201)
	for name, raw := range map[string]string{
		"unknown kind":    `{"widgets":[{"id":"a","kind":"stocks","size":"1x1"}]}`,
		"wrong size":      `{"widgets":[{"id":"a","kind":"clock","size":"5x5"}]}`,
		"two clocks":      `{"widgets":[{"id":"a","kind":"clock","size":"2x1"},{"id":"b","kind":"clock","size":"2x1"}]}`,
		"41 widgets":      `{"widgets":[` + strings.Join(many, ",") + `]}`,
		"long title":      `{"widgets":[{"id":"a","kind":"value","size":"1x1","opts":{"var":"x","title":"` + long + `"}}]}`,
		"unknown opt":     `{"widgets":[{"id":"a","kind":"value","size":"1x1","opts":{"var":"x","color":"red"}}]}`,
		"opts on clock":   `{"widgets":[{"id":"a","kind":"clock","size":"2x1","opts":{"machine":"x"}}]}`,
		"no var":          `{"widgets":[{"id":"a","kind":"value","size":"1x1"}]}`,
		"bad style":       `{"widgets":[{"id":"a","kind":"value","size":"1x1","opts":{"var":"x","style":"pie"}}]}`,
		"five buttons":    `{"widgets":[{"id":"a","kind":"buttons","size":"2x1","opts":{"buttons":["b1","b1","b1","b1","b1"]}}]}`,
		"same id":         `{"widgets":[{"id":"a","kind":"clock","size":"2x1"},{"id":"a","kind":"next","size":"2x1"}]}`,
		"not json":        `{"widgets":`,
		"too large":       `{"widgets":[],"x":"` + strings.Repeat("y", 70<<10) + `"}`,
		"machine missing": `{"widgets":[{"id":"a","kind":"machine.cpu","size":"1x1"}]}`,
	} {
		if _, err := validateLayout(json.RawMessage(raw), exists); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func dashHub(t *testing.T) *Hub {
	t.Helper()
	h, _ := testHub(t)
	d, err := store.OpenDashboards(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h.Dashboards = d
	h.surfaces = map[*surface]bool{}
	return h
}

func newSurface(h *Hub, devID string) *surface {
	s := &surface{device: store.Device{ID: devID, Name: devID}, out: make(chan []byte, 16), mirrors: map[string]string{}}
	h.mu.Lock()
	h.surfaces[s] = true
	h.mu.Unlock()
	return s
}

func drain(s *surface) []protocol.Envelope {
	var out []protocol.Envelope
	for {
		select {
		case b := <-s.out:
			var e protocol.Envelope
			json.Unmarshal(b, &e)
			out = append(out, e)
		default:
			return out
		}
	}
}

func TestValuesOnlyReferenced(t *testing.T) {
	h := dashHub(t)
	h.Vars.SetAll("nas", map[string]any{"up": true})
	h.Vars.SetAll("pc", map[string]any{"cpu": 40.0})
	s := newSurface(h, "tab")
	h.setSurfaceLayout(s, json.RawMessage(`{"widgets":[{"id":"a","kind":"value","size":"1x1","opts":{"var":"nas.up"}},
		{"id":"b","kind":"value","size":"1x1","opts":{"var":"gone.x"}}]}`))
	msgs := drain(s)
	if len(msgs) != 1 || msgs[0].Type != protocol.TypeValues {
		t.Fatalf("messages %+v", msgs)
	}
	var vals map[string]any
	json.Unmarshal(msgs[0].Data, &vals)
	if vals["nas.up"] != true || len(vals) != 2 {
		t.Errorf("values %v; want nas.up and gone.x only", vals)
	}
	if v, ok := vals["gone.x"]; !ok || v != nil {
		t.Errorf("missing variable sent as %v %v; want null", v, ok)
	}

	// Unchanged values aren't sent again; a change is.
	h.pushValues()
	if m := drain(s); len(m) != 0 {
		t.Errorf("sent %d messages with nothing changed", len(m))
	}
	h.Vars.SetAll("pc", map[string]any{"cpu": 41.0})
	h.pushValues()
	if m := drain(s); len(m) != 0 {
		t.Errorf("a variable the layout doesn't show was pushed")
	}
	h.Vars.SetAll("nas", map[string]any{"up": false})
	h.pushValues()
	if m := drain(s); len(m) != 1 {
		t.Errorf("a changed value wasn't pushed: %+v", m)
	}
}

func TestSaveFansOut(t *testing.T) {
	h := dashHub(t)
	cfgHub(t, h)
	a, b, other := newSurface(h, "tab"), newSurface(h, "tab"), newSurface(h, "phone")
	if _, err := h.saveDashboard(a, json.RawMessage(defaultLayoutJSON)); err != nil {
		t.Fatal(err)
	}
	got := drain(b)
	if len(got) != 1 || got[0].Type != protocol.TypeDashboard {
		t.Errorf("other tab got %+v; want the new layout", got)
	}
	if m := drain(other); len(m) != 0 {
		t.Errorf("another device got %+v", m)
	}
	if lay, ok := h.Dashboards.Get("tab"); !ok || !strings.Contains(string(lay), `"music"`) {
		t.Errorf("not saved: %s", lay)
	}
}

func TestRemovedDeviceLayoutKept(t *testing.T) {
	h := dashHub(t)
	dev, _, err := h.Store.AddDevice("Kitchen")
	if err != nil {
		t.Fatal(err)
	}
	h.Dashboards.Set(dev.ID, "Kitchen", json.RawMessage(defaultLayoutJSON))
	mux := http.NewServeMux()
	h.adminRoutes(mux)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("DELETE", "/admin/api/devices/"+dev.ID, nil))
	if w.Code != 200 {
		t.Fatalf("remove: %d", w.Code)
	}
	l := h.Dashboards.List()
	if len(l) != 1 || !l[0].Removed {
		t.Errorf("after removing the device: %+v", l)
	}
	if _, others := h.dashboardFor("new-device"); !others {
		t.Error("a new tablet isn't offered the removed tablet's layout")
	}
}

func cfgHub(t *testing.T, h *Hub) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "hub.json")
	if err := os.WriteFile(p, []byte(`{"title":"T","pages":[{"name":"Main","buttons":[]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	w, err := config.WatchHub(p, func(error) {})
	if err != nil {
		t.Fatal(err)
	}
	h.Cfg = w
}

// A saved layout must save again: a button card whose buttons were all deleted from the deck
// used to be stored in a form the next save refused, so the tablet couldn't save anything.
func TestValidatedLayoutSavesAgain(t *testing.T) {
	exists := func(id string) bool { return false } // every button was deleted
	out, err := validateLayout(json.RawMessage(`{"widgets":[{"id":"a","kind":"buttons","size":"2x1","opts":{"buttons":["b1"]}},{"id":"c","kind":"clock","size":"2x1"}]}`), exists)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := validateLayout(out, exists); err != nil {
		t.Fatalf("a layout the hub saved is refused the next time: %v (%s)", err, out)
	}
}

// A values update the tablet's queue dropped is sent again on the next push, not lost until
// the variable changes.
func TestDroppedValuesAreResent(t *testing.T) {
	h := dashHub(t)
	h.Vars.SetAll("nas", map[string]any{"up": true})
	s := &surface{device: store.Device{ID: "tab"}, out: make(chan []byte, 1), mirrors: map[string]string{}}
	h.mu.Lock()
	h.surfaces[s] = true
	h.mu.Unlock()
	s.out <- []byte("full") // the queue is full, so the first push is dropped
	h.setSurfaceLayout(s, json.RawMessage(`{"widgets":[{"id":"a","kind":"value","size":"1x1","opts":{"var":"nas.up"}}]}`))
	<-s.out
	h.pushValues()
	if m := drain(s); len(m) != 1 || m[0].Type != protocol.TypeValues {
		t.Fatalf("after a dropped push, the next push sent %+v", m)
	}
}
