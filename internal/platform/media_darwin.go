package platform

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"tabletdeck/internal/meetlink"
	"tabletdeck/internal/protocol"
)

// nowPlayingJXA asks Spotify and Music what they're playing, without starting either app.
// Each app asks once for the Automation permission ("tabletdeck wants to control Spotify").
const nowPlayingJXA = `
var BROWSERS = ['Brave Browser', 'Google Chrome', 'Microsoft Edge', 'Arc', 'Vivaldi', 'Safari'];
var MEDIA_URL = /^https:\/\/(www\.|m\.)?youtube\.com\/(watch|shorts\/)|^https:\/\/music\.youtube\.com\/|^https:\/\/open\.spotify\.com\/|^https:\/\/soundcloud\.com\/|^https:\/\/[a-z]+\.bandcamp\.com\//;
// Runs in the page: the playing video/audio element and the site's media session metadata.
var PAGE_JS = "(function(){var v=Array.prototype.slice.call(document.querySelectorAll('video,audio')).sort(function(a,b){return (a.paused-b.paused)||(b.duration||0)-(a.duration||0)})[0];" +
  "var m=navigator.mediaSession&&navigator.mediaSession.metadata;var art='';if(m&&m.artwork&&m.artwork.length){art=m.artwork[m.artwork.length-1].src}" +
  "var f='';if(v&&v.tagName==='VIDEO'&&/^(www|m)\\.youtube\\.com$/.test(location.hostname)&&v.videoWidth&&v.readyState>=2){try{var c=document.createElement('canvas'),w=Math.min(640,v.videoWidth);c.width=w;c.height=Math.round(w*v.videoHeight/v.videoWidth);c.getContext('2d').drawImage(v,0,0,c.width,c.height);f=c.toDataURL('image/jpeg',0.72)}catch(e){}}" +
  "return JSON.stringify({frame:f,has:!!v,paused:v?v.paused:true,t:v?v.currentTime:0,d:v&&isFinite(v.duration)?v.duration:0,title:m&&m.title||'',artist:m&&m.artist||'',album:m&&m.album||'',art:art})})()";

function running(name) {
  try { var a = Application(name); return a.running() ? a : null; } catch (e) { return null; }
}
function denied(e) { var m = String(e); return m.indexOf('-1743') >= 0 || /not authori[sz]ed|Not allowed/i.test(m); }

function app(name) {
  var a = running(name);
  if (!a) return null;
  try {
    var st = String(a.playerState());
    if (st === 'stopped') return { player: name, state: st };
    var t = a.currentTrack();
    var o = { player: name, state: st, title: t.name(), artist: t.artist(), album: t.album(), position: a.playerPosition() };
    if (name === 'Spotify') { o.duration = t.duration() / 1000; try { o.art = t.artworkUrl(); } catch (e) {} }
    else { o.duration = t.duration(); }
    return o;
  } catch (e) {
    return denied(e) ? { player: name, state: 'denied' } : { player: name, state: 'stopped' };
  }
}

function cleanTitle(t) { return String(t || '').replace(/^\(\d+\)\s*/, '').replace(/\s+[-–|]\s+(YouTube( Music)?|Spotify|SoundCloud)$/, ''); }
function ytThumb(u) { var m = /[?&]v=([\w-]{11})/.exec(u) || /\/shorts\/([\w-]{11})/.exec(u); return m ? 'https://i.ytimg.com/vi/' + m[1] + '/hqdefault.jpg' : ''; }

function browser(name) {
  var a = running(name);
  if (!a) return [];
  var out = [];
  try {
    var urls = a.windows.tabs.url(), names = name === 'Safari' ? a.windows.tabs.name() : a.windows.tabs.title();
  } catch (e) {
    return denied(e) ? [{ player: name, state: 'denied' }] : [];
  }
  for (var w = 0; w < urls.length; w++) for (var t = 0; t < urls[w].length; t++) {
    var u = String(urls[w][t] || '');
    if (!MEDIA_URL.test(u)) continue;
    var o = { player: name, state: 'unknown', title: cleanTitle(names[w][t]), art: ytThumb(u), source: 'tab' };
    try {
      var tab = a.windows[w].tabs[t];
      var r = name === 'Safari' ? a.doJavaScript(PAGE_JS, { in: tab }) : tab.execute({ javascript: PAGE_JS });
      var p = JSON.parse(r);
      if (p.has) {
        o.state = p.paused ? 'paused' : 'playing';
        o.position = p.t; o.duration = p.d;
        if (p.title) o.title = p.title;
        o.artist = p.artist; o.album = p.album;
        if (p.art) o.art = p.art;
        if (p.frame) { o.art = p.frame; o.live = true; } // the video's current frame
      }
    } catch (e) { o.note = 'js'; } // JavaScript from Apple Events is off: title only
    out.push(o);
  }
  return out;
}

var r = [app('Spotify'), app('Music')].filter(function (x) { return x; });
for (var i = 0; i < BROWSERS.length; i++) r = r.concat(browser(BROWSERS[i]));
function pick(s) { for (var i = 0; i < r.length; i++) if (r[i].state === s) return r[i]; return null; }
JSON.stringify(pick('playing') || pick('unknown') || pick('paused') || pick('denied') || {});
`

