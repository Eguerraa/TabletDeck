package mirror

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// The tablet browser is a Chromium-based browser (Brave, Chrome, Edge or Chromium) started in
// its own profile and driven over the DevTools protocol. The protocol runs over a pipe to this
// process (--remote-debugging-pipe), never a network port, so nothing else can control it.
//
// Input goes in as DevTools events, not as mouse and keyboard events, so the Mac's pointer,
// its front app and its desktop stay as they are while the tablet clicks, scrolls and types.

var browserCandidates = []struct{ Name, Path string }{
	{"Brave", "/Applications/Brave Browser.app/Contents/MacOS/Brave Browser"},
	{"Google Chrome", "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"},
	{"Microsoft Edge", "/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge"},
	{"Chromium", "/Applications/Chromium.app/Contents/MacOS/Chromium"},
}

// findBrowser returns the first installed Chromium-based browser, or TABLETDECK_BROWSER.
func findBrowser() (name, path string, err error) {
	if p := os.Getenv("TABLETDECK_BROWSER"); p != "" {
		return filepath.Base(p), p, nil
	}
	for _, c := range browserCandidates {
		if _, err := os.Stat(c.Path); err == nil {
			return c.Name, c.Path, nil
		}
	}
	return "", "", errors.New("the tablet browser needs Brave, Google Chrome, Microsoft Edge or Chromium")
}

const defaultHome = "https://www.google.com"

type Browser struct {
	Name string
	Pid  int

	cmd  *exec.Cmd
	cdp  *cdpConn
	done chan struct{}

	mu        sync.Mutex
	shown     bool   // window on the Mac's screen instead of tucked away
	session   string // DevTools session of the page we control
	vp        [4]float64
	vpAt      time.Time
	dragging  bool
	lastClick struct {
		at    time.Time
		x, y  float64
		count int
	}
}

// launchBrowser starts the browser with its own profile in dir.
func launchBrowser(path, name, dir, home string) (*Browser, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	toBrowserR, toBrowserW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	fromBrowserR, fromBrowserW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(path,
		"--remote-debugging-pipe",
		"--user-data-dir="+dir,
		"--no-first-run", "--no-default-browser-check",
		// Keep drawing and playing when the window is covered or on another desktop.
		"--disable-backgrounding-occluded-windows", "--disable-renderer-backgrounding", "--disable-background-timer-throttling",
		"--window-size=1280,860",
		"--app="+home,
	)
	cmd.ExtraFiles = []*os.File{toBrowserR, fromBrowserW} // fd 3: commands in, fd 4: replies out
	if err := cmd.Start(); err != nil {
		toBrowserR.Close()
		toBrowserW.Close()
		fromBrowserR.Close()
		fromBrowserW.Close()
		return nil, fmt.Errorf("starting %s: %w", name, err)
	}
	toBrowserR.Close()
	fromBrowserW.Close()
	b := &Browser{Name: name, Pid: cmd.Process.Pid, cmd: cmd, done: make(chan struct{})}
	b.cdp = newCDP(toBrowserW, fromBrowserR, b.onEvent)
	go func() {
		cmd.Wait()
		b.cdp.close()
		close(b.done)
		log.Printf("tablet browser (%s) closed", name)
	}()
	log.Printf("tablet browser started: %s, profile %s", name, dir)
	return b, nil
}

func (b *Browser) alive() bool {
	select {
	case <-b.done:
		return false
	default:
		return true
	}
}

func (b *Browser) Close() {
	if b.alive() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		b.cdp.call(ctx, "", "Browser.close", nil)
		cancel()
		select {
		case <-b.done:
		case <-time.After(5 * time.Second):
			b.cmd.Process.Kill()
		}
	}
}

func (b *Browser) onEvent(method, session string, params json.RawMessage) {
	if method == "Target.detachedFromTarget" {
		var p struct {
			SessionID string `json:"sessionId"`
		}
		json.Unmarshal(params, &p)
		b.mu.Lock()
		if p.SessionID == b.session {
			b.session = ""
		}
		b.mu.Unlock()
	}
}

