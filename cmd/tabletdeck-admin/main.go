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
	if bundledHub() != "" && !serviceInstalled() {
		go startHub()
	}

	url := adminURL()
	w := newView("TabletDeck", 1180, 820)
	defer w.Destroy()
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
			go openLog(filepath.Join(dataDir(), "hub.log"))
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
