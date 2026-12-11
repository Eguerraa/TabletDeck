package hub

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"

	"tabletdeck/internal/protocol"
)

// handleAgent serves wss://hub:agentPort/agent. Agents authenticate with "Bearer id:key".
func (h *Hub) handleAgent(w http.ResponseWriter, r *http.Request) {
	ip := remoteIP(r)
	if h.fails.blocked(ip) {
		http.Error(w, "too many attempts", http.StatusTooManyRequests)
		return
	}
	auth := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	id, key, _ := strings.Cut(auth, ":")
	rec, ok := h.Store.CheckAgent(id, key)
	if !ok {
		h.fails.note(ip)
		log.Printf("rejected agent credentials from %s", ip)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	conn.SetReadLimit(4 << 20) // icons can be ~100 KB
	defer conn.CloseNow()
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	out := make(chan []byte, 32)
	done := make(chan struct{})
	m := &Machine{
		Info:    protocol.MachineInfo{ID: rec.ID, Name: rec.Name, Online: true},
		pending: map[string]chan protocol.Envelope{},
		close:   cancel,
		done:    done,
		send: func(b []byte) bool {
			select {
			case out <- b:
				return true
			case <-done: // the connection is gone; don't queue into a dead writer
				return false
			case <-time.After(5 * time.Second):
				return false
			}
		},
	}

	h.mu.Lock()
	if old := h.machines[rec.ID]; old != nil && old.close != nil {
		log.Printf("agent %q reconnected; dropping the old connection", rec.Name)
		old.close()
	}
	h.machines[rec.ID] = m
	h.mu.Unlock()
	log.Printf("agent %q connected from %s", rec.Name, ip)
	h.broadcastMachines()

	defer func() {
		close(done) // fail calls waiting on this connection at once (#23)
		h.mu.Lock()
		current := h.machines[rec.ID] == m
		if current {
			delete(h.machines, rec.ID)
		}
		h.mu.Unlock()
		if !current {
			if !h.agentKnown(rec.ID) {
				// The agent was removed. Its values may have been written after the removal
				// cleared them, so clear them again now that nothing more comes in (#29).
				h.forgetMachine(rec.ID, rec.Name)
				return
			}
			// A newer connection from the same agent replaced this one: its values are live,
			// so leave them alone (#22).
			log.Printf("agent %q: old connection closed", rec.Name)
			return
		}
		log.Printf("agent %q disconnected", rec.Name)
		h.Vars.SetAll(varKey(rec.Name), map[string]any{"online": false})
		h.broadcastMachines()
	}()

	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case b := <-out:
				wctx, c := context.WithTimeout(ctx, 10*time.Second)
				err := conn.Write(wctx, websocket.MessageText, b)
				c()
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()

	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		var env protocol.Envelope
		if json.Unmarshal(data, &env) != nil {
			continue
		}
		switch env.Type {
		case protocol.TypeHello:
			var hello protocol.HelloData
			if json.Unmarshal(env.Data, &hello) == nil {
				h.mu.Lock()
				m.Info.OS = hello.OS
				h.mu.Unlock()
				h.Store.SetAgentOS(rec.ID, hello.OS)
				h.broadcastMachines()
			}
		case protocol.TypeStats:
			var s protocol.Stats
			if json.Unmarshal(env.Data, &s) == nil {
				h.onStats(rec.ID, s)
			}
		case protocol.TypeResult:
			h.mu.Lock()
			ch := m.pending[env.ID]
			h.mu.Unlock()
			if ch != nil {
				select {
				case ch <- env:
				default:
				}
			}
		}
	}
}

// agentKnown reports whether an agent is still enrolled.
func (h *Hub) agentKnown(id string) bool {
	for _, a := range h.Store.Agents() {
		if a.ID == id {
			return true
		}
	}
	return false
}

// forgetMachine drops what the hub keeps about a removed agent: its variables (so its name
// leaves the admin variable picker) and the Dashboard's cached answers and icons (#29).
func (h *Hub) forgetMachine(id, name string) {
	if name != "" {
		h.Vars.RemovePrefix(varKey(name))
	}
	hs := &h.home
	hs.mu.Lock()
	delete(hs.now, id)
	delete(hs.shown, id)
	hs.mu.Unlock()
	hs.icons.removePrefix(id + "\x00")
}