// Show puts the window on the Mac's screen, or tucks it away. macOS keeps a small corner
// on screen however far a window is moved; the page still draws and is captured in full.
func (b *Browser) Show(show bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var tg struct {
		TargetInfos []struct {
			TargetID string `json:"targetId"`
			Type     string `json:"type"`
		} `json:"targetInfos"`
	}
	if err := b.cdp.callInto(ctx, "", "Target.getTargets", nil, &tg); err != nil {
		return err
	}
	pos := map[string]any{"left": 100000, "top": 100000}
	if show {
		pos = map[string]any{"left": 80, "top": 80}
	}
	for _, t := range tg.TargetInfos {
		if t.Type != "page" {
			continue
		}
		var w struct {
			WindowID int `json:"windowId"`
		}
		if b.cdp.callInto(ctx, "", "Browser.getWindowForTarget", map[string]any{"targetId": t.TargetID}, &w) == nil {
			b.cdp.call(ctx, "", "Browser.setWindowBounds", map[string]any{"windowId": w.WindowID, "bounds": pos})
		}
	}
	b.mu.Lock()
	b.shown = show
	b.vpAt = time.Time{}
	b.mu.Unlock()
	return nil
}

func (b *Browser) Shown() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.shown
}

// page returns the DevTools session of the browser's page, attaching (or opening one) if needed.
func (b *Browser) page(ctx context.Context) (string, error) {
	b.mu.Lock()
	s := b.session
	b.mu.Unlock()
	if s != "" {
		return s, nil
	}
	var targets struct {
		TargetInfos []struct {
			TargetID string `json:"targetId"`
			Type     string `json:"type"`
			URL      string `json:"url"`
		} `json:"targetInfos"`
	}
	if err := b.cdp.callInto(ctx, "", "Target.getTargets", nil, &targets); err != nil {
		return "", err
	}
	id := ""
	for _, t := range targets.TargetInfos {
		if t.Type == "page" && !strings.HasPrefix(t.URL, "devtools://") {
			id = t.TargetID
			break
		}
	}
	if id == "" {
		var r struct {
			TargetID string `json:"targetId"`
		}
		if err := b.cdp.callInto(ctx, "", "Target.createTarget", map[string]any{"url": defaultHome, "newWindow": true}, &r); err != nil {
			return "", err
		}
		id = r.TargetID
	}
	var att struct {
		SessionID string `json:"sessionId"`
	}
	if err := b.cdp.callInto(ctx, "", "Target.attachToTarget", map[string]any{"targetId": id, "flatten": true}, &att); err != nil {
		return "", err
	}
	// The page acts as if it had focus, so text fields take typing while the window is in the background.
	b.cdp.call(ctx, att.SessionID, "Emulation.setFocusEmulationEnabled", map[string]any{"enabled": true})
	b.mu.Lock()
	b.session = att.SessionID
	b.vpAt = time.Time{}
	b.mu.Unlock()
	return att.SessionID, nil
}

// viewport returns outer and inner window size in CSS pixels, which match screen points at
// 100% zoom. The captured picture is the outer window, including the title bar.
func (b *Browser) viewport(ctx context.Context, sess string) ([4]float64, error) {
	b.mu.Lock()
	if time.Since(b.vpAt) < time.Second {
		v := b.vp
		b.mu.Unlock()
		return v, nil
	}
	b.mu.Unlock()
	var r struct {
		Result struct {
			Value []float64 `json:"value"`
		} `json:"result"`
	}
	err := b.cdp.callInto(ctx, sess, "Runtime.evaluate", map[string]any{
		"expression": "[outerWidth, outerHeight, innerWidth, innerHeight]", "returnByValue": true,
	}, &r)
	if err != nil || len(r.Result.Value) != 4 || r.Result.Value[0] <= 0 || r.Result.Value[1] <= 0 {
		return [4]float64{}, fmt.Errorf("reading the page size: %v", err)
	}
	v := [4]float64(r.Result.Value)
	b.mu.Lock()
	b.vp, b.vpAt = v, time.Now()
	b.mu.Unlock()
	return v, nil
}

