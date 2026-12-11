// Package agent collects stats and runs actions on one machine. The hub uses it in-process
// for its own machine; standalone agents wrap it in a WebSocket client (client.go).
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/host"
	"github.com/shirou/gopsutil/v4/load"
	"github.com/shirou/gopsutil/v4/mem"
	gnet "github.com/shirou/gopsutil/v4/net"

	"tabletdeck/internal/config"
	"tabletdeck/internal/mirror"
	"tabletdeck/internal/platform"
	"tabletdeck/internal/protocol"
)

type Agent struct {
	P       platform.Platform
	DataDir string
	Docker  Docker
	Mirror  *mirror.Manager

	mu       sync.RWMutex
	settings config.Agent
	stats    protocol.Stats
	host     string

	prevNet  map[string][2]uint64
	prevTime time.Time
}

func New(settings config.Agent, dataDir string) *Agent {
	a := &Agent{P: platform.New(), DataDir: dataDir, settings: settings, Mirror: mirror.NewManager()}
	a.Mirror.BrowserDir = filepath.Join(dataDir, "tablet-browser")
	a.host = a.P.Hostname()
	return a
}

// SetSettings replaces the local policy (e.g. after the hub config reloads).
func (a *Agent) SetSettings(s config.Agent) {
	a.mu.Lock()
	a.settings = s
	a.mu.Unlock()
}

func (a *Agent) Settings() config.Agent {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.settings
}

func (a *Agent) Name() string {
	if n := a.Settings().Name; n != "" {
		return n
	}
	return a.host
}

func (a *Agent) Hello() protocol.HelloData {
	return protocol.HelloData{Version: protocol.Version, Name: a.Name(), OS: runtime.GOOS, Arch: runtime.GOARCH, Hostname: a.host}
}

// Run samples stats until ctx ends, calling onStats after each sample.
func (a *Agent) Run(ctx context.Context, onStats func(protocol.Stats)) {
	cpu.Percent(0, false) // prime the CPU delta
	fast := time.NewTicker(2 * time.Second)
	slow := time.NewTicker(5 * time.Second)
	defer fast.Stop()
	defer slow.Stop()
	a.sampleSlow()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-slow.C:
				a.sampleSlow()
			}
		}
	}()
	for {
		a.sampleFast()
		onStats(a.Snapshot())
		select {
		case <-ctx.Done():
			return
		case <-fast.C:
		}
	}
}

func (a *Agent) Snapshot() protocol.Stats {
	a.mu.RLock()
	defer a.mu.RUnlock()
	s := a.stats
	s.Time = time.Now().UnixMilli()
	return s
}

func (a *Agent) sampleFast() {
	s := protocol.Stats{Host: a.host, OS: runtime.GOOS}
	if up, err := host.Uptime(); err == nil {
		s.Uptime = up
	}
	if l, err := load.Avg(); err == nil && runtime.GOOS != "windows" {
		s.Load = []float64{l.Load1, l.Load5, l.Load15}
	}
	if p, err := cpu.Percent(0, false); err == nil && len(p) > 0 {
		s.CPU.Percent = round1(p[0])
	}
	s.CPU.Cores, s.CPU.Model = a.cpuInfo()
	if m, err := mem.VirtualMemory(); err == nil {
		s.Mem = protocol.Usage{Total: m.Total, Used: m.Used, Free: m.Available, Percent: round1(m.UsedPercent)}
	}
	if d, err := disk.Usage(a.P.DiskPath()); err == nil {
		s.Disk = protocol.Usage{Total: d.Total, Used: d.Used, Free: d.Free, Percent: round1(d.UsedPercent)}
	}
	s.Net = a.sampleNet()
	s.Front = a.P.FrontApp()

	a.mu.Lock()
	// keep the slow-changing fields from the last slow sample
	s.Battery, s.Volume, s.Top, s.Toggles, s.Containers = a.stats.Battery, a.stats.Volume, a.stats.Top, a.stats.Toggles, a.stats.Containers
	a.stats = s
	a.mu.Unlock()
}

func (a *Agent) sampleSlow() {
	b, v, top := a.P.Battery(), a.P.Volume(), a.P.TopProcesses(6)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	containers, _ := a.Docker.List(ctx)
	cancel()
	a.mu.Lock()
	a.stats.Battery, a.stats.Volume, a.stats.Top, a.stats.Containers = b, v, top, containers
	if v != nil {
		a.stats.Toggles = protocol.Toggles{Muted: v.Muted, MicMuted: v.Input == 0}
	}
	a.mu.Unlock()
}

// Virtual and VPN interfaces that would double-count traffic.
var skipIface = []string{"lo", "utun", "awdl", "llw", "bridge", "anpi", "ap", "gif", "stf", "vEthernet", "docker", "veth", "tailscale", "Loopback"}

