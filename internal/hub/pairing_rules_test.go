package hub

import (
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestPairOfferShape(t *testing.T) {
	var p pairState
	offer := p.Start()
	if !regexp.MustCompile(`^[0-9]{6}$`).MatchString(offer.PIN) {
		t.Errorf("PIN %q is not 6 digits", offer.PIN)
	}
	if len(offer.Secret) != 43 { // 32 bytes, base64url without padding
		t.Errorf("secret %q is %d characters, want 43", offer.Secret, len(offer.Secret))
	}
	if d := time.Until(offer.Expires); d <= pairTTL-time.Minute || d > pairTTL {
		t.Errorf("offer expires in %v, want about %v", d, pairTTL)
	}
}

// Each offer pairs one tablet: whichever of the QR code and the PIN is used first ends it.
func TestPairOfferIsSingleUse(t *testing.T) {
	var p pairState
	offer := p.Start()
	if !p.Use(offer.Secret, "", "192.168.1.20") {
		t.Fatal("the QR code didn't pair")
	}
	if p.Use(offer.Secret, "", "192.168.1.20") {
		t.Error("the QR code paired twice")
	}
	if p.Use("", offer.PIN, "192.168.1.21") {
		t.Error("the PIN still worked after the QR code was used")
	}

	offer = p.Start()
	if !p.Use("", offer.PIN, "192.168.1.20") {
		t.Fatal("the PIN didn't pair")
	}
	if p.Use("", offer.PIN, "192.168.1.20") {
		t.Error("the PIN paired twice")
	}
	if p.Use(offer.Secret, "", "192.168.1.21") {
		t.Error("the QR code still worked after the PIN was used")
	}
}

func TestPairOfferEnds(t *testing.T) {
	var p pairState
	if p.Use("", "", "192.168.1.20") || p.Use("x", "", "192.168.1.20") || p.Use("", "000000", "192.168.1.20") {
		t.Fatal("paired with no offer")
	}

	offer := p.Start()
	p.mu.Lock()
	p.expires = time.Now().Add(-time.Second)
	p.mu.Unlock()
	if p.Use(offer.Secret, "", "192.168.1.20") || p.Use("", offer.PIN, "192.168.1.20") {
		t.Error("an expired offer paired")
	}

	offer = p.Start()
	p.Cancel()
	if p.Use(offer.Secret, "", "192.168.1.20") || p.Use("", offer.PIN, "192.168.1.20") {
		t.Error("a cancelled offer paired")
	}

	// A new offer replaces the old one, and its tries start again.
	old := p.Start()
	for i := 0; i < pairTriesPerAddress; i++ {
		p.Use("", "000000", "192.168.1.66")
	}
	offer = p.Start()
	if p.Use(old.Secret, "", "192.168.1.20") {
		t.Error("the old QR code worked after a new offer")
	}
	if old.PIN != offer.PIN && p.Use("", old.PIN, "192.168.1.20") {
		t.Error("the old PIN worked after a new offer")
	}
	if !p.Use("", offer.PIN, "192.168.1.66") {
		t.Error("wrong PINs for the old offer counted against the new one")
	}
}

func TestPairPINTries(t *testing.T) {
	var p pairState
	offer := p.Start()
	wrong := "000000"
	if offer.PIN == wrong {
		wrong = "111111"
	}
	// An empty PIN isn't a try.
	for i := 0; i < 20; i++ {
		p.Use("", "", "192.168.1.66")
	}
	// The last try allowed still works.
	for i := 0; i < pairTriesPerAddress-1; i++ {
		p.Use("", wrong, "192.168.1.66")
	}
	if !p.Use("", offer.PIN, "192.168.1.66") {
		t.Fatalf("the right PIN failed after %d wrong ones", pairTriesPerAddress-1)
	}

	// The same address written another way shares its tries.
	for _, c := range []struct{ wrongFrom, rightFrom string }{
		{"::ffff:192.168.1.66", "192.168.1.66"},
		{"fe80::66%en0", "fe80::66%eth1"},
		{"FD00::66", "fd00::66"},
	} {
		offer = p.Start()
		wrong := "000000"
		if offer.PIN == wrong {
			wrong = "111111"
		}
		for i := 0; i < pairTriesPerAddress; i++ {
			p.Use("", wrong, c.wrongFrom)
		}
		if p.Use("", offer.PIN, c.rightFrom) {
			t.Errorf("%s got new tries by writing %s as %s", c.rightFrom, c.rightFrom, c.wrongFrom)
		}
	}
}

func TestAddrKey(t *testing.T) {
	for in, want := range map[string]string{
		"192.168.1.66":        "192.168.1.66",
		"::ffff:192.168.1.66": "192.168.1.66",
		"fe80::1%en0":         "fe80::1",
		"FD00:0:0:0::1":       "fd00::1",
		"not an address":      "not an address",
		"":                    "",
	} {
		if got := addrKey(in); got != want {
			t.Errorf("addrKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestEnrollCodes(t *testing.T) {
	var e enrollState
	code, exp := e.New()
	if !regexp.MustCompile(`^[A-Z2-7]{4}-[A-Z2-7]{4}$`).MatchString(code) {
		t.Errorf("code %q isn't XXXX-XXXX in base32", code)
	}
	if d := time.Until(exp); d <= 14*time.Minute || d > 15*time.Minute {
		t.Errorf("code expires in %v, want 15 minutes", d)
	}
	if e.Use("AAAA-AAAA") && code != "AAAA-AAAA" {
		t.Error("an unknown code worked")
	}
	// Typed in lower case and with spaces around it, as people do.
	if !e.Use("  " + strings.ToLower(code) + "\n") {
		t.Fatal("the code didn't work")
	}
	if e.Use(code) {
		t.Error("the code worked twice")
	}

	// Codes are independent of each other.
	a, _ := e.New()
	b, _ := e.New()
	if !e.Use(b) || !e.Use(a) {
		t.Error("one code stopped another")
	}

	// An expired code fails, and is gone afterwards.
	code, _ = e.New()
	e.mu.Lock()
	e.codes[code] = time.Now().Add(-time.Second)
	e.mu.Unlock()
	if e.Use(code) {
		t.Error("an expired code worked")
	}
	e.mu.Lock()
	_, kept := e.codes[code]
	e.mu.Unlock()
	if kept {
		t.Error("an expired code was kept after use")
	}

	var empty enrollState
	if empty.Use("") || empty.Use("AAAA-AAAA") {
		t.Error("a code worked with none issued")
	}
}

func TestFailCounterBlocks(t *testing.T) {
	var f failCounter
	if f.blocked("192.168.1.66") {
		t.Fatal("blocked with no failures")
	}
	for i := 0; i < 19; i++ {
		f.note("192.168.1.66")
	}
	if f.blocked("192.168.1.66") {
		t.Fatal("blocked after 19 failures")
	}
	f.note("192.168.1.66")
	if !f.blocked("192.168.1.66") {
		t.Fatal("not blocked after 20 failures")
	}
	if f.blocked("192.168.1.20") {
		t.Error("one address's failures blocked another")
	}

	// The block lasts 10 minutes from the failure that crossed the limit, not from the first
	// one, as docs/troubleshooting.md says (#30).
	f.mu.Lock()
	f.m["192.168.1.66"].since = time.Now().Add(-11 * time.Minute)
	f.mu.Unlock()
	if !f.blocked("192.168.1.66") {
		t.Error("block lifted 10 minutes after the first failure instead of after the 20th")
	}
	f.mu.Lock()
	f.m["192.168.1.66"].blockedUntil = time.Now().Add(-time.Second)
	f.mu.Unlock()
	if f.blocked("192.168.1.66") {
		t.Error("still blocked after 10 minutes")
	}
	// A failure after that starts a new count.
	f.note("192.168.1.66")
	f.mu.Lock()
	n := f.m["192.168.1.66"].n
	f.mu.Unlock()
	if n != 1 || f.blocked("192.168.1.66") {
		t.Errorf("after the window: count %d, blocked %v; want 1, false", n, f.blocked("192.168.1.66"))
	}
}
