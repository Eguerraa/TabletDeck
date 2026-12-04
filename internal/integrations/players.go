package integrations

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Media players: VLC (web interface) and mpv (JSON IPC socket).
func init() {
	playerActions := []ActionSpec{
		{Name: "playpause", Label: "Play / pause"},
		{Name: "next", Label: "Next"},
		{Name: "previous", Label: "Previous"},
		{Name: "stop", Label: "Stop"},
		{Name: "volume", Label: "Volume", Params: []Field{{Key: "value", Label: "Volume %", Type: "string", Placeholder: "50, +10 or -10", Required: true}}},
	}
	vars := []string{"playing", "state", "title", "volume", "progress", "position", "length", "running"}
	register(Spec{
		Type:        "vlc",
		Name:        "VLC",
		Description: "Controls VLC through its web interface. In VLC: Preferences → Show All → Interface → Main interfaces → tick Web, then set a password under Main interfaces → Lua. Restart VLC.",
		Settings: []Field{
			{Key: "url", Label: "VLC address", Type: "string", Placeholder: "http://127.0.0.1:8080"},
			{Key: "password", Label: "Lua HTTP password", Type: "secret"},
			{Key: "intervalSec", Label: "Refresh every (seconds)", Type: "number", Placeholder: "2"},
		},
		Actions:   playerActions,
		Variables: vars,
		New:       func() Integration { return &vlc{p: newPoller()} },
	})
	register(Spec{
		Type:        "mpv",
		Name:        "mpv",
		Description: "Controls mpv on the hub's computer through its IPC socket. Start mpv with --input-ipc-server=/tmp/mpvsocket (or add input-ipc-server=/tmp/mpvsocket to mpv.conf).",
		Settings: []Field{
			{Key: "socket", Label: "IPC socket", Type: "string", Placeholder: "/tmp/mpvsocket"},
			{Key: "intervalSec", Label: "Refresh every (seconds)", Type: "number", Placeholder: "2"},
		},
		Actions:   playerActions,
		Variables: vars,
		New:       func() Integration { return &mpv{p: newPoller()} },
	})
}

func playerVars(running bool, state, title string, volume, pos, length float64) map[string]any {
	v := map[string]any{"running": running, "playing": state == "playing", "state": state, "title": title,
		"volume": float64(int(volume + 0.5)), "position": mmss(int(pos)), "length": mmss(int(length)), "progress": 0.0}
	if length > 0 {
		v["progress"] = round1(100 * pos / length)
	}
	if !running {
		v["state"], v["position"], v["length"] = "closed", "", ""
	}
	return v
}

// ---------- VLC ----------

type vlc struct {
	p   poller
	mu  sync.Mutex
	api *jsonAPI
	vol float64
}

type vlcStatus struct {
	State       string  `json:"state"`
	Volume      float64 `json:"volume"` // 256 = 100%
	Time        float64 `json:"time"`
	Length      float64 `json:"length"`
	Information struct {
		Category struct {
			Meta struct {
				Title    string `json:"title"`
				Artist   string `json:"artist"`
				Filename string `json:"filename"`
				NowPlay  string `json:"now_playing"`
			} `json:"meta"`
		} `json:"category"`
	} `json:"information"`
}

func (v *vlc) Run(ctx context.Context, env *Env) error {
	var cfg struct {
		URL         string `json:"url"`
		IntervalSec int    `json:"intervalSec"`
	}
	if err := settings(env, &cfg); err != nil {
		return fail(env, "%v", err)
	}
	if cfg.URL == "" {
		cfg.URL = "http://127.0.0.1:8080"
	}
	if cfg.IntervalSec < 1 {
		cfg.IntervalSec = 2
	}
	pw := env.Secrets["password"]
	v.mu.Lock()
	v.api = newJSONAPI(addrURL(cfg.URL, 8080), &http.Client{Timeout: 5 * time.Second}, func(r *http.Request) { r.SetBasicAuth("", pw) })
	v.mu.Unlock()
	return v.p.loop(ctx, env, time.Duration(cfg.IntervalSec)*time.Second, func(ctx context.Context) (map[string]any, error) {
		st, err := v.status(ctx, "")
		if err != nil {
			if strings.Contains(err.Error(), "connection refused") {
				return playerVars(false, "", "", 0, 0, 0), nil // VLC isn't open: not an error
			}
			return nil, err
		}
		m := st.Information.Category.Meta
		title := m.Title
		if title == "" {
			title = m.NowPlay
		}
		if title == "" {
			title = m.Filename
		}
		if m.Artist != "" && title != "" {
			title = m.Artist + " – " + title
		}
		v.mu.Lock()
		v.vol = st.Volume * 100 / 256
		v.mu.Unlock()
		return playerVars(true, st.State, title, st.Volume*100/256, st.Time, st.Length), nil
	})
}

func (v *vlc) status(ctx context.Context, query string) (vlcStatus, error) {
	var st vlcStatus
	v.mu.Lock()
	api := v.api
	v.mu.Unlock()
	if api == nil {
		return st, errors.New("not ready yet")
	}
	err := api.do(ctx, "GET", "/requests/status.json"+query, nil, &st)
	if statusCode(err) == 401 {
		return st, errors.New("VLC refused the password")
	}
	return st, err
}