// cdpKeys maps the tablet's special keys to DevTools key events.
var cdpKeys = map[string]struct {
	Key, Code string
	VK        int
	Text      string
}{
	"enter": {"Enter", "Enter", 13, "\r"}, "tab": {"Tab", "Tab", 9, ""}, "backspace": {"Backspace", "Backspace", 8, ""},
	"escape": {"Escape", "Escape", 27, ""}, "delete": {"Delete", "Delete", 46, ""},
	"left": {"ArrowLeft", "ArrowLeft", 37, ""}, "right": {"ArrowRight", "ArrowRight", 39, ""},
	"up": {"ArrowUp", "ArrowUp", 38, ""}, "down": {"ArrowDown", "ArrowDown", 40, ""},
	"home": {"Home", "Home", 36, ""}, "end": {"End", "End", 35, ""},
	"pageup": {"PageUp", "PageUp", 33, ""}, "pagedown": {"PageDown", "PageDown", 34, ""},
	"space": {" ", "Space", 32, " "},
}

// Input turns one tablet event into DevTools commands.
func (b *Browser) Input(e inputEvent) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sess, err := b.page(ctx)
	if err != nil {
		return err
	}
	mouse := func(typ string, x, y float64, extra map[string]any) error {
		p := map[string]any{"type": typ, "x": x, "y": y}
		for k, v := range extra {
			p[k] = v
		}
		return b.cdp.call(ctx, sess, "Input.dispatchMouseEvent", p)
	}
	// Position inside the page, or ok=false for a tap on the title bar.
	pos := func() (x, y float64, ok bool) {
		if e.X == nil || e.Y == nil {
			return 0, 0, false
		}
		v, err := b.viewport(ctx, sess)
		if err != nil {
			return 0, 0, false
		}
		x = *e.X*v[0] - (v[0] - v[2])
		y = *e.Y*v[1] - (v[1] - v[3])
		return x, y, x >= 0 && y >= 0 && x <= v[2] && y <= v[3]
	}

	switch e.T {
	case "click":
		x, y, ok := pos()
		if !ok {
			return nil
		}
		button := "left"
		if e.B != nil && *e.B == 1 {
			button = "right"
		}
		b.mu.Lock()
		lc := &b.lastClick
		count := 1
		if button == "left" && time.Since(lc.at) < 400*time.Millisecond && math.Hypot(x-lc.x, y-lc.y) < 8 {
			count = min(lc.count+1, 3)
		}
		lc.at, lc.x, lc.y, lc.count = time.Now(), x, y, count
		b.mu.Unlock()
		mouse("mouseMoved", x, y, nil)
		if err := mouse("mousePressed", x, y, map[string]any{"button": button, "clickCount": count}); err != nil {
			return err
		}
		return mouse("mouseReleased", x, y, map[string]any{"button": button, "clickCount": count})
	case "down":
		x, y, ok := pos()
		if !ok {
			return nil
		}
		b.mu.Lock()
		b.dragging = true
		b.mu.Unlock()
		mouse("mouseMoved", x, y, nil)
		return mouse("mousePressed", x, y, map[string]any{"button": "left", "clickCount": 1})
	case "move", "up":
		b.mu.Lock()
		drag := b.dragging
		if e.T == "up" {
			b.dragging = false
		}
		b.mu.Unlock()
		x, y, _ := pos()
		if !drag || e.X == nil {
			return nil
		}
		if e.T == "move" {
			return mouse("mouseMoved", x, y, map[string]any{"button": "left", "buttons": 1})
		}
		return mouse("mouseReleased", x, y, map[string]any{"button": "left", "clickCount": 1})
	case "wheel":
		x, y, ok := pos()
		if !ok {
			return nil
		}
		v, _ := b.viewport(ctx, sess)
		dx, dy := 0.0, 0.0
		if e.DX != nil {
			dx = -*e.DX * v[0]
		}
		if e.DY != nil {
			dy = -*e.DY * v[1]
		}
		return mouse("mouseWheel", x, y, map[string]any{"deltaX": dx, "deltaY": dy})
	case "text":
		if e.S == nil {
			return nil
		}
		return b.cdp.call(ctx, sess, "Input.insertText", map[string]any{"text": *e.S})
	case "keycode":
		if e.K == nil {
			return nil
		}
		k, ok := cdpKeys[*e.K]
		if !ok {
			return nil
		}
		down := map[string]any{"type": "rawKeyDown", "key": k.Key, "code": k.Code, "windowsVirtualKeyCode": k.VK, "nativeVirtualKeyCode": k.VK}
		if err := b.cdp.call(ctx, sess, "Input.dispatchKeyEvent", down); err != nil {
			return err
		}
		if k.Text != "" {
			b.cdp.call(ctx, sess, "Input.dispatchKeyEvent", map[string]any{"type": "char", "text": k.Text, "key": k.Key, "code": k.Code, "windowsVirtualKeyCode": k.VK})
		}
		return b.cdp.call(ctx, sess, "Input.dispatchKeyEvent", map[string]any{"type": "keyUp", "key": k.Key, "code": k.Code, "windowsVirtualKeyCode": k.VK, "nativeVirtualKeyCode": k.VK})
	case "nav":
		if e.URL == nil {
			return nil
		}
		u, err := browserURL(*e.URL)
		if err != nil {
			return err
		}
		return b.cdp.call(ctx, sess, "Page.navigate", map[string]any{"url": u})
	case "back", "forward":
		return b.cdp.call(ctx, sess, "Runtime.evaluate", map[string]any{"expression": "history." + e.T + "()"})
	case "reload":
		return b.cdp.call(ctx, sess, "Page.reload", nil)
	case "show", "hide":
		return b.Show(e.T == "show")
	}
	return nil
}

