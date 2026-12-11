package hub

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestBgCacheFetchesOnceAndRemembersFailures(t *testing.T) {
	c := bgCache{timeout: time.Second, failFor: time.Hour, max: 4}
	var calls atomic.Int32
	release := make(chan struct{})
	fetch := func(ctx context.Context) string {
		calls.Add(1)
		<-release
		return "v"
	}
	// Many callers at once: one fetch, nobody waits.
	for i := 0; i < 5; i++ {
		if v := c.get("k", fetch); v != "" {
			t.Fatalf("got %q before the fetch finished", v)
		}
	}
	close(release)
	c.wait()
	if v := c.get("k", fetch); v != "v" || calls.Load() != 1 {
		t.Fatalf("value %q after %d fetches; want v after 1", v, calls.Load())
	}

	// A failure is remembered for failFor.
	var fails atomic.Int32
	failing := func(ctx context.Context) string { fails.Add(1); return "" }
	c.get("bad", failing)
	c.wait()
	c.get("bad", failing)
	c.wait()
	if fails.Load() != 1 {
		t.Errorf("failing fetch ran %d times; want 1", fails.Load())
	}
	c.mu.Lock()
	c.entries["bad"].at = time.Now().Add(-2 * time.Hour)
	c.mu.Unlock()
	c.get("bad", failing)
	c.wait()
	if fails.Load() != 2 {
		t.Errorf("failing fetch not retried after failFor: %d runs", fails.Load())
	}

	// Bounded, and removePrefix forgets keys.
	for _, k := range []string{"a\x00x", "a\x00y", "b\x00x", "c"} {
		c.get(k, fetch)
	}
	c.wait()
	c.mu.Lock()
	n := len(c.entries)
	c.mu.Unlock()
	if n > 4 {
		t.Errorf("%d entries; want at most 4", n)
	}
	c.removePrefix("a\x00")
	c.mu.Lock()
	for k := range c.entries {
		if strings.HasPrefix(k, "a\x00") {
			t.Errorf("%q kept after removePrefix", k)
		}
	}
	c.mu.Unlock()
}

func TestCoverArtDoesNotWait(t *testing.T) {
	slow := make(chan struct{})
	var hits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		<-slow
		w.Header().Set("Content-Type", "image/jpeg")
		w.Write([]byte{0xff, 0xd8, 0xff})
	}))
	defer srv.Close()
	old := coverClient
	// The cover hosts are fixed, so send an allowed host's URL to the test server.
	tr := srv.Client().Transport.(*http.Transport).Clone()
	addr := srv.Listener.Addr().String()
	tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	tr.TLSClientConfig.InsecureSkipVerify = true
	coverClient = &http.Client{Transport: tr}
	defer func() { coverClient = old }()

	var h Hub
	const u = "https://i.scdn.co/image/abc"
	start := time.Now()
	for i := 0; i < 3; i++ {
		if d := h.coverArt(u); d != "" {
			t.Fatal("cover returned before it was fetched")
		}
	}
	if time.Since(start) > time.Second {
		t.Errorf("coverArt waited %v for the download", time.Since(start))
	}
	close(slow)
	h.home.covers.wait()
	if d := h.coverArt(u); !strings.HasPrefix(d, "data:image/jpeg;base64,") {
		t.Errorf("cover after the fetch = %q", d)
	}
	if hits.Load() != 1 {
		t.Errorf("%d downloads of one URL; want 1", hits.Load())
	}
}

func TestEnrollCodesArePruned(t *testing.T) {
	var e enrollState
	code, _ := e.New()
	e.mu.Lock()
	e.codes[code] = time.Now().Add(-time.Minute)
	e.mu.Unlock()
	e.New()
	e.mu.Lock()
	_, kept := e.codes[code]
	n := len(e.codes)
	e.mu.Unlock()
	if kept || n != 1 {
		t.Errorf("expired code kept=%v, %d codes; want it gone and 1 left", kept, n)
	}
}