func (v *vlc) Act(ctx context.Context, action string, raw json.RawMessage) error {
	var q string
	switch action {
	case "playpause":
		q = "pl_pause"
	case "next":
		q = "pl_next"
	case "previous":
		q = "pl_previous"
	case "stop":
		q = "pl_stop"
	case "volume":
		v.mu.Lock()
		cur := int(v.vol + 0.5)
		v.mu.Unlock()
		n, err := relative(params(raw)["value"], cur)
		if err != nil {
			return err
		}
		q = "volume&val=" + url.QueryEscape(fmt.Sprint(clampInt(n, 0, 125)*256/100))
	default:
		return ErrUnknownAction
	}
	_, err := v.status(ctx, "?command="+q)
	v.p.Kick()
	return err
}

// ---------- mpv ----------

type mpv struct {
	p      poller
	mu     sync.Mutex
	socket string
	vol    float64
	reqID  atomic.Int64
}

func (m *mpv) Run(ctx context.Context, env *Env) error {
	var cfg struct {
		Socket      string `json:"socket"`
		IntervalSec int    `json:"intervalSec"`
	}
	if err := settings(env, &cfg); err != nil {
		return fail(env, "%v", err)
	}
	if runtime.GOOS == "windows" {
		return fail(env, "mpv control works on macOS and Linux only for now")
	}
	if cfg.Socket == "" {
		cfg.Socket = "/tmp/mpvsocket"
	}
	if cfg.IntervalSec < 1 {
		cfg.IntervalSec = 2
	}
	m.mu.Lock()
	m.socket = cfg.Socket
	m.mu.Unlock()
	return m.p.loop(ctx, env, time.Duration(cfg.IntervalSec)*time.Second, func(ctx context.Context) (map[string]any, error) {
		props, err := m.get(ctx, "pause", "media-title", "volume", "time-pos", "duration", "idle-active")
		if err != nil {
			return playerVars(false, "", "", 0, 0, 0), nil // mpv isn't open
		}
		f := func(k string) float64 { x, _ := props[k].(float64); return x }
		state := "playing"
		if p, _ := props["pause"].(bool); p {
			state = "paused"
		}
		if idle, _ := props["idle-active"].(bool); idle {
			state = "stopped"
		}
		title, _ := props["media-title"].(string)
		m.mu.Lock()
		m.vol = f("volume")
		m.mu.Unlock()
		return playerVars(true, state, title, f("volume"), f("time-pos"), f("duration")), nil
	})
}

// call sends commands over one connection and returns their answers in order.
func (m *mpv) call(ctx context.Context, cmds ...[]any) ([]json.RawMessage, error) {
	m.mu.Lock()
	sock := m.socket
	m.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", sock)
	if err != nil {
		return nil, shortNetErr(err)
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		conn.SetDeadline(dl)
	}
	ids := make([]int64, len(cmds))
	for i, c := range cmds {
		ids[i] = m.reqID.Add(1)
		b, _ := json.Marshal(map[string]any{"command": c, "request_id": ids[i]})
		if _, err := conn.Write(append(b, '\n')); err != nil {
			return nil, err
		}
	}
	out := make([]json.RawMessage, len(cmds))
	got := 0
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for got < len(cmds) && sc.Scan() {
		var r struct {
			RequestID int64           `json:"request_id"`
			Error     string          `json:"error"`
			Data      json.RawMessage `json:"data"`
			Event     string          `json:"event"`
		}
		if json.Unmarshal(sc.Bytes(), &r) != nil || r.Event != "" {
			continue // events are interleaved with answers
		}
		for i, id := range ids {
			if id == r.RequestID {
				if r.Error == "success" {
					out[i] = r.Data
				}
				got++
			}
		}
	}
	if got < len(cmds) {
		if err := sc.Err(); err != nil {
			return nil, err
		}
		return nil, errors.New("mpv didn't answer")
	}
	return out, nil
}

func (m *mpv) get(ctx context.Context, names ...string) (map[string]any, error) {
	cmds := make([][]any, len(names))
	for i, n := range names {
		cmds[i] = []any{"get_property", n}
	}
	res, err := m.call(ctx, cmds...)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	for i, n := range names {
		var v any
		if res[i] != nil && json.Unmarshal(res[i], &v) == nil {
			out[n] = v
		}
	}
	return out, nil
}

func (m *mpv) Act(ctx context.Context, action string, raw json.RawMessage) error {
	var cmd []any
	switch action {
	case "playpause":
		cmd = []any{"cycle", "pause"}
	case "next":
		cmd = []any{"playlist-next"}
	case "previous":
		cmd = []any{"playlist-prev"}
	case "stop":
		cmd = []any{"stop"}
	case "volume":
		m.mu.Lock()
		cur := int(m.vol + 0.5)
		m.mu.Unlock()
		n, err := relative(params(raw)["value"], cur)
		if err != nil {
			return err
		}
		cmd = []any{"set_property", "volume", clampInt(n, 0, 130)}
	default:
		return ErrUnknownAction
	}
	if _, err := m.call(ctx, cmd); err != nil {
		return fmt.Errorf("mpv: %w", err)
	}
	m.p.Kick()
	return nil
}