func (*darwin) NowPlaying() (*protocol.NowPlaying, error) {
	out, err := Run(8*time.Second, "osascript", "-l", "JavaScript", "-e", nowPlayingJXA)
	if err != nil {
		return nil, friendly(err)
	}
	var np protocol.NowPlaying
	if err := json.Unmarshal([]byte(out), &np); err != nil {
		return nil, fmt.Errorf("now playing: %w", err)
	}
	if np.Player == "Music" && np.Art == "" && (np.State == "playing" || np.State == "paused") {
		np.Art = musicArt(np.Artist + "\x00" + np.Album + "\x00" + np.Title)
	}
	return &np, nil
}

// The Music app has no cover URL, only the image itself. It's read once per track, shrunk to a
// small JPEG and kept until the track changes.
var musicArtCache struct {
	sync.Mutex
	key, data string
	tries     int       // failed reads for this track
	last      time.Time // when the last read was tried
}

const musicArtScript = `on run argv
	tell application "Music"
		if (count of artworks of current track) is 0 then return "none"
		set d to raw data of artwork 1 of current track
	end tell
	set f to open for access (POSIX file (item 1 of argv)) with write permission
	set eof f to 0
	write d to f
	close access f
	return "ok"
end run`

func musicArt(key string) string {
	c := &musicArtCache
	c.Lock()
	defer c.Unlock()
	if c.key != key {
		c.key, c.data, c.tries, c.last = key, "", 0, time.Time{}
	}
	// Right after a track change, a streamed track's cover isn't loaded yet and the read fails.
	// Try again every couple of seconds (up to about half a minute) instead of giving up.
	if c.data != "" || c.tries >= 15 || time.Since(c.last) < 2*time.Second {
		return c.data
	}
	c.last = time.Now()
	c.tries++
	dir, err := os.MkdirTemp("", "tabletdeck-art")
	if err != nil {
		return ""
	}
	defer os.RemoveAll(dir)
	raw, jpg := filepath.Join(dir, "art"), filepath.Join(dir, "art.jpg")
	if out, err := Run(5*time.Second, "osascript", "-e", musicArtScript, raw); err != nil || out != "ok" {
		return ""
	}
	if _, err := Run(5*time.Second, "sips", "-s", "format", "jpeg", "-s", "formatOptions", "80", "-Z", "480", raw, "--out", jpg); err != nil {
		return ""
	}
	b, err := os.ReadFile(jpg)
	if err != nil || len(b) == 0 || len(b) > 700_000 {
		return ""
	}
	c.data = "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(b)
	return c.data
}

var mediaJXA = map[string]string{"playpause": "playpause", "next": "nextTrack", "previous": "previousTrack"}
var mediaKeys = map[string]int{"playpause": 16, "next": 17, "previous": 18}

