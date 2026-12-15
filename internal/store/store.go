// Package store keeps paired devices and enrolled agents in state.json, and the hub's
// TLS certificate. Only SHA-256 hashes of tokens are stored.
//
// Milestone 1 uses a JSON file; the architecture's SQLite store arrives with the admin app.
package store

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type Device struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// TokenHash is the token the device last proved it has. PendingHashes are tokens sent to
	// it since then, oldest first; the first one it uses becomes TokenHash.
	TokenHash     string   `json:"tokenHash"`
	PendingHashes []string `json:"pendingTokenHashes,omitempty"`
	// TokenSeq numbers the tokens sent to this device, so its tabs keep the newest one.
	TokenSeq int       `json:"tokenSeq,omitempty"`
	Created  time.Time `json:"created"`
	LastSeen time.Time `json:"lastSeen,omitzero"`
	LastIP   string    `json:"lastIp,omitempty"`
}

type AgentRec struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	KeyHash  string    `json:"keyHash"`
	Created  time.Time `json:"created"`
	LastSeen time.Time `json:"lastSeen,omitempty"`
	OS       string    `json:"os,omitempty"` // darwin, windows or linux, from the agent's last hello
}

type state struct {
	Devices []Device   `json:"devices"`
	Agents  []AgentRec `json:"agents"`
}

type Store struct {
	mu   sync.Mutex
	path string
	st   state
}

