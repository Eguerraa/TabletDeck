//go:build !darwin

package platform

import (
	"os"
	"runtime"

	"tabletdeck/internal/protocol"
)

// generic is used on Windows and Linux until their own implementations land
// (milestones 2 and 5). Stats work everywhere through gopsutil; actions don't yet.
type generic struct{}

func New() Platform { return generic{} }

func (generic) Hostname() string {
	h, _ := os.Hostname()
	return h
}

func (generic) DiskPath() string {
	if runtime.GOOS == "windows" {
		return `C:\`
	}
	return "/"
}

func (generic) Battery() *protocol.Battery             { return nil }
func (generic) Volume() *protocol.Volume               { return nil }
func (generic) TopProcesses(int) []protocol.Process    { return nil }
func (generic) OpenApp(string) error                   { return ErrUnsupported }
func (generic) OpenURL(string) error                   { return ErrUnsupported }
func (generic) OpenPath(string) error                  { return ErrUnsupported }
func (generic) Builtin(string) error                   { return ErrUnsupported }
func (generic) Hotkey(string, []string, string) error  { return ErrUnsupported }
func (generic) AppleScript(string) error               { return ErrUnsupported }
func (generic) RunShortcut(string) error               { return ErrUnsupported }
func (generic) Shortcuts() ([]string, error)           { return nil, nil }
func (generic) Snippet(string, string) error           { return ErrUnsupported }
func (generic) MoveFrontWindow(protocol.Display) error { return ErrUnsupported }
func (generic) AppIcon(string, string) ([]byte, error) { return nil, ErrUnsupported }
func (generic) OpenAppOnDisplay(string, protocol.Display) error {
	return ErrUnsupported
}
func (generic) Apps() ([]string, error)                    { return nil, ErrUnsupported }
func (generic) FrontApp() string                           { return "" }
func (generic) Windows() ([]protocol.Window, error)        { return nil, ErrUnsupported }
func (generic) ApplyLayout([]protocol.Window) (int, error) { return 0, ErrUnsupported }
func (generic) Displays(map[string]string) ([]protocol.Display, error) {
	return nil, nil
}

func (generic) NowPlaying() (*protocol.NowPlaying, error)       { return nil, ErrUnsupported }
func (generic) Media(string, string) error                      { return ErrUnsupported }
func (generic) Seek(string, float64) error                      { return ErrUnsupported }
func (generic) Badges() (map[string]string, error)              { return nil, ErrUnsupported }
func (generic) CalendarEvents(int) ([]protocol.CalEvent, error) { return nil, ErrUnsupported }
