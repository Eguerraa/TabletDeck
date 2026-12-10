// Package mirror streams a window or display of this machine to a tablet over WebRTC.
//
// A platform helper (tabletdeck-mirror on macOS, tabletdeck-mirror.exe on Windows) captures and
// encodes; this package runs it,
// wraps its H.264 and Opus packets in a WebRTC peer connection, and passes the tablet's touch
// and keyboard input back to it over a data channel. Signalling goes through the hub; the media
// goes straight from this machine to the tablet on the local network.
package mirror

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"

	"tabletdeck/internal/netguard"
	"tabletdeck/internal/protocol"
)

// MaxSessions limits concurrent streams per machine.
const MaxSessions = 3

type Manager struct {
	anyOS      bool   // tests: run the fake helper on systems without a real one
	Helper     string // path of the capture helper
	BrowserDir string // profile folder of the tablet browser

	mu       sync.Mutex
	sessions map[string]*session
	browser  *Browser
}

// NewManager looks for the helper next to the running binary.
func NewManager() *Manager {
	m := &Manager{sessions: map[string]*session{}}
	if p := os.Getenv("TABLETDECK_MIRROR"); p != "" {
		m.Helper = p
	} else if exe, err := os.Executable(); err == nil {
		name := "tabletdeck-mirror"
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		m.Helper = filepath.Join(filepath.Dir(exe), name)
	}
	return m
}

func (m *Manager) available() error {
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" && !m.anyOS {
		return errors.New("mirroring works only on macOS and Windows for now")
	}
	if _, err := os.Stat(m.Helper); err != nil {
		how := "build it with scripts/autostart.sh install"
		if runtime.GOOS == "windows" {
			how = "build it with helpers\\mirror-windows\\build.cmd and put it next to tabletdeck.exe"
		}
		return fmt.Errorf("the mirroring helper is missing (%s); %s", m.Helper, how)
	}
	return nil
}

// List returns the windows and displays that can be mirrored.
func (m *Manager) List() (protocol.MirrorTargets, error) {
	t, err := m.list()
	if err != nil {
		return t, err
	}
	if name, _, err := findBrowser(); err == nil {
		t.Browser = name
	}
	if b := m.runningBrowser(); b != nil { // shown as "Tablet browser" instead
		wins := t.Windows[:0]
		for _, w := range t.Windows {
			if w.Pid != b.Pid {
				wins = append(wins, w)
			}
		}
		t.Windows = wins
	}
	return t, nil
}

func (m *Manager) list() (protocol.MirrorTargets, error) {
	var t protocol.MirrorTargets
	if err := m.available(); err != nil {
		return t, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, m.Helper, "list").Output()
	var e struct{ Error string }
	if json.Unmarshal(out, &e) == nil && e.Error != "" {
		return t, errors.New(e.Error)
	}
	if err != nil {
		return t, fmt.Errorf("listing windows: %w", err)
	}
	return t, json.Unmarshal(out, &t)
}

func (m *Manager) runningBrowser() *Browser {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.browser != nil && m.browser.alive() {
		return m.browser
	}
	return nil
}

// openBrowser starts the tablet browser if it isn't running, or opens url in it, and returns
// the id of its window once it appears.
func (m *Manager) openBrowser(rawURL string) (*Browser, int, error) {
	b := m.runningBrowser()
	if b == nil {
		name, path, err := findBrowser()
		if err != nil {
			return nil, 0, err
		}
		home := defaultHome
		if rawURL != "" {
			if home, err = browserURL(rawURL); err != nil {
				return nil, 0, err
			}
		}
		dir := m.BrowserDir
		if dir == "" {
			dir = filepath.Join(os.TempDir(), "tabletdeck-browser")
		}
		if b, err = launchBrowser(path, name, dir, home); err != nil {
			return nil, 0, err
		}
		m.mu.Lock()
		m.browser = b
		m.mu.Unlock()
	} else if rawURL != "" {
		u := rawURL
		go b.Input(inputEvent{T: "nav", URL: &u})
	}
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) && b.alive() {
		if t, err := m.list(); err == nil {
			best, area := 0, 0
			for _, w := range t.Windows {
				if w.Pid == b.Pid && w.W*w.H > area {
					best, area = w.ID, w.W*w.H
				}
			}
			if best != 0 {
				b.Show(false) // the tablet's show button starts off for every session
				return b, best, nil
			}
		}
		time.Sleep(400 * time.Millisecond)
	}
	return nil, 0, fmt.Errorf("the tablet browser (%s) didn't open a window", b.Name)
}

