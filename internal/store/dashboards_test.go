package store

import (
	"encoding/json"
	"testing"
	"time"
)

func TestDashboardsRoundTrip(t *testing.T) {
	dir := t.TempDir()
	d, err := OpenDashboards(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := d.Get("dev1"); ok {
		t.Fatal("layout before any was saved")
	}
	lay := json.RawMessage(`{"version":1,"widgets":[{"id":"w1","kind":"clock","size":"2x1"}]}`)
	if err := d.Set("dev1", "Kitchen", lay); err != nil {
		t.Fatal(err)
	}
	d2, err := OpenDashboards(dir)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := d2.Get("dev1")
	if !ok || string(got) != string(lay) {
		t.Fatalf("after reopening: %s %v", got, ok)
	}
}

func TestDashboardsRemovedKeptThenPruned(t *testing.T) {
	d, _ := OpenDashboards(t.TempDir())
	d.Set("dev1", "Kitchen", json.RawMessage(`{"version":1,"widgets":[]}`))
	if err := d.MarkRemoved("dev1"); err != nil {
		t.Fatal(err)
	}
	l := d.List()
	if len(l) != 1 || !l[0].Removed || l[0].Name != "Kitchen" {
		t.Fatalf("list after removal: %+v", l)
	}
	if n := d.Prune(90 * 24 * time.Hour); n != 0 {
		t.Fatalf("pruned %d fresh entries", n)
	}
	d.mu.Lock()
	e := d.m["dev1"]
	e.RemovedAt = time.Now().Add(-91 * 24 * time.Hour)
	d.m["dev1"] = e
	d.mu.Unlock()
	if n := d.Prune(90 * 24 * time.Hour); n != 1 {
		t.Fatalf("pruned %d; want 1", n)
	}
	if _, ok := d.Get("dev1"); ok {
		t.Error("pruned layout still there")
	}
}

func TestDashboardsCopy(t *testing.T) {
	d, _ := OpenDashboards(t.TempDir())
	src := json.RawMessage(`{"version":1,"widgets":[{"id":"w1","kind":"music","size":"2x3"}]}`)
	d.Set("old", "Old tablet", src)
	d.MarkRemoved("old")
	got, err := d.Copy("old", "new", "New tablet")
	if err != nil || string(got) != string(src) {
		t.Fatalf("copy: %s %v", got, err)
	}
	d.Set("new", "New tablet", json.RawMessage(`{"version":1,"widgets":[]}`))
	if o, _ := d.Copy("old", "x", "x"); string(o) != string(src) {
		t.Error("changing the copy changed the original")
	}
	for _, i := range d.List() {
		if i.ID == "new" && (i.Name != "New tablet" || i.Removed) {
			t.Errorf("copy listed as %+v", i)
		}
	}
	if _, err := d.Copy("missing", "new", "x"); err == nil {
		t.Error("copy from a missing layout worked")
	}
}
