package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// Pi-hole (v6 REST API) and AdGuard Home: show blocking stats and pause blocking for a while.
func init() {
	pauseParams := []Field{{Key: "minutes", Label: "Minutes", Type: "number", Placeholder: "5"}}
	vars := []string{"blocking", "paused_for", "queries", "blocked", "percent_blocked"}
	register(Spec{
		Type:        "pihole",
		Name:        "Pi-hole",
		Description: "Shows today's queries and blocks, and pauses ad blocking for a few minutes. Needs Pi-hole v6 or later. Use an app password (Settings → Web interface / API → Configure app password) rather than your admin password.",
		Settings: []Field{
			{Key: "url", Label: "Pi-hole address", Type: "string", Placeholder: "http://192.168.1.2", Required: true},
			{Key: "password", Label: "App password", Type: "secret"},
			{Key: "fingerprint", Label: "Certificate SHA-256 fingerprint (https only)", Type: "string", Placeholder: "AB:CD:…", Help: "Only for https with Pi-hole's self-signed certificate."},
			{Key: "intervalSec", Label: "Refresh every (seconds)", Type: "number", Placeholder: "30"},
		},
		Actions: []ActionSpec{
			{Name: "pause", Label: "Pause blocking", Params: pauseParams},
			{Name: "toggle", Label: "Pause (5 min) / resume blocking"},
			{Name: "resume", Label: "Resume blocking"},
		},
		Variables: vars,
		New:       func() Integration { return &dnsBlock{kind: "pihole", p: newPoller()} },
	})
	register(Spec{
		Type:        "adguard",
		Name:        "AdGuard Home",
		Description: "Shows today's queries and blocks, and pauses protection for a few minutes.",
		Settings: []Field{
			{Key: "url", Label: "AdGuard Home address", Type: "string", Placeholder: "http://192.168.1.2:3000", Required: true},
			{Key: "username", Label: "Username", Type: "string", Required: true},
			{Key: "password", Label: "Password", Type: "secret"},
			{Key: "fingerprint", Label: "Certificate SHA-256 fingerprint (https only)", Type: "string", Placeholder: "AB:CD:…"},
			{Key: "intervalSec", Label: "Refresh every (seconds)", Type: "number", Placeholder: "30"},
		},
		Actions: []ActionSpec{
			{Name: "pause", Label: "Pause protection", Params: pauseParams},
			{Name: "toggle", Label: "Pause (5 min) / resume protection"},
			{Name: "resume", Label: "Resume protection"},
		},
		Variables: vars,
		New:       func() Integration { return &dnsBlock{kind: "adguard", p: newPoller()} },
	})
}

type dnsBlock struct {
	kind string
	p    poller

	mu       sync.Mutex
	api      *jsonAPI
	password string
	sid      string // Pi-hole session
	blocking bool
}

func (d *dnsBlock) Run(ctx context.Context, env *Env) error {
	var cfg struct {
		URL         string `json:"url"`
		Username    string `json:"username"`
		Fingerprint string `json:"fingerprint"`
		IntervalSec int    `json:"intervalSec"`
	}
	if err := settings(env, &cfg); err != nil {
		return fail(env, "%v", err)
	}
	if cfg.URL == "" {
		return fail(env, "set the address")
	}
	if cfg.IntervalSec < 5 {
		cfg.IntervalSec = 30
	}
	pw := env.Secrets["password"]
	client := pveClient(cfg.Fingerprint)
	client.Timeout = 10 * time.Second
	var auth func(*http.Request)
	if d.kind == "adguard" {
		user := cfg.Username
		auth = func(r *http.Request) { r.SetBasicAuth(user, pw) }
	} else {
		auth = func(r *http.Request) {
			d.mu.Lock()
			if d.sid != "" {
				r.Header.Set("X-FTL-SID", d.sid)
			}
			d.mu.Unlock()
		}
	}
	d.mu.Lock()
	d.api, d.password = newJSONAPI(addrURL(cfg.URL, 0), client, auth), pw
	d.mu.Unlock()
	if d.kind == "pihole" {
		defer d.logout() // Pi-hole allows only a few sessions at once
	}
	return d.p.loop(ctx, env, time.Duration(cfg.IntervalSec)*time.Second, d.fetch)
}

