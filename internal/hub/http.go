package hub

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	qrcode "github.com/skip2/go-qrcode"

	"tabletdeck/internal/netguard"
	"tabletdeck/internal/store"
	"tabletdeck/web"
)

var securityHeaders = map[string]string{
	"X-Content-Type-Options":  "nosniff",
	"Referrer-Policy":         "no-referrer",
	"X-Frame-Options":         "DENY",
	"Content-Security-Policy": "default-src 'self'; img-src 'self' data:; style-src 'self'; script-src 'self'; connect-src 'self'",
}

func withHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for k, v := range securityHeaders {
			w.Header().Set(k, v)
		}
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func remoteIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func readJSON(r *http.Request, v any) error {
	return json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(v)
}

// SurfaceHandler serves the tablet UI, pairing, icons, the surface WebSocket and the admin page.
func (h *Hub) SurfaceHandler() http.Handler {
	surfaceFS, _ := fs.Sub(web.Files, "surface")
	adminFS, _ := fs.Sub(web.Files, "admin")
	static := http.FileServerFS(surfaceFS)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /pair", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, surfaceFS, "index.html")
	})
	mux.Handle("/", static)
	mux.HandleFunc("GET /ws", h.handleSurface)
	mux.HandleFunc("POST /api/pair", h.handlePair)
	mux.HandleFunc("GET /api/icon/{id}", func(w http.ResponseWriter, r *http.Request) {
		// <img> can't send a token; only configured open_app buttons resolve, so nothing
		// arbitrary can be fetched.
		png, err := h.Icon(r.Context(), r.PathValue("id"))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "max-age=86400")
		w.Write(png)
	})

	admin := http.NewServeMux()
	admin.Handle("GET /admin/", http.StripPrefix("/admin/", http.FileServerFS(adminFS)))
	h.adminRoutes(admin)
	h.configRoutes(admin)
	mux.Handle("/admin/", localOnly(h.adminGate(admin)))
	mux.HandleFunc("GET /admin", func(w http.ResponseWriter, r *http.Request) {
		to := "/admin/"
		if r.URL.RawQuery != "" {
			to += "?" + r.URL.RawQuery // keep an admin link's token
		}
		http.Redirect(w, r, to, http.StatusFound)
	})

	return withHeaders(mux)
}

// localOnly allows the admin page only from this machine, and only under a loopback Host
// name (stops DNS-rebinding pages in the user's own browser).
func localOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := remoteIP(r)
		host := r.Host
		if hh, _, err := net.SplitHostPort(host); err == nil {
			host = hh
		}
		if (ip != "127.0.0.1" && ip != "::1") || (host != "127.0.0.1" && host != "localhost" && host != "::1") {
			http.Error(w, "The admin page only opens on the hub machine itself: http://127.0.0.1"+portOf(r.Host)+"/admin/", http.StatusForbidden)
			return
		}
		// State-changing admin calls need a custom header, which cross-site forms can't send.
		if r.Method != http.MethodGet && r.Header.Get("X-TabletDeck") != "1" {
			http.Error(w, "missing X-TabletDeck header", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

const adminCookie = "td_admin"

// adminSessions are the cookies the admin link has handed out. The cookie is a random session
// value rather than the token itself: cookies aren't kept apart by port, so a page served from
// another port on 127.0.0.1 could be sent it, and a session can't be used as the token
// (command-line tools, a new link). They last until the hub restarts; the app then opens the
// page with the token again.
type adminSessions struct {
	mu sync.Mutex
	m  map[string]time.Time
}

func (s *adminSessions) add() string {
	v := store.RandomToken(32)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = map[string]time.Time{}
	}
	for k, at := range s.m { // drop sessions nobody has used for a day
		if time.Since(at) > 24*time.Hour {
			delete(s.m, k)
		}
	}
	s.m[v] = time.Now()
	return v
}

func (s *adminSessions) valid(v string) bool {
	if v == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for k := range s.m {
		if store.SameToken(v, k) {
			s.m[k] = time.Now()
			return true
		}
	}
	return false
}

// adminGate asks for the admin token on top of localOnly: being on this machine isn't enough,
// because other programs and users here (or the tablet browser, which runs on it) aren't the
// owner. The desktop app opens /admin/?t=TOKEN; that sets a session cookie for this browser
// window and drops the token from the address. Command-line tools send the token in
// X-TabletDeck-Admin.
func (h *Hub) adminGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.AdminToken == "" {
			next.ServeHTTP(w, r)
			return
		}
		if t := r.URL.Query().Get("t"); t != "" && r.Method == http.MethodGet {
			if !store.SameToken(t, h.AdminToken) {
				http.Error(w, "That admin link is out of date. Open the admin page from the TabletDeck app, or run: tabletdeck admin", http.StatusForbidden)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: adminCookie, Value: h.adminSessions.add(), Path: "/admin/",
				HttpOnly: true, SameSite: http.SameSiteStrictMode})
			http.Redirect(w, r, r.URL.Path, http.StatusFound)
			return
		}
		ok := store.SameToken(r.Header.Get("X-TabletDeck-Admin"), h.AdminToken)
		if c, err := r.Cookie(adminCookie); err == nil && !ok {
			ok = h.adminSessions.valid(c.Value)
		}
		if !ok {
			if strings.HasPrefix(r.URL.Path, "/admin/api/") {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "open the admin page from the TabletDeck app, or run: tabletdeck admin"})
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, adminLockedPage)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// adminLockedPage has no styles: the hub's Content-Security-Policy blocks inline ones.
const adminLockedPage = `<!doctype html><meta charset="utf-8"><title>TabletDeck admin</title>
<h1>Open the admin page from the TabletDeck app</h1>
<p>The admin page needs this computer's admin link. Open it from the TabletDeck app (menu bar or tray icon), or run <code>tabletdeck admin --open</code> on this computer.</p>`

