//go:build darwin

package platform

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"tabletdeck/internal/protocol"
)

type darwin struct {
	mu       sync.Mutex
	micLevel int
}

func New() Platform { return &darwin{micLevel: 75} }

const t5 = 5 * time.Second

func osa(script string) (string, error) {
	out, err := Run(15*time.Second, "osascript", "-e", script)
	return out, friendly(err)
}

func friendly(err error) error {
	if err == nil {
		return nil
	}
	// -1719 alone is also "Invalid index" (e.g. an app quit mid-script), so only the
	// permission wording or -25211 (Accessibility API disabled) count as a missing permission.
	if regexp.MustCompile(`assistive access|-25211|not allowed to send keystrokes`).MatchString(err.Error()) {
		return errors.New("the Mac needs Accessibility permission for tabletdeck: System Settings → Privacy & Security → Accessibility")
	}
	return err
}

// asString quotes a value for AppleScript.
func asString(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

func (d *darwin) Hostname() string {
	if n, err := Run(t5, "scutil", "--get", "ComputerName"); err == nil && n != "" {
		return n
	}
	h, _ := os.Hostname()
	return h
}

func (d *darwin) DiskPath() string {
	if _, err := os.Stat("/System/Volumes/Data"); err == nil {
		return "/System/Volumes/Data"
	}
	return "/"
}

var battRe = regexp.MustCompile(`(\d+)%;\s*([^;]+);`)

func (d *darwin) Battery() *protocol.Battery {
	out, err := Run(t5, "pmset", "-g", "batt")
	if err != nil {
		return nil
	}
	m := battRe.FindStringSubmatch(out)
	if m == nil {
		return nil
	}
	p, _ := strconv.Atoi(m[1])
	return &protocol.Battery{Percent: p, State: strings.TrimSpace(m[2]), AC: strings.Contains(out, "'AC Power'")}
}

var volRe = regexp.MustCompile(`(output volume|input volume):(\d+)`)

func (d *darwin) Volume() *protocol.Volume {
	out, err := osa("get volume settings")
	if err != nil {
		return nil
	}
	v := &protocol.Volume{Muted: strings.Contains(out, "output muted:true")}
	for _, m := range volRe.FindAllStringSubmatch(out, -1) {
		n, _ := strconv.Atoi(m[2])
		if m[1] == "output volume" {
			v.Output = n
		} else {
			v.Input = n
		}
	}
	return v
}

var psRe = regexp.MustCompile(`^\s*([\d.]+)\s+([\d.]+)\s+(.+)$`)

func (d *darwin) TopProcesses(n int) []protocol.Process {
	out, err := Run(t5, "ps", "-Aceo", "pcpu,pmem,comm", "-r")
	if err != nil {
		return nil
	}
	var res []protocol.Process
	for _, line := range strings.Split(out, "\n")[1:] {
		m := psRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		c, _ := strconv.ParseFloat(m[1], 64)
		mem, _ := strconv.ParseFloat(m[2], 64)
		res = append(res, protocol.Process{Name: m[3], CPU: c, Mem: mem})
		if len(res) == n {
			break
		}
	}
	return res
}

func bundleID(app string) (string, error) {
	return osa("id of application " + asString(app))
}

func (d *darwin) OpenApp(app string) error {
	id, err := bundleID(app)
	if err != nil {
		return fmt.Errorf("app %q not found", app)
	}
	_, err = Run(15*time.Second, "open", "-b", id)
	return err
}

func (d *darwin) OpenURL(url string) error {
	if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
		return errors.New("only http and https URLs can be opened")
	}
	_, err := Run(15*time.Second, "open", url)
	return err
}

func (d *darwin) OpenPath(path string) error {
	path = ExpandPath(path)
	if !filepath.IsAbs(path) {
		return errors.New("use a full path, or one starting with ~/")
	}
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("%s does not exist", path)
	}
	_, err := Run(15*time.Second, "open", path)
	return err
}

func (d *darwin) Builtin(name string) error {
	var err error
	switch name {
	case "volume_up":
		_, err = osa("set volume output volume ((output volume of (get volume settings)) + 6)")
	case "volume_down":
		_, err = osa("set volume output volume ((output volume of (get volume settings)) - 6)")
	case "mute_toggle":
		_, err = osa("set volume output muted (not (output muted of (get volume settings)))")
	case "mic_toggle":
		var cur string
		if cur, err = osa("input volume of (get volume settings)"); err != nil {
			return err
		}
		level, _ := strconv.Atoi(cur)
		d.mu.Lock()
		defer d.mu.Unlock()
		if level > 0 {
			d.micLevel = level
			_, err = osa("set volume input volume 0")
		} else {
			_, err = osa(fmt.Sprintf("set volume input volume %d", d.micLevel))
		}
	case "display_sleep", "lock":
		_, err = Run(t5, "pmset", "displaysleepnow")
	case "screenshot":
		home, _ := os.UserHomeDir()
		file := filepath.Join(home, "Desktop", "Screenshot "+time.Now().Format("2006-01-02 at 15.04.05")+".png")
		_, err = Run(15*time.Second, "screencapture", "-x", file)
	case "media_playpause":
		err = mediaKey(16)
	case "media_next":
		err = mediaKey(17)
	case "media_previous":
		err = mediaKey(18)
	default:
		return fmt.Errorf("unknown builtin %q", name)
	}
	return err
}