// Media sends a command to Spotify or Music when one is named and running, and otherwise
// presses the system media key (which reaches browsers and other players).
func (*darwin) Media(cmd, player string) error {
	fn, ok := mediaJXA[cmd]
	if !ok {
		return fmt.Errorf("unknown media command %q", cmd)
	}
	if isBrowser(player) {
		js := fmt.Sprintf(browserMediaJXA, player, cmd)
		out, err := Run(t5, "osascript", "-l", "JavaScript", "-e", js)
		if err == nil && out == "ok" {
			return nil
		}
	}
	if player == "Spotify" || player == "Music" {
		js := fmt.Sprintf(`var a = Application(%q); if (a.running()) { a.%s(); 'ok' } else { 'off' }`, player, fn)
		out, err := Run(t5, "osascript", "-l", "JavaScript", "-e", js)
		if err == nil && out == "ok" {
			return nil
		}
	}
	return mediaKey(mediaKeys[cmd])
}

// Seek jumps to a position in the playing track: Spotify and Music through their scripting,
// a browser tab by setting its video's current time (needs "Allow JavaScript from Apple Events").
func (*darwin) Seek(player string, seconds float64) error {
	if seconds < 0 || seconds > 24*3600 {
		return fmt.Errorf("can't seek to %v s", seconds)
	}
	pos := strconv.FormatFloat(seconds, 'f', 2, 64)
	switch {
	case player == "Spotify" || player == "Music":
		js := fmt.Sprintf(`var a = Application(%q); if (a.running()) { a.playerPosition = %s; 'ok' } else { 'off' }`, player, pos)
		out, err := Run(t5, "osascript", "-l", "JavaScript", "-e", js)
		if err != nil {
			return friendly(err)
		}
		if out != "ok" {
			return fmt.Errorf("%s isn't running", player)
		}
		return nil
	case isBrowser(player):
		js := strings.Replace(fmt.Sprintf(browserMediaJXA, player, "seek"), "__POS__", pos, 1)
		out, err := Run(t5, "osascript", "-l", "JavaScript", "-e", js)
		if err != nil || out != "ok" {
			return fmt.Errorf("can't jump in the %s tab; turn on View → Developer → Allow JavaScript from Apple Events", player)
		}
		return nil
	}
	return errors.New("this player can't jump to a position")
}

// Badges reads the counts on Dock icons (unread mail, chats, mentions) through Accessibility,
// which tabletdeck already has for hotkeys. Any app that shows a badge appears; the hub keeps
// the communication apps.
func (*darwin) Badges() (map[string]string, error) {
	out, err := Run(5*time.Second, "osascript", "-l", "JavaScript", "-e", badgesJXA)
	if err != nil {
		return nil, friendly(err)
	}
	var b map[string]string
	if err := json.Unmarshal([]byte(out), &b); err != nil {
		return nil, fmt.Errorf("dock badges: %w", err)
	}
	return b, nil
}

const badgesJXA = `
var se = Application("System Events"), out = {};
var items = se.processes.byName("Dock").lists[0].uiElements;
var names = items.name(), n = names.length;
for (var i = 0; i < n; i++) {
  try { var b = items[i].attributes.byName("AXStatusLabel").value(); if (b) out[names[i]] = String(b); } catch (e) {}
}
JSON.stringify(out);
`

var browserNames = map[string]bool{"Brave Browser": true, "Google Chrome": true, "Microsoft Edge": true, "Arc": true, "Vivaldi": true, "Safari": true}

func isBrowser(p string) bool { return browserNames[p] }

