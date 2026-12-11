package platform

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

type fakeInfo struct {
	dir  bool
	mode fs.FileMode
}

func (f fakeInfo) Name() string       { return "" }
func (f fakeInfo) Size() int64        { return 0 }
func (f fakeInfo) Mode() fs.FileMode  { return f.mode }
func (f fakeInfo) ModTime() time.Time { return time.Time{} }
func (f fakeInfo) IsDir() bool        { return f.dir }
func (f fakeInfo) Sys() any           { return nil }

func TestOpensProgramRules(t *testing.T) {
	file, exe, dir := fakeInfo{mode: 0o644}, fakeInfo{mode: 0o755}, fakeInfo{dir: true, mode: 0o755 | fs.ModeDir}
	for _, c := range []struct {
		goos, path string
		fi         fakeInfo
		want       bool
	}{
		{"windows", `C:\Users\me\Documents\report.pdf`, file, false},
		{"windows", `C:\Users\me\Documents\REPORT.PDF`, file, false},
		{"windows", `C:\Users\me\Pictures\cat.jpg`, file, false},
		{"windows", `C:\Users\me\Downloads`, dir, false},
		{"windows", `C:\x\folder.exe`, dir, false},
		{"windows", `C:\x\README`, file, false},
		{"windows", `C:\Users\me\Downloads\setup.exe`, file, true},
		{"windows", `C:\Users\me\Downloads\SETUP.EXE`, file, true},
		{"windows", `C:\Users\me\Downloads\setup.exe. .`, file, true},
		{"windows", `C:\Users\me\Desktop\Tool.lnk`, file, true},
		{"windows", `C:\x\run.bat`, file, true},
		{"windows", `C:\x\a.ps1`, file, true},
		{"windows", `C:\x\a.theme`, file, true},    // not in any list of programs: unknown types are refused
		{"windows", `C:\x\a.sh`, file, true},       // Git Bash runs it
		{"windows", `C:\x\a.anything`, file, true}, // whatever handler is registered
		{"windows", `C:\x\doc.xml`, file, true},    // Office opens Word XML, macros included
		{"windows", `C:\x\notes.txt:hidden.exe`, file, true},
		{"windows", `C:\x\notes.txt:x`, file, true},
		{"windows", `C:\x\Control.{21EC2020-3AEA-1069-A2DD-08002B30309D}`, dir, true},
		{"windows", `\\server\share\report.pdf`, file, true},
		{"windows", `//server/share/folder`, dir, true},
		{"darwin", "/Users/me/Documents/report.pdf", file, false},
		{"darwin", "/Volumes/USB/report.pdf", exe, false}, // FAT and SMB volumes mark every file executable
		{"darwin", "/Users/me/Downloads", dir, false},
		{"darwin", "/Users/me/Projects.2024", dir, false},
		{"darwin", "/Users/me/notes", file, false},
		{"darwin", "/Users/me/Downloads/Evil.app", dir, true},
		{"darwin", "/Users/me/Downloads/Flow.workflow", dir, true},
		{"darwin", "/Users/me/Downloads/run.command", file, true},
		{"darwin", "/Users/me/Downloads/run.COMMAND", file, true},
		{"darwin", "/Users/me/bin/tool", exe, true},
		{"darwin", "/Users/me/Downloads/Installer.pkg", file, true},
		{"darwin", "/Users/me/link.webloc", file, true},
	} {
		if got := opensProgram(c.goos, c.path, c.fi); got != c.want {
			t.Errorf("%s %s: got %v, want %v", c.goos, c.path, got, c.want)
		}
	}
}

func writeFile(t *testing.T, p string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(p, []byte("echo hi"), mode); err != nil {
		t.Fatal(err)
	}
}

func TestOpensProgramOnDisk(t *testing.T) {
	dir := t.TempDir()
	doc := filepath.Join(dir, "notes.txt")
	writeFile(t, doc, 0o644)
	prog := filepath.Join(dir, "tool.command")
	if runtime.GOOS == "windows" {
		prog = filepath.Join(dir, "tool.exe")
	}
	writeFile(t, prog, 0o755)

	if OpensProgram(doc) || OpensProgram(dir) {
		t.Fatal("a document or a folder was refused")
	}
	if !OpensProgram(prog) {
		t.Fatal("a program was allowed")
	}
	if OpensProgram(filepath.Join(dir, "missing.exe")) {
		t.Fatal("a missing file counts as a program (OpenPath refuses it anyway)")
	}
	if !OpensProgram("notes.txt") || !OpensProgram("-a") {
		t.Fatal("a relative path was allowed")
	}
	link := filepath.Join(dir, "report.pdf")
	if err := os.Symlink(prog, link); err != nil {
		t.Log("no symlinks here:", err)
	} else if !OpensProgram(link) {
		t.Fatal("a document-named link to a program was allowed")
	}
}

func TestOpensProgramMacBundles(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS only")
	}
	dir := t.TempDir()
	app := filepath.Join(dir, "Holiday Photos") // a bundle needs no extension
	if err := os.MkdirAll(filepath.Join(app, "Contents"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(app, "Contents", "Info.plist"), 0o644)
	if !OpensProgram(app) {
		t.Fatal("an app bundle without an extension was allowed")
	}
	evil := filepath.Join(dir, "Evil.app")
	if err := os.MkdirAll(evil, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{evil, evil + "/", evil + "/.", evil + "/Contents/.."} {
		if !OpensProgram(p) {
			t.Errorf("%s was allowed", p)
		}
	}
}

// A short 8.3 name can end in a document type while the real name doesn't: NOTES~1.TXT for
// notes.txtx. Windows opens the real file, so the short name must be refused too. (It is,
// because the link check resolves the path to its long name.) Windows only in effect.
func TestShortNameIsJudgedByRealName(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "notes.txtx")
	if err := os.WriteFile(real, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !OpensProgram(real) {
		t.Fatal("an unknown type must be refused")
	}
	short := shortPathForTest(real)
	if short == "" || short == real {
		t.Skip("no 8.3 short names on this system or volume")
	}
	if !strings.HasSuffix(strings.ToUpper(short), ".TXT") {
		t.Skipf("short name %s doesn't end in .TXT", short)
	}
	if !OpensProgram(short) {
		t.Fatalf("%s (short for %s) was allowed as a text file", short, real)
	}
}
