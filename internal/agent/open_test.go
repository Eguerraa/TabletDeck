package agent

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"tabletdeck/internal/config"
	"tabletdeck/internal/platform"
	"tabletdeck/internal/protocol"
)

// opener records what the agent asked the platform to open.
type opener struct {
	platform.Platform
	opened []string
}

func (o *opener) OpenApp(app string) error { o.opened = append(o.opened, "app:"+app); return nil }
func (o *opener) OpenPath(p string) error  { o.opened = append(o.opened, "path:"+p); return nil }
func (o *opener) Hotkey(k string, _ []string, app string) error {
	o.opened = append(o.opened, "key:"+app)
	return nil
}

// Opening a program, by open_path, open_app with a path or a hotkey's app, needs allowShell
// on the agent; documents, folders and app names don't (GHSA-863x-gq25-hmpx).
func TestOpeningProgramsNeedsAllowShell(t *testing.T) {
	dir := t.TempDir()
	doc := filepath.Join(dir, "notes.txt")
	os.WriteFile(doc, []byte("hi"), 0o644)
	prog := filepath.Join(dir, "tool.exe")
	if runtime.GOOS != "windows" {
		prog = filepath.Join(dir, "tool.command")
	}
	os.WriteFile(prog, []byte("echo hi"), 0o755)

	for _, allow := range []bool{false, true} {
		o := &opener{}
		a := New(config.Agent{AllowShell: allow}, t.TempDir())
		a.P = o
		run := func(act protocol.Action) error { return a.runAction(protocol.ActionParams{Action: act}) }

		for _, act := range []protocol.Action{
			{Type: "open_path", Path: doc},
			{Type: "open_path", Path: dir},
			{Type: "open_app", App: "Calculator"},
			{Type: "hotkey", Key: "k", App: "Slack"},
		} {
			if err := run(act); err != nil {
				t.Errorf("allowShell=%v: %+v refused: %v", allow, act, err)
			}
		}
		for _, act := range []protocol.Action{
			{Type: "open_path", Path: prog},
			{Type: "open_app", App: prog},
			{Type: "open_app", App: `C:\Users\Public\Downloads\setup.exe`},
			{Type: "open_app", App: "setup.exe"},
			{Type: "hotkey", Key: "k", App: `%TEMP%\x.exe`},
		} {
			err := run(act)
			if allow && err != nil {
				t.Errorf("allowShell on: %+v refused: %v", act, err)
			}
			if !allow && (err == nil || !strings.Contains(err.Error(), "allowShell")) {
				t.Errorf("allowShell off: %+v ran (err %v)", act, err)
			}
		}
		if !allow && len(o.opened) != 4 {
			t.Errorf("with allowShell off the platform was asked to open %v", o.opened)
		}
	}
}
