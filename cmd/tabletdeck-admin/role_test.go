package main

import "testing"

func TestParseEnrollReadsTheAdminCommand(t *testing.T) {
	hub, code, fp, ok := parseEnroll("tabletdeck agent enroll --hub 192.168.1.20:4788 --code K7QM-2XPA --fingerprint sha256:9f00ab\n")
	if !ok || hub != "192.168.1.20:4788" || code != "K7QM-2XPA" || fp != "sha256:9f00ab" {
		t.Fatalf("got %q %q %q %v", hub, code, fp, ok)
	}
	// install.ps1's form, with quotes and other parameters around it
	hub, code, fp, ok = parseEnroll(`.\install.ps1 -Hub x --hub "10.0.0.2:4788" --code "AB-CD" --fingerprint "sha256:01" -AllowMirror`)
	if !ok || hub != "10.0.0.2:4788" || code != "AB-CD" || fp != "sha256:01" {
		t.Fatalf("quoted: got %q %q %q %v", hub, code, fp, ok)
	}
	if _, _, _, ok := parseEnroll("hello"); ok {
		t.Fatal("accepted text without the command")
	}
}

func TestRoleIsSavedInTheDataFolder(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if r := loadRole(); r != "" {
		t.Fatalf("fresh: %q", r)
	}
	saveRole(roleAgent)
	if r := loadRole(); r != roleAgent {
		t.Fatalf("got %q", r)
	}
}