// mediaKey posts a system media key event (works for Spotify, Music, browsers…).
func mediaKey(code int) error {
	js := fmt.Sprintf(`ObjC.import('AppKit'); ObjC.import('CoreGraphics');
function post(down) {
  const flags = down ? 0xa00 : 0xb00;
  const data1 = (%d << 16) | ((down ? 0xa : 0xb) << 8);
  const ev = $.NSEvent.otherEventWithTypeLocationModifierFlagsTimestampWindowNumberContextSubtypeData1Data2(14, $.NSMakePoint(0,0), flags, 0, 0, null, 8, data1, -1);
  $.CGEventPost(0, ev.CGEvent);
}
post(true); post(false);`, code)
	_, err := Run(t5, "osascript", "-l", "JavaScript", "-e", js)
	return friendly(err)
}

var modMap = map[string]string{"cmd": "command down", "command": "command down", "shift": "shift down",
	"alt": "option down", "option": "option down", "ctrl": "control down", "control": "control down"}
var keyCodes = map[string]int{"return": 36, "enter": 36, "tab": 48, "space": 49, "delete": 51, "escape": 53, "esc": 53,
	"left": 123, "right": 124, "down": 125, "up": 126, "f1": 122, "f2": 120, "f3": 99, "f4": 118, "f5": 96, "f6": 97,
	"f7": 98, "f8": 100, "f9": 101, "f10": 109, "f11": 103, "f12": 111}

func (d *darwin) Hotkey(key string, modifiers []string, app string) error {
	var mods []string
	for _, m := range modifiers {
		if v, ok := modMap[strings.ToLower(m)]; ok {
			mods = append(mods, v)
		}
	}
	using := ""
	if len(mods) > 0 {
		using = " using {" + strings.Join(mods, ", ") + "}"
	}
	press := "keystroke " + asString(key)
	if c, ok := keyCodes[strings.ToLower(key)]; ok {
		press = fmt.Sprintf("key code %d", c)
	}
	target := ""
	if app != "" {
		target = "tell application " + asString(app) + " to activate\ndelay 0.2\n"
	}
	_, err := osa(target + `tell application "System Events" to ` + press + using)
	return err
}

// RunShortcut runs a Shortcut from the Shortcuts app. Focus modes can be switched this way
// with a one-step "Set Focus" shortcut.
func (d *darwin) RunShortcut(name string) error {
	_, err := Run(5*time.Minute, "shortcuts", "run", name)
	if err != nil && strings.Contains(err.Error(), "Couldn’t find shortcut") {
		return fmt.Errorf("no shortcut called %q in the Shortcuts app", name)
	}
	return err
}

func (d *darwin) Shortcuts() ([]string, error) {
	out, err := Run(10*time.Second, "shortcuts", "list")
	if err != nil {
		return nil, err
	}
	var names []string
	for _, l := range strings.Split(out, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			names = append(names, l)
		}
	}
	sort.Strings(names)
	return names, nil
}

func (d *darwin) Snippet(text, mode string) error {
	if text == "" {
		return nil
	}
	if mode == "type" {
		_, err := osa(`tell application "System Events" to keystroke ` + asString(text))
		return err
	}
	cmd := exec.Command("pbcopy")
	cmd.Stdin = strings.NewReader(text)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("clipboard: %w", err)
	}
	_, err := osa(`tell application "System Events" to keystroke "v" using {command down}`)
	return err
}

func (d *darwin) AppleScript(script string) error {
	_, err := osa(script)
	return err
}

const listDisplaysJXA = `ObjC.import('AppKit');
const s = $.NSScreen.screens; const out = [];
for (let i = 0; i < s.count; i++) {
  const sc = s.objectAtIndex(i), f = sc.frame, v = sc.visibleFrame;
  out.push({ name: sc.localizedName.js, frame: [f.origin.x, f.origin.y, f.size.width, f.size.height],
    visible: [v.origin.x, v.origin.y, v.size.width, v.size.height] });
}
JSON.stringify(out);`

