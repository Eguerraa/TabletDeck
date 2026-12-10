//go:build windows

package platform

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/shirou/gopsutil/v4/mem"
	"github.com/shirou/gopsutil/v4/process"
	"golang.org/x/sys/windows"

	"tabletdeck/internal/protocol"
)

// win is the Windows agent. Win32 calls cover apps, keys, windows and displays; the
// tabletdeck-system helper (C++, next to the binary) covers music, volume and app icons,
// which need WinRT or COM.
type win struct {
	mu     sync.Mutex
	appsMu sync.Mutex // one Get-StartApps at a time
	apps   struct {
		list []startApp
		at   time.Time
	}
	procs   map[int32]procSample // last CPU times, for TopProcesses
	procsAt time.Time
	descs   sync.Map // exe path → app name
	vol     struct {
		v  *protocol.Volume
		at time.Time
	}
	art struct {
		key, data string
		tries     int       // cover reads tried for this track
		last      time.Time // when the last one was tried
	}
}

type startApp struct {
	Name  string `json:"Name"`
	AppID string `json:"AppID"`
}

type procSample struct {
	cpu  float64 // seconds
	name string
}

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")
	shell32  = windows.NewLazySystemDLL("shell32.dll")
	version  = windows.NewLazySystemDLL("version.dll")
	dwmapi   = windows.NewLazySystemDLL("dwmapi.dll")

	pSendInput                 = user32.NewProc("SendInput")
	pVkKeyScanW                = user32.NewProc("VkKeyScanW")
	pEnumWindows               = user32.NewProc("EnumWindows")
	pEnumChildWindows          = user32.NewProc("EnumChildWindows")
	pGetWindowTextW            = user32.NewProc("GetWindowTextW")
	pGetWindowTextLengthW      = user32.NewProc("GetWindowTextLengthW")
	pIsWindowVisible           = user32.NewProc("IsWindowVisible")
	pIsIconic                  = user32.NewProc("IsIconic")
	pIsZoomed                  = user32.NewProc("IsZoomed")
	pGetWindow                 = user32.NewProc("GetWindow")
	pGetWindowLongW            = user32.NewProc("GetWindowLongW")
	pGetWindowRect             = user32.NewProc("GetWindowRect")
	pSetWindowPos              = user32.NewProc("SetWindowPos")
	pShowWindow                = user32.NewProc("ShowWindow")
	pSetForegroundWindow       = user32.NewProc("SetForegroundWindow")
	pGetForegroundWindow       = user32.NewProc("GetForegroundWindow")
	pGetWindowThreadProcessId  = user32.NewProc("GetWindowThreadProcessId")
	pEnumDisplayMonitors       = user32.NewProc("EnumDisplayMonitors")
	pGetMonitorInfoW           = user32.NewProc("GetMonitorInfoW")
	pPostMessageW              = user32.NewProc("PostMessageW")
	pLockWorkStation           = user32.NewProc("LockWorkStation")
	pOpenClipboard             = user32.NewProc("OpenClipboard")
	pEmptyClipboard            = user32.NewProc("EmptyClipboard")
	pSetClipboardData          = user32.NewProc("SetClipboardData")
	pCloseClipboard            = user32.NewProc("CloseClipboard")
	pSetProcessDpiAwarenessCtx = user32.NewProc("SetProcessDpiAwarenessContext")
	pGetSystemPowerStatus      = kernel32.NewProc("GetSystemPowerStatus")
	pGlobalAlloc               = kernel32.NewProc("GlobalAlloc")
	pGlobalLock                = kernel32.NewProc("GlobalLock")
	pGlobalUnlock              = kernel32.NewProc("GlobalUnlock")
	pGlobalFree                = kernel32.NewProc("GlobalFree")
	pShellExecuteW             = shell32.NewProc("ShellExecuteW")
	pGetFileVersionInfoSizeW   = version.NewProc("GetFileVersionInfoSizeW")
	pGetFileVersionInfoW       = version.NewProc("GetFileVersionInfoW")
	pVerQueryValueW            = version.NewProc("VerQueryValueW")
	pDwmGetWindowAttribute     = dwmapi.NewProc("DwmGetWindowAttribute")
)

func New() Platform {
	// Physical pixels everywhere, so window and display rectangles agree on every monitor.
	if pSetProcessDpiAwarenessCtx.Find() == nil {
		pSetProcessDpiAwarenessCtx.Call(^uintptr(3)) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 (-4)
	}
	return &win{procs: map[int32]procSample{}}
}

const t5w = 5 * time.Second

// ---------- helper ----------