// CloseBrowser quits the tablet browser.
func (m *Manager) CloseBrowser() {
	if b := m.runningBrowser(); b != nil {
		b.Close()
	}
}

// Start runs the helper and returns a WebRTC offer for the tablet.
func (m *Manager) Start(p protocol.MirrorStart) (protocol.MirrorOffer, error) {
	if err := m.available(); err != nil {
		return protocol.MirrorOffer{}, err
	}
	m.mu.Lock()
	if len(m.sessions) >= MaxSessions {
		m.mu.Unlock()
		return protocol.MirrorOffer{}, fmt.Errorf("already mirroring %d windows; close one first", MaxSessions)
	}
	m.mu.Unlock()

	var browser *Browser
	if p.Target.Browser {
		b, win, err := m.openBrowser(p.Target.URL)
		if err != nil {
			return protocol.MirrorOffer{}, err
		}
		browser, p.Target = b, protocol.MirrorTarget{Window: win}
	}

	args := []string{"stream"}
	switch {
	case p.Target.Window > 0:
		args = append(args, "--window", strconv.Itoa(p.Target.Window))
	case p.Target.App != "":
		args = append(args, "--app", p.Target.App)
	case p.Target.Extend:
		w, h := p.Target.ExtendW, p.Target.ExtendH
		if w < 640 || h < 480 || w > 7680 || h > 7680 {
			return protocol.MirrorOffer{}, fmt.Errorf("second monitor: unusable size %dx%d", w, h)
		}
		args = append(args, "--virtual", fmt.Sprintf("%dx%d", w, h))
	default:
		args = append(args, "--display", strconv.Itoa(p.Target.Display))
	}
	if p.Audio {
		args = append(args, "--audio")
	}
	if p.MaxW > 0 && p.MaxH > 0 {
		args = append(args, "--max", fmt.Sprintf("%dx%d", p.MaxW, p.MaxH))
	}
	if p.Scale >= 0.4 && p.Scale < 1 {
		args = append(args, "--scale", strconv.FormatFloat(p.Scale, 'f', 2, 64))
	}

	s := &session{id: newID(), m: m, ready: make(chan struct{}), connected: make(chan struct{}), quit: make(chan struct{}), browser: browser}
	if browser != nil {
		s.browserIn = make(chan inputEvent, 128)
		go s.browserInput()
	}
	if err := s.startHelper(m.Helper, args); err != nil {
		return protocol.MirrorOffer{}, err
	}
	sdp, err := s.startPeer(p.Audio)
	if err != nil {
		s.stop("setup failed")
		return protocol.MirrorOffer{}, err
	}
	close(s.ready)
	m.mu.Lock()
	m.sessions[s.id] = s
	m.mu.Unlock()
	// The tablet has 30 s to answer and connect.
	time.AfterFunc(30*time.Second, func() {
		select {
		case <-s.connected:
		default:
			s.stop("the tablet never connected")
		}
	})
	return protocol.MirrorOffer{Session: s.id, SDP: sdp}, nil
}

func (m *Manager) Answer(p protocol.MirrorAnswer) error {
	s := m.get(p.Session)
	if s == nil {
		return errors.New("that mirroring session has ended")
	}
	return s.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: p.SDP})
}

func (m *Manager) Stop(id string) {
	if s := m.get(id); s != nil {
		s.stop("stopped on the tablet")
	}
}

// StopAll ends every session (agent shutting down). The tablet browser keeps running.
func (m *Manager) StopAll() {
	m.mu.Lock()
	list := make([]*session, 0, len(m.sessions))
	for _, s := range m.sessions {
		list = append(list, s)
	}
	m.mu.Unlock()
	for _, s := range list {
		s.stop("agent stopped")
	}
}

func (m *Manager) get(id string) *session {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessions[id]
}

func newID() string {
	b := make([]byte, 12)
	rand.Read(b)
	return hex.EncodeToString(b)
}

type session struct {
	id        string
	m         *Manager
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	inMu      sync.Mutex
	pc        *webrtc.PeerConnection
	dc        *webrtc.DataChannel
	fast      *webrtc.DataChannel // unordered, no resends: pointer moves and scrolling
	video     *webrtc.TrackLocalStaticRTP
	vpack     rtp.Packetizer // our own, so each frame carries its own capture time
	audio     *webrtc.TrackLocalStaticSample
	ready     chan struct{} // closed once the peer connection and tracks exist
	connected chan struct{}
	connOnce  sync.Once
	stopOnce  sync.Once
	lastKey   time.Time
	keyMu     sync.Mutex

	// Tablet browser sessions: input goes to the browser over DevTools, in order.
	browser   *Browser
	browserIn chan inputEvent
	quit      chan struct{}
}

