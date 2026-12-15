package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"

	"tabletdeck/internal/protocol"
	"tabletdeck/internal/store"
	"tabletdeck/web"
)

// surface is one connected tablet/phone/browser.
type surface struct {
	device store.Device
	out    chan []byte
	cancel context.CancelFunc // closes the connection (device revoked)

	mirrorMu sync.Mutex
	mirrors  map[string]string // mirroring session -> machine, stopped when the surface disconnects

	dashMu     sync.Mutex
	dashVars   []string       // the variables this connection's Dashboard layout shows
	lastValues map[string]any // what was last sent of them
}

// send queues a broadcast (stats, states, config). A slow tablet misses it: the next one comes
// in 2 s.
func (s *surface) send(b []byte) bool {
	select {
	case s.out <- b:
		return true
	default:
		return false
	}
}

// replyWait is how long a reply waits for room in a slow tablet's queue.
var replyWait = 10 * time.Second

// reply queues the answer to one of the tablet's requests. Unlike a broadcast it isn't
// dropped when the queue is full, because the tablet would wait for it until its own timeout
// (#27); it waits for room until the connection closes or replyWait passes.
func (s *surface) reply(ctx context.Context, b []byte) {
	t := time.NewTimer(replyWait)
	defer t.Stop()
	select {
	case s.out <- b:
	case <-ctx.Done():
	case <-t.C:
		log.Printf("device %q: reply dropped, its connection is stuck", s.device.Name)
	}
}

// maxSurfaceRequests is how many requests from one tablet run at once. Further ones are
// answered "busy" straight away.
const maxSurfaceRequests = 8

func (h *Hub) broadcast(b []byte) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for s := range h.surfaces {
		s.send(b)
	}
}

func (h *Hub) broadcastMachines() {
	if b, err := protocol.Marshal(protocol.TypeMachines, "", "", h.Machines()); err == nil {
		h.broadcast(b)
	}
}

func (h *Hub) broadcastConfig() {
	if b, err := protocol.Marshal(protocol.TypeConfig, "", "", h.PublicConfig()); err == nil {
		h.broadcast(b)
	}
}

// tokenRefresh is how often a connected tablet gets a new token.
var tokenRefresh = 6 * time.Hour