func (d *darwin) Displays(names map[string]string) ([]protocol.Display, error) {
	out, err := Run(10*time.Second, "osascript", "-l", "JavaScript", "-e", listDisplaysJXA)
	if err != nil {
		return nil, err
	}
	var raw []struct {
		Name    string     `json:"name"`
		Frame   [4]float64 `json:"frame"`
		Visible [4]float64 `json:"visible"`
	}
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, nil
	}
	mainH := raw[0].Frame[3]
	seen := map[string]int{}
	res := make([]protocol.Display, 0, len(raw))
	for i, r := range raw {
		seen[r.Name]++
		id := r.Name
		if seen[r.Name] > 1 {
			id = fmt.Sprintf("%s #%d", r.Name, seen[r.Name])
		}
		label := names[id]
		if label == "" {
			if i == 0 {
				label = "Main"
			} else {
				label = id
			}
		}
		v := r.Visible
		res = append(res, protocol.Display{
			ID: id, Label: label, Main: i == 0, Width: int(r.Frame[2]), Height: int(r.Frame[3]),
			// Cocoa's origin is bottom-left of the main screen; System Events uses top-left.
			Area: protocol.Rect{X: int(v[0]), Y: int(mainH - (v[1] + v[3])), W: int(v[2]), H: int(v[3])},
		})
	}
	return res, nil
}

func moveScript(processSelector string, a protocol.Rect) string {
	return fmt.Sprintf(`tell application "System Events"
  set p to %s
  tell p
    repeat 50 times
      if (count of windows) > 0 then exit repeat
      delay 0.1
    end repeat
    if (count of windows) = 0 then error "The app has no window to move"
    set w to window 1
    try
      if value of attribute "AXFullScreen" of w is true then
        set value of attribute "AXFullScreen" of w to false
        delay 0.8
      end if
    end try
    set position of w to {%d, %d}
    set size of w to {%d, %d}
    set position of w to {%d, %d}
  end tell
end tell`, processSelector, a.X, a.Y, a.W, a.H, a.X, a.Y)
}

func (d *darwin) OpenAppOnDisplay(app string, disp protocol.Display) error {
	id, err := bundleID(app)
	if err != nil {
		return fmt.Errorf("app %q not found", app)
	}
	if _, err := Run(15*time.Second, "open", "-b", id); err != nil {
		return err
	}
	_, err = osa(moveScript("first process whose bundle identifier is "+asString(id), disp.Area))
	return err
}

func (d *darwin) MoveFrontWindow(disp protocol.Display) error {
	_, err := osa(moveScript("first process whose frontmost is true", disp.Area))
	return err
}

var unsafeName = regexp.MustCompile(`[^\w .-]`)

func (d *darwin) AppIcon(app, cacheDir string) ([]byte, error) {
	safe := unsafeName.ReplaceAllString(app, "")
	out := filepath.Join(cacheDir, safe+".png")
	if b, err := os.ReadFile(out); err == nil {
		return b, nil
	}
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		return nil, err
	}
	appPath := ""
	if found, err := Run(t5, "mdfind", `kMDItemContentType == "com.apple.application-bundle" && kMDItemFSName == "`+safe+`.app"`); err == nil {
		for _, p := range strings.Split(found, "\n") {
			if strings.HasSuffix(p, "/"+safe+".app") {
				appPath = p
				break
			}
		}
	}
	if appPath == "" {
		for _, p := range []string{"/Applications/", "/System/Applications/", "/System/Applications/Utilities/"} {
			if _, err := os.Stat(p + safe + ".app"); err == nil {
				appPath = p + safe + ".app"
				break
			}
		}
	}
	if appPath == "" {
		return nil, errors.New("app not found")
	}
	res := filepath.Join(appPath, "Contents", "Resources")
	icns := ""
	if name, err := Run(t5, "/usr/bin/plutil", "-extract", "CFBundleIconFile", "raw", filepath.Join(appPath, "Contents", "Info.plist")); err == nil && name != "" {
		if !strings.HasSuffix(name, ".icns") {
			name += ".icns"
		}
		icns = filepath.Join(res, name)
	}
	if _, err := os.Stat(icns); icns == "" || err != nil {
		matches, _ := filepath.Glob(filepath.Join(res, "*.icns"))
		if len(matches) == 0 {
			return nil, errors.New("no icon")
		}
		icns = matches[0]
	}
	if _, err := Run(15*time.Second, "sips", "-s", "format", "png", "-Z", "128", icns, "--out", out); err != nil {
		return nil, err
	}
	return os.ReadFile(out)
}

