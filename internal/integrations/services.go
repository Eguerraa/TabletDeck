package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"tabletdeck/internal/protocol"
)

// Uptime Kuma (public status page JSON) and Jellyfin (REST API with an API key).
func init() {
	register(Spec{
		Type:        "uptimekuma",
		Name:        "Uptime Kuma",
		Description: "Reads monitors from an Uptime Kuma status page, so one tile can show whether everything is up. Create a status page in Uptime Kuma with the monitors you want and give its slug (the end of its address).",
		Settings: []Field{
			{Key: "url", Label: "Uptime Kuma address", Type: "string", Placeholder: "http://192.168.1.10:3001", Required: true},
			{Key: "slug", Label: "Status page slug", Type: "string", Placeholder: "home", Required: true},
			{Key: "intervalSec", Label: "Refresh every (seconds)", Type: "number", Placeholder: "30"},
		},
		Actions:   []ActionSpec{{Name: "refresh", Label: "Refresh now"}},
		Variables: []string{"all_up", "up", "down", "total", "down_names", "<monitor>.up", "<monitor>.status", "<monitor>.ping", "<monitor>.uptime"},
		New:       func() Integration { return &kuma{p: newPoller()} },
	})
	register(Spec{
		Type:        "jellyfin",
		Name:        "Jellyfin",
		Description: "Shows what's playing on your Jellyfin server and controls that session. Create an API key in Dashboard → API Keys.",
		Settings: []Field{
			{Key: "url", Label: "Jellyfin address", Type: "string", Placeholder: "http://192.168.1.10:8096", Required: true},
			{Key: "apiKey", Label: "API key", Type: "secret"},
			{Key: "user", Label: "Only sessions of this user", Type: "string", Placeholder: "Empty: anyone"},
			{Key: "intervalSec", Label: "Refresh every (seconds)", Type: "number", Placeholder: "5"},
		},
		Actions: []ActionSpec{
			{Name: "playpause", Label: "Play / pause"},
			{Name: "next", Label: "Next"},
			{Name: "previous", Label: "Previous"},
			{Name: "stop", Label: "Stop"},
		},
		Variables: []string{"playing", "paused", "title", "user", "device", "progress", "streams"},
		New:       func() Integration { return &jellyfin{p: newPoller()} },
	})
}

// ---------- Uptime Kuma ----------

type kuma struct{ p poller }

func (k *kuma) Run(ctx context.Context, env *Env) error {
	var cfg struct {
		URL         string `json:"url"`
		Slug        string `json:"slug"`
		IntervalSec int    `json:"intervalSec"`
	}
	if err := settings(env, &cfg); err != nil {
		return fail(env, "%v", err)
	}
	slug := url.PathEscape(strings.Trim(strings.TrimSpace(cfg.Slug), "/"))
	if cfg.URL == "" || slug == "" {
		return fail(env, "set the address and the status page slug")
	}
	if cfg.IntervalSec < 10 {
		cfg.IntervalSec = 30
	}
	api := newJSONAPI(addrURL(cfg.URL, 3001), nil, nil)
	return k.p.loop(ctx, env, time.Duration(cfg.IntervalSec)*time.Second, func(ctx context.Context) (map[string]any, error) {
		var page struct {
			Groups []struct {
				Monitors []struct {
					ID   int    `json:"id"`
					Name string `json:"name"`
				} `json:"monitorList"`
			} `json:"publicGroupList"`
		}
		if err := api.do(ctx, "GET", "/api/status-page/"+slug, nil, &page); err != nil {
			if statusCode(err) == 404 {
				return nil, fmt.Errorf("no status page %q", cfg.Slug)
			}
			return nil, err
		}
		var hb struct {
			Heartbeats map[string][]struct {
				Status int      `json:"status"`
				Ping   *float64 `json:"ping"`
			} `json:"heartbeatList"`
			Uptime map[string]float64 `json:"uptimeList"`
		}
		if err := api.do(ctx, "GET", "/api/status-page/heartbeat/"+slug, nil, &hb); err != nil {
			return nil, err
		}
		v := map[string]any{}
		up, down, total := 0, 0, 0
		var downNames []string
		for _, g := range page.Groups {
			for _, m := range g.Monitors {
				name := varName(m.Name)
				if name == "" {
					continue
				}
				total++
				id := strconv.Itoa(m.ID)
				status := "pending"
				beats := hb.Heartbeats[id]
				if len(beats) > 0 {
					last := beats[len(beats)-1] // oldest first
					status = map[int]string{0: "down", 1: "up", 2: "pending", 3: "maintenance"}[last.Status]
					if last.Ping != nil {
						v[name+".ping"] = *last.Ping
					}
				}
				v[name+".status"] = status
				v[name+".up"] = status == "up"
				if u, ok := hb.Uptime[id+"_24"]; ok {
					v[name+".uptime"] = round1(u * 100)
				}
				switch status {
				case "up", "maintenance":
					up++
				case "down":
					down++
					downNames = append(downNames, m.Name)
				}
			}
		}
		sort.Strings(downNames)
		v["up"], v["down"], v["total"] = float64(up), float64(down), float64(total)
		v["all_up"] = down == 0 && total > 0
		v["down_names"] = strings.Join(downNames, ", ")
		return v, nil
	})
}