// handleSurface serves /ws. Browsers can't set headers on WebSockets, so the first
// message must be {"type":"auth","data":{"token":"..."}} within 5 seconds.
func (h *Hub) handleSurface(w http.ResponseWriter, r *http.Request) {
	ip := remoteIP(r)
	if h.fails.blocked(ip) {
		http.Error(w, "too many attempts", http.StatusTooManyRequests)
		return
	}
	// Default Accept options reject cross-origin pages.
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	conn.SetReadLimit(64 << 10)
	defer conn.CloseNow()

	actx, acancel := context.WithTimeout(r.Context(), 5*time.Second)
	_, data, err := conn.Read(actx)
	acancel()
	if err != nil {
		return
	}
	var env protocol.Envelope
	var auth struct{ Token string }
	if json.Unmarshal(data, &env) != nil || env.Type != protocol.TypeAuth || json.Unmarshal(env.Data, &auth) != nil {
		conn.Close(4001, "auth required")
		return
	}
	dev, newToken, ok, expired := h.Store.AuthDevice(auth.Token, ip)
	if expired {
		h.dashboardGone(dev.ID)
		log.Printf("device %q was away more than %d days and was removed; pair it again", dev.Name, int(store.DeviceIdleExpiry.Hours()/24))
		conn.Close(4001, "expired")
		return
	}
	if !ok {
		h.fails.note(ip)
		log.Printf("rejected device token from %s", ip)
		conn.Close(4001, "unauthorized")
		return
	}

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	s := &surface{device: dev, out: make(chan []byte, 64), cancel: cancel, mirrors: map[string]string{}}

	// Initial state, queued before the surface is registered for broadcasts.
	dash, otherDash := h.dashboardFor(dev.ID)
	ready, _ := protocol.Marshal(protocol.TypeReady, "", "", map[string]any{"device": dev.Name, "build": web.SurfaceBuild, "token": newToken, "seq": dev.TokenSeq,
		"dashboard": dash, "otherDashboards": otherDash})
	cfg, _ := protocol.Marshal(protocol.TypeConfig, "", "", h.PublicConfig())
	machines, _ := protocol.Marshal(protocol.TypeMachines, "", "", h.Machines())
	states, _ := protocol.Marshal(protocol.TypeStates, "", "", h.States())
	s.out <- ready
	s.out <- cfg
	s.out <- machines
	s.out <- states
	h.mu.Lock()
	for id, m := range h.machines {
		if m.stats != nil {
			if b, err := protocol.Marshal(protocol.TypeStats, "", id, m.stats); err == nil {
				s.send(b)
			}
		}
	}
	h.surfaces[s] = true
	h.mu.Unlock()
	if dash != nil {
		h.setSurfaceLayout(s, dash)
	}
	defer func() {
		h.mu.Lock()
		delete(h.surfaces, s)
		h.mu.Unlock()
		s.mirrorMu.Lock()
		for id, m := range s.mirrors {
			go h.Call(context.Background(), m, protocol.MethodMirrorStop, protocol.MirrorStop{Session: id})
		}
		s.mirrorMu.Unlock()
	}()

	go func() {
		ping := time.NewTicker(30 * time.Second)
		defer ping.Stop()
		// A tablet can stay connected for days: give it a new token now and then, so the one
		// it connected with doesn't stay valid all that time.
		refresh := time.NewTicker(tokenRefresh)
		defer refresh.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-refresh.C:
				if t, seq := h.Store.NewDeviceToken(dev.ID); t != "" {
					if b, err := protocol.Marshal(protocol.TypeToken, "", "", map[string]any{"token": t, "seq": seq}); err == nil {
						// Written here rather than queued, so a full queue can't lose it.
						wctx, c := context.WithTimeout(ctx, 10*time.Second)
						err := conn.Write(wctx, websocket.MessageText, b)
						c()
						if err != nil {
							cancel()
							return
						}
					}
				}
			case <-ping.C:
				h.Store.TouchDevice(dev.ID)
				pctx, c := context.WithTimeout(ctx, 10*time.Second)
				err := conn.Ping(pctx)
				c()
				if err != nil {
					cancel()
					return
				}
			case b := <-s.out:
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

	who := dev.Name + " (" + ip + ")"
	slots := make(chan struct{}, maxSurfaceRequests)
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		var req protocol.Envelope
		if json.Unmarshal(data, &req) != nil {
			continue
		}
		if req.Type == protocol.TypeTokenSaved {
			var t struct{ Token string }
			if json.Unmarshal(req.Data, &t) == nil && t.Token != "" {
				if !h.Store.ConfirmDeviceToken(dev.ID, t.Token) {
					log.Printf("device %q confirmed a token it wasn't sent (or no longer valid)", dev.Name)
				}
			}
			continue
		}
		// When the tablet already has maxSurfaceRequests running, answer "busy" at once rather
		// than stop reading: the connection's pongs are only seen while it reads.
		select {
		case slots <- struct{}{}:
		default:
			if req.ID != "" {
				if b, err := json.Marshal(protocol.Envelope{Type: protocol.TypeResult, ID: req.ID, Error: "busy: too many requests at once, try again"}); err == nil {
					s.send(b)
				}
			}
			continue
		}
		go func() {
			defer func() { <-slots }()
			h.surfaceRequest(ctx, s, req, who)
		}()
	}
}

