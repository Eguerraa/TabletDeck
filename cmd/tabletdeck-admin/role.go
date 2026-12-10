package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// A computer is the hub (tablets and other computers connect to it) or an agent (it joins a
// hub elsewhere). The choice is kept in app.json in the data folder. The installer asks, and
// the app asks on first launch when it can't tell.

const (
	roleHub   = "hub"
	roleAgent = "agent"
)

func appFile() string { return filepath.Join(dataDir(), "app.json") }

func loadRole() string {
	var s struct {
		Role string `json:"role"`
	}
	if b, err := os.ReadFile(appFile()); err == nil && json.Unmarshal(b, &s) == nil {
		if s.Role == roleHub || s.Role == roleAgent {
			return s.Role
		}
	}
	return ""
}

func saveRole(r string) {
	_ = os.MkdirAll(dataDir(), 0o700)
	b, _ := json.Marshal(map[string]string{"role": r})
	_ = os.WriteFile(appFile(), b, 0o600)
}

func agentFile() string { return filepath.Join(dataDir(), "agent.json") }

func enrolled() bool {
	_, err := os.Stat(agentFile())
	return err == nil
}

// guessRole picks the role when none was chosen yet, from what's set up on this computer.
// "" means ask.
func guessRole() string {
	if !canAgent {
		return roleHub
	}
	hub, agent := serviceInstalled(), enrolled()
	switch {
	case hub && !agent:
		return roleHub
	case agent && !hub:
		return roleAgent
	}
	return ""
}

// agentUI is the state the agent page shows, and runs the page's slow actions (enrolling,
// registering the sign-in task) off the window's thread.
type agentUI struct {
	mu   sync.Mutex
	busy bool
	msg  string // result of the last action, an error or a confirmation
	role func(string)
}

type agentView struct {
	Role        string `json:"role"`
	Hostname    string `json:"hostname"`
	Enrolled    bool   `json:"enrolled"`
	Hub         string `json:"hub"`
	Name        string `json:"name"`
	Connected   bool   `json:"connected"`
	Error       string `json:"error"`
	AllowMirror bool   `json:"allowMirror"`
	Running     bool   `json:"running"`
	Busy        bool   `json:"busy"`
	Msg         string `json:"msg"`
}

func readAgentJSON() map[string]any {
	m := map[string]any{}
	if b, err := os.ReadFile(agentFile()); err == nil {
		_ = json.Unmarshal([]byte(strings.TrimPrefix(string(b), "\ufeff")), &m)
	}
	return m
}

func agentStatus() (hub, name, errText string, connected, fresh bool) {
	var s struct {
		Hub       string    `json:"hub"`
		Name      string    `json:"name"`
		Connected bool      `json:"connected"`
		Error     string    `json:"error"`
		At        time.Time `json:"at"`
	}
	if b, err := os.ReadFile(filepath.Join(dataDir(), "agent-status.json")); err == nil && json.Unmarshal(b, &s) == nil {
		return s.Hub, s.Name, s.Error, s.Connected, true
	}
	return "", "", "", false, false
}

func (u *agentUI) state(role string) agentView {
	v := agentView{Role: role, Enrolled: enrolled(), Running: agentInstalled()}
	v.Hostname, _ = os.Hostname()
	a := readAgentJSON()
	v.Hub, _ = a["hub"].(string)
	v.Name, _ = a["name"].(string)
	v.AllowMirror, _ = a["allowMirror"].(bool)
	if hub, name, errText, connected, ok := agentStatus(); ok && (hub == v.Hub || v.Hub == "") {
		v.Connected, v.Error = connected, errText
		if v.Name == "" {
			v.Name = name
		}
	}
	u.mu.Lock()
	v.Busy, v.Msg = u.busy, u.msg
	u.mu.Unlock()
	return v
}

// run does an action in the background; the page polls state() for busy and msg.
func (u *agentUI) run(f func() string) {
	u.mu.Lock()
	if u.busy { // the page disables its actions while a step runs, so this is only a safeguard
		u.mu.Unlock()
		return
	}
	u.busy, u.msg = true, ""
	u.mu.Unlock()
	go func() {
		msg := f()
		u.mu.Lock()
		u.busy, u.msg = false, msg
		u.mu.Unlock()
	}()
}

