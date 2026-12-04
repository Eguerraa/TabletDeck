// Package platform holds the OS-specific parts of the agent. Each OS has its own file
// (build tags); anything not implemented on an OS returns ErrUnsupported.
package platform

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"time"

	"tabletdeck/internal/protocol"
)

var ErrUnsupported = errors.New("not supported on this OS yet")

// Platform is implemented once per OS.
type Platform interface {
	Hostname() string
	Battery() *protocol.Battery
	Volume() *protocol.Volume
	TopProcesses(n int) []protocol.Process
	DiskPath() string

	OpenApp(app string) error
	OpenURL(url string) error
	OpenPath(path string) error
	Builtin(name string) error
	Hotkey(key string, modifiers []string, app string) error
	AppleScript(script string) error
	RunShortcut(name string) error
	Shortcuts() ([]string, error)
	// Snippet inserts text into the active app: "paste" via the clipboard (left holding the text), or "type" as keystrokes.
	Snippet(text, mode string) error

	Displays(names map[string]string) ([]protocol.Display, error)
	OpenAppOnDisplay(app string, d protocol.Display) error
	MoveFrontWindow(d protocol.Display) error
	AppIcon(app string, cacheDir string) ([]byte, error)
	Apps() ([]string, error) // installed apps, for the admin app's button picker
	FrontApp() string        // name of the app in front, "" if unknown
	Windows() ([]protocol.Window, error)
	ApplyLayout(ws []protocol.Window) (moved int, err error)

	// Home screen
	NowPlaying() (*protocol.NowPlaying, error)
	Media(cmd, player string) error // cmd: playpause, next, previous
	Seek(player string, seconds float64) error
	Badges() (map[string]string, error) // counts on Dock icons, by app name
	CalendarEvents(days int) ([]protocol.CalEvent, error)
}

// Run executes a program with a timeout and returns trimmed stdout; stderr becomes the error.
func Run(timeout time.Duration, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", errors.New(msg)
	}
	return strings.TrimSpace(string(out)), nil
}