// startHelper runs the capture helper and waits for its first message: the stream size, or an
// error such as a missing permission or a closed window.
func (s *session) startHelper(helper string, args []string) error {
	cmd := exec.Command(helper, args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = logWriter{}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("starting the mirroring helper: %w", err)
	}
	s.cmd, s.stdin = cmd, stdin
	first := make(chan map[string]any, 1)
	go s.read(bufio.NewReaderSize(stdout, 1<<20), first)
	select {
	case info, ok := <-first:
		if !ok {
			s.stop("helper exited")
			return errors.New("the mirroring helper stopped before it started")
		}
		if e, _ := info["error"].(string); e != "" {
			s.stop("helper error")
			return errors.New(e)
		}
		return nil
	case <-time.After(15 * time.Second):
		s.stop("helper timeout")
		return errors.New("the mirroring helper did not start in time")
	}
}

func api() (*webrtc.API, error) {
	me := &webrtc.MediaEngine{}
	fb := []webrtc.RTCPFeedback{{Type: "goog-remb"}, {Type: "ccm", Parameter: "fir"}, {Type: "nack"}, {Type: "nack", Parameter: "pli"}}
	if err := me.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000,
			SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f", RTCPFeedback: fb},
		PayloadType: 102,
	}, webrtc.RTPCodecTypeVideo); err != nil {
		return nil, err
	}
	if err := me.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2, SDPFmtpLine: "minptime=10;useinbandfec=1"},
		PayloadType:        111,
	}, webrtc.RTPCodecTypeAudio); err != nil {
		return nil, err
	}
	ir := &interceptor.Registry{}
	if err := webrtc.RegisterDefaultInterceptors(me, ir); err != nil {
		return nil, err
	}
	se := webrtc.SettingEngine{}
	// Only offer addresses on the local network; never contact a STUN or TURN server.
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	se.SetIPFilter(func(ip net.IP) bool {
		a, ok := netip.AddrFromSlice(ip)
		return ok && (netguard.IsPrivate(a) || a.Unmap().IsLoopback())
	})
	se.SetICETimeouts(5*time.Second, 15*time.Second, 2*time.Second)
	return webrtc.NewAPI(webrtc.WithMediaEngine(me), webrtc.WithInterceptorRegistry(ir), webrtc.WithSettingEngine(se)), nil
}

func (s *session) startPeer(withAudio bool) (string, error) {
	a, err := api()
	if err != nil {
		return "", err
	}
	pc, err := a.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return "", err
	}
	s.inMu.Lock()
	s.pc = pc
	gone := s.stdin == nil // the helper already stopped
	s.inMu.Unlock()
	if gone {
		pc.Close()
		return "", errors.New("the mirroring helper stopped")
	}
	s.video, err = webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000}, "video", "mirror")
	s.vpack = rtp.NewPacketizer(1200, 0, 0, &codecs.H264Payloader{}, rtp.NewRandomSequencer(), 90000)
	if err != nil {
		return "", err
	}
	vs, err := pc.AddTrack(s.video)
	if err != nil {
		return "", err
	}
	go s.readRTCP(vs, true)
	if withAudio {
		s.audio, err = webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2}, "audio", "mirror")
		if err != nil {
			return "", err
		}
		as, err := pc.AddTrack(s.audio)
		if err != nil {
			return "", err
		}
		go s.readRTCP(as, false)
	}
	s.dc, err = pc.CreateDataChannel("input", nil)
	if err != nil {
		return "", err
	}
	s.dc.OnMessage(func(msg webrtc.DataChannelMessage) { s.input(msg.Data) })
	// Pointer moves and scrolling go on a second channel that neither waits for lost packets nor
	// resends them: each move carries an absolute position, so a lost one is replaced by the next.
	// Clicks, presses and typing stay on the ordered, reliable channel.
	unordered, noRetry := false, uint16(0)
	s.fast, err = pc.CreateDataChannel("moves", &webrtc.DataChannelInit{Ordered: &unordered, MaxRetransmits: &noRetry})
	if err != nil {
		return "", err
	}
	s.fast.OnMessage(func(msg webrtc.DataChannelMessage) { s.input(msg.Data) })
	pc.OnConnectionStateChange(func(st webrtc.PeerConnectionState) {
		switch st {
		case webrtc.PeerConnectionStateConnected:
			s.connOnce.Do(func() { close(s.connected) })
			s.keyFrame()
		case webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateClosed:
			s.stop("connection " + st.String())
		}
	})

	offer, err := pc.CreateOffer(nil)
	if err != nil {
		return "", err
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(offer); err != nil {
		return "", err
	}
	select {
	case <-gathered:
	case <-time.After(5 * time.Second):
	}
	return pc.LocalDescription().SDP, nil
}

