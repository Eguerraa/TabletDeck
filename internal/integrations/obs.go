package integrations

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
)

// OBS Studio through obs-websocket v5 (built into OBS 28+):
// https://github.com/obsproject/obs-websocket/blob/master/docs/generated/protocol.md
func init() {
	register(Spec{
		Type:        "obs",
		Name:        "OBS Studio",
		Description: "Switch scenes, start and stop streaming or recording, mute inputs, virtual camera, replay buffer. In OBS: Tools → WebSocket Server Settings → enable it and copy the password.",
		Settings: []Field{
			{Key: "url", Label: "OBS WebSocket address", Type: "string", Placeholder: "ws://127.0.0.1:4455"},
			{Key: "password", Label: "Server password", Type: "secret"},
			{Key: "inputs", Label: "Audio inputs to show mute state for", Type: "list", Fields: []Field{
				{Key: "name", Label: "Input name in OBS", Type: "string", Placeholder: "Mic/Aux", Required: true},
			}},
		},
		Actions: []ActionSpec{
			{Name: "scene", Label: "Switch scene", Params: []Field{{Key: "scene", Label: "Scene name", Type: "string", Placeholder: "Camera", Required: true}}},
			{Name: "stream", Label: "Start/stop streaming"},
			{Name: "record", Label: "Start/stop recording"},
			{Name: "virtualcam", Label: "Virtual camera on/off"},
			{Name: "replay", Label: "Save replay"},
			{Name: "mute", Label: "Mute/unmute an input", Params: []Field{{Key: "input", Label: "Input", Type: "select", OptionsFrom: "inputs.name", Required: true}}},
		},
		Variables: []string{"scene", "streaming", "recording", "virtualcam", "mute.<input>"},
		New:       func() Integration { return &obs{} },
	})
}

const (
	obsHello      = 0
	obsIdentify   = 1
	obsIdentified = 2
	obsEvent      = 5
	obsRequest    = 6
	obsResponse   = 7
	// Event subscriptions: Scenes (1<<2) | Inputs (1<<3) | Outputs (1<<6)
	obsEventMask = 1<<2 | 1<<3 | 1<<6
)

type obsMsg struct {
	Op int             `json:"op"`
	D  json.RawMessage `json:"d"`
}

type obs struct {
	mu     sync.Mutex
	conn   *wsConn
	env    *Env
	inputs map[string]bool
	vals   map[string]any
}

// obsAuth computes base64(sha256(base64(sha256(password + salt)) + challenge)).
func obsAuth(password, salt, challenge string) string {
	s1 := sha256.Sum256([]byte(password + salt))
	secret := base64.StdEncoding.EncodeToString(s1[:])
	s2 := sha256.Sum256([]byte(secret + challenge))
	return base64.StdEncoding.EncodeToString(s2[:])
}

func (o *obs) Run(ctx context.Context, env *Env) error {
	var cfg struct {
		URL    string `json:"url"`
		Inputs []struct {
			Name string `json:"name"`
		} `json:"inputs"`
	}
	_ = json.Unmarshal(env.Settings, &cfg)
	url := strings.TrimSpace(cfg.URL)
	if url == "" {
		url = "ws://127.0.0.1:4455"
	}
	if !strings.HasPrefix(url, "ws://") && !strings.HasPrefix(url, "wss://") {
		err := errors.New("the address must start with ws:// or wss://")
		env.SetError(err)
		return err
	}
	inputs := map[string]bool{}
	for _, in := range cfg.Inputs {
		if n := strings.TrimSpace(in.Name); n != "" {
			inputs[n] = true
		}
	}
	o.mu.Lock()
	o.env, o.inputs, o.vals = env, inputs, map[string]any{}
	o.mu.Unlock()
	return reconnect(ctx, env, func(ctx context.Context) error { return o.session(ctx, url, env.Secrets["password"]) })
}

