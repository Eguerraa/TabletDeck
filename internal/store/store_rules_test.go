package store

import (
	"crypto/x509"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
)

// state.json holds hashes only, readable by this user only, and survives a restart.
func TestStateFileKeepsHashesOnly(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	d, tok, err := s.AddDevice("kitchen tablet")
	if err != nil {
		t.Fatal(err)
	}
	next, _ := auth(t, s, tok)
	a, key, err := s.AddAgent("desk")
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{tok, next, key} {
		if strings.Contains(string(b), secret) {
			t.Fatal("state.json has a token in it")
		}
	}
	if !strings.Contains(string(b), Hash(key)) {
		t.Error("state.json doesn't have the agent key's hash")
	}
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(filepath.Join(dir, "state.json")); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("state.json: %v %v, want mode 0600", fi, err)
		}
		if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o700 {
			t.Errorf("data folder: %v %v, want mode 0700", fi, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "state.json.tmp")); !os.IsNotExist(err) {
		t.Error("the temporary file was left behind")
	}

	s2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if ds := s2.Devices(); len(ds) != 1 || ds[0].ID != d.ID || ds[0].Name != "kitchen tablet" || ds[0].LastIP != "10.0.0.2" {
		t.Errorf("devices after reopening: %+v", ds)
	}
	if _, ok := s2.CheckAgent(a.ID, key); !ok {
		t.Error("agent key refused after reopening")
	}
}

func TestOpenRefusesABrokenStateFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{"devices": [`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); err == nil {
		t.Fatal("opened a truncated state.json")
	}
}

func TestAuthDeviceRecordsWhereAndWhen(t *testing.T) {
	s := openTemp(t)
	_, tok, _ := s.AddDevice("tablet")
	d, next, ok, expired := s.AuthDevice(tok, "192.168.1.20")
	if !ok || expired || next == "" {
		t.Fatalf("ok=%v expired=%v next=%q", ok, expired, next)
	}
	if d.LastIP != "192.168.1.20" || time.Since(d.LastSeen) > time.Minute || d.TokenSeq != 1 {
		t.Errorf("device after auth: ip %q, seen %v, seq %d", d.LastIP, d.LastSeen, d.TokenSeq)
	}
	if _, _, ok, expired := s.AuthDevice("made-up", "192.168.1.20"); ok || expired {
		t.Error("an unknown token was accepted or reported as expired")
	}
}

// At most maxPending tokens wait to be used: sending more drops the oldest.
func TestPendingTokensAreBounded(t *testing.T) {
	s := openTemp(t)
	d, _, _ := s.AddDevice("tablet")
	var sent []string
	for i := 1; i <= maxPending+2; i++ {
		tok, seq := s.NewDeviceToken(d.ID)
		if seq != i {
			t.Fatalf("token %d numbered %d", i, seq)
		}
		sent = append(sent, tok)
	}
	if _, ok := auth(t, s, sent[0]); ok {
		t.Error("the oldest token still worked after more than maxPending were sent")
	}
	if _, ok := auth(t, s, sent[1]); ok {
		t.Error("the second oldest token still worked after more than maxPending were sent")
	}
	if _, ok := auth(t, s, sent[2]); !ok {
		t.Error("the oldest token kept was refused")
	}
}

func TestRemoveDevice(t *testing.T) {
	s := openTemp(t)
	d, tok, _ := s.AddDevice("tablet")
	_, other, _ := s.AddDevice("other")
	if s.RemoveDevice("nope") {
		t.Error("removed a device that doesn't exist")
	}
	if !s.RemoveDevice(d.ID) {
		t.Fatal("RemoveDevice failed")
	}
	if _, ok := auth(t, s, tok); ok {
		t.Error("a removed device's token still works")
	}
	if _, ok := auth(t, s, other); !ok {
		t.Error("removing one device stopped another")
	}
	if tok, _ := s.NewDeviceToken(d.ID); tok != "" {
		t.Error("a removed device got a new token")
	}
}

// If state.json can't be written, the tablet keeps its token and nothing changes.
func TestAuthDeviceWhenSavingFails(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("folder permissions work differently on Windows")
	}
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, tok, _ := s.AddDevice("tablet")
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o700)
	if f, err := os.Create(filepath.Join(dir, "probe")); err == nil {
		f.Close()
		t.Skip("running as a user that can write to a read-only folder")
	}
	d, next, ok, _ := s.AuthDevice(tok, "10.0.0.2")
	if !ok || next != tok || d.TokenSeq != 0 {
		t.Fatalf("ok=%v sameToken=%v seq=%d; want the old token back, numbered 0", ok, next == tok, d.TokenSeq)
	}
	if nt, _ := s.NewDeviceToken(d.ID); nt != "" {
		t.Error("a new token was handed out that couldn't be saved")
	}
	os.Chmod(dir, 0o700)
	if _, ok := auth(t, s, tok); !ok {
		t.Error("the token stopped working after a failed save")
	}
}

func TestAgents(t *testing.T) {
	s := openTemp(t)
	a, key, err := s.AddAgent("desk")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AddAgent("desk"); err == nil {
		t.Error("two agents with the same name")
	}
	b, keyB, _ := s.AddAgent("laptop")

	if got, ok := s.CheckAgent(a.ID, key); !ok || got.Name != "desk" || time.Since(got.LastSeen) > time.Minute {
		t.Errorf("CheckAgent: %+v %v", got, ok)
	}
	for _, c := range []struct{ id, key string }{{a.ID, keyB}, {b.ID, key}, {a.ID, ""}, {"", key}, {"nope", key}} {
		if _, ok := s.CheckAgent(c.id, c.key); ok {
			t.Errorf("CheckAgent(%q, %q...) accepted", c.id, c.key[:min(4, len(c.key))])
		}
	}

	s.SetAgentOS(a.ID, "darwin")
	s.SetAgentOS("nope", "windows")
	list := s.Agents()
	if len(list) != 2 || list[0].OS != "darwin" || list[1].OS != "" {
		t.Errorf("agents: %+v", list)
	}
	list[0].Name = "changed"
	if s.Agents()[0].Name != "desk" {
		t.Error("Agents() returned the store's own slice")
	}

	if s.RemoveAgent("nope") {
		t.Error("removed an agent that doesn't exist")
	}
	if !s.RemoveAgent(a.ID) {
		t.Fatal("RemoveAgent failed")
	}
	if _, ok := s.CheckAgent(a.ID, key); ok {
		t.Error("a removed agent's key still works")
	}
	if _, ok := s.CheckAgent(b.ID, keyB); !ok {
		t.Error("removing one agent stopped another")
	}
	// The name is free again.
	if _, _, err := s.AddAgent("desk"); err != nil {
		t.Errorf("re-adding a removed agent's name: %v", err)
	}
}

func TestAdminToken(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	tok, err := AdminToken(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(tok) < 32 {
		t.Fatalf("token %d characters", len(tok))
	}
	again, _ := AdminToken(dir)
	if again != tok {
		t.Error("the admin token changed between calls")
	}
	p := filepath.Join(dir, "admin-token")
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("admin-token: %v %v, want mode 0600", fi, err)
		}
	}
	// A file someone emptied or cut short gets a new token, not a weak one.
	for _, short := range []string{"", "\n", "abc\n", strings.Repeat("x", 31)} {
		os.WriteFile(p, []byte(short), 0o600)
		got, err := AdminToken(dir)
		if err != nil || len(got) < 32 || got == strings.TrimSpace(short) {
			t.Errorf("after %q: %q %v", short, got, err)
		}
	}
	// One written by hand, with spaces around it, is kept.
	mine := strings.Repeat("k", 40)
	os.WriteFile(p, []byte("  "+mine+"\r\n"), 0o600)
	if got, _ := AdminToken(dir); got != mine {
		t.Errorf("hand-written token read as %q", got)
	}
}

func TestSameToken(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"secret", "secret", true},
		{"secret", "Secret", false},
		{"secret", "secret2", false},
		{"", "", false},
		{"", "secret", false},
		{"secret", "", false},
	} {
		if got := SameToken(c.a, c.b); got != c.want {
			t.Errorf("SameToken(%q, %q) = %v", c.a, c.b, got)
		}
	}
}

func TestRandomTokenAndHash(t *testing.T) {
	a, b := RandomToken(32), RandomToken(32)
	if a == b || len(a) != 43 || !regexp.MustCompile(`^[A-Za-z0-9_-]+$`).MatchString(a) {
		t.Errorf("tokens %q %q", a, b)
	}
	if Hash("x") != Hash("x") || Hash("x") == Hash("y") || len(Hash("x")) != 64 {
		t.Error("Hash isn't a stable SHA-256 hex digest")
	}
}

// The hub's certificate is made once and kept: agents pin its fingerprint.
func TestHubCertIsKept(t *testing.T) {
	dir := t.TempDir()
	c1, fp1, err := HubCert(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^sha256:[0-9a-f]{64}$`).MatchString(fp1) {
		t.Errorf("fingerprint %q", fp1)
	}
	_, fp2, err := HubCert(dir)
	if err != nil {
		t.Fatal(err)
	}
	if fp1 != fp2 {
		t.Error("the certificate changed between starts")
	}
	if fp1 != Fingerprint(c1.Certificate[0]) {
		t.Error("returned fingerprint isn't the certificate's")
	}
	cert, err := x509.ParseCertificate(c1.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	if cert.NotAfter.Before(time.Now().AddDate(19, 0, 0)) || cert.NotBefore.After(time.Now()) {
		t.Errorf("valid %v to %v", cert.NotBefore, cert.NotAfter)
	}
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(filepath.Join(dir, "hub-key.pem")); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("hub-key.pem: %v %v, want mode 0600", fi, err)
		}
	}
}
