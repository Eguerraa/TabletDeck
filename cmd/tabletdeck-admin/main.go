// Command tabletdeck-admin is the desktop admin app: a native window (WKWebView on macOS,
// WebView2 on Windows, WebKitGTK on Linux) showing the hub's admin page, plus a menu bar item
// on macOS and a notification area (tray) icon on Windows. A release build carries the hub
// next to it and sets it up to start at sign-in on first launch (service_darwin.go,
// service_windows.go). On macOS and Linux it needs cgo, so it is built separately from the
// CGO-free tabletdeck binary; on Windows it is pure Go.
//
//	TabletDeck.app / TabletDeck.exe                 opens the window
//	TabletDeck.app / TabletDeck.exe --background    starts with only the menu bar or tray icon (used at sign-in)
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unsafe"
)

// view is the part of the webview API the app uses: webview_go on macOS and Linux
// (view_cgo.go), go-webview2 on Windows (view_windows.go).
type view interface {
	Destroy()
	Bind(name string, f interface{}) error
	Navigate(url string)
	SetHtml(html string)
	Window() unsafe.Pointer
	Terminate()
	Dispatch(f func())
	Run()
}

func dataDir() string {
	dir, _ := os.UserConfigDir()
	return filepath.Join(dir, "tabletdeck")
}

// hubInfo is what the hub wrote at startup (hub-info.json in its data folder): the admin
// page's address and the token it needs.
func hubInfo() (url, token string) {
	var info struct {
		AdminURL   string `json:"adminUrl"`
		AdminToken string `json:"adminToken"`
	}
	if b, err := os.ReadFile(filepath.Join(dataDir(), "hub-info.json")); err == nil &&
		json.Unmarshal(b, &info) == nil && info.AdminURL != "" {
		return info.AdminURL, info.AdminToken
	}
	return "http://127.0.0.1:4787/admin/", ""
}

func adminURL() string { u, _ := hubInfo(); return u }

// hubPID is the running hub's process id from hub-info.json, 0 if unknown. A new one means the
// hub restarted, and the admin page's session cookie with it.
func hubPID() int {
	var info struct {
		PID int `json:"pid"`
	}
	if b, err := os.ReadFile(filepath.Join(dataDir(), "hub-info.json")); err == nil {
		_ = json.Unmarshal(b, &info)
	}
	return info.PID
}

// adminLink opens the admin page with the token, which the hub swaps for a cookie.
func adminLink(fragment string) string {
	u, t := hubInfo()
	if t != "" {
		u += "?t=" + t
	}
	return u + fragment
}

type hubStatus struct {
	Devices []json.RawMessage `json:"devices"`
	Agents  []struct {
		Online bool `json:"online"`
	} `json:"agents"`
}