// readRTCP watches for the tablet asking for a key frame (after loss or when it starts), and
// passes the video loss it reports to the helper, which lowers or raises the bitrate.
func (s *session) readRTCP(sender *webrtc.RTPSender, video bool) {
	for {
		pkts, _, err := sender.ReadRTCP()
		if err != nil {
			return
		}
		for _, p := range pkts {
			switch p := p.(type) {
			case *rtcp.PictureLossIndication, *rtcp.FullIntraRequest:
				s.keyFrame()
			case *rtcp.ReceiverReport:
				if video {
					for _, r := range p.Reports {
						s.send(lossLine(r.FractionLost))
					}
				}
			}
		}
	}
}

// lossLine is the helper command for a receiver report: the share of packets lost since the
// last report, from RTCP's fraction (out of 256).
func lossLine(fraction uint8) []byte {
	return []byte(`{"t":"loss","f":` + strconv.FormatFloat(float64(fraction)/256, 'f', 4, 64) + `}`)
}

func (s *session) keyFrame() {
	s.keyMu.Lock()
	if time.Since(s.lastKey) < 500*time.Millisecond {
		s.keyMu.Unlock()
		return
	}
	s.lastKey = time.Now()
	s.keyMu.Unlock()
	s.send([]byte(`{"t":"key"}`))
}

func (s *session) browserInput() {
	for {
		select {
		case <-s.quit:
			return
		case e := <-s.browserIn:
			if e.T == "close" {
				s.browser.Close() // the window closes, so the capture ends and the tablet goes back to the list
				continue
			}
			if err := s.browser.Input(e); err != nil {
				log.Printf("tablet browser input: %v", err)
				if isClosed(s.ready) && s.dc.ReadyState() == webrtc.DataChannelStateOpen {
					b, _ := json.Marshal(map[string]string{"notice": err.Error()})
					s.dc.SendText(string(b))
				}
			}
		}
	}
}

func (s *session) send(line []byte) {
	s.inMu.Lock()
	defer s.inMu.Unlock()
	if s.stdin != nil {
		s.stdin.Write(append(line, '\n'))
	}
}

// inputEvent is everything the tablet may send. Unknown fields are dropped before the
// event reaches the helper.
type inputEvent struct {
	T   string   `json:"t"`
	X   *float64 `json:"x,omitempty"`
	Y   *float64 `json:"y,omitempty"`
	DX  *float64 `json:"dx,omitempty"`
	DY  *float64 `json:"dy,omitempty"`
	B   *int     `json:"b,omitempty"`
	S   *string  `json:"s,omitempty"`
	K   *string  `json:"k,omitempty"`
	URL *string  `json:"url,omitempty"` // tablet browser: nav
	Q   *float64 `json:"q,omitempty"`   // quality: 1 for full size, less for the lighter stream
}

var inputTypes = map[string]bool{"click": true, "down": true, "move": true, "up": true, "wheel": true, "text": true, "keycode": true, "quality": true}

// Only the tablet browser can navigate.
var browserTypes = map[string]bool{"nav": true, "back": true, "forward": true, "reload": true, "close": true, "show": true, "hide": true}

func (s *session) input(data []byte) {
	var e inputEvent
	if len(data) > 4096 || json.Unmarshal(data, &e) != nil || !(inputTypes[e.T] || s.browser != nil && browserTypes[e.T]) {
		return
	}
	if e.S != nil && len(*e.S) > 1000 || e.URL != nil && len(*e.URL) > 2000 {
		return
	}
	if e.T == "quality" { // any session: the helper encodes the video for the tablet browser too
		if e.Q != nil && *e.Q >= 0.4 && *e.Q <= 1 {
			s.send([]byte(`{"t":"scale","f":` + strconv.FormatFloat(*e.Q, 'f', 2, 64) + `}`))
		}
		return
	}
	if s.browser != nil {
		select {
		case s.browserIn <- e:
		default: // the browser is not keeping up; drop rather than block the data channel
		}
		return
	}
	b, _ := json.Marshal(e)
	s.send(b)
}