func helperPath() (string, error) {
	if p := os.Getenv("TABLETDECK_SYSTEM"); p != "" {
		return p, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	p := filepath.Join(filepath.Dir(exe), "tabletdeck-system.exe")
	if _, err := os.Stat(p); err != nil {
		return "", errors.New("tabletdeck-system.exe is missing next to tabletdeck.exe; reinstall TabletDeck")
	}
	return p, nil
}

// hiddenRun runs a console program without flashing a window.
func hiddenRun(timeout time.Duration, name string, args ...string) ([]byte, error) {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	timer := time.AfterFunc(timeout, func() {
		if cmd.Process != nil {
			cmd.Process.Kill()
		}
	})
	defer timer.Stop()
	return cmd.Output()
}

// helper runs tabletdeck-system and decodes its JSON answer into v (when v isn't nil).
func helper(v any, args ...string) error {
	p, err := helperPath()
	if err != nil {
		return err
	}
	out, runErr := hiddenRun(10*time.Second, p, args...)
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(out, &e) == nil && e.Error != "" {
		return errors.New(e.Error)
	}
	if runErr != nil {
		return fmt.Errorf("tabletdeck-system: %v", runErr)
	}
	if v != nil {
		return json.Unmarshal(out, v)
	}
	return nil
}

// ---------- stats ----------

func (*win) Hostname() string {
	h, _ := os.Hostname()
	return h
}

func (*win) DiskPath() string {
	if d := os.Getenv("SystemDrive"); d != "" {
		return d + `\`
	}
	return `C:\`
}

type powerStatus struct {
	ACLineStatus, BatteryFlag, BatteryLifePercent, SystemStatusFlag byte
	BatteryLifeTime, BatteryFullLifeTime                            uint32
}

func (*win) Battery() *protocol.Battery {
	var ps powerStatus
	if r, _, _ := pGetSystemPowerStatus.Call(uintptr(unsafe.Pointer(&ps))); r == 0 {
		return nil
	}
	if ps.BatteryFlag&128 != 0 || ps.BatteryFlag == 255 || ps.BatteryLifePercent > 100 {
		return nil // no battery, or unknown
	}
	b := &protocol.Battery{Percent: int(ps.BatteryLifePercent), AC: ps.ACLineStatus == 1}
	switch {
	case ps.BatteryFlag&8 != 0:
		b.State = "charging"
	case b.AC && b.Percent >= 100:
		b.State = "charged"
	case b.AC:
		b.State = "AC attached"
	default:
		b.State = "discharging"
	}
	return b
}

// Volume asks the helper at most every two seconds; stats and the Dashboard both ask.
func (w *win) Volume() *protocol.Volume {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.vol.v != nil && time.Since(w.vol.at) < 2*time.Second {
		v := *w.vol.v
		return &v
	}
	var v protocol.Volume
	if err := helper(&v, "volume"); err != nil {
		return nil
	}
	w.vol.v, w.vol.at = &v, time.Now()
	c := v
	return &c
}

func (w *win) setVolume(args ...string) error {
	var v protocol.Volume
	err := helper(&v, append([]string{"volume"}, args...)...)
	if err == nil {
		w.mu.Lock()
		w.vol.v, w.vol.at = &v, time.Now()
		w.mu.Unlock()
	}
	return err
}

// TopProcesses ranks processes by CPU since the previous call, in percent of one core (like ps).
func (w *win) TopProcesses(n int) []protocol.Process {
	procs, err := process.Processes()
	if err != nil {
		return nil
	}
	vm, _ := mem.VirtualMemory()
	w.mu.Lock()
	defer w.mu.Unlock()
	now := time.Now()
	elapsed := now.Sub(w.procsAt).Seconds()
	next := make(map[int32]procSample, len(procs))
	var res []protocol.Process
	for _, p := range procs {
		if p.Pid == 0 || p.Pid == 4 {
			continue // System Idle Process and System
		}
		t, err := p.Times()
		if err != nil {
			continue
		}
		cpu := t.User + t.System
		prev, seen := w.procs[p.Pid]
		name := prev.name
		if !seen || name == "" {
			if name, err = p.Name(); err != nil {
				continue
			}
			name = strings.TrimSuffix(name, ".exe")
		}
		next[p.Pid] = procSample{cpu: cpu, name: name}
		if !seen || elapsed <= 0 || w.procsAt.IsZero() {
			continue
		}
		pc := (cpu - prev.cpu) / elapsed * 100
		if pc < 0 {
			pc = 0
		}
		var memPct float64
		if vm != nil && vm.Total > 0 {
			if mi, err := p.MemoryInfo(); err == nil {
				memPct = float64(mi.RSS) / float64(vm.Total) * 100
			}
		}
		res = append(res, protocol.Process{Name: name, CPU: round1(pc), Mem: round1(memPct)})
	}
	w.procs, w.procsAt = next, now
	sort.Slice(res, func(i, j int) bool { return res[i].CPU > res[j].CPU })
	if len(res) > n {
		res = res[:n]
	}
	return res
}

func round1(f float64) float64 { return float64(int(f*10+0.5)) / 10 }

// ---------- opening things ----------

func shellOpen(target string) error {
	verb, _ := windows.UTF16PtrFromString("open")
	file, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	r, _, _ := pShellExecuteW.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(file)), 0, 0, 1)
	if r <= 32 {
		return fmt.Errorf("Windows couldn't open %s (error %d)", target, r)
	}
	return nil
}

// startApps lists the Start menu's apps (classic and Store) with their AppIDs, cached for ten minutes.
func (w *win) startApps(refresh bool) ([]startApp, error) {
	// One PowerShell at a time: callers that arrive while it runs get its result.
	w.appsMu.Lock()
	defer w.appsMu.Unlock()
	w.mu.Lock()
	fresh := w.apps.list != nil && (time.Since(w.apps.at) < 10*time.Minute && !refresh || time.Since(w.apps.at) < time.Minute)
	if fresh {
		l := w.apps.list
		w.mu.Unlock()
		return l, nil
	}
	w.mu.Unlock()
	out, err := hiddenRun(30*time.Second, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
		"[Console]::OutputEncoding=[Text.Encoding]::UTF8; Get-StartApps | Select-Object Name,AppID | ConvertTo-Json -Compress")
	if err != nil {
		return nil, fmt.Errorf("listing apps: %v", err)
	}
	var list []startApp
	if err := json.Unmarshal(out, &list); err != nil {
		var one startApp // a single app comes back as an object
		if json.Unmarshal(out, &one) != nil {
			return nil, fmt.Errorf("listing apps: %v", err)
		}
		list = []startApp{one}
	}
	keep := list[:0]
	for _, a := range list {
		l := strings.ToLower(a.Name)
		if a.Name == "" || strings.HasPrefix(strings.ToLower(a.AppID), "http") || strings.HasPrefix(l, "uninstall") ||
			strings.Contains(l, "uninstall ") || strings.HasSuffix(l, " uninstall") {
			continue
		}
		keep = append(keep, a)
	}
	w.mu.Lock()
	w.apps.list, w.apps.at = keep, time.Now()
	w.mu.Unlock()
	return keep, nil
}

func (w *win) findApp(name string) (startApp, bool) {
	for refresh := false; ; refresh = true {
		list, err := w.startApps(refresh)
		if err != nil {
			return startApp{}, false
		}
		for _, a := range list {
			if strings.EqualFold(a.Name, name) {
				return a, true
			}
		}
		if refresh {
			return startApp{}, false
		}
	}
}

func (w *win) Apps() ([]string, error) {
	list, err := w.startApps(false)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []string
	for _, a := range list {
		if !seen[a.Name] {
			seen[a.Name] = true
			out = append(out, a.Name)
		}
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i]) < strings.ToLower(out[j]) })
	return out, nil
}

// OpenApp starts an app from the Start menu by its name, or a program by its path.
func (w *win) OpenApp(app string) error {
	// A program path doesn't need the Start menu list (reading it starts PowerShell).
	if strings.ContainsAny(app, `\/`) || strings.HasSuffix(strings.ToLower(app), ".exe") {
		return shellOpen(expandPath(app))
	}
	if a, ok := w.findApp(app); ok {
		return shellOpen(`shell:AppsFolder\` + a.AppID)
	}
	return fmt.Errorf("app %q isn't in the Start menu", app)
}

func (*win) OpenURL(url string) error {
	if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
		return errors.New("only http and https URLs can be opened")
	}
	return shellOpen(url)
}

func expandPath(p string) string {
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		home, _ := os.UserHomeDir()
		p = filepath.Join(home, p[2:])
	}
	return os.ExpandEnv(regexp.MustCompile(`%([A-Za-z0-9_]+)%`).ReplaceAllString(p, "$${$1}"))
}

func (*win) OpenPath(path string) error {
	path = expandPath(path)
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("%s does not exist", path)
	}
	return shellOpen(path)
}

var unsafeIconName = regexp.MustCompile(`[^\w .-]`)

func (w *win) AppIcon(app, cacheDir string) ([]byte, error) {
	out := filepath.Join(cacheDir, unsafeIconName.ReplaceAllString(app, "")+".png")
	if b, err := os.ReadFile(out); err == nil {
		return b, nil
	}
	a, ok := w.findApp(app)
	if !ok {
		return nil, errors.New("app not found")
	}
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		return nil, err
	}
	if err := helper(nil, "icon", a.AppID, out); err != nil {
		return nil, err
	}
	return os.ReadFile(out)
}

// AppleScript and Shortcuts are macOS features.
func (*win) AppleScript(string) error     { return errors.New("AppleScript buttons only work on a Mac") }
func (*win) RunShortcut(string) error     { return errors.New("Shortcuts buttons only work on a Mac") }
func (*win) Shortcuts() ([]string, error) { return nil, nil }
func (*win) Badges() (map[string]string, error) {
	return nil, ErrUnsupported // Windows doesn't let other programs read taskbar badges
}
func (*win) CalendarEvents(int) ([]protocol.CalEvent, error) {
	return nil, ErrUnsupported // Windows only opens its calendar to Store apps; the hub reads a Mac's instead
}

// ---------- keyboard ----------

// keyInput is Win32's INPUT for a keyboard event, laid out for 64-bit Windows.
type keyInput struct {
	typ   uint32
	_     uint32
	vk    uint16
	scan  uint16
	flags uint32
	time  uint32
	_     uint32
	extra uintptr
	_     [8]byte
}

const (
	keyUp       = 0x0002
	keyUnicode  = 0x0004
	keyExtended = 0x0001
)

func sendKeys(in []keyInput) error {
	if len(in) == 0 {
		return nil
	}
	for i := range in {
		in[i].typ = 1 // INPUT_KEYBOARD
	}
	n, _, err := pSendInput.Call(uintptr(len(in)), uintptr(unsafe.Pointer(&in[0])), unsafe.Sizeof(in[0]))
	if int(n) != len(in) {
		return fmt.Errorf("Windows blocked the key press (%v); this happens when an app running as administrator is in front", err)
	}
	return nil
}

var extendedVK = map[uint16]bool{0x21: true, 0x22: true, 0x23: true, 0x24: true, 0x25: true, 0x26: true, 0x27: true, 0x28: true, 0x2D: true, 0x2E: true, 0x5B: true}

func down(vk uint16) keyInput {
	k := keyInput{vk: vk}
	if extendedVK[vk] {
		k.flags = keyExtended
	}
	return k
}
func up(vk uint16) keyInput { k := down(vk); k.flags |= keyUp; return k }

func tap(vk uint16) error { return sendKeys([]keyInput{down(vk), up(vk)}) }

// Mac-style button settings work on Windows too: cmd becomes Ctrl, option becomes Alt.
var winMods = map[string]uint16{"cmd": 0x11, "command": 0x11, "ctrl": 0x11, "control": 0x11, "shift": 0x10,
	"alt": 0x12, "option": 0x12, "win": 0x5B, "windows": 0x5B, "super": 0x5B, "meta": 0x5B}

var winKeys = map[string]uint16{"return": 0x0D, "enter": 0x0D, "tab": 0x09, "space": 0x20, "delete": 0x08, "backspace": 0x08,
	"forwarddelete": 0x2E, "del": 0x2E, "escape": 0x1B, "esc": 0x1B, "left": 0x25, "up": 0x26, "right": 0x27, "down": 0x28,
	"home": 0x24, "end": 0x23, "pageup": 0x21, "pagedown": 0x22, "insert": 0x2D, "printscreen": 0x2C,
	"f1": 0x70, "f2": 0x71, "f3": 0x72, "f4": 0x73, "f5": 0x74, "f6": 0x75, "f7": 0x76, "f8": 0x77, "f9": 0x78,
	"f10": 0x79, "f11": 0x7A, "f12": 0x7B}

func (w *win) Hotkey(key string, modifiers []string, app string) error {
	var vk uint16
	var extra []uint16 // modifiers the key itself needs, e.g. Shift for "?"
	if v, ok := winKeys[strings.ToLower(key)]; ok {
		vk = v
	} else if r := []rune(key); len(r) == 1 && r[0] < 0x10000 {
		res, _, _ := pVkKeyScanW.Call(uintptr(r[0]))
		if int16(res) == -1 {
			return fmt.Errorf("no key for %q on this keyboard layout", key)
		}
		vk = uint16(res & 0xff)
		sh := (res >> 8) & 0xff
		if sh&1 != 0 {
			extra = append(extra, 0x10)
		}
		if sh&2 != 0 {
			extra = append(extra, 0x11)
		}
		if sh&4 != 0 {
			extra = append(extra, 0x12)
		}
	} else {
		return fmt.Errorf("unknown key %q", key)
	}
	var mods []uint16
	seen := map[uint16]bool{}
	for _, m := range modifiers {
		if v, ok := winMods[strings.ToLower(m)]; ok && !seen[v] {
			seen[v] = true
			mods = append(mods, v)
		}
	}
	for _, v := range extra {
		if !seen[v] {
			seen[v] = true
			mods = append(mods, v)
		}
	}
	if app != "" {
		if err := w.activate(app); err != nil {
			return err
		}
		time.Sleep(200 * time.Millisecond)
	}
	var in []keyInput
	for _, m := range mods {
		in = append(in, down(m))
	}
	in = append(in, down(vk), up(vk))
	for i := len(mods) - 1; i >= 0; i-- {
		in = append(in, up(mods[i]))
	}
	return sendKeys(in)
}

func (w *win) Snippet(text, mode string) error {
	if text == "" {
		return nil
	}
	if mode == "type" {
		var in []keyInput
		for _, u := range utf16.Encode([]rune(strings.ReplaceAll(text, "\r\n", "\n"))) {
			if u == '\n' {
				in = append(in, down(0x0D), up(0x0D))
				continue
			}
			in = append(in, keyInput{scan: u, flags: keyUnicode}, keyInput{scan: u, flags: keyUnicode | keyUp})
		}
		return sendKeys(in)
	}
	if err := setClipboard(text); err != nil {
		return fmt.Errorf("clipboard: %w", err)
	}
	return sendKeys([]keyInput{down(0x11), down('V'), up('V'), up(0x11)})
}

func setClipboard(text string) error {
	// The clipboard belongs to the thread that opened it, so stay on one thread until it's closed.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	u := utf16.Encode([]rune(text + "\x00"))
	var ok uintptr
	for i := 0; i < 10; i++ { // another app may hold the clipboard for a moment
		if ok, _, _ = pOpenClipboard.Call(0); ok != 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if ok == 0 {
		return errors.New("another app is using the clipboard")
	}
	defer pCloseClipboard.Call()
	pEmptyClipboard.Call()
	h, _, _ := pGlobalAlloc.Call(0x0002, uintptr(len(u)*2)) // GMEM_MOVEABLE
	if h == 0 {
		return errors.New("out of memory")
	}
	p, _, _ := pGlobalLock.Call(h)
	if p == 0 {
		pGlobalFree.Call(h)
		return errors.New("out of memory")
	}
	copy(unsafe.Slice((*uint16)(*(*unsafe.Pointer)(unsafe.Pointer(&p))), len(u)), u) // p is memory Windows owns
	pGlobalUnlock.Call(h)
	if r, _, err := pSetClipboardData.Call(13, h); r == 0 { // CF_UNICODETEXT
		pGlobalFree.Call(h) // Windows owns the memory only once it accepts it
		return err
	}
	return nil
}

func (w *win) Builtin(name string) error {
	switch name {
	case "volume_up":
		return w.setVolume("up")
	case "volume_down":
		return w.setVolume("down")
	case "mute_toggle":
		return w.setVolume("mute")
	case "mic_toggle":
		return w.setVolume("micmute")
	case "display_sleep":
		pPostMessageW.Call(0xFFFF, 0x0112, 0xF170, 2) // HWND_BROADCAST, WM_SYSCOMMAND, SC_MONITORPOWER, off
		return nil
	case "lock":
		if r, _, err := pLockWorkStation.Call(); r == 0 {
			return err
		}
		return nil
	case "screenshot":
		// Win+Print Screen saves the screen to Pictures\Screenshots.
		return sendKeys([]keyInput{down(0x5B), down(0x2C), up(0x2C), up(0x5B)})
	case "media_playpause":
		return w.Media("playpause", "")
	case "media_next":
		return w.Media("next", "")
	case "media_previous":
		return w.Media("previous", "")
	}
	return fmt.Errorf("unknown builtin %q", name)
}

// ---------- windows ----------

type hwnd = uintptr

type rect struct{ Left, Top, Right, Bottom int32 }

func windowText(h hwnd) string {
	n, _, _ := pGetWindowTextLengthW.Call(h)
	if n == 0 {
		return ""
	}
	buf := make([]uint16, n+1)
	pGetWindowTextW.Call(h, uintptr(unsafe.Pointer(&buf[0])), n+1)
	return windows.UTF16ToString(buf)
}

func windowPID(h hwnd) uint32 {
	var pid uint32
	pGetWindowThreadProcessId.Call(h, uintptr(unsafe.Pointer(&pid)))
	return pid
}

func exePath(pid uint32) string {
	ph, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(ph)
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(buf))
	if windows.QueryFullProcessImageName(ph, 0, &buf[0], &n) != nil {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}

// appName is what a program calls itself ("Google Chrome", "Visual Studio Code"): the file
// description in its version info, else the file name.
func (w *win) appName(exe string) string {
	if exe == "" {
		return ""
	}
	if v, ok := w.descs.Load(exe); ok {
		return v.(string)
	}
	name := strings.TrimSuffix(filepath.Base(exe), filepath.Ext(exe))
	if d := fileDescription(exe); d != "" {
		name = d
	}
	w.descs.Store(exe, name)
	return name
}

func fileDescription(exe string) string {
	p, _ := windows.UTF16PtrFromString(exe)
	size, _, _ := pGetFileVersionInfoSizeW.Call(uintptr(unsafe.Pointer(p)), 0)
	if size == 0 {
		return ""
	}
	data := make([]byte, size)
	if r, _, _ := pGetFileVersionInfoW.Call(uintptr(unsafe.Pointer(p)), 0, size, uintptr(unsafe.Pointer(&data[0]))); r == 0 {
		return ""
	}
	query := func(sub string) (unsafe.Pointer, uint32) {
		s, _ := windows.UTF16PtrFromString(sub)
		var ptr unsafe.Pointer // points into data
		var n uint32
		if r, _, _ := pVerQueryValueW.Call(uintptr(unsafe.Pointer(&data[0])), uintptr(unsafe.Pointer(s)), uintptr(unsafe.Pointer(&ptr)), uintptr(unsafe.Pointer(&n))); r == 0 {
			return nil, 0
		}
		return ptr, n
	}
	langs := []string{"040904b0", "040904e4", "000004b0"}
	if ptr, n := query(`\VarFileInfo\Translation`); ptr != nil && n >= 4 {
		t := unsafe.Slice((*uint16)(ptr), 2)
		langs = append([]string{fmt.Sprintf("%04x%04x", t[0], t[1])}, langs...)
	}
	for _, l := range langs {
		if ptr, n := query(`\StringFileInfo\` + l + `\FileDescription`); ptr != nil && n > 1 {
			d := strings.TrimSpace(windows.UTF16ToString(unsafe.Slice((*uint16)(ptr), n)))
			if d != "" {
				return d
			}
		}
	}
	return ""
}

type topWindow struct {
	h    hwnd
	app  string
	exe  string
	t    string
	r    rect
	zoom bool
	min  bool // minimized
}

var ownPID = uint32(os.Getpid())

// Enumeration callbacks are made once: Go keeps every callback it creates and stops the program
// after about 2000, so making one per call crashed the agent within the hour (#3). Each has its
// own lock and results, because topWindows calls childProcessExe while it walks its list.
var (
	enumMu   sync.Mutex
	enumList []hwnd
	enumCB   = syscall.NewCallback(func(h hwnd, _ uintptr) uintptr {
		enumList = append(enumList, h)
		return 1
	})

	childMu    sync.Mutex
	childHost  uint32
	childFound uint32
	childCB    = syscall.NewCallback(func(c hwnd, _ uintptr) uintptr {
		if pid := windowPID(c); pid != childHost {
			childFound = pid
			return 0
		}
		return 1
	})

	monMu   sync.Mutex
	monList []monitorInfoEx
	monCB   = syscall.NewCallback(func(hm, hdc, lprc, data uintptr) uintptr {
		mi := monitorInfoEx{cbSize: uint32(unsafe.Sizeof(monitorInfoEx{}))}
		if r, _, _ := pGetMonitorInfoW.Call(hm, uintptr(unsafe.Pointer(&mi))); r != 0 {
			monList = append(monList, mi)
		}
		return 1
	})
)

// topWindows lists the windows a person sees in Alt+Tab, front to back. Minimized ones are
// left out unless asked for: a saved layout shouldn't record them, but bringing an app forward
// or putting windows back should find them.
func (w *win) topWindows(minimized bool) []topWindow {
	enumMu.Lock()
	enumList = enumList[:0]
	pEnumWindows.Call(enumCB, 0)
	hs := append([]hwnd(nil), enumList...)
	enumMu.Unlock()
	var out []topWindow
	for _, h := range hs {
		if v, _, _ := pIsWindowVisible.Call(h); v == 0 {
			continue
		}
		iconic, _, _ := pIsIconic.Call(h)
		if iconic != 0 && !minimized {
			continue
		}
		if owner, _, _ := pGetWindow.Call(h, 4); owner != 0 { // GW_OWNER
			continue
		}
		ex, _, _ := pGetWindowLongW.Call(h, ^uintptr(19)) // GWL_EXSTYLE (-20)
		if ex&0x80 != 0 {                                 // WS_EX_TOOLWINDOW
			continue
		}
		var cloaked uint32
		if pDwmGetWindowAttribute.Find() == nil {
			pDwmGetWindowAttribute.Call(h, 14, uintptr(unsafe.Pointer(&cloaked)), 4) // DWMWA_CLOAKED
		}
		if cloaked != 0 {
			continue
		}
		title := windowText(h)
		if title == "" {
			continue
		}
		pid := windowPID(h)
		if pid == ownPID {
			continue
		}
		var r rect
		pGetWindowRect.Call(h, uintptr(unsafe.Pointer(&r)))
		// Skip tiny helper windows. A minimized window is a small strip off-screen, so it's exempt.
		if iconic == 0 && (r.Right-r.Left < 50 || r.Bottom-r.Top < 50) {
			continue
		}
		exe := exePath(pid)
		base := strings.ToLower(filepath.Base(exe))
		if base == "explorer.exe" && (title == "Program Manager") {
			continue
		}
		app := ""
		if base == "applicationframehost.exe" {
			// Store apps (Calculator, Settings…) draw inside a frame host; name them after the app
			// inside. A minimized one has no app inside the frame (Windows suspends it), so its
			// title, which is the app's name, stands in.
			if inner := childProcessExe(h, pid); inner != "" {
				exe = inner
			} else {
				app = title
			}
		}
		if app == "" {
			app = w.appName(exe)
		}
		z, _, _ := pIsZoomed.Call(h)
		out = append(out, topWindow{h: h, app: app, exe: exe, t: title, r: r, zoom: z != 0, min: iconic != 0})
	}
	return out
}

// childProcessExe finds the program behind a Store app's frame window: the child window that
// belongs to another process.
func childProcessExe(h hwnd, hostPID uint32) string {
	childMu.Lock()
	childHost, childFound = hostPID, 0
	pEnumChildWindows.Call(h, childCB, 0)
	found := childFound
	childMu.Unlock()
	if found == 0 {
		return ""
	}
	return exePath(found)
}

func (w *win) Windows() ([]protocol.Window, error) {
	var ws []protocol.Window
	for _, t := range w.topWindows(false) {
		ws = append(ws, protocol.Window{App: t.app, Title: t.t, X: int(t.r.Left), Y: int(t.r.Top),
			W: int(t.r.Right - t.r.Left), H: int(t.r.Bottom - t.r.Top)})
	}
	return ws, nil
}

func (w *win) FrontApp() string {
	h, _, _ := pGetForegroundWindow.Call()
	if h == 0 {
		return ""
	}
	pid := windowPID(h)
	exe := exePath(pid)
	if strings.EqualFold(filepath.Base(exe), "ApplicationFrameHost.exe") {
		if inner := childProcessExe(h, pid); inner != "" {
			exe = inner
		}
	}
	return w.appName(exe)
}

// matches says whether a window belongs to an app named as in the Start menu or by the program.
func (t topWindow) matches(app string) bool {
	a := strings.ToLower(app)
	exe := strings.ToLower(strings.TrimSuffix(filepath.Base(t.exe), filepath.Ext(t.exe)))
	name := strings.ToLower(t.app)
	return name == a || exe == a || strings.TrimSuffix(a, ".exe") == exe ||
		(len(a) > 3 && (strings.Contains(name, a) || strings.Contains(a, name) && len(name) > 3))
}

func (w *win) findWindow(app string) (topWindow, bool) {
	for _, t := range w.topWindows(true) {
		if t.matches(app) {
			return t, true
		}
	}
	return topWindow{}, false
}

// waitWindow waits for an app's window, for apps just started.
func (w *win) waitWindow(app string, timeout time.Duration) (topWindow, bool) {
	end := time.Now().Add(timeout)
	for {
		if t, ok := w.findWindow(app); ok {
			return t, true
		}
		if time.Now().After(end) {
			return topWindow{}, false
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func foreground(h hwnd) {
	if ic, _, _ := pIsIconic.Call(h); ic != 0 {
		pShowWindow.Call(h, 9) // SW_RESTORE
	}
	// Windows only lets the program that got the last input bring a window forward; a tap of
	// Alt counts as that input.
	sendKeys([]keyInput{down(0x12), up(0x12)})
	pSetForegroundWindow.Call(h)
}

// activate brings an app's window to the front, starting the app when it has none.
func (w *win) activate(app string) error {
	t, ok := w.findWindow(app)
	if !ok {
		if err := w.OpenApp(app); err != nil {
			return err
		}
		if t, ok = w.waitWindow(app, 8*time.Second); !ok {
			return fmt.Errorf("%s has no window", app)
		}
	}
	foreground(t.h)
	return nil
}

func place(t topWindow, a protocol.Rect) {
	if t.zoom || t.min {
		pShowWindow.Call(t.h, 9) // SW_RESTORE: a maximized or minimized window ignores the move
	}
	pSetWindowPos.Call(t.h, 0, uintptr(int32(a.X)), uintptr(int32(a.Y)), uintptr(int32(a.W)), uintptr(int32(a.H)), 0x0004|0x0010) // NOZORDER|NOACTIVATE
}

func (w *win) ApplyLayout(ws []protocol.Window) (int, error) {
	open := w.topWindows(true)
	used := map[hwnd]bool{}
	idx := map[string]int{}
	moved := 0
	for _, s := range ws {
		idx[s.App]++
		var pick *topWindow
		var same []*topWindow
		for i := range open {
			t := &open[i]
			if used[t.h] || !strings.EqualFold(t.app, s.App) {
				continue
			}
			same = append(same, t)
			if s.Title != "" && t.t == s.Title && pick == nil {
				pick = t
			}
		}
		if pick == nil && len(same) > 0 {
			n := idx[s.App] - 1
			if n >= len(same) {
				n = len(same) - 1
			}
			pick = same[n]
		}
		if pick == nil {
			continue
		}
		used[pick.h] = true
		place(*pick, protocol.Rect{X: s.X, Y: s.Y, W: s.W, H: s.H})
		moved++
	}
	return moved, nil
}

// ---------- displays ----------

type monitorInfoEx struct {
	cbSize  uint32
	monitor rect
	work    rect
	flags   uint32
	device  [32]uint16
}

func (*win) Displays(names map[string]string) ([]protocol.Display, error) {
	monMu.Lock()
	monList = monList[:0]
	pEnumDisplayMonitors.Call(0, 0, monCB, 0)
	mons := append([]monitorInfoEx(nil), monList...)
	monMu.Unlock()
	// The main display first, then left to right.
	sort.SliceStable(mons, func(i, j int) bool {
		if (mons[i].flags&1 != 0) != (mons[j].flags&1 != 0) {
			return mons[i].flags&1 != 0
		}
		return mons[i].monitor.Left < mons[j].monitor.Left
	})
	res := make([]protocol.Display, 0, len(mons))
	for i, m := range mons {
		id := strings.TrimPrefix(windows.UTF16ToString(m.device[:]), `\\.\`)
		label := names[id]
		if label == "" {
			if i == 0 {
				label = "Main"
			} else {
				label = fmt.Sprintf("Display %d", i+1)
			}
		}
		res = append(res, protocol.Display{ID: id, Label: label, Main: m.flags&1 != 0,
			Width: int(m.monitor.Right - m.monitor.Left), Height: int(m.monitor.Bottom - m.monitor.Top),
			Area: protocol.Rect{X: int(m.work.Left), Y: int(m.work.Top), W: int(m.work.Right - m.work.Left), H: int(m.work.Bottom - m.work.Top)}})
	}
	return res, nil
}

func (w *win) OpenAppOnDisplay(app string, d protocol.Display) error {
	t, ok := w.findWindow(app)
	if !ok {
		if err := w.OpenApp(app); err != nil {
			return err
		}
		if t, ok = w.waitWindow(app, 10*time.Second); !ok {
			return fmt.Errorf("%s has no window to move", app)
		}
		time.Sleep(300 * time.Millisecond) // let it finish placing itself first
		if t2, ok := w.findWindow(app); ok {
			t = t2
		}
	}
	place(t, d.Area)
	foreground(t.h)
	return nil
}

func (w *win) MoveFrontWindow(d protocol.Display) error {
	h, _, _ := pGetForegroundWindow.Call()
	for _, t := range w.topWindows(false) {
		if t.h == h {
			place(t, d.Area)
			return nil
		}
	}
	return errors.New("no window in front to move")
}

// ---------- music ----------

func (w *win) NowPlaying() (*protocol.NowPlaying, error) {
	var np protocol.NowPlaying
	if err := helper(&np, "now"); err != nil {
		return nil, err
	}
	if np.Title == "" {
		return &np, nil
	}
	// The cover is read once per track and kept. A new track's cover may take a moment to
	// appear, so it's tried a few times, at least 2 s apart; every try counts, failed or not, so
	// a track without a cover doesn't cost a second helper run on every poll (#10).
	key := np.Player + "\x00" + np.Artist + "\x00" + np.Album + "\x00" + np.Title
	w.mu.Lock()
	if w.art.key != key {
		w.art.key, w.art.data, w.art.tries, w.art.last = key, "", 0, time.Time{}
	}
	need := w.art.data == "" && w.art.tries < 5 && time.Since(w.art.last) >= 2*time.Second
	if need {
		w.art.tries++
		w.art.last = time.Now()
	}
	w.mu.Unlock()
	if need {
		var withArt protocol.NowPlaying
		if helper(&withArt, "now", "--art") == nil && withArt.Title == np.Title && withArt.Art != "" {
			w.mu.Lock()
			if w.art.key == key {
				w.art.data = withArt.Art
			}
			w.mu.Unlock()
		}
	}
	w.mu.Lock()
	np.Art = w.art.data
	w.mu.Unlock()
	return &np, nil
}

func (*win) Media(cmd, player string) error {
	switch cmd {
	case "playpause", "next", "previous":
	default:
		return fmt.Errorf("unknown media command %q", cmd)
	}
	if player != "" {
		return helper(nil, "media", cmd, player)
	}
	return helper(nil, "media", cmd)
}

func (*win) Seek(player string, seconds float64) error {
	if seconds < 0 || seconds > 24*3600 {
		return fmt.Errorf("can't seek to %v s", seconds)
	}
	return helper(nil, "seek", player, fmt.Sprintf("%.2f", seconds))
}
