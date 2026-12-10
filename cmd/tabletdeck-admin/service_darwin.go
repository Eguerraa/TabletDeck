//go:build darwin

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const launchdLabel = "com.local.tabletdeck"

func hubPlist() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents", launchdLabel+".plist")
}

// serviceInstalled reports whether a LaunchAgent for the hub exists (from this app or from
// scripts/autostart.sh in a source checkout).
func serviceInstalled() bool {
	_, err := os.Stat(hubPlist())
	return err == nil
}

func openLog(path string) { exec.Command("open", "-a", "Console", path).Run() }

func launchctl(args ...string) ([]byte, error) {
	return exec.Command("launchctl", args...).CombinedOutput()
}

// bundledHub is the hub binary shipped inside TabletDeck.app (release builds), or "" when the
// app was built on its own and the hub runs from a source checkout (scripts/autostart.sh).
func bundledHub() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	hub := filepath.Join(filepath.Dir(exe), "tabletdeck-hub")
	if _, err := os.Stat(hub); err != nil {
		return ""
	}
	return hub
}

// installService writes the LaunchAgents that start the bundled hub at login (and keep it
// running) and open this app's menu bar item at login. Called when no hub service exists yet,
// or when the existing one points at a hub binary that's gone (the app was moved).
func installService(hub, plist string) string {
	if strings.Contains(hub, "/AppTranslocation/") {
		return "Move TabletDeck to the Applications folder first, then open it again."
	}
	data := dataDir()
	if err := os.MkdirAll(data, 0o700); err != nil {
		return "Could not create " + data + ": " + err.Error()
	}
	log := filepath.Join(data, "hub.log")
	agent := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>Label</key><string>%s</string>
  <key>ProgramArguments</key><array>
    <string>%s</string><string>hub</string>
    <string>--config</string><string>%s</string>
    <string>--data</string><string>%s</string>
  </array>
  <key>WorkingDirectory</key><string>%s</string>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>StandardOutPath</key><string>%s</string>
  <key>StandardErrorPath</key><string>%s</string>
</dict></plist>
`, launchdLabel, xmlEsc(hub), xmlEsc(filepath.Join(data, "hub.json")), xmlEsc(data), xmlEsc(data), xmlEsc(log), xmlEsc(log))
	os.MkdirAll(filepath.Dir(plist), 0o755)
	if err := os.WriteFile(plist, []byte(agent), 0o644); err != nil {
		return "Could not write " + plist + ": " + err.Error()
	}
	writeMenubar(hub, filepath.Dir(plist))
	return ""
}

// writeMenubar adds a LaunchAgent that opens this app's menu bar item at login, from wherever
// the app lives.
func writeMenubar(hub, dir string) {
	app := filepath.Dir(filepath.Dir(filepath.Dir(hub))) // …/TabletDeck.app
	menu := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>Label</key><string>%s.menubar</string>
  <key>ProgramArguments</key><array>
    <string>/usr/bin/open</string><string>-g</string><string>-a</string><string>%s</string>
    <string>--args</string><string>--background</string>
  </array>
  <key>RunAtLoad</key><true/>
</dict></plist>
`, launchdLabel, xmlEsc(app))
	os.WriteFile(filepath.Join(dir, launchdLabel+".menubar.plist"), []byte(menu), 0o644)
}

func xmlEsc(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// plistProgram returns the first program argument of an installed LaunchAgent, or "".
func plistProgram(plist string) string {
	b, err := os.ReadFile(plist)
	if err != nil {
		return ""
	}
	s := string(b)
	i := strings.Index(s, "<key>ProgramArguments</key>")
	if i < 0 {
		return ""
	}
	s = s[i:]
	a, b2 := strings.Index(s, "<string>"), strings.Index(s, "</string>")
	if a < 0 || b2 < a {
		return ""
	}
	return s[a+len("<string>") : b2]
}

// startHub asks launchd to (re)start the hub service. A release build installs the service for
// its bundled hub on first use; a source checkout installs it with scripts/autostart.sh.
func startHub() string {
	uid := fmt.Sprint(os.Getuid())
	plist := hubPlist()
	if hub := bundledHub(); hub != "" {
		installed := plistProgram(plist)
		if _, err := os.Stat(installed); installed == "" || err != nil {
			if msg := installService(hub, plist); msg != "" {
				return msg
			}
			launchctl("bootout", "gui/"+uid+"/"+launchdLabel)
			time.Sleep(500 * time.Millisecond)
		}
	}
	if _, err := launchctl("kickstart", "-k", "gui/"+uid+"/"+launchdLabel); err != nil {
		if _, statErr := os.Stat(plist); statErr != nil {
			return "The hub service is not installed. In the TabletDeck folder run: scripts/autostart.sh install"
		}
		if out, err := launchctl("bootstrap", "gui/"+uid, plist); err != nil {
			return "Could not start the hub: " + string(out)
		}
	}
	return ""
}

// stopHub unloads the service until it is started again (or the next login).
func stopHub() {
	launchctl("bootout", "gui/"+fmt.Sprint(os.Getuid())+"/"+launchdLabel)
}

// ---------- agent mode ----------

// A Mac can also be an agent of a hub on another computer. That needs the app from a release,
// which carries the tabletdeck program; a source checkout runs "tabletdeck agent" itself.
var canAgent = bundledHub() != ""

const agentLabel = launchdLabel + ".agent"

func agentPlist() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents", agentLabel+".plist")
}