func TestFailCounterForgetsOldAddresses(t *testing.T) {
	var f failCounter
	f.note("10.0.0.1")
	f.mu.Lock()
	f.m["10.0.0.1"].since = time.Now().Add(-time.Hour)
	f.swept = time.Time{}
	f.mu.Unlock()
	f.note("10.0.0.2")
	f.mu.Lock()
	_, kept := f.m["10.0.0.1"]
	f.mu.Unlock()
	if kept {
		t.Error("an address that stopped failing an hour ago is still counted")
	}
}

func TestReplyWaitsForRoom(t *testing.T) {
	s := &surface{out: make(chan []byte, 1)}
	s.out <- []byte("stats")
	got := make(chan struct{})
	go func() {
		s.reply(context.Background(), []byte("answer"))
		close(got)
	}()
	select {
	case <-got:
		t.Fatal("reply returned while the queue was full; it should wait")
	case <-time.After(50 * time.Millisecond):
	}
	<-s.out
	select {
	case <-got:
	case <-time.After(time.Second):
		t.Fatal("reply didn't go out once there was room")
	}
	if b := <-s.out; string(b) != "answer" {
		t.Errorf("queued %q", b)
	}

	// A closed connection doesn't leave it waiting.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s.out <- []byte("full")
	done := make(chan struct{})
	go func() { s.reply(ctx, []byte("x")); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("reply kept waiting after the connection closed")
	}
}

// Removing an agent clears its variables, even when its connection's cleanup runs after the
// removal (#29).
func TestRemovedAgentLeavesNoVariables(t *testing.T) {
	h, st := testHub(t)
	rec, key, err := st.AddAgent("pc")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(h.handleAgent))
	defer srv.Close()
	a := dialAgent(t, srv.URL, rec.ID, key)
	defer a.CloseNow()
	waitFor(t, "connection", func() bool { h.mu.RLock(); defer h.mu.RUnlock(); return h.machines[rec.ID] != nil })
	h.mu.RLock()
	m := h.machines[rec.ID]
	h.mu.RUnlock()
	h.Vars.SetAll(varKey("pc"), map[string]any{"online": true, "cpu": 12.0})
	h.home.mu.Lock()
	h.home.now = map[string]*nowEntry{rec.ID: {}}
	h.home.mu.Unlock()

	// What the admin page's remove does.
	mux := http.NewServeMux()
	h.adminRoutes(mux)
	req := httptest.NewRequest("DELETE", "/admin/api/agents/"+rec.ID, nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("remove: %d %s", w.Code, w.Body)
	}
	select {
	case <-m.done:
	case <-time.After(3 * time.Second):
		t.Fatal("the connection was never closed")
	}
	time.Sleep(50 * time.Millisecond)
	for _, k := range []string{".online", ".cpu"} {
		if v, ok := h.Vars.Get(varKey("pc") + k); ok {
			t.Errorf("%s still set to %v after the agent was removed", k, v)
		}
	}
	h.home.mu.Lock()
	_, cached := h.home.now[rec.ID]
	h.home.mu.Unlock()
	if cached {
		t.Error("the Dashboard still caches the removed agent's music")
	}
}

// The connection cleanup of an agent that was removed while it was still sending clears the
// values it wrote after the removal (#29).
func TestLateCleanupOfRemovedAgent(t *testing.T) {
	h, st := testHub(t)
	rec, key, err := st.AddAgent("pc")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(h.handleAgent))
	defer srv.Close()
	a := dialAgent(t, srv.URL, rec.ID, key)
	waitFor(t, "connection", func() bool { h.mu.RLock(); defer h.mu.RUnlock(); return h.machines[rec.ID] != nil })
	h.mu.Lock()
	m := h.machines[rec.ID]
	delete(h.machines, rec.ID) // removed, but the connection hasn't closed yet
	h.mu.Unlock()
	st.RemoveAgent(rec.ID)
	h.Vars.SetAll(varKey("pc"), map[string]any{"online": true, "cpu": 12.0}) // a late stats message
	a.CloseNow()
	select {
	case <-m.done:
	case <-time.After(3 * time.Second):
		t.Fatal("cleanup never ran")
	}
	waitFor(t, "values cleared", func() bool { _, ok := h.Vars.Get(varKey("pc") + ".cpu"); return !ok })
}
