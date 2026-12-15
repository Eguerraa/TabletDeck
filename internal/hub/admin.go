package hub

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"time"

	"tabletdeck/internal/alerts"
	"tabletdeck/internal/config"
	"tabletdeck/internal/integrations"
	"tabletdeck/internal/netguard"
	"tabletdeck/internal/protocol"
)

// adminRoutes is the minimal admin API for milestone 1: pairing, devices and agents.
// The full admin app (buttons, integrations, notifications) is milestone 3.
func (h *Hub) adminRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /admin/api/status", func(w http.ResponseWriter, r *http.Request) {
		c := h.Cfg.Get()
		online := map[string]bool{}
		for _, m := range h.Machines() {
			online[m.ID] = m.Online
		}
		type agentOut struct {
			ID       string    `json:"id"`
			Name     string    `json:"name"`
			Online   bool      `json:"online"`
			Created  time.Time `json:"created"`
			LastSeen time.Time `json:"lastSeen"`
			OS       string    `json:"os,omitempty"`
		}
		var agents []agentOut
		for _, a := range h.Store.Agents() {
			agents = append(agents, agentOut{a.ID, a.Name, online[a.ID], a.Created, a.LastSeen, a.OS})
		}
		writeJSON(w, 200, map[string]any{
			"title":       c.Title,
			"port":        c.Port,
			"agentPort":   c.AgentPort,
			"addresses":   netguard.LANAddresses(),
			"networks":    h.Guard.Policy().String(),
			"fingerprint": h.Fingerprint,
			"devices":     h.Store.Devices(),
			"agents":      agents,
			"local":       h.Local.Name(),
			"localOS":     h.Local.Hello().OS,
		})
	})

	mux.HandleFunc("POST /admin/api/pair", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Host string }
		_ = readJSON(r, &req)
		c := h.Cfg.Get()
		host := req.Host
		if host == "" {
			if addrs := netguard.LANAddresses(); len(addrs) > 0 {
				host = addrs[0]
			} else {
				host = "127.0.0.1"
			}
		}
		offer := h.pairing.Start()
		// The secret goes in the fragment: browsers never send it to the server or to logs.
		url := fmt.Sprintf("http://%s:%d/pair#s=%s", host, c.Port, offer.Secret)
		qr, err := qrDataURL(url)
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		log.Printf("pairing started (PIN %s, valid until %s)", offer.PIN, offer.Expires.Format("15:04:05"))
		writeJSON(w, 200, map[string]any{"url": url, "qr": qr, "pin": offer.PIN, "expires": offer.Expires,
			"manualUrl": fmt.Sprintf("http://%s:%d", host, c.Port)})
	})

	mux.HandleFunc("POST /admin/api/pair/cancel", func(w http.ResponseWriter, r *http.Request) {
		h.pairing.Cancel()
		writeJSON(w, 200, map[string]bool{"ok": true})
	})

	mux.HandleFunc("DELETE /admin/api/devices/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !h.Store.RemoveDevice(id) {
			http.NotFound(w, r)
			return
		}
		h.disconnectDevice(id)
		h.dashboardGone(id)
		log.Printf("device %s removed", id)
		writeJSON(w, 200, map[string]bool{"ok": true})
	})

	mux.HandleFunc("POST /admin/api/enroll", func(w http.ResponseWriter, r *http.Request) {
		code, exp := h.enroll.New()
		c := h.Cfg.Get()
		host := "<hub-address>"
		if addrs := netguard.LANAddresses(); len(addrs) > 0 {
			host = addrs[0]
		}
		cmd := fmt.Sprintf("tabletdeck agent enroll --hub %s:%d --code %s --fingerprint %s", host, c.AgentPort, code, h.Fingerprint)
		writeJSON(w, 200, map[string]any{"code": code, "expires": exp, "command": cmd})
	})

	mux.HandleFunc("DELETE /admin/api/agents/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		name := ""
		for _, a := range h.Store.Agents() {
			if a.ID == id {
				name = a.Name
			}
		}
		if !h.Store.RemoveAgent(id) {
			http.NotFound(w, r)
			return
		}
		h.mu.Lock()
		if m := h.machines[id]; m != nil && m.close != nil {
			m.close()
		}
		delete(h.machines, id)
		h.mu.Unlock()
		h.forgetMachine(id, name)
		h.broadcastMachines()
		log.Printf("agent %s removed", id)
		writeJSON(w, 200, map[string]bool{"ok": true})
	})
}

