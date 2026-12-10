package agent

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"time"

	"github.com/coder/websocket"

	"tabletdeck/internal/config"
	"tabletdeck/internal/netguard"
	"tabletdeck/internal/protocol"
	"tabletdeck/internal/store"
)

// pinnedClient returns an HTTP client that only trusts the hub certificate with this fingerprint,
// and only connects to private addresses unless allowPublic is set.
func pinnedClient(fingerprint string, allowPublic bool) *http.Client {
	tlsCfg := &tls.Config{
		InsecureSkipVerify: true, // replaced by the fingerprint check below
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return errors.New("hub sent no certificate")
			}
			if got := store.Fingerprint(cs.PeerCertificates[0].Raw); got != fingerprint {
				return fmt.Errorf("hub certificate fingerprint %s does not match the pinned %s", got, fingerprint)
			}
			return nil
		},
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	tr := &http.Transport{
		TLSClientConfig: tlsCfg,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			c, err := dialer.DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			host, _, _ := net.SplitHostPort(c.RemoteAddr().String())
			if a, err := netip.ParseAddr(host); err == nil && !allowPublic && !netguard.IsPrivate(a) && !a.IsLoopback() {
				c.Close()
				return nil, fmt.Errorf("refusing to connect to public address %s (set allowPublic to override)", host)
			}
			return c, nil
		},
	}
	return &http.Client{Transport: tr, Timeout: 0}
}

// Enroll exchanges a one-time code for this agent's credentials and writes agent.json.
func Enroll(dataDir, hub, code, fingerprint, name string) error {
	if name == "" {
		name = New(config.Agent{}, dataDir).Name()
	}
	body, _ := json.Marshal(map[string]string{"code": code, "name": name})
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "POST", "https://"+hub+"/enroll", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := pinnedClient(fingerprint, false).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode != 200 {
		return fmt.Errorf("hub refused enrollment: %s", bytes.TrimSpace(b))
	}
	var r struct{ ID, Key string }
	if err := json.Unmarshal(b, &r); err != nil {
		return err
	}
	cfg := config.AgentFile{Agent: config.Agent{Name: name}, Hub: hub, Fingerprint: fingerprint, ID: r.ID, Key: r.Key}
	return SaveAgentFile(dataDir, cfg)
}

func agentFilePath(dataDir string) string { return filepath.Join(dataDir, "agent.json") }

func SaveAgentFile(dataDir string, cfg config.AgentFile) error {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(cfg, "", "  ")
	return os.WriteFile(agentFilePath(dataDir), b, 0o600)
}

func LoadAgentFile(dataDir string) (config.AgentFile, error) {
	var cfg config.AgentFile
	b, err := os.ReadFile(agentFilePath(dataDir))
	if err != nil {
		return cfg, fmt.Errorf("not enrolled yet (%w); run: tabletdeck agent enroll", err)
	}
	return cfg, json.Unmarshal(config.StripBOM(b), &cfg)
}

// ErrRevoked means the hub no longer accepts this agent's key.
var ErrRevoked = errors.New("the hub rejected this agent's key (removed in the admin page?); enroll again")

// Status is what agent-status.json in the data folder says, for the desktop app to show.
type Status struct {
	Hub       string    `json:"hub"`
	Name      string    `json:"name"`
	Connected bool      `json:"connected"`
	Error     string    `json:"error,omitempty"`
	At        time.Time `json:"at"`
}

func StatusPath(dataDir string) string { return filepath.Join(dataDir, "agent-status.json") }

func writeStatus(dataDir string, s Status) {
	s.At = time.Now()
	if b, err := json.Marshal(s); err == nil {
		_ = os.WriteFile(StatusPath(dataDir), b, 0o600)
	}
}

// RunRemote keeps a connection to the hub open, reconnecting with backoff.
func RunRemote(ctx context.Context, dataDir string) error {
	cfg, err := LoadAgentFile(dataDir)
	if err != nil {
		return err
	}
	a := New(cfg.Agent, dataDir)
	client := pinnedClient(cfg.Fingerprint, cfg.AllowPublic)
	backoff := time.Second
	for ctx.Err() == nil {
		start := time.Now()
		err := a.session(ctx, client, cfg)
		if ctx.Err() != nil {
			return nil
		}
		writeStatus(dataDir, Status{Hub: cfg.Hub, Name: a.Name(), Error: err.Error()})
		if errors.Is(err, ErrRevoked) {
			return err
		}
		if time.Since(start) > time.Minute {
			backoff = time.Second
		}
		log.Printf("hub connection lost: %v; retrying in %s", err, backoff)
		select {
		case <-time.After(backoff):
		case <-ctx.Done():
		}
		if backoff < time.Minute {
			backoff *= 2
		}
	}
	return nil
}

func (a *Agent) session(ctx context.Context, client *http.Client, cfg config.AgentFile) error {
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer "+cfg.ID+":"+cfg.Key)
	conn, resp, err := websocket.Dial(ctx, "wss://"+cfg.Hub+"/agent", &websocket.DialOptions{HTTPClient: client, HTTPHeader: hdr})
	if err != nil {
		if resp != nil && resp.StatusCode == 401 {
			return ErrRevoked
		}
		return err
	}
	conn.SetReadLimit(1 << 20)
	defer conn.CloseNow()
	log.Printf("connected to hub %s as %q", cfg.Hub, a.Name())
	writeStatus(a.DataDir, Status{Hub: cfg.Hub, Name: a.Name(), Connected: true})
	defer writeStatus(a.DataDir, Status{Hub: cfg.Hub, Name: a.Name()})

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	out := make(chan []byte, 16)
	send := func(b []byte) {
		select {
		case out <- b:
		default: // drop stats if the link is slow
		}
	}
	hello, _ := protocol.Marshal(protocol.TypeHello, "", "", a.Hello())
	out <- hello

	go a.Run(ctx, func(s protocol.Stats) {
		if b, err := protocol.Marshal(protocol.TypeStats, "", "", s); err == nil {
			send(b)
		}
	})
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
			return err
		}
		var env protocol.Envelope
		if json.Unmarshal(data, &env) != nil || env.Type != protocol.TypeCall {
			continue
		}
		var call protocol.CallData
		if json.Unmarshal(env.Data, &call) != nil {
			continue
		}
		go func(id string, call protocol.CallData) {
			res, err := a.Call(call.Method, call.Params)
			reply := protocol.Envelope{Type: protocol.TypeResult, ID: id}
			if err != nil {
				reply.Error = err.Error()
			} else if res != nil {
				reply.Data, _ = json.Marshal(res)
			}
			b, _ := json.Marshal(reply)
			select {
			case out <- b:
			case <-ctx.Done():
			}
		}(env.ID, call)
	}
}
