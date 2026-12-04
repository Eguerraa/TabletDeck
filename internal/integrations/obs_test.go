package integrations

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestOBSAuthVector(t *testing.T) {
	// Same algorithm as the protocol doc: base64(sha256(base64(sha256(pw+salt)) + challenge)).
	got := obsAuth("supersecretpassword", "lM1GncleQOaCu9lT1yeUZhFYnqhsLLP1G5lAGo3ixaI=", "+IxH4CnCiqpX1rM9scsNynZzbOe4KhDeYcTNS3PDaeY=")
	if want := "1Ct943GAT+6YQUUX47Ia/ncufilbe6+oD6lY+5kaCu4="; got != want {
		t.Fatalf("auth string %q, want %q (protocol doc example)", got, want)
	}
}

func fakeOBS(t *testing.T, password string, reqs chan map[string]any) *httptest.Server {
	const salt, challenge = "c2FsdA==", "Y2hhbGxlbmdl"
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		ctx := r.Context()
		send := func(op int, d any) {
			b, _ := json.Marshal(map[string]any{"op": op, "d": d})
			_ = c.Write(ctx, websocket.MessageText, b)
		}
		send(0, map[string]any{"obsWebSocketVersion": "5.5.0", "rpcVersion": 1, "authentication": map[string]any{"salt": salt, "challenge": challenge}})
		_, b, err := c.Read(ctx)
		if err != nil {
			return
		}
		var m struct {
			Op int `json:"op"`
			D  struct {
				Auth string `json:"authentication"`
				Subs int    `json:"eventSubscriptions"`
			} `json:"d"`
		}
		_ = json.Unmarshal(b, &m)
		if m.Op != 1 || m.D.Auth != obsAuth(password, salt, challenge) {
			c.Close(4009, "Authentication failed.")
			return
		}
		send(2, map[string]any{"negotiatedRpcVersion": 1})
		state := map[string]any{"scene": "Camera", "stream": false}
		for {
			_, b, err := c.Read(ctx)
			if err != nil {
				return
			}
			var req struct {
				Op int `json:"op"`
				D  struct {
					Type string         `json:"requestType"`
					ID   string         `json:"requestId"`
					Data map[string]any `json:"requestData"`
				} `json:"d"`
			}
			_ = json.Unmarshal(b, &req)
			reply := func(ok bool, data any) {
				send(7, map[string]any{"requestType": req.D.Type, "requestId": req.D.ID,
					"requestStatus": map[string]any{"result": ok, "code": map[bool]int{true: 100, false: 600}[ok], "comment": "No source was found"}, "responseData": data})
			}
			switch req.D.Type {
			case "GetCurrentProgramScene":
				reply(true, map[string]any{"currentProgramSceneName": state["scene"], "sceneName": state["scene"]})
			case "GetStreamStatus", "GetRecordStatus", "GetVirtualCamStatus":
				reply(true, map[string]any{"outputActive": false})
			case "GetInputMute":
				reply(true, map[string]any{"inputMuted": true})
			case "SetCurrentProgramScene":
				reqs <- map[string]any{"type": req.D.Type, "scene": req.D.Data["sceneName"]}
				reply(true, nil)
				send(5, map[string]any{"eventType": "CurrentProgramSceneChanged", "eventIntent": 4, "eventData": map[string]any{"sceneName": req.D.Data["sceneName"]}})
			case "ToggleStream":
				reqs <- map[string]any{"type": req.D.Type}
				reply(true, map[string]any{"outputActive": true})
				send(5, map[string]any{"eventType": "StreamStateChanged", "eventIntent": 64, "eventData": map[string]any{"outputActive": true, "outputState": "OBS_WEBSOCKET_OUTPUT_STARTED"}})
			case "ToggleInputMute":
				reqs <- map[string]any{"type": req.D.Type}
				reply(false, nil)
			}
		}
	}))
}

func TestOBS(t *testing.T) {
	reqs := make(chan map[string]any, 4)
	srv := fakeOBS(t, "pw", reqs)
	defer srv.Close()
	url := "ws" + srv.URL[len("http"):]

	var mu sync.Mutex
	var last map[string]any
	env := &Env{
		ID: "obs", Settings: json.RawMessage(`{"url":"` + url + `","inputs":[{"name":"Mic/Aux"}]}`), Secrets: map[string]string{"password": "pw"},
		SetVars: func(v map[string]any) { mu.Lock(); last = v; mu.Unlock() }, Logf: func(string, ...any) {}, SetError: func(error) {},
	}
	o := &obs{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go o.Run(ctx, env)
	time.Sleep(200 * time.Millisecond)

	mu.Lock()
	if last["scene"] != "Camera" || last["streaming"] != false || last["mute.mic-aux"] != true {
		t.Errorf("initial vars: %v", last)
	}
	mu.Unlock()

	if err := o.Act(ctx, "scene", json.RawMessage(`{"scene":"Screen"}`)); err != nil {
		t.Fatal(err)
	}
	if r := <-reqs; r["scene"] != "Screen" {
		t.Errorf("scene request: %v", r)
	}
	if err := o.Act(ctx, "stream", nil); err != nil {
		t.Fatal(err)
	}
	<-reqs
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	if last["scene"] != "Screen" || last["streaming"] != true {
		t.Errorf("after events: %v", last)
	}
	mu.Unlock()
	if err := o.Act(ctx, "mute", json.RawMessage(`{"input":"Nope"}`)); err == nil {
		t.Error("failed request should return an error")
	}
}

func TestOBSWrongPassword(t *testing.T) {
	srv := fakeOBS(t, "pw", make(chan map[string]any, 1))
	defer srv.Close()
	errs := make(chan error, 4)
	env := &Env{ID: "obs", Settings: json.RawMessage(`{"url":"ws` + srv.URL[4:] + `"}`), Secrets: map[string]string{"password": "nope"},
		SetVars: func(map[string]any) {}, Logf: func(string, ...any) {}, SetError: func(err error) { errs <- err }}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	go (&obs{}).Run(ctx, env)
	select {
	case err := <-errs:
		if err == nil || !contains(err.Error(), "refused the password") {
			t.Errorf("error: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("expected a password error")
	}
}
