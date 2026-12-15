// Package protocol defines the messages exchanged between hub, agents and surfaces.
// Every message is a JSON Envelope sent over a WebSocket.
package protocol

import "encoding/json"

// Version is bumped when a message changes in a way old peers can't handle.
const Version = 1

// Envelope wraps every WebSocket message.
type Envelope struct {
	Type    string          `json:"type"`
	ID      string          `json:"id,omitempty"`      // set on requests; replies carry the same ID
	Machine string          `json:"machine,omitempty"` // which machine a message is about
	Data    json.RawMessage `json:"data,omitempty"`
	Error   string          `json:"error,omitempty"`
}

// Message types.
const (
	// agent -> hub
	TypeHello  = "hello"  // HelloData, first message
	TypeStats  = "stats"  // Stats, every 2 s
	TypeResult = "result" // reply to a call

	// hub -> agent
	TypeCall = "call" // CallData

	// surface <-> hub
	TypeAuth       = "auth"       // surface -> hub, first message: {"token": "..."}
	TypeReady      = "ready"      // hub -> surface after auth, with the device's new token
	TypeToken      = "token"      // hub -> surface: {"token": "..."}, a new token for this device
	TypeTokenSaved = "tokenSaved" // surface -> hub: {"token": "..."}, the tablet saved it
	TypeConfig     = "config"     // hub -> surface: public config
	TypeMachines   = "machines"   // hub -> surface: []MachineInfo
	TypePress      = "press"      // surface -> hub: PressData
	TypeDisplays   = "displays"   // surface -> hub: list displays of a machine
	TypeMoveWindow = "moveWindow" // surface -> hub: MoveData
	TypeStates     = "states"     // hub -> surface: map[buttonID]ButtonState (dynamic buttons only)
	TypeAlert      = "alert"      // hub -> surface: an alert event to show as a banner

	// surface -> hub, mirroring (WebRTC signalling; the media goes straight from agent to tablet)
	TypeMirrorList   = "mirrorList"   // windows and displays of a machine
	TypeMirrorStart  = "mirrorStart"  // MirrorStart -> MirrorOffer
	TypeMirrorAnswer = "mirrorAnswer" // MirrorAnswer
	TypeMirrorStop   = "mirrorStop"   // MirrorStop

	// surface -> hub, home screen
	TypeHome      = "home"      // -> Home: today's agenda and what's playing on the machine
	TypeHomeMedia = "homeMedia" // MediaParams: play/pause, next, previous
	TypeHomeJoin  = "homeJoin"  // HomeJoin: open an event's meeting link on the machine
	TypeHomeOpen  = "homeOpen"  // HomeOpen: open an app that has unread messages

	// Dashboard layouts (the tablet's editable widget grid)
	TypeDashboardSave = "dashboardSave" // surface -> hub: a layout; the reply is the layout as saved
	TypeDashboardList = "dashboardList" // surface -> hub: -> []store.DashboardInfo, layouts to copy from
	TypeDashboardCopy = "dashboardCopy" // surface -> hub: {"from": id}; the reply is the copied layout
	TypeDashboard     = "dashboard"     // hub -> surface: a layout another tab of this device saved
	TypeVarList       = "varList"       // surface -> hub: -> []vars.Var, for the value widget's picker
	TypeValues        = "values"        // hub -> surface: {name: value} for the layout's value widgets
)

// Agent call methods.
const (
	MethodAction       = "action"
	MethodDisplays     = "displays"
	MethodMoveWindow   = "moveWindow"
	MethodIcon         = "icon"
	MethodApps         = "apps"
	MethodShortcuts    = "shortcuts"    // list macOS Shortcuts by name
	MethodWindows      = "windows"      // list visible windows with positions
	MethodLayout       = "applyLayout"  // LayoutParams
	MethodMirrorList   = "mirrorList"   // -> MirrorTargets
	MethodMirrorStart  = "mirrorStart"  // MirrorStart -> MirrorOffer
	MethodMirrorAnswer = "mirrorAnswer" // MirrorAnswer
	MethodMirrorStop   = "mirrorStop"   // MirrorStop
	MethodCalendar     = "calendar"     // CalendarParams -> []CalEvent (macOS Calendar app)
	MethodNowPlaying   = "nowPlaying"   // -> NowPlaying
	MethodMedia        = "media"        // MediaParams
)

