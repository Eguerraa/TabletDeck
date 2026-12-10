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
	// the menu bar item at login, from wherever this app lives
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
	os.WriteFile(filepath.Join(filepath.Dir(plist), launchdLabel+".menubar.plist"), []byte(menu), 0o644)
	return ""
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