// read turns the helper's packets into WebRTC samples.
func (s *session) read(r *bufio.Reader, first chan<- map[string]any) {
	firstSent := false
	defer func() {
		if !firstSent {
			close(first)
		}
		s.stop("helper exited")
	}()
	var hdr [13]byte
	var lastVideo uint64
	buf := make([]byte, 0, 1<<20)
	for {
		if _, err := io.ReadFull(r, hdr[:]); err != nil {
			return
		}
		typ, ts, n := hdr[0], binary.BigEndian.Uint64(hdr[1:9]), binary.BigEndian.Uint32(hdr[9:13])
		if n > 32<<20 {
			log.Printf("mirror: oversized packet from helper (%d bytes)", n)
			return
		}
		if cap(buf) < int(n) {
			buf = make([]byte, n)
		}
		buf = buf[:n]
		if _, err := io.ReadFull(r, buf); err != nil {
			return
		}
		if typ != 3 && !isClosed(s.ready) {
			continue // nothing to send to yet; the tablet asks for a key frame once connected
		}
		switch typ {
		case 1:
			// Stamp the frame with its own capture time. (A sample track stamps each frame with the
			// gap before the previous one, so after a still moment a frame looked seconds late and
			// the tablet's jitter buffer grew: a long delay on a screen that changes in bursts.)
			if lastVideo > 0 {
				s.vpack.SkipSamples(rtpTicks(lastVideo, ts))
			}
			lastVideo = ts
			for _, pkt := range s.vpack.Packetize(buf, 0) {
				s.video.WriteRTP(pkt)
			}
		case 2:
			if s.audio != nil {
				s.audio.WriteSample(media.Sample{Data: append([]byte(nil), buf...), Duration: 20 * time.Millisecond})
			}
		case 3:
			var info map[string]any
			if json.Unmarshal(buf, &info) != nil {
				continue
			}
			if !firstSent {
				firstSent = true
				first <- info
			}
			if isClosed(s.ready) && s.dc.ReadyState() == webrtc.DataChannelStateOpen {
				s.dc.SendText(string(buf))
			}
			if e, _ := info["ended"].(string); e != "" {
				log.Printf("mirror %s: %s", s.id[:6], e)
			}
		case 4: // pointer position: the unordered channel, a late one is useless
			if s.fast != nil && s.fast.ReadyState() == webrtc.DataChannelStateOpen {
				s.fast.SendText(string(buf))
			}
		case 5: // pointer image: the reliable channel
			if s.dc.ReadyState() == webrtc.DataChannelStateOpen {
				s.dc.SendText(string(buf))
			}
		}
	}
}

func (s *session) stop(why string) {
	s.stopOnce.Do(func() {
		if s.quit != nil {
			close(s.quit)
		}
		if s.m != nil {
			s.m.mu.Lock()
			_, known := s.m.sessions[s.id]
			delete(s.m.sessions, s.id)
			s.m.mu.Unlock()
			if known {
				log.Printf("mirror %s ended: %s", s.id[:6], why)
			}
		}
		s.inMu.Lock()
		if s.stdin != nil {
			s.stdin.Close() // the helper exits on EOF
			s.stdin = nil
		}
		pc := s.pc
		s.inMu.Unlock()
		if pc != nil {
			go pc.Close() // may be called from inside a pion callback
		}
		if s.cmd != nil {
			go func(cmd *exec.Cmd) {
				done := make(chan struct{})
				go func() { cmd.Wait(); close(done) }()
				select {
				case <-done:
				case <-time.After(3 * time.Second):
					cmd.Process.Kill()
					<-done
				}
			}(s.cmd)
		}
	})
}

func isClosed(c chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

type logWriter struct{}

func (logWriter) Write(p []byte) (int, error) {
	log.Printf("mirror helper: %s", p)
	return len(p), nil
}

// rtpTicks is the 90 kHz RTP time between two capture times in microseconds. Out-of-order or
// absurd gaps (over 5 s, e.g. after the Mac slept) count as one frame at 30 fps.
func rtpTicks(prev, cur uint64) uint32 {
	if cur <= prev || cur-prev > 5_000_000 {
		return 3000
	}
	return uint32((cur - prev) * 90 / 1000)
}