var (
	reHub  = regexp.MustCompile(`--hub[= ]+"?([^\s"]+)`)
	reCode = regexp.MustCompile(`--code[= ]+"?([^\s"]+)`)
	reFP   = regexp.MustCompile(`--fingerprint[= ]+"?([^\s"]+)`)
)

// parseEnroll reads the hub address, code and fingerprint from the command the hub's admin
// page shows under Machines → Add a machine.
func parseEnroll(cmd string) (hub, code, fp string, ok bool) {
	get := func(re *regexp.Regexp) string {
		if m := re.FindStringSubmatch(cmd); m != nil {
			return m[1]
		}
		return ""
	}
	hub, code, fp = get(reHub), get(reCode), get(reFP)
	return hub, code, fp, hub != "" && code != "" && fp != ""
}

var logPrefix = regexp.MustCompile(`(?m)^\d{4}/\d\d/\d\d \d\d:\d\d:\d\d `)

// connect enrolls this computer with a hub, then runs the agent at sign-in instead of the hub.
func (u *agentUI) connect(cmd, name string, allowMirror bool) {
	u.run(func() string {
		hub, code, fp, ok := parseEnroll(cmd)
		if !ok {
			return "That doesn't look like the command from the hub. On the hub's admin page, open Machines → Add a machine and copy the whole command."
		}
		args := []string{"agent", "enroll", "--hub", hub, "--code", code, "--fingerprint", fp, "--data", dataDir()}
		if name = strings.TrimSpace(name); name != "" {
			args = append(args, "--name", name)
		}
		// Enroll before touching the running agent: if the code is wrong or the hub can't be
		// reached, the agent that was working keeps working (#33). Enrolling only writes
		// agent.json once the hub accepts.
		if out, err := runCLI(args...); err != nil {
			out = strings.TrimSpace(logPrefix.ReplaceAllString(out, ""))
			if out == "" {
				out = err.Error()
			}
			return "Couldn't connect: " + out
		}
		if err := setAllowMirror(allowMirror); err != "" {
			return err
		}
		stopAgent()
		_ = os.Remove(filepath.Join(dataDir(), "agent-status.json"))
		removeHub()
		saveRole(roleAgent)
		u.role(roleAgent)
		if err := startAgent(); err != "" {
			return err
		}
		return "Connected. This computer now starts as an agent when you sign in."
	})
}

func setAllowMirror(on bool) string {
	a := readAgentJSON()
	if len(a) == 0 {
		return "This computer isn't connected to a hub yet"
	}
	if on {
		a["allowMirror"] = true
	} else {
		delete(a, "allowMirror")
	}
	b, _ := json.MarshalIndent(a, "", "  ")
	if err := os.WriteFile(agentFile(), b, 0o600); err != nil {
		return "Couldn't save the setting: " + err.Error()
	}
	return ""
}

func (u *agentUI) mirror(on bool) {
	u.run(func() string {
		if err := setAllowMirror(on); err != "" {
			return err
		}
		stopAgent()
		return startAgent()
	})
}

func (u *agentUI) restart() {
	u.run(func() string {
		stopAgent()
		_ = os.Remove(filepath.Join(dataDir(), "agent-status.json"))
		return startAgent()
	})
}

// useAgent turns a hub into an agent of the hub it's already enrolled with.
func (u *agentUI) useAgent() {
	u.run(func() string {
		removeHub()
		saveRole(roleAgent)
		u.role(roleAgent)
		return startAgent()
	})
}

// useHub turns this computer back into the hub.
func (u *agentUI) useHub() {
	u.run(func() string {
		removeAgent()
		saveRole(roleHub)
		u.role(roleHub)
		return startHub()
	})
}

