package hub

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"tabletdeck/internal/store"
)

func TestAdminPageNeedsTheToken(t *testing.T) {
	const token = "0123456789abcdef0123456789abcdef0123456789a"
	h := &Hub{AdminToken: token}
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("admin")) })
	srv := localOnly(h.adminGate(ok))
	do := func(method, target string, set func(*http.Request)) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://127.0.0.1:4787"+target, nil)
		r.RemoteAddr = "127.0.0.1:50000"
		if method != http.MethodGet {
			r.Header.Set("X-TabletDeck", "1")
		}
		if set != nil {
			set(r)
		}
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		return w
	}

	// Another program or browser on this machine, without the token: the page explains, the API refuses.
	if w := do("GET", "/admin/", nil); w.Code != 401 || !strings.Contains(w.Body.String(), "tabletdeck admin") {
		t.Errorf("page without token: %d %q", w.Code, w.Body.String())
	}
	if w := do("PUT", "/admin/api/config", nil); w.Code != 401 {
		t.Errorf("API without token: %d", w.Code)
	}
	if w := do("GET", "/admin/api/status", func(r *http.Request) { r.Header.Set("X-TabletDeck-Admin", "wrong") }); w.Code != 401 {
		t.Errorf("wrong token: %d", w.Code)
	}
	if w := do("GET", "/admin/?t=wrong", nil); w.Code != 403 {
		t.Errorf("wrong link: %d", w.Code)
	}

	// The app's link sets a session cookie (not the token) and drops the token from the address.
	w := do("GET", "/admin/?t="+token, nil)
	if w.Code != 302 || w.Header().Get("Location") != "/admin/" {
		t.Fatalf("link: %d %q", w.Code, w.Header().Get("Location"))
	}
	cookie := w.Result().Cookies()
	if len(cookie) != 1 || cookie[0].Value == "" || cookie[0].Value == token || !cookie[0].HttpOnly ||
		cookie[0].SameSite != http.SameSiteStrictMode || cookie[0].Path != "/admin/" {
		t.Fatalf("cookie: %+v", cookie)
	}
	if w := do("PUT", "/admin/api/config", func(r *http.Request) { r.AddCookie(cookie[0]) }); w.Code != 200 {
		t.Errorf("API with the session cookie: %d", w.Code)
	}
	if w := do("GET", "/admin/", func(r *http.Request) { r.AddCookie(cookie[0]) }); w.Code != 200 {
		t.Errorf("page with the session cookie: %d", w.Code)
	}
	// The token itself isn't accepted as a cookie, and a made-up session isn't either.
	for _, v := range []string{token, "made-up-session-value-0123456789abcdefghij"} {
		if w := do("GET", "/admin/api/status", func(r *http.Request) { r.AddCookie(&http.Cookie{Name: adminCookie, Value: v}) }); w.Code != 401 {
			t.Errorf("cookie %q: %d, want 401", v[:8], w.Code)
		}
	}
	// Command-line tools send it as a header.
	if w := do("POST", "/admin/api/pair", func(r *http.Request) { r.Header.Set("X-TabletDeck-Admin", token) }); w.Code != 200 {
		t.Errorf("with header: %d", w.Code)
	}

	// The token doesn't help from another machine.
	r := httptest.NewRequest("GET", "http://192.168.1.20:4787/admin/api/status", nil)
	r.RemoteAddr = "192.168.1.30:50000"
	r.Header.Set("X-TabletDeck-Admin", token)
	rw := httptest.NewRecorder()
	srv.ServeHTTP(rw, r)
	if rw.Code != 403 {
		t.Errorf("from the network: %d", rw.Code)
	}
}

func TestAdminTokenIsKeptPrivately(t *testing.T) {
	dir := t.TempDir()
	tok, err := store.AdminToken(dir)
	if err != nil || len(tok) < 32 {
		t.Fatalf("token %q, %v", tok, err)
	}
	fi, err := os.Stat(filepath.Join(dir, "admin-token"))
	if err != nil {
		t.Fatal(err)
	}
	// Windows doesn't report Unix permissions (Go shows 0666 there); elsewhere only the owner may read it.
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Fatalf("admin-token mode %v, want 0600", fi.Mode().Perm())
	}
	if again, _ := store.AdminToken(dir); again != tok {
		t.Fatal("the token changed on the next start")
	}
	os.WriteFile(filepath.Join(dir, "admin-token"), []byte("short\n"), 0o600)
	if fresh, _ := store.AdminToken(dir); fresh == "short" || len(fresh) < 32 {
		t.Fatalf("a too-short token was kept: %q", fresh)
	}
}