// CalEvent is one calendar event. Link is the meeting link found in the event; it stays on
// the hub (tablets get HasLink and ask the hub to open it).
type CalEvent struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Start    int64  `json:"start"` // Unix seconds
	End      int64  `json:"end"`
	AllDay   bool   `json:"allDay,omitempty"`
	Calendar string `json:"calendar,omitempty"`
	Color    string `json:"color,omitempty"` // #rrggbb
	Location string `json:"location,omitempty"`
	Link     string `json:"link,omitempty"`
	HasLink  bool   `json:"hasLink,omitempty"`
}

type CalendarParams struct {
	Days int `json:"days"` // from the start of today
}

// NowPlaying is what a music app on the machine is playing. Player is empty when no
// supported app is running; the media keys still work then.
type NowPlaying struct {
	Player   string            `json:"player,omitempty"` // Spotify, Music, or a browser (Brave Browser, Google Chrome, Safari…)
	State    string            `json:"state,omitempty"`  // playing, paused, stopped, denied, unknown (browser tab, state not readable)
	Source   string            `json:"source,omitempty"` // "tab" for a browser tab
	Note     string            `json:"note,omitempty"`   // "js": the browser doesn't allow JavaScript from Apple Events
	Title    string            `json:"title,omitempty"`
	Artist   string            `json:"artist,omitempty"`
	Album    string            `json:"album,omitempty"`
	Duration float64           `json:"duration,omitempty"` // seconds
	Position float64           `json:"position,omitempty"`
	Art      string            `json:"art,omitempty"` // cover image URL, or a data: URL of the video's current frame when Live
	Live     bool              `json:"live,omitempty"`
	Volume   *Volume           `json:"volume,omitempty"` // system output volume, filled by the agent
	Badges   map[string]string `json:"badges,omitempty"` // Dock badges by app name, filled by the agent
}

type MediaParams struct {
	Cmd      string  `json:"cmd"`                // playpause, next, previous, volup, voldown, mute, seek
	Player   string  `json:"player,omitempty"`   // send to this app; empty uses the media keys
	Position float64 `json:"position,omitempty"` // seek: where to jump to, in seconds
}

type HomeJoin struct {
	ID string `json:"id"`
}

// Home is what the tablet's home screen shows.
type Home struct {
	Events   []CalEvent  `json:"events"`
	Weather  *Weather    `json:"weather,omitempty"`
	Now      *NowPlaying `json:"now,omitempty"`
	Volume   *Volume     `json:"volume,omitempty"`   // system output volume of the machine
	Unread   []Unread    `json:"unread,omitempty"`   // communication apps with unread items
	Media    bool        `json:"media"`              // the machine can take media commands
	Problems []string    `json:"problems,omitempty"` // calendars that couldn't be read
	ArtKey   string      `json:"artKey,omitempty"`   // identifies the cover image
	ArtData  string      `json:"artData,omitempty"`  // data: URL, sent only when the tablet doesn't have ArtKey yet
	ArtLive  bool        `json:"artLive,omitempty"`  // the art is a frame of the playing video, refreshed each poll
}

// Weather is the current weather and the next hours, for the home screen.
type Weather struct {
	Place      string        `json:"place"`
	Units      string        `json:"units"` // metric, imperial
	Temp       float64       `json:"temp"`
	Feels      float64       `json:"feels"`
	High       float64       `json:"high"`
	Low        float64       `json:"low"`
	Code       int           `json:"code"` // WMO weather code
	IsDay      bool          `json:"isDay"`
	Summary    string        `json:"summary"`
	RainChance float64       `json:"rainChance"`
	Wind       float64       `json:"wind"`
	Humidity   float64       `json:"humidity"`
	Sunrise    string        `json:"sunrise,omitempty"` // HH:MM
	Sunset     string        `json:"sunset,omitempty"`
	Hours      []WeatherHour `json:"hours,omitempty"`
}

type WeatherHour struct {
	T     int64   `json:"t"` // Unix seconds
	Temp  float64 `json:"temp"`
	Code  int     `json:"code"`
	Rain  float64 `json:"rain"` // chance, %
	IsDay bool    `json:"isDay"`
}

// HomeRequest is the optional body of a home request.
type HomeRequest struct {
	HaveArt   string   `json:"haveArt,omitempty"`
	HaveIcons []string `json:"haveIcons,omitempty"` // apps whose icon the tablet already has
	Quick     bool     `json:"quick,omitempty"`     // answer from the hub's last reading of that machine, if it has one (switching machines)
}

// HomeOpen opens one of the apps listed in Home.Unread.
type HomeOpen struct {
	App string `json:"app"`
}

// Unread is an app with a count on its Dock icon: unread mail, chats, mentions.
type Unread struct {
	App   string `json:"app"`
	Count string `json:"count"`          // as the app shows it: "3", "99+", or "•" for a dot
	Icon  string `json:"icon,omitempty"` // data: URL, sent only when the tablet doesn't have it
}