func (a *Agent) sampleNet() protocol.NetStats {
	counters, err := gnet.IOCounters(true)
	if err != nil {
		return protocol.NetStats{}
	}
	now := time.Now()
	cur := map[string][2]uint64{}
	best, bestTotal := "", uint64(0)
	for _, c := range counters {
		skip := false
		for _, p := range skipIface {
			if strings.HasPrefix(c.Name, p) {
				skip = true
				break
			}
		}
		if skip {
			continue
		}
		cur[c.Name] = [2]uint64{c.BytesRecv, c.BytesSent}
		if t := c.BytesRecv + c.BytesSent; t > bestTotal {
			best, bestTotal = c.Name, t
		}
	}
	res := protocol.NetStats{Iface: best}
	if prev, ok := a.prevNet[best]; ok && !a.prevTime.IsZero() {
		dt := now.Sub(a.prevTime).Seconds()
		if c := cur[best]; dt > 0 && c[0] >= prev[0] && c[1] >= prev[1] {
			res.Rx, res.Tx = float64(c[0]-prev[0])/dt, float64(c[1]-prev[1])/dt
		}
	}
	a.prevNet, a.prevTime = cur, now
	return res
}

var (
	cpuOnce  sync.Once
	cpuCores int
	cpuModel string
)

func (a *Agent) cpuInfo() (int, string) {
	cpuOnce.Do(func() {
		cpuCores, _ = cpu.Counts(true)
		if info, err := cpu.Info(); err == nil && len(info) > 0 {
			cpuModel = info[0].ModelName
		}
	})
	return cpuCores, cpuModel
}

func round1(f float64) float64 { return float64(int(f*10+0.5)) / 10 }

// Call runs one request from the hub. Local policy (allowShell, allowScripts) is checked
// here, so a misconfigured or compromised hub can't run commands the owner didn't allow.
func (a *Agent) Call(method string, params json.RawMessage) (any, error) {
	switch method {
	case protocol.MethodAction:
		var p protocol.ActionParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		err := a.runAction(p)
		go func() { time.Sleep(200 * time.Millisecond); a.sampleSlow() }()
		return nil, err
	case protocol.MethodDisplays:
		return a.P.Displays(a.Settings().DisplayNames)
	case protocol.MethodMoveWindow:
		var p protocol.MoveParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		d, err := a.display(p.Display)
		if err != nil {
			return nil, err
		}
		return nil, a.P.MoveFrontWindow(d)
	case protocol.MethodApps:
		return a.P.Apps()
	case protocol.MethodShortcuts:
		return a.P.Shortcuts()
	case protocol.MethodWindows:
		return a.P.Windows()
	case protocol.MethodLayout:
		var p protocol.LayoutParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		n, err := a.P.ApplyLayout(p.Windows)
		if err == nil && n == 0 && len(p.Windows) > 0 {
			err = errors.New("none of the layout's windows are open")
		}
		return map[string]int{"moved": n}, err
	case protocol.MethodMirrorList, protocol.MethodMirrorStart, protocol.MethodMirrorAnswer, protocol.MethodMirrorStop:
		return a.mirrorCall(method, params)
	case protocol.MethodNowPlaying:
		np, err := a.P.NowPlaying()
		if np == nil && err == nil {
			np = &protocol.NowPlaying{}
		}
		if np != nil {
			np.Volume = a.P.Volume()
			var berr error
			if np.Badges, berr = a.P.Badges(); berr != nil && !errors.Is(berr, platform.ErrUnsupported) {
				badgeErrOnce.Do(func() { log.Printf("reading Dock badges (unread counts): %v", berr) })
			}
		}
		return np, err
	case protocol.MethodMedia:
		var p protocol.MediaParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		if p.Cmd == "seek" {
			return nil, a.P.Seek(p.Player, p.Position)
		}
		if b, ok := volumeCmds[p.Cmd]; ok {
			return nil, a.P.Builtin(b)
		}
		return nil, a.P.Media(p.Cmd, p.Player)
	case protocol.MethodCalendar:
		var p protocol.CalendarParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return a.P.CalendarEvents(p.Days)
	case protocol.MethodIcon:
		var p protocol.IconParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return a.P.AppIcon(p.App, filepath.Join(a.DataDir, "icons"))
	}
	return nil, fmt.Errorf("unknown method %q", method)
}

// mirrorCall handles window mirroring. It is off unless the owner turned on allowMirror for
// this machine, because the tablet sees the screen and can click and type.
func (a *Agent) mirrorCall(method string, params json.RawMessage) (any, error) {
	if method == protocol.MethodMirrorStop {
		var p protocol.MirrorStop
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		a.Mirror.Stop(p.Session)
		return nil, nil
	}
	if !a.Settings().AllowMirror {
		return nil, errors.New("mirroring is off on this machine (allowMirror)")
	}
	switch method {
	case protocol.MethodMirrorList:
		return a.Mirror.List()
	case protocol.MethodMirrorStart:
		var p protocol.MirrorStart
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return a.Mirror.Start(p)
	default:
		var p protocol.MirrorAnswer
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return nil, a.Mirror.Answer(p)
	}
}