func (k *kuma) Act(_ context.Context, action string, _ json.RawMessage) error {
	if action != "refresh" {
		return ErrUnknownAction
	}
	k.p.Kick()
	return nil
}

// ---------- Jellyfin ----------

type jellyfin struct {
	p       poller
	mu      sync.Mutex
	api     *jsonAPI
	session string
}

type jfSession struct {
	ID       string `json:"Id"`
	UserName string `json:"UserName"`
	Device   string `json:"DeviceName"`
	Client   string `json:"Client"`
	Item     *struct {
		Name    string   `json:"Name"`
		Series  string   `json:"SeriesName"`
		Album   string   `json:"Album"`
		Artists []string `json:"Artists"`
		Type    string   `json:"Type"`
		Ticks   float64  `json:"RunTimeTicks"`
	} `json:"NowPlayingItem"`
	PlayState struct {
		Paused   bool    `json:"IsPaused"`
		Position float64 `json:"PositionTicks"`
	} `json:"PlayState"`
	Remote bool `json:"SupportsRemoteControl"`
}

func (j *jellyfin) Run(ctx context.Context, env *Env) error {
	var cfg struct {
		URL         string `json:"url"`
		User        string `json:"user"`
		IntervalSec int    `json:"intervalSec"`
	}
	if err := settings(env, &cfg); err != nil {
		return fail(env, "%v", err)
	}
	key := env.Secrets["apiKey"]
	if cfg.URL == "" || key == "" {
		return fail(env, "set the address and an API key")
	}
	if cfg.IntervalSec < 2 {
		cfg.IntervalSec = 5
	}
	j.mu.Lock()
	j.api = newJSONAPI(addrURL(cfg.URL, 8096), nil, func(r *http.Request) {
		r.Header.Set("Authorization", `MediaBrowser Client="TabletDeck", Device="TabletDeck", DeviceId="tabletdeck", Version="1", Token="`+key+`"`)
	})
	j.mu.Unlock()
	return j.p.loop(ctx, env, time.Duration(cfg.IntervalSec)*time.Second, func(ctx context.Context) (map[string]any, error) {
		var sessions []jfSession
		if err := j.api.do(ctx, "GET", "/Sessions?activeWithinSeconds=960", nil, &sessions); err != nil {
			if c := statusCode(err); c == 401 || c == 403 {
				return nil, errors.New("Jellyfin refused the API key")
			}
			return nil, err
		}
		v := map[string]any{"playing": false, "paused": false, "title": "", "user": "", "device": "", "progress": 0.0}
		streams := 0
		var pick *jfSession
		for i := range sessions {
			s := &sessions[i]
			if s.Item == nil || (cfg.User != "" && !strings.EqualFold(s.UserName, cfg.User)) {
				continue
			}
			streams++
			if pick == nil || (pick.PlayState.Paused && !s.PlayState.Paused) {
				pick = s
			}
		}
		v["streams"] = float64(streams)
		j.mu.Lock()
		j.session = ""
		if pick != nil {
			j.session = pick.ID
		}
		j.mu.Unlock()
		if pick == nil {
			return v, nil
		}
		it := pick.Item
		title := it.Name
		switch {
		case it.Series != "":
			title = it.Series + " – " + it.Name
		case len(it.Artists) > 0:
			title = strings.Join(it.Artists, ", ") + " – " + it.Name
		}
		v["playing"], v["paused"] = !pick.PlayState.Paused, pick.PlayState.Paused
		v["title"], v["user"], v["device"] = title, pick.UserName, pick.Device
		if it.Ticks > 0 {
			v["progress"] = round1(100 * pick.PlayState.Position / it.Ticks)
		}
		return v, nil
	})
}

