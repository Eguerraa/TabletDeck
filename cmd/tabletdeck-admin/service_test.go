//go:build darwin

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallServiceWritesBothAgents(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	hub := filepath.Join(home, "Applications", "TabletDeck.app", "Contents", "MacOS", "tabletdeck-hub")
	plist := filepath.Join(home, "Library", "LaunchAgents", launchdLabel+".plist")
	if msg := installService(hub, plist); msg != "" {
		t.Fatal(msg)
	}
	if got := plistProgram(plist); got != hub {
		t.Fatalf("hub plist runs %q, want %q", got, hub)
	}
	b, _ := os.ReadFile(plist)
	if !strings.Contains(string(b), filepath.Join(dataDir(), "hub.json")) {
		t.Fatalf("hub plist has no config path:\n%s", b)
	}
	menu, err := os.ReadFile(filepath.Join(filepath.Dir(plist), launchdLabel+".menubar.plist"))
	if err != nil || !strings.Contains(string(menu), filepath.Join(home, "Applications", "TabletDeck.app")+"<") {
		t.Fatalf("menu bar plist wrong (%v):\n%s", err, menu)
	}
}

func TestInstallServiceRefusesTranslocatedApp(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	msg := installService("/private/var/folders/x/AppTranslocation/ABC/d/TabletDeck.app/Contents/MacOS/tabletdeck-hub", filepath.Join(t.TempDir(), "x.plist"))
	if !strings.Contains(msg, "Applications") {
		t.Fatalf("got %q", msg)
	}
}

func TestPlistProgramReadsInstalledHub(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.plist")
	os.WriteFile(p, []byte("<plist><dict><key>ProgramArguments</key><array>\n    <string>/x/bin/tabletdeck</string><string>hub</string></array></dict></plist>"), 0o644)
	if got := plistProgram(p); got != "/x/bin/tabletdeck" {
		t.Fatalf("got %q", got)
	}
}