// browserURL accepts an address or search words from the tablet. Only web pages: no file:,
// chrome: or javascript: URLs.
func browserURL(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", errors.New("type an address")
	}
	if !strings.Contains(s, "://") && strings.Contains(s, ".") && !strings.Contains(s, " ") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "https://www.google.com/search?q=" + url.QueryEscape(s), nil
	}
	return u.String(), nil
}

// cdpConn speaks the DevTools protocol over the browser's pipe: JSON messages ending in a NUL byte.
type cdpConn struct {
	w       io.WriteCloser
	r       io.ReadCloser
	onEvent func(method, session string, params json.RawMessage)

	mu      sync.Mutex
	seq     int64
	pending map[int64]chan cdpMsg
	closed  bool
}

type cdpMsg struct {
	ID        int64           `json:"id,omitempty"`
	Method    string          `json:"method,omitempty"`
	SessionID string          `json:"sessionId,omitempty"`
	Params    json.RawMessage `json:"params,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

func newCDP(w io.WriteCloser, r io.ReadCloser, onEvent func(string, string, json.RawMessage)) *cdpConn {
	c := &cdpConn{w: w, r: r, onEvent: onEvent, pending: map[int64]chan cdpMsg{}}
	go c.read()
	return c
}

func (c *cdpConn) read() {
	br := bufio.NewReaderSize(c.r, 1<<20)
	for {
		b, err := br.ReadBytes(0)
		if err != nil {
			c.close()
			return
		}
		var m cdpMsg
		if json.Unmarshal(b[:len(b)-1], &m) != nil {
			continue
		}
		if m.ID == 0 {
			if c.onEvent != nil && m.Method != "" {
				c.onEvent(m.Method, m.SessionID, m.Params)
			}
			continue
		}
		c.mu.Lock()
		ch := c.pending[m.ID]
		delete(c.pending, m.ID)
		c.mu.Unlock()
		if ch != nil {
			ch <- m
		}
	}
}

func (c *cdpConn) close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	c.closed = true
	c.w.Close()
	c.r.Close()
	for id, ch := range c.pending {
		close(ch)
		delete(c.pending, id)
	}
}

func (c *cdpConn) callInto(ctx context.Context, session, method string, params, out any) error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return errors.New("the tablet browser was closed")
	}
	c.seq++
	id := c.seq
	ch := make(chan cdpMsg, 1)
	c.pending[id] = ch
	msg := map[string]any{"id": id, "method": method}
	if params != nil {
		msg["params"] = params
	}
	if session != "" {
		msg["sessionId"] = session
	}
	b, _ := json.Marshal(msg)
	_, err := c.w.Write(append(b, 0))
	c.mu.Unlock()
	if err != nil {
		return err
	}
	select {
	case m, ok := <-ch:
		if !ok {
			return errors.New("the tablet browser was closed")
		}
		if m.Error != nil {
			return fmt.Errorf("%s: %s", method, m.Error.Message)
		}
		if out != nil {
			return json.Unmarshal(m.Result, out)
		}
		return nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return fmt.Errorf("%s: no answer from the tablet browser", method)
	}
}

func (c *cdpConn) call(ctx context.Context, session, method string, params any) error {
	return c.callInto(ctx, session, method, params, nil)
}
