package platform

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

// A Finder alias opens its target whatever it's called, so "notes.txt" can run a script.
func TestFinderAliasIsAProgram(t *testing.T) {
	dir := t.TempDir()
	for _, c := range []struct {
		name string
		info []byte
	}{
		{"alias", func() []byte { b := make([]byte, 32); b[8] = 0x80; return b }()},        // kIsAlias
		{"appl", func() []byte { b := make([]byte, 32); copy(b, "APPLabcd"); return b }()}, // type code APPL
	} {
		p := filepath.Join(dir, c.name+".txt")
		if err := os.WriteFile(p, []byte("book"), 0o644); err != nil {
			t.Fatal(err)
		}
		if OpensProgram(p) {
			t.Fatalf("%s: a plain text file was refused", c.name)
		}
		if err := unix.Setxattr(p, "com.apple.FinderInfo", c.info, 0); err != nil {
			t.Skip("can't set Finder info here:", err)
		}
		if !OpensProgram(p) {
			t.Errorf("%s: allowed", c.name)
		}
	}
}
