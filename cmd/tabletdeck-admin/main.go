// Command tabletdeck-admin is the desktop admin app: a native window (WKWebView on macOS,
// WebView2 on Windows, WebKitGTK on Linux) showing the hub's admin page, plus a menu bar
// item on macOS. It needs cgo, so it is built separately from the CGO-free tabletdeck binary.
//
//	TabletDeck.app                 opens the window
//	TabletDeck.app --background    starts with only the menu bar item (used at login)
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	webview "github.com/webview/webview_go"
)

const launchdLabel = "com.local.tabletdeck"

func dataDir() string {
	dir, _ := os.UserConfigDir()
	return filepath.Join(dir, "tabletdeck")
}

// adminURL reads the address the hub wrote at startup (hub-info.json in its data folder).
func adminURL() string {
	var info struct {
		AdminURL string `json:"adminUrl"`
	}
	if b, err := os.ReadFile(filepath.Join(dataDir(), "hub-info.json")); err == nil &&
		json.Unmarshal(b, &info) == nil && info.AdminURL != "" {
		return info.AdminURL
	}
	return "http://127.0.0.1:4787/admin/"
}

type hubStatus struct {
	Devices []json.RawMessage `json:"devices"`
	Agents  []struct {
		Online bool `json:"online"`
	} `json:"agents"`
}

func fetchStatus(url string) (*hubStatus, bool) {
	c := http.Client{Timeout: 2 * time.Second}
	resp, err := c.Get(url + "api/status")
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, false
	}
	var s hubStatus
	_ = json.NewDecoder(resp.Body).Decode(&s)
	return &s, true
}

func hubUp(url string) bool { _, ok := fetchStatus(url); return ok }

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
	if runtime.GOOS != "darwin" {
		return "Start the hub with: tabletdeck hub"
	}
	uid := fmt.Sprint(os.Getuid())
	home, _ := os.UserHomeDir()
	plist := filepath.Join(home, "Library", "LaunchAgents", launchdLabel+".plist")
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

const offlinePage = `<!doctype html><html><head><meta charset="utf-8"><style>
:root { color-scheme: dark; }
body { margin: 0; height: 100vh; display: grid; place-items: center; background: #0b0d10; color: #e8eaed;
  font: 15px/1.4 -apple-system, system-ui, sans-serif; }
.box { text-align: center; max-width: 420px; }
h1 { font-size: 20px; margin: 0 0 8px; }
p { color: #8b93a1; margin: 0 0 18px; }
button { font: inherit; padding: 10px 18px; border-radius: 10px; border: 0; background: #4f8cff; color: #fff; font-weight: 600; cursor: pointer; }
#msg { margin-top: 14px; color: #f5a524; min-height: 1.4em; }
</style></head><body><div class="box">
<h1>The TabletDeck hub isn't running</h1>
<p>The hub serves your tablets and machines. This window connects to it as soon as it's up.</p>
<button onclick="go()">Start hub</button>
<div id="msg"></div>
</div><script>
async function go() {
  document.getElementById('msg').textContent = 'Starting…';
  const err = await window.startHub();
  document.getElementById('msg').textContent = err || 'Waiting for the hub…';
}
</script></body></html>`

func main() {
	background := flag.Bool("background", false, "start with only the menu bar item")
	flag.Parse()

	// First launch of a release build: install and start the bundled hub without asking.
	if home, _ := os.UserHomeDir(); runtime.GOOS == "darwin" && bundledHub() != "" {
		if _, err := os.Stat(filepath.Join(home, "Library", "LaunchAgents", launchdLabel+".plist")); err != nil {
			go startHub()
		}
	}

	url := adminURL()
	w := webview.New(false)
	defer w.Destroy()
	w.SetTitle("TabletDeck")
	w.SetSize(1180, 820, webview.HintNone)
	if err := w.Bind("startHub", startHub); err != nil {
		panic(err)
	}

	showingAdmin := false
	load := func(fragment string) {
		url = adminURL()
		if hubUp(url) {
			w.Navigate(url + fragment)
			showingAdmin = true
		} else if !showingAdmin {
			w.SetHtml(offlinePage)
		}
	}

	traySetup(w.Window(), *background, func(tag int) {
		switch tag {
		case tagOpen:
			if !showingAdmin {
				load("")
			}
			trayShowWindow()
		case tagPair:
			load("#pair")
			trayShowWindow()
		case tagStart:
			go startHub()
		case tagStop:
			go stopHub()
		case tagLog:
			go exec.Command("open", "-a", "Console", filepath.Join(dataDir(), "hub.log")).Run()
		case tagQuit:
			w.Terminate()
		}
	})

	if !*background || !hasTray {
		load("")
	}

	// Menu bar status, and switch the window to the admin page once the hub is up.
	go func() {
		for {
			s, ok := fetchStatus(adminURL())
			if ok {
				online := 1 // this machine
				for _, a := range s.Agents {
					if a.Online {
						online++
					}
				}
				traySetStatus(fmt.Sprintf("Hub running · %d device%s · %d machine%s online",
					len(s.Devices), plural(len(s.Devices)), online, plural(online)), true)
				if !showingAdmin && (!*background || hasTray) {
					w.Dispatch(func() {
						if !showingAdmin {
							load("")
						}
					})
				}
			} else {
				traySetStatus("Hub not running", false)
			}
			time.Sleep(3 * time.Second)
		}
	}()
	w.Run()
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}
