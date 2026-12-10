package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"tabletdeck/internal/protocol"
	"tabletdeck/internal/store"
	"tabletdeck/internal/vars"
)

func testHub(t *testing.T) (*Hub, *store.Store) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := &Hub{Store: st, machines: map[string]*Machine{}}
	h.Vars = vars.New(func() {})
	return h, st
}

func dialAgent(t *testing.T, url, id, key string) *websocket.Conn {
	t.Helper()
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer "+id+":"+key)
	c, _, err := websocket.Dial(context.Background(), strings.Replace(url, "http", "ws", 1), &websocket.DialOptions{HTTPHeader: hdr})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

// When an agent reconnects, the old connection's cleanup must leave the new one's values (#22).
func TestReconnectKeepsLiveValues(t *testing.T) {
	h, st := testHub(t)
	rec, key, err := st.AddAgent("pc")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(h.handleAgent))
	defer srv.Close()

	a := dialAgent(t, srv.URL, rec.ID, key)
	defer a.CloseNow()
	waitFor(t, "first connection", func() bool { h.mu.RLock(); defer h.mu.RUnlock(); return h.machines[rec.ID] != nil })
	h.mu.RLock()
	first := h.machines[rec.ID]
	h.mu.RUnlock()
	// The values are set before the reconnect, so the old connection's cleanup can't run first
	// and have them written back afterwards (nothing in the handler writes them on connect).
	h.Vars.SetAll(varKey("pc"), map[string]any{"online": true, "cpu": 12.0})

	b := dialAgent(t, srv.URL, rec.ID, key)
	defer b.CloseNow()
	waitFor(t, "second connection", func() bool { h.mu.RLock(); defer h.mu.RUnlock(); return h.machines[rec.ID] != first })

	// The hub closes the first connection; wait for its cleanup to run.
	select {
	case <-first.done:
	case <-time.After(3 * time.Second):
		t.Fatal("the first connection was never closed")
	}
	time.Sleep(50 * time.Millisecond)
	if v, ok := h.Vars.Get(varKey("pc") + ".cpu"); !ok || v != 12.0 {
		t.Fatalf("the old connection's cleanup wiped the live values: cpu=%v %v", v, ok)
	}

	// The current connection closing does mark it offline.
	b.Close(websocket.StatusNormalClosure, "")
	waitFor(t, "offline", func() bool { v, _ := h.Vars.Get(varKey("pc") + ".online"); return v == false })
}

// A call waiting on an agent fails at once when the connection drops (#23), and a caller's own
// deadline is kept instead of the default (#24).
func TestCallStopsWaitingWhenTheAgentDrops(t *testing.T) {
	h, _ := testHub(t)
	done := make(chan struct{})
	h.machines["pc"] = &Machine{pending: map[string]chan protocol.Envelope{}, done: done, send: func([]byte) bool { return true }}
	go func() { time.Sleep(100 * time.Millisecond); close(done) }()
	start := time.Now()
	_, err := h.Call(context.Background(), "pc", "nowPlaying", nil)
	if err == nil || !strings.Contains(err.Error(), "went offline") || time.Since(start) > 2*time.Second {
		t.Fatalf("got %v after %s, want \"went offline\" at once", err, time.Since(start))
	}

	old := callTimeout
	callTimeout = 50 * time.Millisecond
	defer func() { callTimeout = old }()
	h.machines["pc"] = &Machine{pending: map[string]chan protocol.Envelope{}, done: make(chan struct{}), send: func([]byte) bool { return true }}
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	start = time.Now()
	h.Call(ctx, "pc", "calendar", nil)
	if d := time.Since(start); d < 350*time.Millisecond {
		t.Fatalf("a call with its own 400 ms deadline gave up after %s", d)
	}
}

// A failed read keeps the last good answer (#25).
func TestNowEntryKeepsLastGoodAnswer(t *testing.T) {
	e := &nowEntry{}
	e.store([]byte(`{"title":"Song"}`), nil)
	e.store(nil, context.DeadlineExceeded)
	if string(e.res) != `{"title":"Song"}` || e.err == nil {
		t.Fatalf("res=%s err=%v", e.res, e.err)
	}
}

// A failed read, or a player that briefly reports no track (an AutoMix or crossfade between
// songs), keeps the last track on the Dashboard instead of emptying the music card.
func TestNowPlayingHoldsTheLastTrack(t *testing.T) {
	t0 := time.Now()
	song := json.RawMessage(`{"player":"Music","state":"playing","title":"Song"}`)
	empty := json.RawMessage(`{}`)
	stopped := json.RawMessage(`{"player":"Music","state":"stopped"}`)
	e := &nowEntry{}
	got := func(res json.RawMessage, err error, at time.Duration) string {
		r, gotErr := e.steady(res, err, t0.Add(at))
		if gotErr != nil {
			return "error"
		}
		return string(r)
	}
	if g := got(song, nil, 0); g != string(song) {
		t.Fatalf("a playing track: %s", g)
	}
	if g := got(empty, nil, 3*time.Second); g != string(song) {
		t.Errorf("an empty read 3 s later (a transition): %s, want the last track", g)
	}
	if g := got(stopped, nil, 5*time.Second); g != string(song) {
		t.Errorf("a stopped read 5 s later: %s, want the last track", g)
	}
	if g := got(nil, context.DeadlineExceeded, 20*time.Second); g != string(song) {
		t.Errorf("a failed read 20 s later: %s, want the last track", g)
	}
	if g := got(empty, nil, 15*time.Second); g != string(empty) {
		t.Errorf("an empty read 15 s later: %s, want nothing playing", g)
	}
	if g := got(nil, context.DeadlineExceeded, 31*time.Second); g != "error" {
		t.Errorf("a failed read 31 s later: %s, want the error", g)
	}

	// Pausing shows at once: a paused player still names its track.
	paused := json.RawMessage(`{"player":"Music","state":"paused","title":"Song"}`)
	e = &nowEntry{}
	got(song, nil, 0)
	if g := got(paused, nil, time.Second); g != string(paused) {
		t.Errorf("paused: %s", g)
	}

	// A machine that never played anything shows nothing.
	e = &nowEntry{}
	if g := got(empty, nil, 0); g != string(empty) {
		t.Errorf("nothing ever played: %s", g)
	}
}
