package integrations

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Names that become the same variable are refused when saving (#68).
func TestCheckSettingsRejectsClashingNames(t *testing.T) {
	ok := json.RawMessage(`{"targets":[{"name":"NAS","address":"10.0.0.5:22"},{"name":"Router","address":"10.0.0.1:80"}]}`)
	if err := CheckSettings("checks", ok); err != nil {
		t.Fatalf("distinct names: %v", err)
	}
	dup := json.RawMessage(`{"targets":[{"name":"My NAS","address":"10.0.0.5:22"},{"name":"my-nas","address":"10.0.0.6:22"}]}`)
	err := CheckSettings("checks", dup)
	if err == nil || !strings.Contains(err.Error(), `"My NAS"`) || !strings.Contains(err.Error(), `"my-nas"`) {
		t.Fatalf("clashing names: %v", err)
	}
	if err := CheckSettings("checks", json.RawMessage(`{"targets":[{"name":"!!","address":"x:1"}]}`)); err == nil {
		t.Fatal("a name with no letter or digit should be refused")
	}
	if err := CheckSettings("checks", nil); err != nil {
		t.Fatalf("no settings: %v", err)
	}
	if err := CheckSettings("no-such-type", dup); err != nil {
		t.Fatalf("unknown type: %v", err)
	}
}

// A config edited by hand still runs: the first of two clashing targets is checked, and the
// integration shows why the other isn't.
func TestCheckNamesKeepsTheFirst(t *testing.T) {
	got, err := checkNames([]checkTarget{{Name: "NAS"}, {Name: "nas"}, {Name: "Router"}})
	if err == nil || len(got) != 2 || got[0].Name != "NAS" || got[1].Name != "Router" {
		t.Fatalf("got %v, %v", got, err)
	}
}

// A failed probe says why (#68).
func TestProbeSaysWhyItIsDown(t *testing.T) {
	ctx := context.Background()

	// A closed TCP port.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := l.Addr().String()
	l.Close()
	if r := probe(ctx, closed); r["up"] != false || !strings.Contains(r["error"].(string), "refused") || strings.Contains(r["error"].(string), closed) {
		t.Errorf("closed port: %v", r)
	}

	// An open one.
	l, err = net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if r := probe(ctx, l.Addr().String()); r["up"] != true || r["error"] != "" {
		t.Errorf("open port: %v", r)
	}

	// No port.
	if r := probe(ctx, "nas.example"); r["up"] != false || !strings.HasPrefix(r["error"].(string), "bad address") {
		t.Errorf("no port: %v", r)
	}

	// A web server that answers with an error, and one that works.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/broken" {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer srv.Close()
	if r := probe(ctx, srv.URL+"/broken"); r["up"] != false || r["error"] != "HTTP 503" {
		t.Errorf("HTTP 503: %v", r)
	}
	if r := probe(ctx, srv.URL); r["up"] != true || r["error"] != "" {
		t.Errorf("HTTP 200: %v", r)
	}
	url := srv.URL
	srv.Close()
	if r := probe(ctx, url); r["up"] != false || !strings.Contains(r["error"].(string), "refused") || strings.Contains(r["error"].(string), "127.0.0.1") {
		t.Errorf("web server gone: %v", r)
	}
}
