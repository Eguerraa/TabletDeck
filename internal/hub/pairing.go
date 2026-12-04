package hub

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base32"
	"fmt"
	"math/big"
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
	wrong   int
}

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
	p.wrong = 0
	return PairOffer{Secret: p.secret, PIN: p.pin, Expires: p.expires}
}

// Use consumes the offer if the secret or PIN matches. 5 wrong tries cancel it.
func (p *pairState) Use(secret, pin string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.secret == "" || time.Now().After(p.expires) {
		return false
	}
	ok := (secret != "" && subtle.ConstantTimeCompare([]byte(secret), []byte(p.secret)) == 1) ||
		(pin != "" && subtle.ConstantTimeCompare([]byte(pin), []byte(p.pin)) == 1)
	if ok {
		p.secret, p.pin = "", ""
		return true
	}
	p.wrong++
	if p.wrong >= 5 {
		p.secret, p.pin = "", ""
	}
	return false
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

// failCounter blocks an IP after 20 failed auth/pairing attempts in 10 minutes.
type failCounter struct {
	mu sync.Mutex
	m  map[string]*failRec
}

type failRec struct {
	n     int
	since time.Time
}

func (f *failCounter) note(ip string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.m == nil {
		f.m = map[string]*failRec{}
	}
	r := f.m[ip]
	if r == nil || time.Since(r.since) > 10*time.Minute {
		f.m[ip] = &failRec{n: 1, since: time.Now()}
		return
	}
	r.n++
}

func (f *failCounter) blocked(ip string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.m[ip]
	return r != nil && r.n >= 20 && time.Since(r.since) < 10*time.Minute
}