func Open(dataDir string) (*Store, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	s := &Store{path: filepath.Join(dataDir, "state.json")}
	b, err := os.ReadFile(s.path)
	if err == nil {
		if err := json.Unmarshal(b, &s.st); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return s, nil
}

func (s *Store) save() error {
	b, _ := json.MarshalIndent(s.st, "", "  ")
	return writeFileSynced(s.path, b)
}

// writeFileSynced replaces a file through a synced temporary file: tokens change on every tablet
// connection, and after a power cut an empty or old file would lock tablets out or stop the hub
// from starting.
func writeFileSynced(path string, b []byte) error {
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// RandomToken returns n random bytes, base64url encoded.
func RandomToken(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func Hash(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

func equalHash(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

// AddDevice creates a device and returns its token (shown once, never stored).
func (s *Store) AddDevice(name string) (Device, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	token := RandomToken(32)
	d := Device{ID: RandomToken(6), Name: name, TokenHash: Hash(token), Created: time.Now()}
	s.st.Devices = append(s.st.Devices, d)
	return d, token, s.save()
}

// DeviceIdleExpiry is how long a paired device may stay away. After that its token no longer
// works and the device is removed; pair it again.
const DeviceIdleExpiry = 30 * 24 * time.Hour

// maxPending is how many tokens sent to a device may wait to be used. Several tabs on one
// tablet each get one; older ones are dropped.
const maxPending = 8

func idle(d Device, now time.Time) bool {
	last := d.LastSeen
	if last.IsZero() {
		last = d.Created
	}
	return now.Sub(last) > DeviceIdleExpiry
}

// AuthDevice checks a device's token and gives it a new one. The tablet port is plain HTTP,
// so tokens change: when the device connects with a token it was sent, the one it used
// before stops working. A token sent to it stays valid until it uses a newer one, so a
// device that never received its new token (the connection dropped, the page was
// suspended) still gets in with the one it has. A device not seen for DeviceIdleExpiry is
// removed. expired=true means the token belonged to a device just removed for that.
func (s *Store) AuthDevice(token, ip string) (d Device, newToken string, ok, expired bool) {
	if token == "" {
		return Device{}, "", false, false
	}
	h := Hash(token)
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, dev := range s.st.Devices {
		pending := -1
		for k, p := range dev.PendingHashes {
			if equalHash(p, h) {
				pending = k
			}
		}
		if pending < 0 && !equalHash(dev.TokenHash, h) {
			continue
		}
		if idle(dev, now) {
			s.st.Devices = append(s.st.Devices[:i], s.st.Devices[i+1:]...)
			_ = s.save()
			return dev, "", false, true
		}
		p := &s.st.Devices[i]
		if pending >= 0 {
			// The device has this one: the token before it is done. Tokens sent after it
			// (to another tab) stay valid.
			p.TokenHash = h
			p.PendingHashes = append([]string(nil), dev.PendingHashes[pending+1:]...)
		}
		p.LastSeen, p.LastIP = now, ip
		newToken = p.addPending()
		if err := s.save(); err != nil {
			// Not stored: keep the device as it was, and its token working. Number 0, so the
			// tablet doesn't take this older token for a newer one.
			s.st.Devices[i] = dev
			dev.TokenSeq = 0
			return dev, token, true, false
		}
		return *p, newToken, true, false
	}
	return Device{}, "", false, false
}

func (d *Device) addPending() string {
	t := RandomToken(32)
	d.TokenSeq++
	d.PendingHashes = append(d.PendingHashes, Hash(t))
	if n := len(d.PendingHashes); n > maxPending {
		d.PendingHashes = append([]string(nil), d.PendingHashes[n-maxPending:]...)
	}
	return t
}

// ConfirmDeviceToken is the device saying it saved a token it was sent: from then on only
// that token and newer ones work, so the token it connected with (which crossed the network)
// stops working at once.
func (s *Store) ConfirmDeviceToken(id, token string) bool {
	h := Hash(token)
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.st.Devices {
		d := &s.st.Devices[i]
		if d.ID != id {
			continue
		}
		for k, p := range d.PendingHashes {
			if equalHash(p, h) {
				old := *d
				d.TokenHash = h
				d.PendingHashes = append([]string(nil), d.PendingHashes[k+1:]...)
				if s.save() != nil {
					*d = old
					return false
				}
				return true
			}
		}
		return false
	}
	return false
}

// NewDeviceToken sends a connected device a fresh token, so one that stays connected for
// days doesn't keep the same token all that time. It returns the token and its number, or ""
// if the device is gone.
func (s *Store) NewDeviceToken(id string) (string, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.st.Devices {
		if s.st.Devices[i].ID == id {
			old := s.st.Devices[i]
			old.PendingHashes = append([]string(nil), old.PendingHashes...)
			t := s.st.Devices[i].addPending()
			if s.save() != nil {
				s.st.Devices[i] = old
				return "", 0
			}
			return t, s.st.Devices[i].TokenSeq
		}
	}
	return "", 0
}

// TouchDevice records that a device is still connected, so one that stays connected
// doesn't count as away. Written at most once an hour.
func (s *Store) TouchDevice(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.st.Devices {
		if s.st.Devices[i].ID == id && time.Since(s.st.Devices[i].LastSeen) > time.Hour {
			s.st.Devices[i].LastSeen = time.Now()
			_ = s.save()
			return
		}
	}
}

// Devices lists the paired devices, without their token hashes.
func (s *Store) Devices() []Device {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Device, len(s.st.Devices))
	for i, d := range s.st.Devices {
		d.TokenHash, d.PendingHashes = "", nil
		out[i] = d
	}
	return out
}

func (s *Store) RemoveDevice(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, d := range s.st.Devices {
		if d.ID == id {
			s.st.Devices = append(s.st.Devices[:i], s.st.Devices[i+1:]...)
			_ = s.save()
			return true
		}
	}
	return false
}

// AddAgent enrolls an agent and returns its key (shown once).
func (s *Store) AddAgent(name string) (AgentRec, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.st.Agents {
		if a.Name == name {
			return AgentRec{}, "", errors.New("an agent with this name already exists; remove it first")
		}
	}
	key := RandomToken(32)
	a := AgentRec{ID: RandomToken(6), Name: name, KeyHash: Hash(key), Created: time.Now()}
	s.st.Agents = append(s.st.Agents, a)
	return a, key, s.save()
}

func (s *Store) CheckAgent(id, key string) (AgentRec, bool) {
	h := Hash(key)
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, a := range s.st.Agents {
		if a.ID == id && equalHash(a.KeyHash, h) {
			s.st.Agents[i].LastSeen = time.Now()
			_ = s.save()
			return s.st.Agents[i], true
		}
	}
	return AgentRec{}, false
}

func (s *Store) Agents() []AgentRec {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]AgentRec(nil), s.st.Agents...)
}

// SetAgentOS remembers an agent's system, so it can be shown while the agent is offline.
func (s *Store) SetAgentOS(id, os string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, a := range s.st.Agents {
		if a.ID == id && a.OS != os {
			s.st.Agents[i].OS = os
			_ = s.save()
			return
		}
	}
}

func (s *Store) RemoveAgent(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, a := range s.st.Agents {
		if a.ID == id {
			s.st.Agents = append(s.st.Agents[:i], s.st.Agents[i+1:]...)
			_ = s.save()
			return true
		}
	}
	return false
}

// AdminToken returns the secret the admin page needs, kept in admin-token in the data folder
// (readable only by this user). The desktop app and `tabletdeck admin` read it from
// hub-info.json; a program or a browser on this machine without it can't use the admin page.
func AdminToken(dataDir string) (string, error) {
	p := filepath.Join(dataDir, "admin-token")
	if b, err := os.ReadFile(p); err == nil {
		if t := strings.TrimSpace(string(b)); len(t) >= 32 {
			return t, nil
		}
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return "", err
	}
	t := RandomToken(32)
	return t, os.WriteFile(p, []byte(t+"\n"), 0o600)
}

// SameToken compares two secrets in constant time.
func SameToken(a, b string) bool { return a != "" && equalHash(a, b) }
