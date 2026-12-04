package config

import (
	"path/filepath"
	"testing"
)

func TestStarterCreated(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hub.json")
	h, err := LoadHub(path)
	if err != nil {
		t.Fatal(err)
	}
	if h.Layout != "home" || len(h.Pages) == 0 {
		t.Fatalf("starter not loaded: layout %q, %d pages", h.Layout, len(h.Pages))
	}
	if _, err := LoadHub(path); err != nil {
		t.Fatal("written starter does not load again:", err)
	}
}

func TestStripBOM(t *testing.T) {
	if got := string(StripBOM([]byte("\xef\xbb\xbf{}"))); got != "{}" {
		t.Errorf("StripBOM = %q", got)
	}
	if got := string(StripBOM([]byte("{}"))); got != "{}" {
		t.Errorf("StripBOM changed a plain file: %q", got)
	}
}