func portOf(host string) string {
	if _, p, err := net.SplitHostPort(host); err == nil {
		return ":" + p
	}
	return ""
}

func (h *Hub) handlePair(w http.ResponseWriter, r *http.Request) {
	ip := remoteIP(r)
	if h.fails.blocked(ip) {
		writeJSON(w, 429, map[string]string{"error": "too many attempts, wait 10 minutes"})
		return
	}
	// Only JSON: a page on another site can't send that without the browser asking first, so it
	// can't make a visitor's browser try PINs here.
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		writeJSON(w, 415, map[string]string{"error": "send JSON"})
		return
	}
	var req struct{ Secret, PIN, Name string }
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, 400, map[string]string{"error": "bad request"})
		return
	}
	secret, pin := strings.TrimSpace(req.Secret), strings.TrimSpace(req.PIN)
	if secret == "" && pin == "" {
		writeJSON(w, 400, map[string]string{"error": "enter the PIN"})
		return
	}
	if !h.pairing.Use(secret, pin, ip) {
		h.fails.note(ip)
		log.Printf("wrong or expired pairing code from %s", ip)
		writeJSON(w, 401, map[string]string{"error": "wrong or expired code; start pairing again on the computer"})
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 60 {
		name = "Device " + ip
	}
	dev, token, err := h.Store.AddDevice(name)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	log.Printf("paired %q from %s", dev.Name, ip)
	writeJSON(w, 200, map[string]string{"token": token, "device": dev.Name})
}

// AgentHandler serves enrollment and the agent WebSocket on the TLS port.
func (h *Hub) AgentHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /agent", h.handleAgent)
	mux.HandleFunc("POST /enroll", func(w http.ResponseWriter, r *http.Request) {
		ip := remoteIP(r)
		if h.fails.blocked(ip) {
			http.Error(w, "too many attempts", http.StatusTooManyRequests)
			return
		}
		var req struct{ Code, Name string }
		if readJSON(r, &req) != nil || !h.enroll.Use(req.Code) {
			h.fails.note(ip)
			log.Printf("wrong or expired enrollment code from %s", ip)
			http.Error(w, "wrong or expired enrollment code", http.StatusUnauthorized)
			return
		}
		name := strings.TrimSpace(req.Name)
		if name == "" || len(name) > 60 {
			name = "agent-" + ip
		}
		rec, key, err := h.Store.AddAgent(name)
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		log.Printf("enrolled agent %q from %s", rec.Name, ip)
		h.broadcastMachines()
		writeJSON(w, 200, map[string]string{"id": rec.ID, "key": key})
	})
	return mux
}

// Serve starts both listeners behind the network guard and blocks until ctx ends.
func (h *Hub) Serve(ctx context.Context, cert tls.Certificate) error {
	c := h.Cfg.Get()
	surfaceLn, err := net.Listen("tcp", net.JoinHostPort(c.Host, fmt.Sprint(c.Port)))
	if err != nil {
		return err
	}
	agentLn, err := net.Listen("tcp", net.JoinHostPort(c.Host, fmt.Sprint(c.AgentPort)))
	if err != nil {
		return err
	}
	surfaceSrv := &http.Server{Handler: h.SurfaceHandler(), ReadHeaderTimeout: 10 * time.Second}
	agentSrv := &http.Server{Handler: h.AgentHandler(), ReadHeaderTimeout: 10 * time.Second,
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS13}}

	errc := make(chan error, 2)
	go func() { errc <- surfaceSrv.Serve(netguard.Listener{Listener: surfaceLn, G: h.Guard}) }()
	go func() {
		errc <- agentSrv.ServeTLS(netguard.Listener{Listener: agentLn, G: h.Guard}, "", "")
	}()
	select {
	case <-ctx.Done():
		sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		surfaceSrv.Shutdown(sctx)
		agentSrv.Shutdown(sctx)
		return nil
	case err := <-errc:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

func qrDataURL(text string) (string, error) {
	png, err := qrcode.Encode(text, qrcode.Medium, 512)
	if err != nil {
		return "", err
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(png), nil
}
