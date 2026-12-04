package integrations

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
)

func init() {
	register(Spec{
		Type:        "checks",
		Name:        "Up/down checks",
		Description: "Checks websites (HTTP/HTTPS) and devices (TCP port) on a timer. Use the results in button labels and colours, e.g. a red tile when the NAS is down.",
		Settings: []Field{
			{Key: "intervalSec", Label: "Check every (seconds)", Type: "number", Placeholder: "30"},
			{Key: "targets", Label: "Targets", Type: "list", Fields: []Field{
				{Key: "name", Label: "Name", Type: "string", Placeholder: "nas", Required: true, Help: "Used in variable names: <id>.<name>.up"},
				{Key: "address", Label: "Address", Type: "string", Placeholder: "https://192.168.1.10:5001 or 192.168.1.10:22", Required: true},
			}},
		},
		Actions:   []ActionSpec{{Name: "check", Label: "Check now"}},
		Variables: []string{"<name>.up", "<name>.ms", "<name>.status", "<name>.tls_days"},
		New:       func() Integration { return &checks{} },
	})
}

type checkTarget struct {
	Name    string `json:"name"`
	Address string `json:"address"`
}

type checks struct {
	mu      sync.Mutex
	targets []checkTarget
	env     *Env
	now     chan struct{}
}

var nameRe = regexp.MustCompile(`[^a-z0-9_-]+`)

// varName turns a display name into a variable-safe key: "My NAS" -> "my-nas".
func varName(s string) string {
	return strings.Trim(nameRe.ReplaceAllString(strings.ToLower(strings.TrimSpace(s)), "-"), "-")
}

func (c *checks) Run(ctx context.Context, env *Env) error {
	var cfg struct {
		IntervalSec int           `json:"intervalSec"`
		Targets     []checkTarget `json:"targets"`
	}
	if len(env.Settings) > 0 {
		if err := json.Unmarshal(env.Settings, &cfg); err != nil {
			return fmt.Errorf("settings: %w", err)
		}
	}
	if cfg.IntervalSec < 5 {
		cfg.IntervalSec = 30
	}
	c.mu.Lock()
	c.targets, c.env, c.now = cfg.Targets, env, make(chan struct{}, 1)
	c.mu.Unlock()

	t := time.NewTicker(time.Duration(cfg.IntervalSec) * time.Second)
	defer t.Stop()
	for {
		c.runAll(ctx)
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		case <-c.now:
		}
	}
}

func (c *checks) runAll(ctx context.Context) {
	c.mu.Lock()
	targets := append([]checkTarget(nil), c.targets...)
	c.mu.Unlock()
	vars := map[string]any{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, tg := range targets {
		n := varName(tg.Name)
		if n == "" {
			continue
		}
		wg.Add(1)
		go func(tg checkTarget) {
			defer wg.Done()
			res := probe(ctx, tg.Address)
			mu.Lock()
			for k, v := range res {
				vars[n+"."+k] = v
			}
			mu.Unlock()
		}(tg)
	}
	wg.Wait()
	if ctx.Err() == nil {
		c.env.SetVars(vars)
	}
}

func probe(ctx context.Context, addr string) map[string]any {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	start := time.Now()
	out := map[string]any{"up": false}
	if strings.HasPrefix(addr, "http://") || strings.HasPrefix(addr, "https://") {
		// Reachability only: no credentials are sent, so self-signed homelab certificates are accepted.
		tr := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
		defer tr.CloseIdleConnections()
		client := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		req, err := http.NewRequestWithContext(ctx, "GET", addr, nil)
		if err != nil {
			return out
		}
		req.Header.Set("User-Agent", "TabletDeck-check")
		resp, err := client.Do(req)
		if err != nil {
			return out
		}
		resp.Body.Close()
		out["status"] = float64(resp.StatusCode)
		out["up"] = resp.StatusCode < 500
		out["ms"] = float64(time.Since(start).Milliseconds())
		if resp.TLS != nil && len(resp.TLS.PeerCertificates) > 0 {
			out["tls_days"] = float64(int(time.Until(resp.TLS.PeerCertificates[0].NotAfter).Hours() / 24))
		}
		return out
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return out
	}
	conn.Close()
	out["up"] = true
	out["ms"] = float64(time.Since(start).Milliseconds())
	return out
}

func (c *checks) Act(ctx context.Context, action string, _ json.RawMessage) error {
	if action != "check" {
		return ErrUnknownAction
	}
	c.mu.Lock()
	ch := c.now
	c.mu.Unlock()
	if ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	return nil
}