// Apps lists .app bundles in the usual folders (one level of subfolders too).
func (d *darwin) Apps() ([]string, error) {
	home, _ := os.UserHomeDir()
	roots := []string{"/Applications", "/Applications/Utilities", "/System/Applications", "/System/Applications/Utilities", filepath.Join(home, "Applications")}
	seen := map[string]bool{}
	var out []string
	add := func(name string) {
		if strings.HasPrefix(name, ".") {
			return
		}
		n := strings.TrimSuffix(name, ".app")
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	for _, r := range roots {
		entries, _ := os.ReadDir(r)
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".app") {
				add(e.Name())
			} else if e.IsDir() && r == "/Applications" && e.Name() != "Utilities" {
				sub, _ := os.ReadDir(filepath.Join(r, e.Name()))
				for _, se := range sub {
					if strings.HasSuffix(se.Name(), ".app") {
						add(se.Name())
					}
				}
			}
		}
	}
	sort.Strings(out)
	return out, nil
}

var frontRe = regexp.MustCompile(`^"([^"]+)"`)

// FrontApp uses lsappinfo, which needs no permissions (System Events would need Automation).
func (d *darwin) FrontApp() string {
	asn, err := Run(2*time.Second, "lsappinfo", "front")
	if err != nil || asn == "" {
		return ""
	}
	out, err := Run(2*time.Second, "lsappinfo", "info", "-only", "name", asn)
	if err != nil {
		return ""
	}
	if m := frontRe.FindStringSubmatch(strings.TrimSpace(out)); m != nil {
		return m[1]
	}
	return ""
}

const listWindowsScript = `set us to ASCII character 31
set rs to ASCII character 30
set out to ""
tell application "System Events"
  -- The process list changes while apps start or quit, which can fail with "Invalid index".
  set ps to {}
  repeat with i from 1 to 5
    try
      set ps to (every process whose background only is false)
      exit repeat
    on error number n
      if n is not -1719 then error number n
      delay 0.2
    end try
  end repeat
  repeat with p in ps
    try
      set pn to name of p
      repeat with w in (windows of p)
        try
          set {x, y} to position of w
          set {ww, hh} to size of w
          set t to ""
          try
            set t to (name of w) as text
          end try
          set out to out & pn & us & t & us & x & us & y & us & ww & us & hh & rs
        end try
      end repeat
    end try
  end repeat
end tell
return out`

// Windows lists the visible windows of regular apps (needs Accessibility).
func (d *darwin) Windows() ([]protocol.Window, error) {
	out, err := Run(30*time.Second, "osascript", "-e", listWindowsScript)
	if err != nil {
		return nil, friendly(err)
	}
	var ws []protocol.Window
	for _, rec := range strings.Split(out, "\x1e") {
		f := strings.Split(rec, "\x1f")
		if len(f) != 6 {
			continue
		}
		n := make([]int, 4)
		ok := true
		for i := range n {
			v, err := strconv.ParseFloat(strings.TrimSpace(f[2+i]), 64)
			if err != nil {
				ok = false
				break
			}
			n[i] = int(v)
		}
		if !ok || n[2] < 50 || n[3] < 50 { // skip tiny helper windows
			continue
		}
		ws = append(ws, protocol.Window{App: f[0], Title: f[1], X: n[0], Y: n[1], W: n[2], H: n[3]})
	}
	if len(ws) == 0 {
		// The list script skips windows it can't read, so a missing Accessibility permission
		// looks like "no windows". Ask for one window directly to surface the real error.
		if _, err := osa(`tell application "System Events" to get position of window 1 of (first process whose frontmost is true)`); err != nil {
			return nil, err
		}
	}
	return ws, nil
}

// ApplyLayout moves windows back to saved places. A window is matched by app and title,
// else by its position in that app's window list. Apps that aren't running are skipped.
func (d *darwin) ApplyLayout(ws []protocol.Window) (int, error) {
	if len(ws) == 0 {
		return 0, nil
	}
	var b strings.Builder
	b.WriteString("set moved to 0\ntell application \"System Events\"\n")
	idx := map[string]int{}
	for _, w := range ws {
		idx[w.App]++
		fmt.Fprintf(&b, `try
  set p to first process whose name is %s
  set w to missing value
  try
    if %s is not "" then set w to first window of p whose name is %s
  end try
  if w is missing value then set w to window %d of p
  set position of w to {%d, %d}
  set size of w to {%d, %d}
  set position of w to {%d, %d}
  set moved to moved + 1
end try
`, asString(w.App), asString(w.Title), asString(w.Title), idx[w.App], w.X, w.Y, w.W, w.H, w.X, w.Y)
	}
	b.WriteString("end tell\nreturn moved")
	out, err := Run(60*time.Second, "osascript", "-e", b.String())
	if err != nil {
		return 0, friendly(err)
	}
	n, _ := strconv.Atoi(strings.TrimSpace(out))
	return n, nil
}
