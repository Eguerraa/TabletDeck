package integrations

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"sync"
)

// Secrets keeps integration secrets in secrets.json (mode 0600) in the hub's data folder,
// apart from the config file so hub.json can be shared or committed safely.
// The admin app can set and clear values but never read them back.
type Secrets struct {
	mu   sync.Mutex
	path string
	m    map[string]map[string]string
}

func OpenSecrets(dataDir string) (*Secrets, error) {
	s := &Secrets{path: filepath.Join(dataDir, "secrets.json"), m: map[string]map[string]string{}}
	b, err := os.ReadFile(s.path)
	if err == nil {
		if err := json.Unmarshal(b, &s.m); err != nil {
			return nil, err
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	return s, nil
}

func (s *Secrets) Get(id string) map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]string{}
	for k, v := range s.m[id] {
		out[k] = v
	}
	return out
}

// Keys lists which secrets are set for an integration (never their values).
func (s *Secrets) Keys(id string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for k := range s.m[id] {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Set stores a value; an empty value deletes it.
func (s *Secrets) Set(id, key, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if value == "" {
		delete(s.m[id], key)
		if len(s.m[id]) == 0 {
			delete(s.m, id)
		}
	} else {
		if s.m[id] == nil {
			s.m[id] = map[string]string{}
		}
		s.m[id][key] = value
	}
	return s.save()
}

// Prune drops secrets of integrations that no longer exist.
func (s *Secrets) Prune(keep map[string]bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := false
	for id := range s.m {
		if !keep[id] {
			delete(s.m, id)
			changed = true
		}
	}
	if changed {
		_ = s.save()
	}
}

func (s *Secrets) Fingerprint(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, _ := json.Marshal(s.m[id]) // map keys are sorted by encoding/json
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:8])
}

func (s *Secrets) save() error {
	b, _ := json.MarshalIndent(s.m, "", "  ")
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}