// browserMediaJXA plays, pauses or skips in the browser's media tab (the playing one first).
// It answers "off" when it can't (JavaScript from Apple Events turned off, no media tab), and
// the media keys are used instead.
const browserMediaJXA = `
var a = Application(%q), cmd = %q;
var MEDIA_URL = /^https:\/\/(www\.|m\.)?youtube\.com\/(watch|shorts\/)|^https:\/\/music\.youtube\.com\/|^https:\/\/open\.spotify\.com\/|^https:\/\/soundcloud\.com\/|^https:\/\/[a-z]+\.bandcamp\.com\//;
var JS = {
  playpause: "(function(){var v=document.querySelector('video,audio');if(!v)return 'none';v.paused?v.play():v.pause();return v.paused?'paused':'playing'})()",
  next: "(function(){var b=document.querySelector('.ytp-next-button,tp-yt-paper-icon-button.next-button,[data-testid=control-button-skip-forward]');if(b){b.click();return 'ok'}return 'none'})()",
  previous: "(function(){var v=document.querySelector('video,audio');if(v&&v.currentTime>3){v.currentTime=0;return 'ok'}var b=document.querySelector('tp-yt-paper-icon-button.previous-button,[data-testid=control-button-skip-back]');if(b){b.click();return 'ok'}history.back();return 'ok'})()",
  seek: "(function(){var v=document.querySelector('video,audio');if(!v||!isFinite(v.duration))return 'none';v.currentTime=Math.min(v.duration-0.5,__POS__);return 'ok'})()"
}[cmd];
function run(tab) { return String(a.name() === 'Safari' ? a.doJavaScript(JS, { in: tab }) : tab.execute({ javascript: JS })); }
var res = 'off';
try {
  if (a.running()) {
    var urls = a.windows.tabs.url(), tabs = [];
    for (var w = 0; w < urls.length; w++) for (var t = 0; t < urls[w].length; t++) if (MEDIA_URL.test(String(urls[w][t] || ''))) tabs.push(a.windows[w].tabs[t]);
    var state = "(function(){var v=document.querySelector('video,audio');return v&&!v.paused?'1':'0'})()";
    tabs.sort(function (x, y) {
      function p(tab) { try { return a.name() === 'Safari' ? a.doJavaScript(state, { in: tab }) : tab.execute({ javascript: state }); } catch (e) { return '0'; } }
      return Number(p(y)) - Number(p(x));
    });
    if (tabs.length && run(tabs[0]) !== 'none') res = 'ok';
  }
} catch (e) {}
res;
`

// CalendarEvents reads the Calendar app's events through the tabletdeck-calendar helper,
// which sits next to the tabletdeck binary.
func (*darwin) CalendarEvents(days int) ([]protocol.CalEvent, error) {
	helper := os.Getenv("TABLETDECK_CALENDAR")
	if helper == "" {
		exe, err := os.Executable()
		if err != nil {
			return nil, err
		}
		helper = filepath.Join(filepath.Dir(exe), "tabletdeck-calendar")
	}
	if _, err := os.Stat(helper); err != nil {
		return nil, errors.New("the calendar helper is missing; build it with scripts/autostart.sh install")
	}
	// The first run may wait on the permission prompt.
	cmd := exec.Command(helper, "--days", fmt.Sprint(days))
	timer := time.AfterFunc(150*time.Second, func() {
		if cmd.Process != nil {
			cmd.Process.Kill()
		}
	})
	defer timer.Stop()
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, runErr := cmd.Output()
	var res struct {
		Events []struct {
			protocol.CalEvent
			URL   string `json:"url"`
			Notes string `json:"notes"`
		} `json:"events"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		// Say why: a helper that can't even start (macOS older than 14, a damaged app) prints
		// nothing on stdout, which used to leave "calendar helper: " with nothing after it.
		why := strings.TrimSpace(string(out) + " " + stderr.String())
		if why == "" && runErr != nil {
			why = runErr.Error()
		}
		return nil, fmt.Errorf("calendar helper: %s", why)
	}
	if res.Error != "" {
		return nil, errors.New(res.Error)
	}
	evs := make([]protocol.CalEvent, 0, len(res.Events))
	for _, e := range res.Events {
		ev := e.CalEvent
		ev.Link = meetlink.Find(e.URL, ev.Location, e.Notes)
		evs = append(evs, ev)
	}
	return evs, nil
}