func (d *dnsBlock) fetch(ctx context.Context) (map[string]any, error) {
	if d.kind == "adguard" {
		var st struct {
			Enabled  bool    `json:"protection_enabled"`
			Disabled float64 `json:"protection_disabled_duration"` // ms
		}
		if err := d.api.do(ctx, "GET", "/control/status", nil, &st); err != nil {
			return nil, d.explain(err)
		}
		var stats struct {
			Queries float64 `json:"num_dns_queries"`
			Blocked float64 `json:"num_blocked_filtering"`
		}
		if err := d.api.do(ctx, "GET", "/control/stats", nil, &stats); err != nil {
			return nil, d.explain(err)
		}
		d.setBlocking(st.Enabled)
		return blockVars(st.Enabled, st.Disabled/1000, stats.Queries, stats.Blocked), nil
	}
	var bl struct {
		Blocking string   `json:"blocking"` // enabled, disabled, failed, unknown
		Timer    *float64 `json:"timer"`
	}
	if err := d.pihole(ctx, "GET", "/api/dns/blocking", nil, &bl); err != nil {
		return nil, err
	}
	var sum struct {
		Queries struct {
			Total   float64 `json:"total"`
			Blocked float64 `json:"blocked"`
		} `json:"queries"`
	}
	if err := d.pihole(ctx, "GET", "/api/stats/summary", nil, &sum); err != nil {
		return nil, err
	}
	on := bl.Blocking == "enabled"
	left := 0.0
	if bl.Timer != nil {
		left = *bl.Timer
	}
	d.setBlocking(on)
	return blockVars(on, left, sum.Queries.Total, sum.Queries.Blocked), nil
}

func blockVars(on bool, leftSec, queries, blocked float64) map[string]any {
	pct := 0.0
	if queries > 0 {
		pct = round1(100 * blocked / queries)
	}
	paused := ""
	if !on && leftSec > 0 {
		paused = mmss(int(leftSec + 0.5))
	}
	return map[string]any{"blocking": on, "paused_for": paused, "queries": queries, "blocked": blocked, "percent_blocked": pct}
}

func (d *dnsBlock) setBlocking(on bool) {
	d.mu.Lock()
	d.blocking = on
	d.mu.Unlock()
}

// pihole calls the API, logging in first and again when the session expires.
func (d *dnsBlock) pihole(ctx context.Context, method, path string, body, out any) error {
	d.mu.Lock()
	have := d.sid != ""
	d.mu.Unlock()
	if !have {
		if err := d.login(ctx); err != nil {
			return err
		}
	}
	err := d.api.do(ctx, method, path, body, out)
	if statusCode(err) == 401 {
		if err := d.login(ctx); err != nil {
			return err
		}
		err = d.api.do(ctx, method, path, body, out)
	}
	return d.explain(err)
}

func (d *dnsBlock) login(ctx context.Context) error {
	d.mu.Lock()
	d.sid = ""
	pw := d.password
	d.mu.Unlock()
	var res struct {
		Session struct {
			Valid bool   `json:"valid"`
			SID   string `json:"sid"`
		} `json:"session"`
	}
	err := d.api.do(ctx, "POST", "/api/auth", map[string]string{"password": pw}, &res)
	if statusCode(err) == 404 {
		return errors.New("this Pi-hole has no /api: TabletDeck needs Pi-hole v6 or later")
	}
	if err != nil && statusCode(err) != 401 {
		return d.explain(err)
	}
	if !res.Session.Valid {
		return errors.New("Pi-hole refused the password")
	}
	d.mu.Lock()
	d.sid = res.Session.SID // empty when Pi-hole has no password set
	d.mu.Unlock()
	return nil
}

func (d *dnsBlock) logout() {
	d.mu.Lock()
	sid := d.sid
	d.mu.Unlock()
	if sid == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = d.api.do(ctx, "DELETE", "/api/auth", nil, nil)
}

func (d *dnsBlock) explain(err error) error {
	if err == nil {
		return nil
	}
	if statusCode(err) == 401 || statusCode(err) == 403 {
		if d.kind == "adguard" {
			return errors.New("AdGuard Home refused the username or password")
		}
		return errors.New("Pi-hole refused the password")
	}
	return err
}

func (d *dnsBlock) Act(ctx context.Context, action string, raw json.RawMessage) error {
	d.mu.Lock()
	ready, on := d.api != nil, d.blocking
	d.mu.Unlock()
	if !ready {
		return errors.New("not connected yet")
	}
	var pause bool
	minutes := 5.0
	switch action {
	case "pause":
		pause = true
		if m := params(raw)["minutes"]; m != "" {
			f, err := strconv.ParseFloat(m, 64)
			if err != nil || f <= 0 || f > 24*60 {
				return fmt.Errorf("minutes must be between 1 and 1440")
			}
			minutes = f
		}
	case "toggle":
		pause = on
	case "resume":
	default:
		return ErrUnknownAction
	}
	var err error
	if d.kind == "adguard" {
		body := map[string]any{"enabled": !pause}
		if pause {
			body["duration"] = int(minutes * 60000)
		}
		err = d.explain(d.api.do(ctx, "POST", "/control/protection", body, nil))
	} else {
		body := map[string]any{"blocking": !pause}
		if pause {
			body["timer"] = int(minutes * 60)
		}
		err = d.pihole(ctx, "POST", "/api/dns/blocking", body, nil)
	}
	if err == nil {
		d.setBlocking(!pause)
		d.p.Kick()
	}
	return err
}
