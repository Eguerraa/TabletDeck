package mirror

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"math"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeDevTools answers like a browser on the other end of the pipe and records what it gets.
type fakeDevTools struct {
	mu    sync.Mutex
	calls []cdpMsg
}

func (f *fakeDevTools) serve(in io.Reader, out io.Writer) {
	br := bufio.NewReader(in)
	for {
		b, err := br.ReadBytes(0)
		if err != nil {
			return
		}
		var m cdpMsg
		json.Unmarshal(b[:len(b)-1], &m)
		f.mu.Lock()
		f.calls = append(f.calls, m)
		f.mu.Unlock()
		res := `{}`
		switch m.Method {
		case "Target.getTargets":
			res = `{"targetInfos":[{"targetId":"T1","type":"page","url":"https://example.com"}]}`
		case "Target.attachToTarget":
			res = `{"sessionId":"S1"}`
		case "Runtime.evaluate":
			res = `{"result":{"value":[1000,800,1000,772]}}` // 28-point title bar
		}
		reply, _ := json.Marshal(map[string]any{"id": m.ID, "result": json.RawMessage(res)})
		out.Write(append(reply, 0))
	}
}

func (f *fakeDevTools) take() []cdpMsg {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.calls
	f.calls = nil
	return c
}

func fakeBrowser(t *testing.T) (*Browser, *fakeDevTools) {
	toR, toW := io.Pipe()
	fromR, fromW := io.Pipe()
	f := &fakeDevTools{}
	go f.serve(toR, fromW)
	b := &Browser{Name: "fake", done: make(chan struct{})}
	b.cdp = newCDP(toW, fromR, b.onEvent)
	t.Cleanup(b.cdp.close)
	return b, f
}

func ptr[T any](v T) *T { return &v }

func params(m cdpMsg) map[string]any {
	var p map[string]any
	json.Unmarshal(m.Params, &p)
	return p
}

func TestBrowserInput(t *testing.T) {
	b, f := fakeBrowser(t)

	// A tap in the middle of the picture lands in the page, below the title bar.
	if err := b.Input(inputEvent{T: "click", X: ptr(0.5), Y: ptr(0.5)}); err != nil {
		t.Fatal(err)
	}
	var press cdpMsg
	for _, m := range f.take() {
		if m.Method == "Input.dispatchMouseEvent" && params(m)["type"] == "mousePressed" {
			press = m
		}
		if strings.HasPrefix(m.Method, "Input.") && m.SessionID != "S1" {
			t.Errorf("%s sent outside the page session", m.Method)
		}
	}
	p := params(press)
	if p["x"] != 500.0 || p["y"] != 372.0 || p["button"] != "left" || p["clickCount"] != 1.0 {
		t.Errorf("press: %v", p)
	}

	// A quick second tap at the same spot is a double click.
	b.Input(inputEvent{T: "click", X: ptr(0.5), Y: ptr(0.5)})
	for _, m := range f.take() {
		if params(m)["type"] == "mousePressed" && params(m)["clickCount"] != 2.0 {
			t.Errorf("second tap: %v", params(m))
		}
	}

	// Taps on the title bar are ignored.
	b.Input(inputEvent{T: "click", X: ptr(0.5), Y: ptr(0.01)})
	if c := f.take(); len(c) != 0 {
		t.Errorf("title bar tap sent %d commands", len(c))
	}

	// Finger moves down by 10% of the picture: the page scrolls up by 80 px.
	b.Input(inputEvent{T: "wheel", X: ptr(0.5), Y: ptr(0.5), DY: ptr(0.1)})
	for _, m := range f.take() {
		if p := params(m); p["type"] == "mouseWheel" && math.Abs(p["deltaY"].(float64)+80) > 0.01 {
			t.Errorf("wheel: %v", p)
		}
	}

	b.Input(inputEvent{T: "text", S: ptr("héllo")})
	b.Input(inputEvent{T: "keycode", K: ptr("enter")})
	var methods []string
	for _, m := range f.take() {
		methods = append(methods, m.Method+":"+strings.TrimSpace(string(m.Params)))
	}
	all := strings.Join(methods, "\n")
	if !strings.Contains(all, `Input.insertText:{"text":"héllo"}`) || !strings.Contains(all, `"type":"char"`) {
		t.Errorf("typing:\n%s", all)
	}

	// Navigation only to web pages; anything else becomes a search.
	b.Input(inputEvent{T: "nav", URL: ptr("javascript:alert(1)")})
	b.Input(inputEvent{T: "nav", URL: ptr("youtube.com")})
	var navs []string
	for _, m := range f.take() {
		if m.Method == "Page.navigate" {
			navs = append(navs, params(m)["url"].(string))
		}
	}
	if len(navs) != 2 || !strings.HasPrefix(navs[0], "https://www.google.com/search?q=javascript") || navs[1] != "https://youtube.com" {
		t.Errorf("navigations: %v", navs)
	}
}

func TestBrowserURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://claude.ai":    "https://claude.ai",
		"youtube.com/watch":    "https://youtube.com/watch",
		"cats and dogs":        "https://www.google.com/search?q=cats+and+dogs",
		"file:///etc/passwd":   "https://www.google.com/search?q=file%3A%2F%2F%2Fetc%2Fpasswd",
		"chrome://settings":    "https://www.google.com/search?q=chrome%3A%2F%2Fsettings",
		"http://192.168.1.5:8": "http://192.168.1.5:8",
	} {
		if got, _ := browserURL(in); got != want {
			t.Errorf("browserURL(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestRealBrowser drives an installed browser in a throwaway profile. It opens a window for a
// few seconds, so it only runs with TABLETDECK_REAL_BROWSER=1.
func TestRealBrowser(t *testing.T) {
	if os.Getenv("TABLETDECK_REAL_BROWSER") != "1" {
		t.Skip("set TABLETDECK_REAL_BROWSER=1")
	}
	name, path, err := findBrowser()
	if err != nil {
		t.Skip(err)
	}
	b, err := launchBrowser(path, name, t.TempDir(), "about:blank")
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	sess, err := b.page(ctx)
	if err != nil {
		t.Fatal(err)
	}
	page := `<body style="margin:0"><button id=b style="position:absolute;left:100px;top:100px;width:200px;height:100px" onclick="document.title='clicked'">x</button>` +
		`<input id=i style="position:absolute;left:100px;top:300px;width:300px" onfocus="document.title='focused'">` +
		`<div style="height:5000px"></div></body>`
	if err := b.cdp.call(ctx, sess, "Page.navigate", map[string]any{"url": "data:text/html," + page}); err != nil {
		t.Fatal(err)
	}
	eval := func(expr string) any {
		var r struct {
			Result struct{ Value any } `json:"result"`
		}
		b.cdp.callInto(ctx, sess, "Runtime.evaluate", map[string]any{"expression": expr, "returnByValue": true}, &r)
		return r.Result.Value
	}
	waitFor := func(expr string, want any) {
		t.Helper()
		for i := 0; i < 50; i++ {
			if eval(expr) == want {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Errorf("%s never became %v (is %v)", expr, want, eval(expr))
	}
	waitFor("document.readyState", "complete")
	// Put another app in front: everything below must work with the browser in the background.
	exec.Command("osascript", "-e", `tell application "Finder" to activate`).Run()
	time.Sleep(800 * time.Millisecond)
	front := func() string {
		asn, _ := exec.Command("lsappinfo", "front").Output()
		out, _ := exec.Command("lsappinfo", "info", "-only", "name", strings.TrimSpace(string(asn))).Output()
		name, _, _ := strings.Cut(strings.TrimPrefix(string(out), `"`), `"`)
		return name
	}
	before := front()
	v, err := b.viewport(ctx, sess)
	if err != nil {
		t.Fatal(err)
	}
	// Tablet coordinates are fractions of the whole window, title bar included.
	at := func(cssX, cssY float64) (*float64, *float64) {
		return ptr((cssX + v[0] - v[2]) / v[0]), ptr((cssY + v[1] - v[3]) / v[1])
	}
	x, y := at(200, 150)
	if err := b.Input(inputEvent{T: "click", X: x, Y: y}); err != nil {
		t.Fatal(err)
	}
	waitFor("document.title", "clicked")

	x, y = at(150, 310)
	b.Input(inputEvent{T: "click", X: x, Y: y})
	waitFor("document.title", "focused")
	b.Input(inputEvent{T: "text", S: ptr("hello tablet")})
	waitFor("document.getElementById('i').value", "hello tablet")

	x, y = at(500, 500)
	b.Input(inputEvent{T: "wheel", X: x, Y: y, DY: ptr(-0.3)})
	for i := 0; i < 30 && eval("window.scrollY").(float64) == 0; i++ {
		time.Sleep(100 * time.Millisecond)
	}
	if eval("window.scrollY").(float64) <= 0 {
		t.Error("the page did not scroll")
	}
	if after := front(); after != before || strings.Contains(after, name) {
		t.Errorf("front app changed from %s to %s", before, after)
	}
	t.Logf("front app stayed %s", before)
}
