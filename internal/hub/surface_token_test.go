package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"tabletdeck/internal/config"
	"tabletdeck/internal/protocol"
)

// surfaceAuth connects a tablet with token and returns the token the hub sent back, or the
// close status when the hub refused it.
func surfaceAuth(t *testing.T, url, token string) (string, websocket.StatusCode) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, strings.Replace(url, "http", "ws", 1), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	auth, _ := protocol.Marshal(protocol.TypeAuth, "", "", map[string]string{"token": token})
	if err := c.Write(ctx, websocket.MessageText, auth); err != nil {
		t.Fatal(err)
	}
	_, data, err := c.Read(ctx)
	if err != nil {
		return "", websocket.CloseStatus(err)
	}
	var env protocol.Envelope
	var ready struct{ Token string }
	if json.Unmarshal(data, &env) != nil || env.Type != protocol.TypeReady || json.Unmarshal(env.Data, &ready) != nil {
		t.Fatalf("first message: %s", data)
	}
	return ready.Token, -1
}

// GHSA-44v5: each connection gets a new token, and the old one stops working.
func TestSurfaceTokenRotates(t *testing.T) {
	h, st := testHub(t)
	cfgPath := filepath.Join(t.TempDir(), "hub.json")
	if err := os.WriteFile(cfgPath, []byte(`{"title":"T","pages":[{"name":"Main","buttons":[]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	w, err := config.WatchHub(cfgPath, func(error) {})
	if err != nil {
		t.Fatal(err)
	}
	h.Cfg = w
	h.surfaces = map[*surface]bool{}
	_, t1, err := st.AddDevice("tablet")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(h.handleSurface))
	defer srv.Close()

	t2, code := surfaceAuth(t, srv.URL, t1)
	if code != -1 || t2 == "" || t2 == t1 {
		t.Fatalf("first connection: token %q, close %v", t2, code)
	}
	t3, code := surfaceAuth(t, srv.URL, t2)
	if code != -1 || t3 == "" || t3 == t2 {
		t.Fatalf("second connection: token %q, close %v", t3, code)
	}
	// t1 was two tokens ago: refused.
	if _, code := surfaceAuth(t, srv.URL, t1); code != 4001 {
		t.Fatalf("old token: close %v, want 4001", code)
	}
}
