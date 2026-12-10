package mirror

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"

	"tabletdeck/internal/protocol"
)

// The test binary doubles as a fake capture helper when FAKE_MIRROR_HELPER is set.
func TestMain(m *testing.M) {
	if os.Getenv("FAKE_MIRROR_HELPER") == "1" {
		fakeHelper()
		return
	}
	os.Exit(m.Run())
}

func fakeHelper() {
	out := bufio.NewWriter(os.Stdout)
	packet := func(typ byte, ts uint64, payload []byte) {
		var h [13]byte
		h[0] = typ
		binary.BigEndian.PutUint64(h[1:9], ts)
		binary.BigEndian.PutUint32(h[9:13], uint32(len(payload)))
		out.Write(h[:])
		out.Write(payload)
		out.Flush()
	}
	args := strings.Join(os.Args[1:], " ")
	switch {
	case os.Args[1] == "list":
		os.Stdout.WriteString(`{"windows":[{"id":5,"app":"Safari","title":"YouTube","w":1200,"h":800,"onScreen":true}],"displays":[{"id":1,"w":3024,"h":1964,"main":true}]}`)
		return
	case strings.Contains(args, "--window 404"):
		packet(3, 0, []byte(`{"error":"That window is closed."}`))
		os.Exit(1)
	}
	packet(3, 0, []byte(`{"size":[1200,800],"points":[600,400]}`))
	log, _ := os.Create(os.Getenv("FAKE_MIRROR_LOG"))
	defer log.Close()
	done := make(chan struct{})
	go func() {
		sc := bufio.NewScanner(os.Stdin)
		for sc.Scan() {
			log.WriteString(sc.Text() + "\n")
			log.Sync()
		}
		close(done)
	}()
	// A tiny fake H.264 access unit (SPS, PPS, IDR) and an Opus packet, over and over.
	au := []byte{0, 0, 0, 1, 0x67, 0x42, 0xe0, 0x1f, 0, 0, 0, 1, 0x68, 0xce, 0x38, 0x80, 0, 0, 0, 1, 0x65, 0x88, 0x84, 0x21}
	var ts uint64 = 1_000_000
	tick := time.NewTicker(20 * time.Millisecond)
	for {
		select {
		case <-done:
			return // EOF on stdin: stop
		case <-tick.C:
			ts += 20_000
			packet(1, ts, au)
			packet(2, ts, []byte{0xfc, 0xff, 0xfe})
		}
	}
}

func testManager(t *testing.T) (*Manager, string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	logFile := t.TempDir() + "/input.log"
	t.Setenv("FAKE_MIRROR_HELPER", "1")
	t.Setenv("FAKE_MIRROR_LOG", logFile)
	return &Manager{Helper: exe, sessions: map[string]*session{}, anyOS: true}, logFile
}

func TestList(t *testing.T) {
	m, _ := testManager(t)
	got, err := m.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Windows) != 1 || got.Windows[0].Title != "YouTube" || len(got.Displays) != 1 {
		t.Fatalf("list: %+v", got)
	}
}

func TestStartError(t *testing.T) {
	m, _ := testManager(t)
	_, err := m.Start(protocol.MirrorStart{Target: protocol.MirrorTarget{Window: 404}})
	if err == nil || err.Error() != "That window is closed." {
		t.Fatalf("want the helper's error, got %v", err)
	}
	if len(m.sessions) != 0 {
		t.Fatal("a failed start must not leave a session behind")
	}
}

