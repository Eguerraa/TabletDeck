package hub

import (
	"bytes"
	"fmt"
	"net/http/httptest"
	"testing"

	"tabletdeck/internal/store"
)

// Someone else on the network can't stop a tablet from pairing (GHSA-69f9-4fpv-7jfv).
func TestPairingLimitsOnlyThePIN(t *testing.T) {
	var p pairState

	// Wrong PINs from one address don't stop another address.
	offer := p.Start()
	for i := 0; i < 20; i++ {
		p.Use("", "000000", "192.168.1.66")
	}
	if !p.Use("", offer.PIN, "192.168.1.20") {
		t.Fatal("wrong PINs from another address stopped the offer")
	}

	// An address with 5 wrong PINs can't try the PIN again, but can still scan the QR code.
	offer = p.Start()
	for i := 0; i < 5; i++ {
		p.Use("", "000000", "192.168.1.66")
	}
	if p.Use("", offer.PIN, "192.168.1.66") {
		t.Fatal("an address with 5 wrong PINs could still use the PIN")
	}
	if !p.Use(offer.Secret, "", "192.168.1.66") {
		t.Fatal("the QR code stopped working after wrong PINs")
	}

	// Wrong PINs from many addresses end the PIN, but the QR code keeps working.
	offer = p.Start()
	for i := 0; i < pairTriesTotal; i++ {
		p.Use("", "000000", fmt.Sprintf("10.0.%d.%d", i/250, i%250))
	}
	if p.Use("", offer.PIN, "192.168.1.20") {
		t.Fatal("the PIN still worked after the total limit")
	}
	if !p.Use(offer.Secret, "", "192.168.1.20") {
		t.Fatal("the total limit stopped the QR code")
	}

	// Wrong secrets aren't counted.
	offer = p.Start()
	for i := 0; i < 100; i++ {
		p.Use("wrong", "", "192.168.1.66")
	}
	if !p.Use("", offer.PIN, "192.168.1.66") {
		t.Fatal("wrong secrets counted against the PIN")
	}

	// Another device on the same IPv6 network keeps its own tries.
	offer = p.Start()
	for i := 0; i < 5; i++ {
		p.Use("", "000000", "fd00:1:2:3::66")
	}
	if !p.Use("", offer.PIN, "fd00:1:2:3::20") {
		t.Fatal("one device's wrong PINs locked out another on the same network")
	}
}

func TestPairRequestsMustBeJSONAndNotEmpty(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := &Hub{Store: st}
	offer := h.pairing.Start()
	post := func(ctype, body string) int {
		r := httptest.NewRequest("POST", "/api/pair", bytes.NewBufferString(body))
		r.RemoteAddr = "192.168.1.66:5000"
		if ctype != "" {
			r.Header.Set("Content-Type", ctype)
		}
		w := httptest.NewRecorder()
		h.handlePair(w, r)
		return w.Code
	}
	if c := post("text/plain", `{"pin":"000000"}`); c != 415 {
		t.Errorf("text/plain: %d, want 415", c)
	}
	for _, ct := range []string{"application/json; charset=utf-8", "Application/JSON"} {
		if c := post(ct, `{"pin":"000000"}`); c != 401 {
			t.Errorf("%s: %d, want 401 (a wrong PIN, but accepted as JSON)", ct, c)
		}
	}
	for i := 0; i < 10; i++ {
		if c := post("application/json", `{}`); c != 400 {
			t.Fatalf("empty request: %d, want 400", c)
		}
	}
	if !h.pairing.Use("", offer.PIN, "192.168.1.20") {
		t.Fatal("empty requests counted against the offer")
	}
}