func (a *Agent) display(id string) (protocol.Display, error) {
	list, err := a.P.Displays(a.Settings().DisplayNames)
	if err != nil {
		return protocol.Display{}, err
	}
	for _, d := range list {
		if d.ID == id {
			return d, nil
		}
	}
	return protocol.Display{}, fmt.Errorf("display %q is not connected", id)
}

func (a *Agent) runAction(p protocol.ActionParams) error {
	act := p.Action
	s := a.Settings()
	switch act.Type {
	case "open_app":
		// An app given by its path is a program to run, not an installed app to open.
		if platform.LooksLikeProgramPath(act.App) && !s.AllowShell {
			return errors.New("opening a program by its path is off on this machine (allowShell); use the app's name instead")
		}
		if p.Display != "" {
			d, err := a.display(p.Display)
			if err != nil {
				return err
			}
			return a.P.OpenAppOnDisplay(act.App, d)
		}
		return a.P.OpenApp(act.App)
	case "open_url":
		return a.P.OpenURL(act.URL)
	case "open_path":
		// Documents and folders open freely; programs, scripts, shortcuts, installers and
		// anything on a network share run code, so they follow the shell switch.
		if !s.AllowShell && platform.OpensProgram(act.Path) {
			return errors.New("without allowShell on this machine, only folders and common document and media files open by path (by full path or ~/, not on a \\\\server share)")
		}
		return a.P.OpenPath(act.Path)
	case "builtin":
		return a.P.Builtin(act.Name)
	case "hotkey":
		// On Windows the hotkey's app is opened when it isn't running.
		if act.App != "" && platform.LooksLikeProgramPath(act.App) && !s.AllowShell {
			return errors.New("a hotkey's app given by its path is off on this machine (allowShell); use the app's name instead")
		}
		return a.P.Hotkey(act.Key, act.Modifiers, act.App)
	case "docker":
		if !s.AllowDocker {
			return errors.New("Docker buttons are off on this machine (allowDocker)")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		err := a.Docker.Act(ctx, act.Name, act.Container)
		go func() { time.Sleep(time.Second); a.sampleSlow() }()
		return err
	case "shortcut":
		// Shortcuts can run shell scripts, so they follow the scripts switch.
		if !s.AllowScripts {
			return errors.New("Shortcut buttons are off on this machine (allowScripts)")
		}
		return a.P.RunShortcut(act.Name)
	case "snippet":
		return a.P.Snippet(act.Text, act.Mode)
	case "applescript":
		if !s.AllowShell {
			return errors.New("applescript actions are off on this machine (allowShell)")
		}
		return a.P.AppleScript(act.Script)
	case "shell":
		if !s.AllowShell {
			return errors.New("shell actions are off on this machine (allowShell)")
		}
		if len(act.Argv) == 0 {
			return errors.New("shell action needs argv")
		}
		_, err := platform.Run(timeout(act, 30*time.Second), act.Argv[0], act.Argv[1:]...)
		return err
	case "script":
		if !s.AllowScripts {
			return errors.New("script actions are off on this machine (allowScripts)")
		}
		path, err := a.scriptPath(act.Path)
		if err != nil {
			return err
		}
		shell := "/bin/bash"
		args := append([]string{path}, act.Args...)
		if runtime.GOOS == "windows" {
			shell, args = "powershell.exe", append([]string{"-NoProfile", "-File", path}, act.Args...)
		}
		_, err = platform.Run(timeout(act, 60*time.Second), shell, args...)
		return err
	}
	return fmt.Errorf("unknown action type %q", act.Type)
}

// scriptPath only allows files inside the scripts folder.
func (a *Agent) scriptPath(rel string) (string, error) {
	dir := a.Settings().ScriptsDir
	if dir == "" {
		dir = filepath.Join(a.DataDir, "scripts")
	}
	dir, _ = filepath.Abs(dir)
	p := filepath.Join(dir, filepath.Clean("/"+rel))
	if !strings.HasPrefix(p, dir+string(filepath.Separator)) {
		return "", errors.New("script must be inside the scripts folder")
	}
	if _, err := os.Stat(p); err != nil {
		return "", fmt.Errorf("script %s not found", p)
	}
	return p, nil
}

func timeout(a protocol.Action, def time.Duration) time.Duration {
	if a.TimeoutMs > 0 {
		return time.Duration(a.TimeoutMs) * time.Millisecond
	}
	return def
}

// volumeCmds maps the Home music card's volume buttons to the system volume builtins.
var volumeCmds = map[string]string{"volup": "volume_up", "voldown": "volume_down", "mute": "mute_toggle"}

// badgeErrOnce logs a failed Dock badge read once (usually a missing Accessibility permission),
// not on every Dashboard poll.
var badgeErrOnce sync.Once