func (h *Hub) surfaceRequest(ctx context.Context, s *surface, req protocol.Envelope, who string) {
	reply := protocol.Envelope{Type: protocol.TypeResult, ID: req.ID}
	var err error
	var res json.RawMessage
	switch req.Type {
	case protocol.TypePress:
		var p protocol.PressData
		if err = json.Unmarshal(req.Data, &p); err == nil {
			var pr protocol.PressResult
			if pr, err = h.Press(ctx, p.Button, p.Display, p.Gesture, who); err == nil {
				res = pressReply(pr)
			}
		}
	case protocol.TypeDisplays:
		res, err = h.Call(ctx, h.resolveMachine(req.Machine), protocol.MethodDisplays, struct{}{})
	case protocol.TypeMoveWindow:
		var p protocol.MoveData
		if err = json.Unmarshal(req.Data, &p); err == nil {
			log.Printf("move active window on %s to %q by %s", req.Machine, p.Display, who)
			_, err = h.Call(ctx, h.resolveMachine(req.Machine), protocol.MethodMoveWindow, protocol.MoveParams{Display: p.Display})
			if err != nil {
				log.Printf("move window failed: %v", err)
			}
		}
	case protocol.TypeMirrorList:
		res, err = h.Call(ctx, h.resolveMachine(req.Machine), protocol.MethodMirrorList, struct{}{})
		if err != nil {
			log.Printf("mirror list on %s for %s failed: %v", req.Machine, who, err)
		}
	case protocol.TypeMirrorStart:
		var p protocol.MirrorStart
		if err = json.Unmarshal(req.Data, &p); err == nil {
			m := h.resolveMachine(req.Machine)
			log.Printf("mirror %s on %s started by %s", mirrorWhat(p.Target), m, who)
			if res, err = h.Call(ctx, m, protocol.MethodMirrorStart, p); err == nil {
				var o protocol.MirrorOffer
				if json.Unmarshal(res, &o) == nil {
					s.mirrorMu.Lock()
					s.mirrors[o.Session] = m
					s.mirrorMu.Unlock()
				}
			} else {
				log.Printf("mirror failed: %v", err)
			}
		}
	case protocol.TypeMirrorAnswer, protocol.TypeMirrorStop:
		var p struct {
			Session string `json:"session"`
			SDP     string `json:"sdp"`
		}
		if err = json.Unmarshal(req.Data, &p); err != nil {
			break
		}
		// Only the surface that started a session may answer or stop it.
		s.mirrorMu.Lock()
		m, ok := s.mirrors[p.Session]
		if ok && req.Type == protocol.TypeMirrorStop {
			delete(s.mirrors, p.Session)
		}
		s.mirrorMu.Unlock()
		if !ok {
			err = errors.New("that mirroring session has ended")
			break
		}
		if req.Type == protocol.TypeMirrorStop {
			_, err = h.Call(ctx, m, protocol.MethodMirrorStop, protocol.MirrorStop{Session: p.Session})
		} else {
			_, err = h.Call(ctx, m, protocol.MethodMirrorAnswer, protocol.MirrorAnswer{Session: p.Session, SDP: p.SDP})
		}
	case protocol.TypeHome:
		var p protocol.HomeRequest
		_ = json.Unmarshal(req.Data, &p)
		res, err = json.Marshal(h.Home(ctx, h.resolveMachine(req.Machine), p.HaveArt, p.HaveIcons, p.Quick))
	case protocol.TypeHomeMedia:
		var p protocol.MediaParams
		if err = json.Unmarshal(req.Data, &p); err == nil {
			_, err = h.Call(ctx, h.resolveMachine(req.Machine), protocol.MethodMedia, protocol.MediaParams{Cmd: p.Cmd, Player: p.Player, Position: p.Position})
		}
	case protocol.TypeHomeOpen:
		var p protocol.HomeOpen
		if err = json.Unmarshal(req.Data, &p); err == nil {
			m := h.resolveMachine(req.Machine)
			log.Printf("open %s (unread) on %s by %s", p.App, m, who)
			err = h.homeOpen(ctx, m, p.App)
		}
	case protocol.TypeDashboardSave:
		res, err = h.saveDashboard(s, req.Data)
	case protocol.TypeDashboardList:
		if h.Dashboards != nil {
			res, err = json.Marshal(h.Dashboards.List())
		}
	case protocol.TypeDashboardCopy:
		var p struct{ From string }
		if err = json.Unmarshal(req.Data, &p); err == nil && h.Dashboards != nil {
			var lay json.RawMessage
			if lay, err = h.Dashboards.Copy(p.From, s.device.ID, s.device.Name); err == nil {
				res, err = h.saveDashboard(s, lay)
			}
		}
	case protocol.TypeVarList:
		res, err = json.Marshal(h.Vars.Snapshot())
	case protocol.TypeHomeJoin:
		var p protocol.HomeJoin
		if err = json.Unmarshal(req.Data, &p); err == nil {
			m := h.resolveMachine(req.Machine)
			log.Printf("join meeting on %s by %s", m, who)
			err = h.homeJoin(ctx, m, p.ID)
		}
	default:
		return
	}
	if err != nil {
		reply.Error = err.Error()
	}
	reply.Data = res
	b, _ := json.Marshal(reply)
	s.reply(ctx, b)
}

func mirrorWhat(t protocol.MirrorTarget) string {
	switch {
	case t.Window > 0:
		return fmt.Sprintf("window %d", t.Window)
	case t.App != "":
		return "app " + t.App
	case t.Browser:
		return "tablet browser"
	}
	return fmt.Sprintf("display %d", t.Display)
}

// pressReply is what the tablet gets back after a button press: the page to switch to and/or
// the mirror view to open, or nothing when the press needs no follow-up on the tablet.
func pressReply(pr protocol.PressResult) json.RawMessage {
	if pr.Page == "" && pr.Mirror == nil {
		return nil
	}
	b, _ := json.Marshal(pr)
	return b
}
