package hub

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base32"
	"fmt"
	"math/big"
	"net/netip"
	"strings"
	"sync"
	"time"

	"tabletdeck/internal/store"
)

const pairTTL = 5 * time.Minute

// pairState is the one active pairing offer: a QR secret and a 6-digit PIN for the same session.
type pairState struct {
	mu      sync.Mutex
	secret  string
	pin     string
	expires time.Time
	wrong   map[string]int // wrong PINs for this offer, by address
	total   int            // wrong PINs from all addresses
}

// The PIN is short, so its tries are limited: an address that gets it wrong 5 times can't try
// the PIN again for this offer, and 30 wrong PINs in all end the PIN (not the offer). The QR
// code's secret is 32 random bytes, which can't be guessed, so wrong secrets aren't counted and
// the QR code keeps working whatever happens to the PIN. Nobody else on the network can then
// stop a tablet from pairing with the QR code.
const (
	pairTriesPerAddress = 5
	pairTriesTotal      = 30
)

type PairOffer struct {
	Secret  string    `json:"secret"`
	PIN     string    `json:"pin"`
	Expires time.Time `json:"expires"`
}

// Start creates a new pairing offer, replacing any previous one.
func (p *pairState) Start() PairOffer {
	p.mu.Lock()
	defer p.mu.Unlock()
	n, _ := rand.Int(rand.Reader, big.NewInt(1_000_000))
	p.secret = store.RandomToken(32)
	p.pin = fmt.Sprintf("%06d", n.Int64())
	p.expires = time.Now().Add(pairTTL)
	p.wrong, p.total = map[string]int{}, 0
	return PairOffer{Secret: p.secret, PIN: p.pin, Expires: p.expires}
}

// Use consumes the offer if the secret or PIN matches.
func (p *pairState) Use(secret, pin, ip string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.secret == "" || time.Now().After(p.expires) {
		return false
	}
	if secret != "" {
		if subtle.ConstantTimeCompare([]byte(secret), []byte(p.secret)) == 1 {
			p.secret, p.pin = "", ""
			return true
		}
		return false // a wrong secret isn't a guess worth counting
	}
	key := addrKey(ip)
	if pin == "" || p.pin == "" || p.wrong[key] >= pairTriesPerAddress {
		return false
	}
	if subtle.ConstantTimeCompare([]byte(pin), []byte(p.pin)) == 1 {
		p.secret, p.pin = "", ""
		return true
	}
	if p.wrong == nil {
		p.wrong = map[string]int{}
	}
	p.wrong[key]++
	p.total++
	if p.total >= pairTriesTotal {
		p.pin = "" // the QR code still works
	}
	return false
}

// addrKey is the address a wrong PIN is counted against. Each address counts by itself: on a
// home network every IPv6 device shares one /64, so grouping by network would let one device
// lock the PIN for all of them. The 30-in-all limit bounds guessing from many addresses.
func addrKey(ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return ip
	}
	return a.WithZone("").Unmap().String()
}

func (p *pairState) Cancel() {
	p.mu.Lock()
	p.secret, p.pin = "", ""
	p.mu.Unlock()
}

// enrollState holds one-time agent enrollment codes (15 minutes, single use).
type enrollState struct {
	mu    sync.Mutex
	codes map[string]time.Time
}

func (e *enrollState) New() (string, time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.codes == nil {
		e.codes = map[string]time.Time{}
	}
	now := time.Now()
	for c, exp := range e.codes { // codes nobody used (#30)
		if now.After(exp) {
			delete(e.codes, c)
		}
	}
	b := make([]byte, 5)
	rand.Read(b)
	s := base32.StdEncoding.EncodeToString(b) // 8 chars
	code := s[:4] + "-" + s[4:]
	exp := time.Now().Add(15 * time.Minute)
	e.codes[code] = exp
	return code, exp
}

func (e *enrollState) Use(code string) bool {
	code = strings.ToUpper(strings.TrimSpace(code))
	e.mu.Lock()
	defer e.mu.Unlock()
	exp, ok := e.codes[code]
	if !ok {
		return false
	}
	delete(e.codes, code)
	return time.Now().Before(exp)
}

// failCounter blocks an address for failWindow after failLimit failed auth or pairing attempts
// within failWindow of the first one. docs/troubleshooting.md describes this.
type failCounter struct {
	mu    sync.Mutex
	m     map[string]*failRec
	swept time.Time
}

const (
	failLimit  = 20
	failWindow = 10 * time.Minute
)

type failRec struct {
	n            int
	since        time.Time // the first failure counted
	blockedUntil time.Time
}

func (f *failCounter) note(ip string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := time.Now()
	if f.m == nil {
		f.m = map[string]*failRec{}
	}
	if now.Sub(f.swept) > time.Minute { // forget addresses that stopped failing (#30)
		for k, r := range f.m {
			if now.Sub(r.since) > failWindow && now.After(r.blockedUntil) {
				delete(f.m, k)
			}
		}
		f.swept = now
	}
	r := f.m[ip]
	if r == nil || (now.Sub(r.since) > failWindow && now.After(r.blockedUntil)) {
		r = &failRec{since: now}
		f.m[ip] = r
	}
	r.n++
	if r.n >= failLimit && r.blockedUntil.IsZero() {
		// Blocked for the full window from the failure that crossed the limit, not from the
		// first one (#30).
		r.blockedUntil = now.Add(failWindow)
	}
}

func (f *failCounter) blocked(ip string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.m[ip]
	return r != nil && time.Now().Before(r.blockedUntil)
}