func (j *jellyfin) Act(ctx context.Context, action string, _ json.RawMessage) error {
	cmd := map[string]string{"playpause": "PlayPause", "next": "NextTrack", "previous": "PreviousTrack", "stop": "Stop"}[action]
	if cmd == "" {
		return ErrUnknownAction
	}
	j.mu.Lock()
	api, id := j.api, j.session
	j.mu.Unlock()
	if api == nil || id == "" {
		return errors.New("nothing is playing on Jellyfin")
	}
	err := api.do(ctx, "POST", "/Sessions/"+url.PathEscape(id)+"/Playing/"+cmd, nil, nil)
	j.p.Kick()
	return err
}

// ---------- GitHub Actions and GitLab CI ----------

func init() {
	register(Spec{
		Type:        "github",
		Name:        "GitHub Actions",
		Description: "The latest workflow run of your repositories: passing, failing or running. Public repositories work without a token; add a fine-grained token with read-only Actions access for private ones (and a higher rate limit).",
		Internet:    true,
		Settings: []Field{
			{Key: "token", Label: "Token (optional)", Type: "secret"},
			{Key: "repos", Label: "Repositories", Type: "list", Fields: []Field{
				{Key: "name", Label: "Name", Type: "string", Placeholder: "tabletdeck", Required: true},
				{Key: "repo", Label: "Repository", Type: "string", Placeholder: "owner/repo", Required: true},
				{Key: "branch", Label: "Branch", Type: "string", Placeholder: "main"},
				{Key: "workflow", Label: "Workflow file (optional)", Type: "string", Placeholder: "ci.yml"},
			}},
			{Key: "intervalSec", Label: "Refresh every (seconds)", Type: "number", Placeholder: "120 with a token, 300 without"},
		},
		Actions:   []ActionSpec{{Name: "open", Label: "Open the latest run", Params: []Field{{Key: "repo", Label: "Repository", Type: "select", OptionsFrom: "repos.name", Required: true}}}},
		Variables: ciVars,
		New:       func() Integration { return &ci{kind: "github", p: newPoller()} },
	})
	register(Spec{
		Type:        "gitlab",
		Name:        "GitLab CI",
		Description: "The latest pipeline of your GitLab projects, on gitlab.com or your own GitLab. Use a token with read_api scope.",
		Internet:    true,
		Settings: []Field{
			{Key: "url", Label: "GitLab address", Type: "string", Placeholder: "https://gitlab.com"},
			{Key: "token", Label: "Access token", Type: "secret"},
			{Key: "fingerprint", Label: "Certificate SHA-256 fingerprint (self-hosted only)", Type: "string", Placeholder: "AB:CD:…"},
			{Key: "repos", Label: "Projects", Type: "list", Fields: []Field{
				{Key: "name", Label: "Name", Type: "string", Placeholder: "website", Required: true},
				{Key: "repo", Label: "Project path", Type: "string", Placeholder: "group/project", Required: true},
				{Key: "branch", Label: "Branch", Type: "string", Placeholder: "main"},
			}},
			{Key: "intervalSec", Label: "Refresh every (seconds)", Type: "number", Placeholder: "120"},
		},
		Actions:   []ActionSpec{{Name: "open", Label: "Open the latest pipeline", Params: []Field{{Key: "repo", Label: "Project", Type: "select", OptionsFrom: "repos.name", Required: true}}}},
		Variables: ciVars,
		New:       func() Integration { return &ci{kind: "gitlab", p: newPoller()} },
	})
}

