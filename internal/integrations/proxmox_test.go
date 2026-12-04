package integrations

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestProxmox(t *testing.T) {
	var mu sync.Mutex
	var posts []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "PVEAPIToken=deck@pve!tab=s3cret" {
			w.WriteHeader(401)
			return
		}
		switch {
		case r.Method == "GET" && r.URL.Path == "/api2/json/nodes":
			w.Write([]byte(`{"data":[{"node":"pve1","status":"online","cpu":0.123,"mem":4e9,"maxmem":16e9}]}`))
		case r.Method == "GET" && r.URL.Path == "/api2/json/cluster/resources":
			w.Write([]byte(`{"data":[{"vmid":101,"name":"home-assistant","node":"pve1","type":"qemu","status":"running","cpu":0.05},
			                         {"vmid":200,"name":"pihole","node":"pve1","type":"lxc","status":"stopped","cpu":0}]}`))
		case r.Method == "POST":
			mu.Lock()
			posts = append(posts, r.URL.Path)
			mu.Unlock()
			w.Write([]byte(`{"data":"UPID:pve1:..."}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	sum := sha256.Sum256(srv.Certificate().Raw)
	fp := colonHex(sum[:])

	run := func(fingerprint, secret string) (*proxmox, chan map[string]any, chan error, context.CancelFunc) {
		vars := make(chan map[string]any, 8)
		errs := make(chan error, 8)
		settings, _ := json.Marshal(map[string]any{"url": srv.URL, "tokenId": "deck@pve!tab", "fingerprint": fingerprint})
		env := &Env{ID: "pve", Settings: settings, Secrets: map[string]string{"secret": secret},
			SetVars: func(v map[string]any) { vars <- v }, Logf: func(string, ...any) {}, SetError: func(err error) { errs <- err }}
		p := &proxmox{}
		ctx, cancel := context.WithCancel(context.Background())
		go p.Run(ctx, env)
		return p, vars, errs, cancel
	}

	// Pinned fingerprint: works.
	p, vars, errs, cancel := run(fp, "s3cret")
	select {
	case v := <-vars:
		if v["node.pve1.cpu"] != 12.3 || v["node.pve1.mem"] != 25.0 || v["vm.home-assistant.running"] != true || v["vm.pihole.status"] != "stopped" || v["running"] != 1.0 {
			t.Errorf("vars: %v", v)
		}
	case err := <-errs:
		t.Fatalf("error: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("no vars")
	}
	if err := p.Act(context.Background(), "start", json.RawMessage(`{"guest":"pihole"}`)); err != nil {
		t.Fatal(err)
	}
	if err := p.Act(context.Background(), "reboot", json.RawMessage(`{"guest":"101"}`)); err != nil {
		t.Fatal(err)
	}
	if err := p.Act(context.Background(), "start", json.RawMessage(`{"guest":"nope"}`)); err == nil {
		t.Error("unknown guest should fail")
	}
	mu.Lock()
	if strings.Join(posts, ",") != "/api2/json/nodes/pve1/lxc/200/status/start,/api2/json/nodes/pve1/qemu/101/status/reboot" {
		t.Errorf("posts: %v", posts)
	}
	mu.Unlock()
	cancel()

	// No fingerprint: the error tells you which one to paste.
	_, _, errs, cancel = run("", "s3cret")
	select {
	case err := <-errs:
		if err == nil || !strings.Contains(err.Error(), fp) {
			t.Errorf("expected fingerprint hint, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no error")
	}
	cancel()

	// Wrong fingerprint: refused.
	_, _, errs, cancel = run("AA:BB", "s3cret")
	if err := <-errs; err == nil {
		t.Error("wrong pin must fail")
	}
	cancel()

	// Wrong token.
	_, _, errs, cancel = run(fp, "nope")
	if err := <-errs; err == nil || !strings.Contains(err.Error(), "refused the API token") {
		t.Errorf("token error: %v", err)
	}
	cancel()
}