func (o *obs) session(ctx context.Context, url, password string) error {
	c, err := dialWS(ctx, url)
	if err != nil {
		return err
	}
	defer c.close()

	b, err := c.read(ctx)
	if err != nil {
		return err
	}
	var m obsMsg
	var hello struct {
		RPCVersion     int `json:"rpcVersion"`
		Authentication *struct {
			Challenge string `json:"challenge"`
			Salt      string `json:"salt"`
		} `json:"authentication"`
	}
	if json.Unmarshal(b, &m) != nil || m.Op != obsHello || json.Unmarshal(m.D, &hello) != nil {
		return fmt.Errorf("unexpected first message from OBS: %s", b)
	}
	identify := map[string]any{"rpcVersion": 1, "eventSubscriptions": obsEventMask}
	if hello.Authentication != nil {
		if password == "" {
			return errors.New("OBS asks for a password; set it in the integration")
		}
		identify["authentication"] = obsAuth(password, hello.Authentication.Salt, hello.Authentication.Challenge)
	}
	if err := c.send(ctx, obsMsg{Op: obsIdentify, D: mustJSON(identify)}); err != nil {
		return err
	}
	b, err = c.read(ctx)
	if err != nil {
		// OBS closes with code 4009 on a wrong password.
		if strings.Contains(err.Error(), "4009") {
			return errors.New("OBS refused the password")
		}
		return err
	}
	if json.Unmarshal(b, &m) != nil || m.Op != obsIdentified {
		return fmt.Errorf("OBS did not accept the connection: %s", b)
	}

	go c.loop(ctx, func(b json.RawMessage) string {
		var m obsMsg
		var d struct {
			RequestID string `json:"requestId"`
		}
		if json.Unmarshal(b, &m) == nil && m.Op == obsResponse && json.Unmarshal(m.D, &d) == nil {
			return d.RequestID
		}
		return ""
	})
	o.mu.Lock()
	o.conn = c
	o.mu.Unlock()
	defer func() { o.mu.Lock(); o.conn = nil; o.mu.Unlock() }()

	// Initial state.
	set := func(k string, v any) { o.mu.Lock(); o.vals[k] = v; o.mu.Unlock() }
	if r, err := o.request(ctx, c, "GetCurrentProgramScene", nil); err == nil {
		var d struct {
			Name    string `json:"currentProgramSceneName"`
			NewName string `json:"sceneName"`
		}
		_ = json.Unmarshal(r, &d)
		set("scene", firstNonEmpty(d.NewName, d.Name))
	}
	for k, req := range map[string]string{"streaming": "GetStreamStatus", "recording": "GetRecordStatus", "virtualcam": "GetVirtualCamStatus"} {
		if r, err := o.request(ctx, c, req, nil); err == nil {
			var d struct {
				Active bool `json:"outputActive"`
			}
			_ = json.Unmarshal(r, &d)
			set(k, d.Active)
		}
	}
	o.mu.Lock()
	names := make([]string, 0, len(o.inputs))
	for n := range o.inputs {
		names = append(names, n)
	}
	o.mu.Unlock()
	for _, n := range names {
		if r, err := o.request(ctx, c, "GetInputMute", map[string]any{"inputName": n}); err == nil {
			var d struct {
				Muted bool `json:"inputMuted"`
			}
			_ = json.Unmarshal(r, &d)
			set("mute."+varName(n), d.Muted)
		}
	}
	o.publish()
	o.env.SetError(nil)
	o.env.Logf("connected")

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-c.done:
			return c.err
		case b := <-c.events:
			var m obsMsg
			var ev struct {
				Type string `json:"eventType"`
				Data struct {
					SceneName    string `json:"sceneName"`
					OutputActive *bool  `json:"outputActive"`
					InputName    string `json:"inputName"`
					InputMuted   *bool  `json:"inputMuted"`
				} `json:"eventData"`
			}
			if json.Unmarshal(b, &m) != nil || m.Op != obsEvent || json.Unmarshal(m.D, &ev) != nil {
				continue
			}
			d := ev.Data
			switch ev.Type {
			case "CurrentProgramSceneChanged":
				set("scene", d.SceneName)
			case "StreamStateChanged":
				if d.OutputActive != nil {
					set("streaming", *d.OutputActive)
				}
			case "RecordStateChanged":
				if d.OutputActive != nil {
					set("recording", *d.OutputActive)
				}
			case "VirtualcamStateChanged":
				if d.OutputActive != nil {
					set("virtualcam", *d.OutputActive)
				}
			case "InputMuteStateChanged":
				o.mu.Lock()
				watched := o.inputs[d.InputName]
				o.mu.Unlock()
				if watched && d.InputMuted != nil {
					set("mute."+varName(d.InputName), *d.InputMuted)
				}
			default:
				continue
			}
			o.publish()
		}
	}
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func mustJSON(v any) json.RawMessage { b, _ := json.Marshal(v); return b }

func (o *obs) request(ctx context.Context, c *wsConn, typ string, data map[string]any) (json.RawMessage, error) {
	id := "td" + strconv.FormatInt(c.seq.Add(1), 10)
	d := map[string]any{"requestType": typ, "requestId": id}
	if data != nil {
		d["requestData"] = data
	}
	b, err := c.request(ctx, id, obsMsg{Op: obsRequest, D: mustJSON(d)})
	if err != nil {
		return nil, err
	}
	var m obsMsg
	var r struct {
		Status struct {
			Result  bool   `json:"result"`
			Code    int    `json:"code"`
			Comment string `json:"comment"`
		} `json:"requestStatus"`
		Data json.RawMessage `json:"responseData"`
	}
	if json.Unmarshal(b, &m) != nil || json.Unmarshal(m.D, &r) != nil {
		return nil, errors.New("bad response from OBS")
	}
	if !r.Status.Result {
		return nil, fmt.Errorf("OBS: %s (code %d)", r.Status.Comment, r.Status.Code)
	}
	return r.Data, nil
}

func (o *obs) publish() {
	o.mu.Lock()
	out := make(map[string]any, len(o.vals))
	for k, v := range o.vals {
		out[k] = v
	}
	env := o.env
	o.mu.Unlock()
	env.SetVars(out)
}

func (o *obs) Act(ctx context.Context, action string, params json.RawMessage) error {
	var p struct {
		Scene string `json:"scene"`
		Input string `json:"input"`
	}
	_ = json.Unmarshal(params, &p)
	o.mu.Lock()
	c := o.conn
	o.mu.Unlock()
	if c == nil {
		return errors.New("not connected to OBS")
	}
	var err error
	switch action {
	case "scene":
		if p.Scene == "" {
			return errors.New("choose a scene")
		}
		_, err = o.request(ctx, c, "SetCurrentProgramScene", map[string]any{"sceneName": p.Scene})
	case "stream":
		_, err = o.request(ctx, c, "ToggleStream", nil)
	case "record":
		_, err = o.request(ctx, c, "ToggleRecord", nil)
	case "virtualcam":
		_, err = o.request(ctx, c, "ToggleVirtualCam", nil)
	case "replay":
		_, err = o.request(ctx, c, "SaveReplayBuffer", nil)
	case "mute":
		if p.Input == "" {
			return errors.New("choose an input")
		}
		_, err = o.request(ctx, c, "ToggleInputMute", map[string]any{"inputName": p.Input})
	default:
		return ErrUnknownAction
	}
	return err
}