// configRoutes lets the admin app read and replace the whole hub config. Tablets get the
// new layout pushed over their WebSocket as soon as it is saved.
func (h *Hub) configRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /admin/api/config", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, h.Cfg.Get())
	})

	mux.HandleFunc("PUT /admin/api/config", func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			writeJSON(w, 400, map[string]string{"error": "could not read the config"})
			return
		}
		next, err := config.ParseHub(body, true)
		if err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		for _, in := range next.Integrations {
			if err := integrations.CheckSettings(in.Type, in.Settings); err != nil {
				writeJSON(w, 400, map[string]string{"error": fmt.Sprintf("integration %q: %v", in.ID, err)})
				return
			}
		}
		// Loopback is always allowed, so a strict network list can't lock the admin app out.
		if _, err := policyFor(next); err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		prev := h.Cfg.Get()
		if err := h.Cfg.Save(next); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		restart := prev.Port != next.Port || prev.AgentPort != next.AgentPort || prev.Host != next.Host
		log.Printf("config saved from the admin app%s", ifs(restart, " (port change: restart the hub)"))
		writeJSON(w, 200, map[string]any{"ok": true, "restartNeeded": restart})
	})

	mux.HandleFunc("GET /admin/api/integrations/catalog", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, integrations.Catalog())
	})

	// Which secrets are set (never their values) and any error per running integration.
	mux.HandleFunc("GET /admin/api/integrations/status", func(w http.ResponseWriter, r *http.Request) {
		out := map[string]any{}
		errs := h.Integrations.Status()
		for _, in := range h.Cfg.Get().Integrations {
			_, running := errs[in.ID]
			out[in.ID] = map[string]any{"running": running, "error": errs[in.ID], "secrets": h.Secrets.Keys(in.ID)}
		}
		writeJSON(w, 200, out)
	})

	// Write-only: sets or clears secrets of an integration, then restarts it.
	mux.HandleFunc("PUT /admin/api/integrations/{id}/secrets", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		found := false
		for _, in := range h.Cfg.Get().Integrations {
			found = found || in.ID == id
		}
		if !found {
			writeJSON(w, 404, map[string]string{"error": "save the integration first, then set its secrets"})
			return
		}
		var body map[string]string
		if err := readJSON(r, &body); err != nil {
			writeJSON(w, 400, map[string]string{"error": "bad request"})
			return
		}
		for k, v := range body {
			if err := h.Secrets.Set(id, k, v); err != nil {
				writeJSON(w, 500, map[string]string{"error": err.Error()})
				return
			}
		}
		h.applyIntegrations(h.Cfg.Get())
		log.Printf("secrets updated for integration %s", id)
		writeJSON(w, 200, map[string]bool{"ok": true})
	})

	mux.HandleFunc("POST /admin/api/integrations/{id}/act", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Name   string          `json:"name"`
			Params json.RawMessage `json:"params"`
		}
		if err := readJSON(r, &body); err != nil {
			writeJSON(w, 400, map[string]string{"error": "bad request"})
			return
		}
		if err := h.Integrations.Act(r.Context(), r.PathValue("id"), body.Name, body.Params); err != nil {
			writeJSON(w, 502, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	})

	mux.HandleFunc("GET /admin/api/alerts", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"firing": h.Alerts.Firing(), "history": h.Alerts.History(), "secrets": h.Secrets.Keys(alerts.SecretsID)})
	})
	mux.HandleFunc("PUT /admin/api/alerts/secrets", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		if err := readJSON(r, &body); err != nil {
			writeJSON(w, 400, map[string]string{"error": "bad request"})
			return
		}
		for k, v := range body {
			if err := h.Secrets.Set(alerts.SecretsID, k, v); err != nil {
				writeJSON(w, 500, map[string]string{"error": err.Error()})
				return
			}
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /admin/api/alerts/test/{dest}", func(w http.ResponseWriter, r *http.Request) {
		if err := h.Alerts.Test(r.PathValue("dest")); err != nil {
			writeJSON(w, 502, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	})

	mux.HandleFunc("GET /admin/api/variables", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, h.Vars.Snapshot())
	})

	mux.HandleFunc("GET /admin/api/machines", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, h.Machines())
	})

	mux.HandleFunc("GET /admin/api/machines/{id}/apps", func(w http.ResponseWriter, r *http.Request) {
		raw, err := h.Call(r.Context(), h.resolveMachine(r.PathValue("id")), protocol.MethodApps, struct{}{})
		if err != nil {
			writeJSON(w, 502, map[string]string{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(raw)
	})

	mux.HandleFunc("GET /admin/api/machines/{id}/shortcuts", func(w http.ResponseWriter, r *http.Request) {
		raw, err := h.Call(r.Context(), h.resolveMachine(r.PathValue("id")), protocol.MethodShortcuts, struct{}{})
		if err != nil {
			writeJSON(w, 502, map[string]string{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if len(raw) == 0 || string(raw) == "null" {
			raw = []byte("[]")
		}
		w.Write(raw)
	})

	mux.HandleFunc("GET /admin/api/machines/{id}/windows", func(w http.ResponseWriter, r *http.Request) {
		raw, err := h.Call(r.Context(), h.resolveMachine(r.PathValue("id")), protocol.MethodWindows, struct{}{})
		if err != nil {
			writeJSON(w, 502, map[string]string{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if len(raw) == 0 || string(raw) == "null" {
			raw = []byte("[]")
		}
		w.Write(raw)
	})
	mux.HandleFunc("POST /admin/api/layouts/apply", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Name string }
		if err := readJSON(r, &body); err != nil {
			writeJSON(w, 400, map[string]string{"error": "bad request"})
			return
		}
		if err := h.ApplyLayout(r.Context(), body.Name); err != nil {
			writeJSON(w, 502, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	})

	mux.HandleFunc("GET /admin/api/machines/{id}/displays", func(w http.ResponseWriter, r *http.Request) {
		raw, err := h.Call(r.Context(), h.resolveMachine(r.PathValue("id")), protocol.MethodDisplays, struct{}{})
		if err != nil {
			writeJSON(w, 502, map[string]string{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if len(raw) == 0 {
			raw = []byte("[]")
		}
		w.Write(raw)
	})

	mux.HandleFunc("GET /admin/api/appicon", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		raw, err := h.Call(r.Context(), h.resolveMachine(q.Get("machine")), protocol.MethodIcon, protocol.IconParams{App: q.Get("app")})
		var png []byte
		if err != nil || json.Unmarshal(raw, &png) != nil || len(png) == 0 {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "max-age=3600")
		w.Write(png)
	})
}

// disconnectDevice drops live connections of a revoked device.
func (h *Hub) disconnectDevice(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.surfaces {
		if s.device.ID == id {
			s.cancel()
			delete(h.surfaces, s)
		}
	}
}