const agentPage = `<!doctype html><html><head><meta charset="utf-8"><style>
:root { color-scheme: dark; }
* { box-sizing: border-box; }
body { margin: 0; min-height: 100vh; display: grid; place-items: center; background: #0b0d10; color: #e8eaed;
  font: 15px/1.45 "Segoe UI", -apple-system, system-ui, sans-serif; }
main { width: min(560px, 92vw); padding: 32px 0; }
h1 { font-size: 22px; font-weight: 600; margin: 0 0 6px; }
p { color: #8b93a1; margin: 0 0 18px; }
section[hidden] { display: none; }
.cards { display: grid; gap: 12px; }
.card { text-align: left; font: inherit; color: inherit; background: #14171c; border: 1px solid #262b33; border-radius: 12px;
  padding: 16px 18px; cursor: pointer; }
.card:hover { border-color: #4f8cff; }
.card b { display: block; font-size: 16px; margin-bottom: 2px; }
.card span { color: #8b93a1; }
label { display: block; margin: 14px 0 6px; color: #c3c8d0; }
textarea, input[type=text] { width: 100%; font: 13px/1.4 Consolas, ui-monospace, monospace; color: #e8eaed; background: #14171c;
  border: 1px solid #262b33; border-radius: 8px; padding: 10px; }
textarea { height: 84px; resize: vertical; }
input[type=text] { font-family: inherit; font-size: 15px; }
.check { display: flex; gap: 10px; align-items: flex-start; color: #c3c8d0; margin-top: 14px; }
.check input { margin-top: 4px; }
.check small { display: block; color: #8b93a1; }
.row { display: flex; gap: 10px; flex-wrap: wrap; margin-top: 20px; }
button.b { font: inherit; padding: 9px 16px; border-radius: 9px; border: 1px solid #262b33; background: #1b1f26; color: #e8eaed; cursor: pointer; }
button.b.primary { background: #4f8cff; border-color: #4f8cff; color: #fff; font-weight: 600; }
button.b:disabled { opacity: .5; cursor: default; }
.link { background: none; border: 0; color: #8fb4ff; font: inherit; padding: 0; cursor: pointer; margin-top: 18px; }
.status { display: flex; gap: 12px; align-items: center; background: #14171c; border: 1px solid #262b33; border-radius: 12px; padding: 14px 16px; }
.dot { width: 10px; height: 10px; border-radius: 50%; background: #f5a524; flex: none; }
.dot.on { background: #3ecf8e; }
.status small { display: block; color: #8b93a1; }
#msg, #msg2 { margin-top: 14px; min-height: 1.4em; color: #f5a524; }
</style></head><body><main>

<section id="choose" hidden>
  <h1>How should this computer use TabletDeck?</h1>
  <p>You can change this later from the TabletDeck icon in the menu bar (Mac) or next to the clock (Windows).</p>
  <div class="cards">
    <button class="card" onclick="choose('hub')"><b>As the hub</b><span>Tablets connect to this computer, and your other computers join it.</span></button>
    <button class="card" onclick="choose('agent')"><b>As an agent</b><span>This computer joins a hub that runs on another one. Its screen, apps and music show on that hub's tablets.</span></button>
  </div>
</section>

<section id="connect" hidden>
  <h1>Connect to your hub</h1>
  <p>On the computer that runs the hub, open the admin page, go to <b>Machines</b> and click <b>Add a machine</b>. Copy the command it shows and paste it here.</p>
  <label for="cmd">Command from the hub</label>
  <textarea id="cmd" spellcheck="false" placeholder="tabletdeck agent enroll --hub 192.168.1.20:4788 --code … --fingerprint sha256:…"></textarea>
  <label for="name">Name for this computer</label>
  <input type="text" id="name" maxlength="40">
  <label class="check"><input type="checkbox" id="mirror1"><span>Allow mirroring<small>The tablet can show this computer's screen and click and type in it.</small></span></label>
  <div class="row"><button class="b primary" id="go" onclick="connect()">Connect</button></div>
  <div id="msg"></div>
  <button class="link" onclick="show('choose')">Back</button>
</section>

<section id="status" hidden>
  <h1>This computer is an agent</h1>
  <p>It starts at sign-in and keeps a connection to your hub. Tablets reach it through the hub.</p>
  <div class="status"><i class="dot" id="dot"></i><div><b id="line"></b><small id="sub"></small></div></div>
  <label class="check"><input type="checkbox" id="mirror2" onchange="setMirror(this.checked)"><span>Allow mirroring<small>The tablet can show this computer's screen and click and type in it.</small></span></label>
  <div class="row">
    <button class="b" onclick="restart()">Restart agent</button>
    <button class="b" data-keep onclick="openLog()">Open agent log</button>
    <button class="b" onclick="show('connect')">Connect to a different hub</button>
  </div>
  <div id="msg2"></div>
  <button class="link" onclick="useHub()">Use this computer as the hub instead</button>
</section>

<section id="ask" hidden>
  <h1 id="ask-title"></h1>
  <p id="ask-text"></p>
  <div class="row"><button class="b primary" id="ask-yes"></button><button class="b" id="ask-no"></button></div>
</section>

</main><script>
let st = {}, view = '', start = location.hash.slice(1);
const $ = id => document.getElementById(id);
function show(v) {
  view = v;
  for (const s of document.querySelectorAll('section')) s.hidden = s.id !== v;
  if (v === 'connect' && !$('name').value) $('name').value = st.name || st.hostname || '';
}
async function refresh() {
  st = await window.tdState();
  if (!view) show(start || (st.role === 'agent' && st.enrolled ? 'status' : st.role === 'agent' ? 'connect' : 'choose'));
  if (view === 'status') {
    $('dot').className = 'dot' + (st.connected ? ' on' : '');
    $('line').textContent = st.connected ? 'Connected to the hub at ' + st.hub : st.running ? 'Not connected right now' : 'The agent isn\'t running';
    $('sub').textContent = st.connected ? 'It shows up as "' + st.name + '".' : (st.error || (st.running ? 'Connecting to ' + st.hub + '…' : 'Click Restart agent.'));
    if (document.activeElement !== $('mirror2')) $('mirror2').checked = st.allowMirror;
  }
  // While a step runs, every action waits for it (#34).
  for (const el of document.querySelectorAll('button:not([data-keep]), input[type=checkbox]')) el.disabled = st.busy;
  const m = st.busy ? 'Working…' : st.msg;
  if (view === 'connect') $('msg').textContent = m || '';
  if (view === 'status') $('msg2').textContent = m || '';
  if (!st.busy && st.msg && st.msg.startsWith('Connected.') && view === 'connect') show('status');
}
async function choose(r) {
  if (r === 'hub') { await window.tdUseHub(); return; }
  if (st.enrolled && st.role !== 'agent') {
    // An earlier connection is saved on this computer. Say which hub before switching to it (#35).
    const back = view;
    if (await ask('Use the hub you connected to before?', 'This computer was an agent of the hub at ' + (st.hub || 'a saved address') + '. Connect to it again, or to a different hub.', 'Use that hub', 'A different hub', back)) {
      await window.tdUseAgent(); show('status');
    } else {
      show('connect');
    }
    return;
  }
  show(st.enrolled ? 'status' : 'connect');
}
async function connect() { await window.tdConnect($('cmd').value, $('name').value, $('mirror1').checked); refresh(); }
async function setMirror(on) { await window.tdMirror(on); }
async function restart() { await window.tdRestart(); }
async function openLog() { await window.tdLog(); }
async function useHub() {
  if (await ask('Run the hub on this computer instead?', 'It stops being an agent of ' + (st.hub || 'the other hub') + '.', 'Run the hub here', 'Cancel', 'status')) await window.tdUseHub();
}
// ask shows a question in the page and resolves true or false. The Mac app's web view doesn't
// show JavaScript's confirm() at all (it answers Cancel at once), so the page asks itself.
function ask(title, text, yes, no, back) {
  return new Promise(resolve => {
    $('ask-title').textContent = title; $('ask-text').textContent = text;
    $('ask-yes').textContent = yes; $('ask-no').textContent = no;
    const done = v => { $('ask-yes').onclick = $('ask-no').onclick = null; show(back || 'status'); resolve(v); };
    $('ask-yes').onclick = () => done(true);
    $('ask-no').onclick = () => done(false);
    show('ask');
  });
}
refresh(); setInterval(refresh, 1500);
</script></body></html>`
