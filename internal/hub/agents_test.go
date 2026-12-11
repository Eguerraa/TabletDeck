package hub

import (
	"context"
	"encoding/json"
	"errors"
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

// A slow read, or a player that briefly reports no track (an AutoMix or crossfade between
// songs), keeps the last track on the Dashboard instead of emptying the music card. A machine
// that went offline shows that at once.
func TestNowPlayingHoldsTheLastTrack(t *testing.T) {
	t0 := time.Now()
	song := json.RawMessage(`{"player":"Music","state":"playing","title":"Song","live":true,"volume":{"output":40}}`)
	e := &nowEntry{}
	read := func(res json.RawMessage, err error, slow bool, at time.Duration) (map[string]any, error) {
		r, gotErr := e.steady(res, err, peekTrack(res, err), slow, t0.Add(at))
		if gotErr != nil {
			return nil, gotErr
		}
		var m map[string]any
		_ = json.Unmarshal(r, &m)
		return m, nil
	}
	title := func(m map[string]any) any { return m["title"] }

	read(song, nil, false, 0)
	// Between songs: the track stays, with this reading's volume, and its frame isn't live.
	m, _ := read(json.RawMessage(`{"volume":{"output":70}}`), nil, false, 3*time.Second)
	if title(m) != "Song" || m["live"] != nil || m["volume"].(map[string]any)["output"] != 70.0 {
		t.Errorf("an empty read 3 s later: %v", m)
	}
	if m, _ := read(json.RawMessage(`{"player":"Music","state":"stopped"}`), nil, false, 6*time.Second); title(m) != "Song" {
		t.Errorf("a stopped read without a title 6 s later: %v", m)
	}
	// After 10 s an empty reading is shown as it is.
	if m, _ := read(json.RawMessage(`{}`), nil, false, 11*time.Second); title(m) != nil {
		t.Errorf("an empty read 11 s later: %v, want nothing playing", m)
	}

	// A slow read rides on the last track for up to 30 s; a machine that went offline doesn't.
	e = &nowEntry{}
	read(song, nil, false, 0)
	if m, err := read(nil, context.DeadlineExceeded, true, 20*time.Second); err != nil || title(m) != "Song" {
		t.Errorf("a slow read 20 s later: %v %v, want the last track", m, err)
	}
	if _, err := read(nil, errors.New("that machine went offline"), false, 21*time.Second); err == nil {
		t.Error("an offline machine kept showing its last track")
	}
	if _, err := read(nil, context.DeadlineExceeded, true, 31*time.Second); err == nil {
		t.Error("a slow read 31 s later still showed the last track")
	}

	// Pausing shows at once: a paused player still names its track. A stopped player that
	// names its track shows as stopped.
	for _, state := range []string{"paused", "stopped"} {
		e = &nowEntry{}
		read(song, nil, false, 0)
		res := json.RawMessage(`{"player":"Music","state":"` + state + `","title":"Song"}`)
		if m, _ := read(res, nil, false, time.Second); m["state"] != state {
			t.Errorf("%s: %v", state, m)
		}
	}

	// A machine that never played anything shows nothing.
	e = &nowEntry{}
	if m, _ := read(json.RawMessage(`{}`), nil, false, 0); title(m) != nil {
		t.Errorf("nothing ever played: %v", m)
	}
}

// The Dashboard's answer for a machine that went offline: no music, no media buttons.
func TestHomeShowsAnOfflineMachineAtOnce(t *testing.T) {
	h, _ := testHub(t)
	done := make(chan struct{})
	h.machines["pc"] = &Machine{pending: map[string]chan protocol.Envelope{}, done: done,
		send: func([]byte) bool { return true }}
	h.home.now = map[string]*nowEntry{"pc": {track: json.RawMessage(`{"state":"playing","title":"Song"}`), trackAt: time.Now()}}
	close(done)              // the agent drops: Call fails with "went offline"
	delete(h.machines, "pc") // and the hub forgets it, as the agent handler does
	res, err := h.nowPlaying(context.Background(), "pc", false)
	if err == nil {
		t.Fatalf("got %s, want the offline error", res)
	}
}