func fetchStatus(url string) (*hubStatus, bool) {
	c := http.Client{Timeout: 2 * time.Second}
	req, _ := http.NewRequest("GET", url+"api/status", nil)
	if _, t := hubInfo(); t != "" {
		req.Header.Set("X-TabletDeck-Admin", t)
	}
	resp, err := c.Do(req)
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
	setup := flag.String("setup", "", `"hub" or "agent", as chosen in the installer`)
	flag.Parse()

	ui := &agentUI{}
	var roleMu sync.Mutex
	role := loadRole()
	if role == "" {
		role = guessRole()
	}
	if !canAgent {
		role = roleHub
	}
	ask := "" // the agent page's first view when the app has to ask
	switch {
	case *setup == roleHub && canAgent:
		role = roleHub
		saveRole(roleHub)
		if agentInstalled() {
			removeAgent()
		}
	case *setup == roleAgent && canAgent:
		if enrolled() {
			role = roleAgent
			saveRole(roleAgent)
			removeHub()
		} else {
			role, ask = "", "connect"
		}
	case role != "":
		saveRole(role)
	}
	getRole := func() string { roleMu.Lock(); defer roleMu.Unlock(); return role }

	// First launch of a release build: set up and start the bundled hub or agent without asking.
	switch {
	case role == roleHub && bundledHub() != "" && !serviceInstalled():
		go startHub()
	case role == roleAgent && enrolled() && !agentPlistCurrent(): // also rewrites an older plist
		go startAgent()
	}

	url := adminURL()
	w := newView("TabletDeck", 1180, 820)
	defer w.Destroy()
	showingAdmin, showingAgent := false, false
	// pinned keeps the choice page or a message on screen: the status loop otherwise switches
	// the window to the admin page as soon as it sees the hub running (#32).
	pinned := false
	load := func(fragment string) {
		if getRole() != roleHub {
			if !showingAgent {
				w.SetHtml(agentPage)
				showingAgent, showingAdmin = true, false
			}
			return
		}
		url = adminURL()
		if hubUp(url) {
			w.Navigate(adminLink(fragment))
			showingAdmin, showingAgent = true, false
		} else if !showingAdmin {
			w.SetHtml(offlinePage)
			showingAgent = false
		}
	}
	ui.role = func(r string) {
		roleMu.Lock()
		role = r
		roleMu.Unlock()
		traySetRole(r == roleAgent)
		if r == roleHub {
			w.Dispatch(func() { showingAgent, pinned = false, false; load("") })
		}
	}
	askRole := func() {
		w.SetHtml(strings.Replace(agentPage, "let st = {}, view = '', start = location.hash.slice(1);", "let st = {}, view = '', start = 'choose';", 1))
		showingAgent, showingAdmin, pinned = true, false, true
		trayShowWindow()
	}

	bind := func(name string, f interface{}) {
		if err := w.Bind(name, f); err != nil {
			panic(err)
		}
	}
	bind("startHub", startHub)
	bind("tdState", func() agentView { return ui.state(getRole()) })
	bind("tdConnect", func(cmd, name string, mirror bool) { ui.connect(cmd, name, mirror) })
	bind("tdMirror", func(on bool) { ui.mirror(on) })
	bind("tdRestart", func() { ui.restart() })
	bind("tdLog", func() { go openLog(filepath.Join(dataDir(), "agent.log")) })
	bind("tdUseHub", func() { ui.useHub() })
	bind("tdUseAgent", func() { ui.useAgent() })

	traySetup(w.Window(), *background && role != "", func(tag int) {
		agent := getRole() == roleAgent
		switch tag {
		case tagOpen:
			if pinned {
				pinned, showingAgent = false, false
			}
			if !showingAdmin {
				load("")
			}
			trayShowWindow()
		case tagPair:
			pinned, showingAgent = false, false
			load("#pair")
			trayShowWindow()
		case tagStart:
			if agent {
				go startAgent()
			} else {
				go startHub()
			}
		case tagStop:
			if agent {
				go stopAgent()
			} else {
				go stopHub()
			}
		case tagLog:
			name := "hub.log"
			if agent {
				name = "agent.log"
			}
			go openLog(filepath.Join(dataDir(), name))
		case tagRole:
			if !canAgent {
				w.SetHtml(strings.Replace(offlinePage, "<h1>The TabletDeck hub isn't running</h1>", "<h1>This copy runs only as the hub</h1><p>Hub or agent needs the TabletDeck app from a release. From a source checkout, run <code>tabletdeck agent</code> instead (docs/multiple-machines.md).</p>", 1))
				showingAdmin, showingAgent, pinned = false, false, true
				trayShowWindow()
				return
			}
			askRole()
		case tagQuit:
			w.Terminate()
		}
	})
	traySetRole(role == roleAgent)

	switch {
	case role == "":
		w.SetHtml(strings.Replace(agentPage, "let st = {}, view = '', start = location.hash.slice(1);", "let st = {}, view = '', start = '"+ask+"';", 1))
		showingAgent = true
	case !*background || !hasTray:
		load("")
	}

	// Tray status, and switch the window to the admin page once the hub is up.
	go func() {
		lastPID := 0
		for {
			if getRole() == roleAgent {
				hub, _, _, connected, _ := agentStatus()
				if connected {
					traySetStatus("Agent · connected to "+hub, true)
				} else if agentInstalled() {
					traySetStatus("Agent · not connected", true)
				} else {
					traySetStatus("Agent not running", false)
				}
				time.Sleep(3 * time.Second)
				continue
			}
			s, ok := fetchStatus(adminURL())
			if pid := hubPID(); ok && pid != 0 && pid != lastPID {
				// The hub restarted: its admin sessions are gone, so open the page again with the
				// token (keeping whatever the window shows otherwise).
				if lastPID != 0 && showingAdmin {
					w.Dispatch(func() {
						if showingAdmin {
							w.Navigate(adminLink(""))
						}
					})
				}
				lastPID = pid
			}
			if ok {
				online := 1 // this machine
				for _, a := range s.Agents {
					if a.Online {
						online++
					}
				}
				traySetStatus(fmt.Sprintf("Hub running · %d device%s · %d machine%s online",
					len(s.Devices), plural(len(s.Devices)), online, plural(online)), true)
				if !showingAdmin && !pinned && getRole() == roleHub && (!*background || hasTray) {
					w.Dispatch(func() {
						if !showingAdmin && !pinned && getRole() == roleHub {
							load("")
						}
					})
				}
			} else if getRole() == roleHub {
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
