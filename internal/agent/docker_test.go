package agent

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// fakeDocker serves the two Engine API calls the agent uses on a Unix socket.
func fakeDocker(t *testing.T) (string, *[]string) {
	dir, err := os.MkdirTemp("/tmp", "td") // short path: Unix socket paths are limited to ~104 bytes
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	calls := &[]string{}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		*calls = append(*calls, r.Method+" "+r.URL.Path)
		mu.Unlock()
		switch {
		case r.Method == "GET" && r.URL.Path == "/containers/json":
			w.Write([]byte(`[{"Names":["/plex"],"Image":"plexinc/pms-docker","State":"running","Status":"Up 3 hours"},
			                 {"Names":["/backup"],"Image":"restic","State":"exited","Status":"Exited (0) 2 days ago"}]`))
		case r.Method == "POST" && r.URL.Path == "/containers/plex/restart":
			w.WriteHeader(204)
		case r.Method == "POST" && r.URL.Path == "/containers/plex/start":
			w.WriteHeader(304)
		case r.Method == "POST" && strings.HasPrefix(r.URL.Path, "/containers/nope/"):
			w.WriteHeader(404)
			w.Write([]byte(`{"message":"No such container: nope"}`))
		default:
			w.WriteHeader(500)
			w.Write([]byte(`{"message":"boom"}`))
		}
	})}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return sock, calls
}

func TestDocker(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Docker actions use a Unix socket; not on Windows agents yet (#76)")
	}
	sock, calls := fakeDocker(t)
	d := &Docker{socket: sock}
	ctx := context.Background()

	list, err := d.List(ctx)
	if err != nil || len(list) != 2 || list[0].Name != "plex" || list[0].State != "running" || list[1].State != "exited" {
		t.Fatalf("list: %v %v", list, err)
	}
	if err := d.Act(ctx, "restart", "plex"); err != nil {
		t.Errorf("restart: %v", err)
	}
	if err := d.Act(ctx, "start", "plex"); err != nil {
		t.Errorf("start of a running container (304) should be fine: %v", err)
	}
	if err := d.Act(ctx, "stop", "nope"); err == nil || !strings.Contains(err.Error(), "no container") {
		t.Errorf("missing container: %v", err)
	}
	if err := d.Act(ctx, "rm", "plex"); err == nil {
		t.Error("only start/stop/restart are allowed")
	}
	if err := d.Act(ctx, "stop", "../../images/x"); err == nil {
		t.Error("container names with slashes must be refused")
	}
	if got := strings.Join(*calls, ","); !strings.Contains(got, "POST /containers/plex/restart") || strings.Contains(got, "images") {
		t.Errorf("calls: %s", got)
	}

	// No socket: no containers, no error.
	none := &Docker{socket: "/nonexistent/docker.sock"}
	if l, err := none.List(ctx); l != nil || err != nil {
		t.Errorf("no docker: %v %v", l, err)
	}
}