// MirrorTarget picks what to mirror: one window, an app's main window, or a display.
type MirrorTarget struct {
	Window  int    `json:"window,omitempty"`
	App     string `json:"app,omitempty"`
	Display int    `json:"display,omitempty"` // with no window or app: 0 means the main display
	Browser bool   `json:"browser,omitempty"` // the tablet browser, started if needed
	URL     string `json:"url,omitempty"`     // tablet browser: page to open
	// Extend adds a virtual display of ExtendW × ExtendH pixels to the Mac and streams it, so the
	// tablet works as a second monitor. The display goes away when the stream stops.
	Extend  bool `json:"extend,omitempty"`
	ExtendW int  `json:"extendW,omitempty"`
	ExtendH int  `json:"extendH,omitempty"`
}

type MirrorStart struct {
	Target MirrorTarget `json:"target"`
	Audio  bool         `json:"audio,omitempty"`
	MaxW   int          `json:"maxW,omitempty"` // the tablet's screen in pixels; the stream is scaled to fit
	MaxH   int          `json:"maxH,omitempty"`
	// Scale below 1 streams a smaller picture (the "lighter stream" option): less to encode,
	// send and decode, so less delay, at the cost of sharpness.
	Scale float64 `json:"scale,omitempty"`
}

type MirrorOffer struct {
	Session string `json:"session"`
	SDP     string `json:"sdp"`
}

type MirrorAnswer struct {
	Session string `json:"session"`
	SDP     string `json:"sdp"`
}

type MirrorStop struct {
	Session string `json:"session"`
}

type MirrorWindow struct {
	ID       int    `json:"id"`
	App      string `json:"app"`
	Bundle   string `json:"bundle,omitempty"`
	Title    string `json:"title"`
	W        int    `json:"w"`
	H        int    `json:"h"`
	OnScreen bool   `json:"onScreen"`
	Pid      int    `json:"pid,omitempty"`
}

type MirrorDisplay struct {
	ID   int  `json:"id"`
	W    int  `json:"w"`
	H    int  `json:"h"`
	Main bool `json:"main"`
}

type MirrorTargets struct {
	Windows  []MirrorWindow  `json:"windows"`
	Displays []MirrorDisplay `json:"displays"`
	Browser  string          `json:"browser,omitempty"` // browser used for the tablet browser, if one is installed
}

type HelloData struct {
	Version  int    `json:"v"`
	Name     string `json:"name"`
	OS       string `json:"os"`
	Arch     string `json:"arch"`
	Hostname string `json:"hostname"`
}

type CallData struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

// Action is one button's action, as written in the hub config.
type Action struct {
	Type      string   `json:"type"`                // open_app, open_url, open_path, builtin, hotkey, shell, script, applescript, shortcut, snippet, mirror, browser
	App       string   `json:"app,omitempty"`       // open_app, hotkey target
	URL       string   `json:"url,omitempty"`       // open_url
	Path      string   `json:"path,omitempty"`      // open_path, script
	Name      string   `json:"name,omitempty"`      // builtin, shortcut
	Argv      []string `json:"argv,omitempty"`      // shell
	Args      []string `json:"args,omitempty"`      // script
	Script    string   `json:"script,omitempty"`    // applescript
	Key       string   `json:"key,omitempty"`       // hotkey
	Modifiers []string `json:"modifiers,omitempty"` // hotkey
	TimeoutMs int      `json:"timeoutMs,omitempty"`
	Text      string   `json:"text,omitempty"` // snippet
	Mode      string   `json:"mode,omitempty"` // snippet: "paste" (default) or "type"

	// Run by the hub, never sent to an agent:
	Integration string          `json:"integration,omitempty"` // integration: instance id
	Params      json.RawMessage `json:"params,omitempty"`      // integration: action parameters
	Page        string          `json:"page,omitempty"`        // page: switch the tablet to this page
	Container   string          `json:"container,omitempty"`   // docker: container name (Name is start/stop/restart)
	Layout      string          `json:"layout,omitempty"`      // layout: name of a saved window layout
	Audio       bool            `json:"audio,omitempty"`       // mirror: play the app's sound on the tablet
}

// HubSide reports whether the hub runs this action itself instead of an agent.
func (a Action) HubSide() bool {
	return a.Type == "integration" || a.Type == "page" || a.Type == "layout" || a.Type == "mirror" || a.Type == "browser"
}

type ActionParams struct {
	Action  Action `json:"action"`
	Display string `json:"display,omitempty"` // open_app only: move the window to this display
}