var ciVars = []string{"<name>.status", "<name>.passing", "<name>.running", "<name>.title", "<name>.ago", "all_passing", "failing"}

type ciRepo struct {
	Name     string `json:"name"`
	Repo     string `json:"repo"`
	Branch   string `json:"branch"`
	Workflow string `json:"workflow"`
}

type ciRun struct {
	Status string // success, failure, running, queued, cancelled, skipped
	Title  string
	URL    string
	When   time.Time
}

type ci struct {
	kind  string
	p     poller
	mu    sync.Mutex
	urls  map[string]string // repo varName -> latest run URL
	run   func(ctx context.Context, machine string, a protocol.Action) error
	repos []ciRepo
}

func (c *ci) Run(ctx context.Context, env *Env) error {
	var cfg struct {
		URL         string   `json:"url"`
		Fingerprint string   `json:"fingerprint"`
		Repos       []ciRepo `json:"repos"`
		IntervalSec int      `json:"intervalSec"`
	}
	if err := settings(env, &cfg); err != nil {
		return fail(env, "%v", err)
	}
	if len(cfg.Repos) == 0 {
		return fail(env, "add at least one repository")
	}
	token := env.Secrets["token"]
	var api *jsonAPI
	if c.kind == "github" {
		base := cfg.URL
		if base == "" {
			base = "https://api.github.com"
		}
		api = newJSONAPI(base, nil, func(r *http.Request) {
			r.Header.Set("Accept", "application/vnd.github+json")
			r.Header.Set("X-GitHub-Api-Version", "2022-11-28")
			if token != "" {
				r.Header.Set("Authorization", "Bearer "+token)
			}
		})
		if cfg.IntervalSec < 30 {
			cfg.IntervalSec = 120
			if token == "" {
				cfg.IntervalSec = 300 // 60 requests an hour without a token
			}
		}
	} else {
		base := cfg.URL
		if base == "" {
			base = "https://gitlab.com"
		}
		client := pveClient(cfg.Fingerprint)
		client.Timeout = 10 * time.Second
		api = newJSONAPI(strings.TrimRight(base, "/")+"/api/v4", client, func(r *http.Request) {
			if token != "" {
				r.Header.Set("PRIVATE-TOKEN", token)
			}
		})
		if cfg.IntervalSec < 30 {
			cfg.IntervalSec = 120
		}
	}
	c.mu.Lock()
	c.urls, c.run, c.repos = map[string]string{}, env.RunAction, cfg.Repos
	c.mu.Unlock()
	return c.p.loop(ctx, env, time.Duration(cfg.IntervalSec)*time.Second, func(ctx context.Context) (map[string]any, error) {
		v := map[string]any{}
		var failing, errs []string
		for _, r := range cfg.Repos {
			k := varName(r.Name)
			if k == "" || r.Repo == "" {
				continue
			}
			run, err := c.latest(ctx, api, r)
			if err != nil {
				errs = append(errs, r.Name+": "+err.Error())
				continue
			}
			v[k+".status"] = run.Status
			v[k+".passing"] = run.Status == "success"
			v[k+".running"] = run.Status == "running" || run.Status == "queued"
			v[k+".title"] = run.Title
			v[k+".ago"] = ago(time.Since(run.When))
			if run.Status == "failure" {
				failing = append(failing, r.Name)
			}
			c.mu.Lock()
			c.urls[k] = run.URL
			c.mu.Unlock()
		}
		v["failing"] = strings.Join(failing, ", ")
		v["all_passing"] = len(failing) == 0 && len(errs) == 0
		if len(errs) > 0 {
			return v, errors.New(strings.Join(errs, "; "))
		}
		return v, nil
	})
}