// TestStream connects a real WebRTC client (standing in for the tablet), checks that video and
// sound arrive, and that only known input events reach the helper.
func TestStream(t *testing.T) {
	m, logFile := testManager(t)
	offer, err := m.Start(protocol.MirrorStart{Target: protocol.MirrorTarget{Window: 5}, Audio: true, MaxW: 2560, MaxH: 1600})
	if err != nil {
		t.Fatal(err)
	}

	client, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	var video, audio atomic.Int32
	client.OnTrack(func(tr *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		for {
			if _, _, err := tr.ReadRTP(); err != nil {
				return
			}
			if tr.Kind() == webrtc.RTPCodecTypeVideo {
				video.Add(1)
			} else {
				audio.Add(1)
			}
		}
	})
	client.OnDataChannel(func(dc *webrtc.DataChannel) {
		dc.OnOpen(func() {
			dc.SendText(`{"t":"click","x":0.5,"y":0.25}`)
			dc.SendText(`{"t":"shell","s":"rm -rf /"}`)
			dc.SendText(`{"t":"text","s":"hi","extra":"dropped"}`)
		})
	})
	if err := client.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: offer.SDP}); err != nil {
		t.Fatal(err)
	}
	ans, err := client.CreateAnswer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := webrtc.GatheringCompletePromise(client)
	client.SetLocalDescription(ans)
	<-gathered
	if err := m.Answer(protocol.MirrorAnswer{Session: offer.Session, SDP: client.LocalDescription().SDP}); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) && (video.Load() < 5 || audio.Load() < 5) {
		time.Sleep(50 * time.Millisecond)
	}
	if video.Load() < 5 || audio.Load() < 5 {
		t.Fatalf("media did not arrive: %d video, %d audio RTP packets", video.Load(), audio.Load())
	}

	var lines []string
	for time.Now().Before(deadline) {
		b, _ := os.ReadFile(logFile)
		lines = strings.Split(strings.TrimSpace(string(b)), "\n")
		if len(lines) >= 3 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, `{"t":"key"}`) {
		t.Errorf("no key frame request after connecting:\n%s", joined)
	}
	if !strings.Contains(joined, `{"t":"click","x":0.5,"y":0.25}`) || !strings.Contains(joined, `{"t":"text","s":"hi"}`) {
		t.Errorf("input not forwarded:\n%s", joined)
	}
	if strings.Contains(joined, "shell") || strings.Contains(joined, "extra") {
		t.Errorf("unknown input reached the helper:\n%s", joined)
	}
	for _, l := range lines {
		if l != "" && !json.Valid([]byte(l)) {
			t.Errorf("invalid line %q", l)
		}
	}

	m.Stop(offer.Session)
	if m.get(offer.Session) != nil {
		t.Error("session still listed after Stop")
	}
	if err := m.Answer(protocol.MirrorAnswer{Session: offer.Session, SDP: "x"}); err == nil {
		t.Error("answer to a stopped session must fail")
	}
}

func TestMaxSessions(t *testing.T) {
	m, _ := testManager(t)
	var ids []string
	for i := 0; i < MaxSessions; i++ {
		o, err := m.Start(protocol.MirrorStart{Target: protocol.MirrorTarget{Window: 5}})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, o.Session)
	}
	if _, err := m.Start(protocol.MirrorStart{Target: protocol.MirrorTarget{Window: 5}}); err == nil {
		t.Error("expected the session limit")
	}
	m.StopAll()
	if len(m.sessions) != 0 {
		t.Errorf("%d sessions left after StopAll", len(m.sessions))
	}
}

func TestRTPTicks(t *testing.T) {
	for _, c := range []struct {
		prev, cur uint64
		want      uint32
	}{
		{1_000_000, 1_033_333, 2999},   // one frame at 30 fps
		{1_000_000, 3_000_000, 180000}, // two still seconds keep their real length
		{3_000_000, 1_000_000, 3000},   // out of order
		{0, 10_000_000, 3000},          // a gap longer than 5 s
	} {
		if got := rtpTicks(c.prev, c.cur); got != c.want {
			t.Errorf("rtpTicks(%d, %d) = %d, want %d", c.prev, c.cur, got, c.want)
		}
	}
}

func TestLossLine(t *testing.T) {
	if got := string(lossLine(0)); got != `{"t":"loss","f":0.0000}` {
		t.Errorf("lossLine(0) = %s", got)
	}
	if got := string(lossLine(64)); got != `{"t":"loss","f":0.2500}` {
		t.Errorf("lossLine(64) = %s", got)
	}
}