type MoveParams struct {
	Display string `json:"display"`
}

type IconParams struct {
	App string `json:"app"`
}

type PressData struct {
	Button  string `json:"button"`
	Display string `json:"display,omitempty"`
	Gesture string `json:"gesture,omitempty"` // "", "tap", "hold" or "double"
}

// PressResult tells the tablet about follow-ups it handles itself (page switches).
type PressResult struct {
	Page   string        `json:"page,omitempty"`
	Mirror *MirrorButton `json:"mirror,omitempty"` // open the mirror view on this app
}

type MirrorButton struct {
	Machine string `json:"machine"`
	App     string `json:"app,omitempty"`
	Browser bool   `json:"browser,omitempty"` // the tablet browser, at URL
	URL     string `json:"url,omitempty"`
	Audio   bool   `json:"audio,omitempty"`
}

// ButtonState is the live look of a button, computed on the hub from variables.
type ButtonState struct {
	Label string `json:"label,omitempty"`
	Color string `json:"color,omitempty"`
	Icon  string `json:"icon,omitempty"`
	On    bool   `json:"on,omitempty"`
}

type MoveData struct {
	Display string `json:"display"`
}

type Display struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Main   bool   `json:"main"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Area   Rect   `json:"area"` // usable area in global top-left coordinates
}

type Rect struct {
	X int `json:"x"`
	Y int `json:"y"`
	W int `json:"w"`
	H int `json:"h"`
}

type MachineInfo struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	OS     string `json:"os"`
	Online bool   `json:"online"`
	Local  bool   `json:"local"`
}

// Stats is one sample from an agent.
type Stats struct {
	Host       string      `json:"host"`
	OS         string      `json:"os"`
	Uptime     uint64      `json:"uptime"`
	Load       []float64   `json:"load,omitempty"`
	CPU        CPUStats    `json:"cpu"`
	Mem        Usage       `json:"mem"`
	Disk       Usage       `json:"disk"`
	Net        NetStats    `json:"net"`
	Battery    *Battery    `json:"battery,omitempty"`
	Volume     *Volume     `json:"volume,omitempty"`
	Top        []Process   `json:"top"`
	Front      string      `json:"front,omitempty"`      // app in front, for automatic page switching
	Containers []Container `json:"containers,omitempty"` // Docker containers, when Docker runs
	Toggles    Toggles     `json:"toggles"`
	History    *History    `json:"history,omitempty"` // filled in by the hub
	Time       int64       `json:"time"`
}

type CPUStats struct {
	Percent float64 `json:"percent"`
	Cores   int     `json:"cores"`
	Model   string  `json:"model"`
}

type Usage struct {
	Total   uint64  `json:"total"`
	Used    uint64  `json:"used"`
	Free    uint64  `json:"free"`
	Percent float64 `json:"percent"`
}

type NetStats struct {
	Iface string  `json:"iface"`
	Rx    float64 `json:"rx"` // bytes/s
	Tx    float64 `json:"tx"`
}

type Battery struct {
	Percent int    `json:"percent"`
	State   string `json:"state"`
	AC      bool   `json:"ac"`
}

type Volume struct {
	Output int  `json:"output"`
	Input  int  `json:"input"`
	Muted  bool `json:"muted"`
}

// Window is one app window's place on screen, in global top-left coordinates.
type Window struct {
	App   string `json:"app"` // process name
	Title string `json:"title,omitempty"`
	X     int    `json:"x"`
	Y     int    `json:"y"`
	W     int    `json:"w"`
	H     int    `json:"h"`
}

type LayoutParams struct {
	Windows []Window `json:"windows"`
}

type Container struct {
	Name   string `json:"name"`
	Image  string `json:"image"`
	State  string `json:"state"`  // running, exited, paused, …
	Status string `json:"status"` // "Up 3 hours"
}

type Process struct {
	Name string  `json:"name"`
	CPU  float64 `json:"cpu"`
	Mem  float64 `json:"mem"`
}

type Toggles struct {
	Muted    bool `json:"muted"`
	MicMuted bool `json:"micMuted"`
}

type History struct {
	CPU    []float64 `json:"cpu"`
	NetIn  []float64 `json:"netIn"`
	NetOut []float64 `json:"netOut"`
}

// Marshal is a helper that builds an Envelope with JSON data.
func Marshal(typ, id, machine string, data any) ([]byte, error) {
	env := Envelope{Type: typ, ID: id, Machine: machine}
	if data != nil {
		b, err := json.Marshal(data)
		if err != nil {
			return nil, err
		}
		env.Data = b
	}
	return json.Marshal(env)
}
