package hub

import (
	"testing"

	"tabletdeck/internal/protocol"
	"tabletdeck/internal/store"
)

func TestPickCalendarMachine(t *testing.T) {
	local := protocol.MachineInfo{ID: LocalID, Name: "hub", OS: "windows", Online: true, Local: true}
	winPC := protocol.MachineInfo{ID: "w1", Name: "gaming", OS: "windows", Online: true}
	macOff := protocol.MachineInfo{ID: "m0", Name: "air", OS: "darwin", Online: false}
	macA := protocol.MachineInfo{ID: "m1", Name: "imac", OS: "darwin", Online: true}
	macB := protocol.MachineInfo{ID: "m2", Name: "mini", OS: "darwin", Online: true}
	resolve := func(ref string) string { return "resolved:" + ref }

	for _, c := range []struct {
		name     string
		ref      string
		localOS  string
		machines []protocol.MachineInfo
		want     string
	}{
		{"the config wins", "mini", "darwin", []protocol.MachineInfo{local, macA}, "resolved:mini"},
		{"the config wins over a Mac agent", "gaming", "windows", []protocol.MachineInfo{local, macA}, "resolved:gaming"},
		{"the hub's own Mac", "", "darwin", []protocol.MachineInfo{local, macA}, LocalID},
		{"the first Mac agent online", "", "windows", []protocol.MachineInfo{local, macOff, winPC, macA, macB}, "m1"},
		{"an offline Mac is skipped", "", "linux", []protocol.MachineInfo{local, macOff, winPC}, LocalID},
		{"no Mac at all", "", "windows", []protocol.MachineInfo{local, winPC}, LocalID},
		{"no machines", "", "windows", nil, LocalID},
	} {
		listed := false
		machines := func() []protocol.MachineInfo { listed = true; return c.machines }
		if got := pickCalendarMachine(c.ref, c.localOS, machines, resolve); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
		if listed && (c.ref != "" || c.localOS == "darwin") {
			t.Errorf("%s: listed the machines when it didn't need to", c.name)
		}
	}
}

// resolveMachine reads a config value as "local", a machine's id or name (online or not), or
// leaves it as it is.
func TestResolveMachine(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	offline, _, _ := st.AddAgent("air")
	h := &Hub{Store: st, machines: map[string]*Machine{
		LocalID: {Info: protocol.MachineInfo{ID: LocalID, Name: "hub", Local: true}},
		"m1":    {Info: protocol.MachineInfo{ID: "m1", Name: "imac"}},
	}}
	for ref, want := range map[string]string{
		"":         LocalID,
		LocalID:    LocalID,
		"m1":       "m1",
		"imac":     "m1",
		"hub":      LocalID,
		"air":      offline.ID,
		offline.ID: offline.ID,
		"unknown":  "unknown",
	} {
		if got := h.resolveMachine(ref); got != want {
			t.Errorf("resolveMachine(%q) = %q, want %q", ref, got, want)
		}
	}
}
