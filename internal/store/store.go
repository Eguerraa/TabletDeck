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
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	TokenHash string    `json:"tokenHash"`
	Created   time.Time `json:"created"`
	LastSeen  time.Time `json:"lastSeen,omitempty"`
	LastIP    string    `json:"lastIp,omitempty"`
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
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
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

// CheckDevice returns the device a token belongs to.
func (s *Store) CheckDevice(token, ip string) (Device, bool) {
	if token == "" {
		return Device{}, false
	}
	h := Hash(token)
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, d := range s.st.Devices {
		if equalHash(d.TokenHash, h) {
			// Only write lastSeen occasionally.
			if time.Since(d.LastSeen) > time.Minute || d.LastIP != ip {
				s.st.Devices[i].LastSeen, s.st.Devices[i].LastIP = time.Now(), ip
				_ = s.save()
			}
			return s.st.Devices[i], true
		}
	}
	return Device{}, false
}

func (s *Store) Devices() []Device {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Device(nil), s.st.Devices...)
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