// agentInstalled reports whether this app's agent is set up to run at login.
func agentInstalled() bool {
	p := plistProgram(agentPlist())
	return p != "" && p == bundledHub()
}

// agentPlistCurrent is agentInstalled with the current settings; an older plist (from before
// the agent rotated its own log) is rewritten when the agent starts.
func agentPlistCurrent() bool {
	if !agentInstalled() {
		return false
	}
	b, _ := os.ReadFile(agentPlist())
	return strings.Contains(string(b), "<string>--log</string>")
}

// installAgentService writes the LaunchAgent that runs the bundled agent at login.
func installAgentService(hub, plist string) string {
	if strings.Contains(hub, "/AppTranslocation/") {
		return "Move TabletDeck to the Applications folder first, then open it again."
	}
	data := dataDir()
	if err := os.MkdirAll(data, 0o700); err != nil {
		return "Could not create " + data + ": " + err.Error()
	}
	// The agent writes and rotates agent.log itself (--log); launchd's own output file only
	// catches a crash. KeepAlive restarts it after a failure but not after a clean exit, which
	// is what the agent does when the hub removed it or it isn't enrolled (#39).
	log := filepath.Join(data, "agent.log")
	crash := filepath.Join(data, "agent-crash.log")
	agent := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>Label</key><string>%s</string>
  <key>ProgramArguments</key><array>
    <string>%s</string><string>agent</string>
    <string>--data</string><string>%s</string>
    <string>--log</string><string>%s</string>
  </array>
  <key>WorkingDirectory</key><string>%s</string>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>
  <key>StandardOutPath</key><string>%s</string>
  <key>StandardErrorPath</key><string>%s</string>
</dict></plist>
`, agentLabel, xmlEsc(hub), xmlEsc(data), xmlEsc(log), xmlEsc(data), xmlEsc(crash), xmlEsc(crash))
	os.MkdirAll(filepath.Dir(plist), 0o755)
	if err := os.WriteFile(plist, []byte(agent), 0o644); err != nil {
		return "Could not write " + plist + ": " + err.Error()
	}
	writeMenubar(hub, filepath.Dir(plist))
	return ""
}

func startAgent() string {
	hub := bundledHub()
	if hub == "" {
		return "Agent mode needs the TabletDeck app from a release"
	}
	uid := fmt.Sprint(os.Getuid())
	job := "gui/" + uid + "/" + agentLabel
	if !agentPlistCurrent() {
		if msg := installAgentService(hub, agentPlist()); msg != "" {
			return msg
		}
		launchctl("bootout", job)
		waitUnloaded(job)
	}
	if _, err := launchctl("kickstart", "-k", job); err == nil {
		return ""
	}
	// Not loaded. bootout returns before the job is gone, and bootstrapping too early fails
	// with error 5 (#38), so wait for it to go, then try a few times.
	waitUnloaded(job)
	var out []byte
	for i := 0; i < 5; i++ {
		var err error
		if out, err = launchctl("bootstrap", "gui/"+uid, agentPlist()); err == nil {
			return ""
		}
		time.Sleep(500 * time.Millisecond)
	}
	return "Could not start the agent: " + strings.TrimSpace(string(out))
}

// waitUnloaded waits up to 5 s for launchd to forget a job after bootout.
func waitUnloaded(job string) {
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		if _, err := launchctl("print", job); err != nil {
			return
		}
	}
}

// stopAgent unloads the agent and waits until launchd has let it go, so a start right after it
// doesn't find the dying job (kickstart "succeeds" on it, or bootstrap fails with error 5).
func stopAgent() {
	job := "gui/" + fmt.Sprint(os.Getuid()) + "/" + agentLabel
	launchctl("bootout", job)
	waitUnloaded(job)
}

func removeAgent() {
	stopAgent()
	os.Remove(agentPlist())
}

// removeHub stops the hub and no longer starts it at login (this Mac became an agent). Only
// the app's own hub is removed, never one set up from a source checkout.
func removeHub() {
	if p := plistProgram(hubPlist()); p == "" || p != bundledHub() {
		return
	}
	stopHub()
	os.Remove(hubPlist())
}

func runCLI(args ...string) (string, error) {
	out, err := exec.Command(bundledHub(), args...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}
