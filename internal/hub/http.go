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
	"net"
	"net/http"
	"strings"
	"time"

	qrcode "github.com/skip2/go-qrcode"

	"tabletdeck/internal/netguard"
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
	mux.Handle("/admin/", localOnly(admin))
	mux.HandleFunc("GET /admin", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/admin/", http.StatusFound) })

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
	var req struct{ Secret, PIN, Name string }
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, 400, map[string]string{"error": "bad request"})
		return
	}
	if !h.pairing.Use(strings.TrimSpace(req.Secret), strings.TrimSpace(req.PIN)) {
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