func (c *ci) latest(ctx context.Context, api *jsonAPI, r ciRepo) (ciRun, error) {
	if c.kind == "github" {
		path := "/repos/" + strings.Trim(r.Repo, "/") + "/actions/runs"
		if r.Workflow != "" {
			path = "/repos/" + strings.Trim(r.Repo, "/") + "/actions/workflows/" + url.PathEscape(r.Workflow) + "/runs"
		}
		q := url.Values{"per_page": {"1"}, "exclude_pull_requests": {"true"}}
		if r.Branch != "" {
			q.Set("branch", r.Branch)
		}
		var res struct {
			Runs []struct {
				Status     string    `json:"status"`     // queued, in_progress, completed, …
				Conclusion string    `json:"conclusion"` // success, failure, cancelled, …
				Title      string    `json:"display_title"`
				URL        string    `json:"html_url"`
				Updated    time.Time `json:"updated_at"`
			} `json:"workflow_runs"`
		}
		if err := api.do(ctx, "GET", path+"?"+q.Encode(), nil, &res); err != nil {
			switch statusCode(err) {
			case 404:
				return ciRun{}, errors.New("repository not found (private? add a token)")
			case 401:
				return ciRun{}, errors.New("GitHub refused the token")
			case 403, 429:
				return ciRun{}, errors.New("GitHub rate limit reached; add a token or refresh less often")
			}
			return ciRun{}, err
		}
		if len(res.Runs) == 0 {
			return ciRun{Status: "none"}, nil
		}
		x := res.Runs[0]
		st := x.Conclusion
		switch x.Status {
		case "queued", "waiting", "pending", "requested":
			st = "queued"
		case "in_progress":
			st = "running"
		}
		switch st {
		case "timed_out", "startup_failure", "action_required":
			st = "failure"
		case "":
			st = "running"
		}
		return ciRun{Status: st, Title: x.Title, URL: x.URL, When: x.Updated}, nil
	}
	q := url.Values{"per_page": {"1"}}
	if r.Branch != "" {
		q.Set("ref", r.Branch)
	}
	var res []struct {
		Status  string    `json:"status"`
		Ref     string    `json:"ref"`
		URL     string    `json:"web_url"`
		Updated time.Time `json:"updated_at"`
	}
	if err := api.do(ctx, "GET", "/projects/"+url.PathEscape(strings.Trim(r.Repo, "/"))+"/pipelines?"+q.Encode(), nil, &res); err != nil {
		switch statusCode(err) {
		case 404:
			return ciRun{}, errors.New("project not found (check the path and the token's access)")
		case 401:
			return ciRun{}, errors.New("GitLab refused the token")
		}
		return ciRun{}, err
	}
	if len(res) == 0 {
		return ciRun{Status: "none"}, nil
	}
	x := res[0]
	st := map[string]string{"success": "success", "failed": "failure", "canceled": "cancelled", "skipped": "skipped",
		"running": "running", "pending": "queued", "created": "queued", "preparing": "queued", "waiting_for_resource": "queued",
		"scheduled": "queued", "manual": "manual"}[x.Status]
	if st == "" {
		st = x.Status
	}
	return ciRun{Status: st, Title: x.Ref, URL: x.URL, When: x.Updated}, nil
}

func ago(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h ago", int(d.Hours()))
	}
	return fmt.Sprintf("%d days ago", int(d.Hours()/24))
}

func (c *ci) Act(ctx context.Context, action string, raw json.RawMessage) error {
	if action != "open" {
		return ErrUnknownAction
	}
	c.mu.Lock()
	repos, run := c.repos, c.run
	c.mu.Unlock()
	sel, err := named(repos, params(raw)["repo"], func(r ciRepo) string { return r.Name })
	if err != nil {
		return err
	}
	if len(sel) != 1 {
		return errors.New("choose a repository")
	}
	c.mu.Lock()
	u := c.urls[varName(sel[0].Name)]
	c.mu.Unlock()
	if u == "" || !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
		return errors.New("no run to open yet")
	}
	if run == nil {
		return errors.New("can't open links here")
	}
	return run(ctx, "local", protocol.Action{Type: "open_url", URL: u})
}
