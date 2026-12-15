package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// Dashboards keeps each tablet's Dashboard layout, by device id, in dashboards.json. The hub
// checks a layout before saving it; this only stores it. A removed tablet's layout is kept for
// a while, so a tablet paired again can copy it back.
type Dashboards struct {
	path string
	mu   sync.Mutex
	m    map[string]dashEntry
}

type dashEntry struct {
	Name      string          `json:"name"`
	Changed   time.Time       `json:"changed"`
	RemovedAt time.Time       `json:"removedAt,omitzero"`
	Layout    json.RawMessage `json:"layout"`
}

// DashboardInfo describes a saved layout, for the tablet's "copy from" list.
type DashboardInfo struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Changed time.Time `json:"changed"`
	Removed bool      `json:"removed,omitempty"`
}

func OpenDashboards(dataDir string) (*Dashboards, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	d := &Dashboards{path: filepath.Join(dataDir, "dashboards.json"), m: map[string]dashEntry{}}
	b, err := os.ReadFile(d.path)
	if err == nil {
		if err := json.Unmarshal(b, &d.m); err != nil {
			return nil, err
		}
		if d.m == nil {
			d.m = map[string]dashEntry{}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return d, nil
}

// save writes the file. Call with d.mu held.
func (d *Dashboards) save() error {
	b, _ := json.Marshal(d.m)
	return writeFileSynced(d.path, b)
}

func (d *Dashboards) Get(deviceID string) (json.RawMessage, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	e, ok := d.m[deviceID]
	if !ok || !e.RemovedAt.IsZero() {
		return nil, false
	}
	return e.Layout, true
}

// Set saves a tablet's layout.
func (d *Dashboards) Set(deviceID, name string, layout json.RawMessage) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.m[deviceID] = dashEntry{Name: name, Changed: time.Now(), Layout: append(json.RawMessage(nil), layout...)}
	return d.save()
}

// MarkRemoved keeps a removed tablet's layout for copying; Prune deletes it later.
func (d *Dashboards) MarkRemoved(deviceID string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	e, ok := d.m[deviceID]
	if !ok || !e.RemovedAt.IsZero() {
		return nil
	}
	e.RemovedAt = time.Now()
	d.m[deviceID] = e
	return d.save()
}

// List returns every saved layout, newest first.
func (d *Dashboards) List() []DashboardInfo {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]DashboardInfo, 0, len(d.m))
	for id, e := range d.m {
		out = append(out, DashboardInfo{ID: id, Name: e.Name, Changed: e.Changed, Removed: !e.RemovedAt.IsZero()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Changed.After(out[j].Changed) })
	return out
}

// Copy returns the layout saved under fromID (removed or not), for the hub to check and save
// as toID's. It saves nothing itself.
func (d *Dashboards) Copy(fromID, toID, toName string) (json.RawMessage, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	e, ok := d.m[fromID]
	if !ok {
		return nil, errors.New("that layout no longer exists")
	}
	return append(json.RawMessage(nil), e.Layout...), nil
}

// Prune deletes layouts of tablets removed more than keep ago and returns how many.
func (d *Dashboards) Prune(keep time.Duration) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	n := 0
	for id, e := range d.m {
		if !e.RemovedAt.IsZero() && time.Since(e.RemovedAt) > keep {
			delete(d.m, id)
			n++
		}
	}
	if n > 0 {
		d.save()
	}
	return n
}
