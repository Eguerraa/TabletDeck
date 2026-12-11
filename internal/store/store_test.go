package store

import (
	"path/filepath"
	"testing"
	"time"
)

func openTemp(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func auth(t *testing.T, s *Store, tok string) (string, bool) {
	t.Helper()
	_, next, ok, _ := s.AuthDevice(tok, "10.0.0.2")
	return next, ok
}

func TestDeviceTokenRotates(t *testing.T) {
	s := openTemp(t)
	_, t1, err := s.AddDevice("tablet")
	if err != nil {
		t.Fatal(err)
	}
	t2, ok := auth(t, s, t1)
	if !ok || t2 == "" || t2 == t1 {
		t.Fatalf("first auth: ok=%v new=%q", ok, t2)
	}
	// t2 never arrived: t1 still works, however much later.
	t3, ok := auth(t, s, t1)
	if !ok {
		t.Fatal("token refused while its replacement was never used")
	}
	// Using a newer token retires the one before it.
	t4, ok := auth(t, s, t3)
	if !ok {
		t.Fatal("pending token refused")
	}
	if _, ok := auth(t, s, t1); ok {
		t.Fatal("old token still works after the device used a newer one")
	}
	if _, ok := auth(t, s, t2); ok {
		t.Fatal("a token sent before the one used still works")
	}
	if _, ok := auth(t, s, t4); !ok {
		t.Fatal("latest token refused")
	}
	if _, ok := auth(t, s, ""); ok {
		t.Fatal("empty token accepted")
	}
}

// Two tabs on one tablet connect with the same token at once: whichever token ends up
// saved must still work.
func TestTwoTabs(t *testing.T) {
	s := openTemp(t)
	_, t1, _ := s.AddDevice("tablet")
	a, _ := auth(t, s, t1)
	b, _ := auth(t, s, t1)
	if _, ok := auth(t, s, b); !ok {
		t.Fatal("tab B's token refused")
	}
	_, u1, _ := s.AddDevice("tablet 2")
	a, _ = auth(t, s, u1)
	b, _ = auth(t, s, u1)
	if _, ok := auth(t, s, a); !ok {
		t.Fatal("tab A's token refused")
	}
	if _, ok := auth(t, s, b); !ok {
		t.Fatal("a token sent after the one used must stay valid")
	}
}

func TestNewDeviceTokenWhileConnected(t *testing.T) {
	s := openTemp(t)
	d, t1, _ := s.AddDevice("tablet")
	t2, _ := auth(t, s, t1)
	t3, _ := s.NewDeviceToken(d.ID)
	if t3 == "" {
		t.Fatal("no token")
	}
	if _, ok := auth(t, s, t3); !ok {
		t.Fatal("refreshed token refused")
	}
	if _, ok := auth(t, s, t1); ok {
		t.Fatal("connection token still works after a newer one was used")
	}
	_ = t2
	if tok, _ := s.NewDeviceToken("nope"); tok != "" {
		t.Fatal("token for a missing device")
	}
}

func TestDeviceTokenChain(t *testing.T) {
	s := openTemp(t)
	_, tok, _ := s.AddDevice("tablet")
	for i := 0; i < 20; i++ {
		next, ok := auth(t, s, tok)
		if !ok {
			t.Fatalf("connection %d refused", i)
		}
		tok = next
	}
	s2, err := Open(filepath.Dir(s.path))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := auth(t, s2, tok); !ok {
		t.Fatal("latest token refused after reopening the store")
	}
	if len(s2.Devices()[0].PendingHashes) != 0 || s2.Devices()[0].TokenHash != "" {
		t.Fatal("Devices() exposes token hashes")
	}
}

func TestIdleDeviceExpires(t *testing.T) {
	s := openTemp(t)
	_, tok, _ := s.AddDevice("tablet")
	s.mu.Lock()
	s.st.Devices[0].Created = time.Now().Add(-DeviceIdleExpiry - time.Hour)
	s.mu.Unlock()
	d, _, ok, expired := s.AuthDevice(tok, "10.0.0.2")
	if ok || !expired || d.Name != "tablet" {
		t.Fatalf("ok=%v expired=%v name=%q", ok, expired, d.Name)
	}
	if len(s.Devices()) != 0 {
		t.Fatal("expired device was not removed")
	}
	// A device seen recently doesn't expire, however old its pairing.
	d2, tok, _ := s.AddDevice("tablet 2")
	s.mu.Lock()
	s.st.Devices[0].Created = time.Now().Add(-2 * DeviceIdleExpiry)
	s.st.Devices[0].LastSeen = time.Now().Add(-2 * time.Hour)
	s.mu.Unlock()
	// Staying connected counts as being seen.
	s.TouchDevice(d2.ID)
	if time.Since(s.Devices()[0].LastSeen) > time.Minute {
		t.Fatal("TouchDevice didn't update lastSeen")
	}
	if _, _, ok, _ := s.AuthDevice(tok, "10.0.0.2"); !ok {
		t.Fatal("recently seen device refused")
	}
}

func TestConfirmRetiresConnectToken(t *testing.T) {
	s := openTemp(t)
	d, t1, _ := s.AddDevice("tablet")
	t2, _ := auth(t, s, t1)
	if !s.ConfirmDeviceToken(d.ID, t2) {
		t.Fatal("confirm failed")
	}
	if _, ok := auth(t, s, t1); ok {
		t.Fatal("connect token still works after the new one was saved")
	}
	// The refresh while connected retires the token too, once saved.
	t3, _ := s.NewDeviceToken(d.ID)
	if !s.ConfirmDeviceToken(d.ID, t3) {
		t.Fatal("confirm of refreshed token failed")
	}
	if _, ok := auth(t, s, t2); ok {
		t.Fatal("token still works after a refresh was saved")
	}
	if _, ok := auth(t, s, t3); !ok {
		t.Fatal("saved token refused")
	}
	if s.ConfirmDeviceToken(d.ID, "made-up") || s.ConfirmDeviceToken("other", t3) {
		t.Fatal("confirmed a token that wasn't sent to this device")
	}
}
