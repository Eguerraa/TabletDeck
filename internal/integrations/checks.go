package integrations

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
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
		Variables: []string{"<name>.up", "<name>.error", "<name>.ms", "<name>.status", "<name>.tls_days"},
		New:       func() Integration { return &checks{} },
		Check: func(raw json.RawMessage) error {
			var cfg struct {
				Targets []checkTarget `json:"targets"`
			}
			if len(raw) > 0 {
				if err := json.Unmarshal(raw, &cfg); err != nil {
					return fmt.Errorf("settings: %w", err)
				}
			}
			_, err := checkNames(cfg.Targets)
			return err
		},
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

// checkNames returns the targets that can run and an error for the rest: a name without a
// letter or digit, or two names that become the same variable ("My NAS" and "my-nas") and would
// overwrite each other's values (#68). The first of two clashing targets is kept.
func checkNames(ts []checkTarget) ([]checkTarget, error) {
	var ok []checkTarget
	var problems []string
	first := map[string]string{}
	for _, t := range ts {
		n := varName(t.Name)
		switch prev, dup := first[n]; {
		case n == "":
			problems = append(problems, fmt.Sprintf("target name %q needs a letter or digit", t.Name))
		case dup:
			problems = append(problems, fmt.Sprintf("targets %q and %q would both be %q; give them different names", prev, t.Name, n))
		default:
			first[n] = t.Name
			ok = append(ok, t)
		}
	}
	if len(problems) > 0 {
		return ok, errors.New(strings.Join(problems, "; "))
	}
	return ok, nil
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
	// A hand-edited hub.json skips the admin page's check: run what can run and say why the
	// rest doesn't.
	targets, err := checkNames(cfg.Targets)
	env.SetError(err)
	c.mu.Lock()
	c.targets, c.env, c.now = targets, env, make(chan struct{}, 1)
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

// probe tests one address. "error" says why it's down, in a few words fit for a button label,
// and is empty when it's up.
func probe(ctx context.Context, addr string) map[string]any {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	start := time.Now()
	out := map[string]any{"up": false, "error": ""}
	down := func(err error) map[string]any {
		out["error"] = probeError(ctx, err)
		return out
	}
	if strings.HasPrefix(addr, "http://") || strings.HasPrefix(addr, "https://") {
		// Reachability only: no credentials are sent, so self-signed homelab certificates are accepted.
		tr := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
		defer tr.CloseIdleConnections()
		client := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		req, err := http.NewRequestWithContext(ctx, "GET", addr, nil)
		if err != nil {
			return down(errors.New("bad address"))
		}
		req.Header.Set("User-Agent", "TabletDeck-check")
		resp, err := client.Do(req)
		if err != nil {
			return down(err)
		}
		resp.Body.Close()
		out["status"] = float64(resp.StatusCode)
		out["up"] = resp.StatusCode < 500
		if resp.StatusCode >= 500 {
			out["error"] = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		out["ms"] = float64(time.Since(start).Milliseconds())
		if resp.TLS != nil && len(resp.TLS.PeerCertificates) > 0 {
			out["tls_days"] = float64(int(time.Until(resp.TLS.PeerCertificates[0].NotAfter).Hours() / 24))
		}
		return out
	}
	if _, _, err := net.SplitHostPort(addr); err != nil {
		return down(errors.New("bad address: use host:port, or a URL starting with http:// or https://"))
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return down(err)
	}
	conn.Close()
	out["up"] = true
	out["ms"] = float64(time.Since(start).Milliseconds())
	return out
}

// probeError shortens a failed probe's error. The address is left out: the target's name
// already says which one it is.
func probeError(ctx context.Context, err error) string {
	if ctx.Err() == context.DeadlineExceeded {
		return "timed out"
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	if refused(err) { // shortNetErr adds advice, too long for a button label
		return "connection refused"
	}
	err = shortNetErr(err)
	var oe *net.OpError
	if errors.As(err, &oe) && oe.Err != nil {
		err = oe.Err // "dial tcp 10.0.0.5:22: connect: …" -> "connect: …"
	}
	return err.Error()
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
