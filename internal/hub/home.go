package hub

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"tabletdeck/internal/platform"
	"tabletdeck/internal/protocol"
)

// homeState backs the tablet's home screen: the Mac's Calendar events (read in the
// background, because the first read can wait on a permission prompt) and the meeting links
// of the events last shown, so a tablet can ask to join by event id without seeing the link.
type homeState struct {
	mu      sync.Mutex
	macEvs  []protocol.CalEvent
	macErr  string
	macAt   time.Time
	loading bool
	links   map[string]string
	arts    map[string]artEntry  // covers fetched from the music services, by URL
	lookups map[string]lookup    // Music covers found on iTunes Search, by artist and title
	now     map[string]*nowEntry // each machine's last "now playing" answer, by machine id
	shown   map[string][]string  // the unread apps last shown for each machine: the only ones a tablet may open
}

type artEntry struct {
	data string
	at   time.Time
}

// nowEntry is a machine's last answer to nowPlaying. The Dashboard asks the machine it shows
// every few seconds; while it does, the hub also reads the other machines in the background,
// so switching machines can show their music at once.
type nowEntry struct {
	res      json.RawMessage // the last good answer, kept when a later read fails (#25)
	track    json.RawMessage // the last answer that named a track
	trackAt  time.Time       // when it was read
	okAt     time.Time       // when res was read
	err      error           // the last read's error, if it failed
	at       time.Time       // when the last read finished, good or not
	fetching bool
}

// store records a read. A failed one keeps the last good answer, so one timeout doesn't leave
// the tablet with nothing to show when it switches to this machine. Call with hs.mu held.
func (e *nowEntry) store(res json.RawMessage, err error) {
	e.err, e.at = err, time.Now()
	if err == nil {
		e.res, e.okAt = res, e.at
	}
}

const nowCacheFor = time.Minute // a cached answer older than this isn't shown

// nowPlaying reads what a machine is playing and remembers the answer. With quick, a cached
// answer is returned instead when there is one.
func (h *Hub) nowPlaying(ctx context.Context, machine string, quick bool) (json.RawMessage, error) {
	hs := &h.home
	if quick && h.online(machine) { // an offline machine's last song isn't shown as current
		hs.mu.Lock()
		e := hs.now[machine]
		if e != nil && e.res != nil && time.Since(e.okAt) < nowCacheFor {
			res := e.res
			hs.mu.Unlock()
			return res, nil
		}
		hs.mu.Unlock()
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	res, err := h.Call(cctx, machine, protocol.MethodNowPlaying, struct{}{})
	// Only a slow read of a machine that's still connected is worth riding out; "offline" and
	// "not supported" are real answers and show at once.
	slow := err != nil && !unsupported(err) && h.online(machine) && !strings.Contains(err.Error(), "offline")
	info := peekTrack(res, err) // decoded before taking the lock: answers can carry a 1 MB cover
	hs.mu.Lock()
	defer hs.mu.Unlock()
	if hs.now == nil {
		hs.now = map[string]*nowEntry{}
	}
	e := hs.now[machine]
	if e == nil {
		e = &nowEntry{}
		hs.now[machine] = e
	}
	e.store(res, err)
	return e.steady(res, err, info, slow, time.Now())
}

// How long the Dashboard keeps showing the last track when a read is slow, or when the player
// says nothing is playing right after something was. Reading a Mac's players can stall for a
// poll, and during an Apple Music AutoMix or a Spotify crossfade the player briefly reports no
// track; without this, the music card would empty and come back a few seconds later.
var (
	holdOnError   = 30 * time.Second
	holdOnSilence = 10 * time.Second
)

type trackInfo struct {
	State string `json:"state"`
	Title string `json:"title"`
}

func peekTrack(res json.RawMessage, err error) trackInfo {
	var t trackInfo
	if err == nil {
		_ = json.Unmarshal(res, &t)
	}
	return t
}

// steady returns what the Dashboard should show for a read: the read itself, unless it was slow
// (slow: failed, but the machine is still connected) or came back without a track shortly
// after a track was playing; then the last track stands in. A paused player still names its
// track, so pausing shows at once. Call with hs.mu held.
func (e *nowEntry) steady(res json.RawMessage, err error, info trackInfo, slow bool, now time.Time) (json.RawMessage, error) {
	if err == nil && info.Title != "" {
		if info.State == "playing" || info.State == "paused" || info.State == "unknown" {
			e.track, e.trackAt = res, now
		}
		return res, nil
	}
	if e.track == nil {
		return res, err
	}
	switch {
	case err == nil && now.Sub(e.trackAt) < holdOnSilence:
		// Between songs: the track from before, with this reading's volume and unread counts.
		return heldTrack(e.track, res), nil
	case slow && now.Sub(e.trackAt) < holdOnError:
		return heldTrack(e.track, nil), nil
	}
	return res, err
}

// heldTrack is a remembered answer shown again: a video frame in it isn't live any more, and
// the volume and badges come from the current reading when there is one.
func heldTrack(track, current json.RawMessage) json.RawMessage {
	var m map[string]json.RawMessage
	if json.Unmarshal(track, &m) != nil {
		return track
	}
	delete(m, "live")
	if current != nil {
		var c map[string]json.RawMessage
		if json.Unmarshal(current, &c) == nil {
			for _, k := range []string{"volume", "badges"} {
				if v, ok := c[k]; ok {
					m[k] = v
				} else {
					delete(m, k)
				}
			}
		}
	}
	b, err := json.Marshal(m)
	if err != nil {
		return track
	}
	return b
}

// prefetchOthers refreshes the other online machines' answers in the background, at most
// every five seconds each. It runs only while a Dashboard is asking, so it costs nothing otherwise.
func (h *Hub) prefetchOthers(shown string) {
	hs := &h.home
	for _, m := range h.Machines() {
		if m.ID == shown || !m.Online {
			continue
		}
		hs.mu.Lock()
		if hs.now == nil {
			hs.now = map[string]*nowEntry{}
		}
		e := hs.now[m.ID]
		if e == nil {
			e = &nowEntry{}
			hs.now[m.ID] = e
		}
		if e.fetching || time.Since(e.at) < 5*time.Second {
			hs.mu.Unlock()
			continue
		}
		e.fetching = true
		hs.mu.Unlock()
		go func(id string, e *nowEntry) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			res, err := h.Call(ctx, id, protocol.MethodNowPlaying, struct{}{})
			hs.mu.Lock()
			e.store(res, err)
			e.fetching = false
			hs.mu.Unlock()
			if err == nil {
				// Fetch the cover too, so it's ready when the tablet switches to this machine.
				var np protocol.NowPlaying
				if json.Unmarshal(res, &np) == nil && np.Art != "" && !strings.HasPrefix(np.Art, "data:") {
					h.coverArt(ctx, np.Art)
				}
			}
		}(m.ID, e)
	}
}

type lookup struct {
	url     string
	at      time.Time
	pending bool
}

const homeDays = 2 // today and tomorrow

func unsupported(err error) bool {
	return err != nil && (errors.Is(err, platform.ErrUnsupported) || strings.Contains(err.Error(), platform.ErrUnsupported.Error()))
}

// calendarMachine picks the machine that reads the Calendar app for the Dashboard: the one
// set in the config, else the hub's own machine when it's a Mac, else the first Mac agent online.
func (h *Hub) calendarMachine() string {
	return pickCalendarMachine(h.Cfg.Get().CalendarMachine, h.Local.Hello().OS, h.Machines, h.resolveMachine)
}

// pickCalendarMachine is calendarMachine's rule, given the config value, the hub's own
// system, the machines (local first, then by name) and a way to resolve a config value.
func pickCalendarMachine(ref, localOS string, machines func() []protocol.MachineInfo, resolve func(string) string) string {
	if ref != "" {
		return resolve(ref)
	}
	if localOS == "darwin" {
		return LocalID
	}
	for _, m := range machines() {
		if m.Online && m.OS == "darwin" {
			return m.ID
		}
	}
	return LocalID
}

// macCalendar returns the cached Calendar app events and starts a refresh when they're
// older than a minute.
func (h *Hub) macCalendar() ([]protocol.CalEvent, string) {
	hs := &h.home
	hs.mu.Lock()
	defer hs.mu.Unlock()
	if !hs.loading && time.Since(hs.macAt) > time.Minute {
		hs.loading = true
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
			defer cancel()
			res, err := h.Call(ctx, h.calendarMachine(), protocol.MethodCalendar, protocol.CalendarParams{Days: homeDays})
			var evs []protocol.CalEvent
			if err == nil {
				err = json.Unmarshal(res, &evs)
			}
			hs.mu.Lock()
			defer hs.mu.Unlock()
			hs.loading, hs.macAt = false, time.Now()
			switch {
			case unsupported(err):
				hs.macEvs, hs.macErr = nil, ""
			case err != nil:
				if hs.macErr != err.Error() {
					log.Printf("home: Calendar app: %v", err)
				}
				hs.macErr = err.Error() // keep the last good events
				hs.macAt = time.Now().Add(-30 * time.Second)
			default:
				hs.macEvs, hs.macErr = evs, ""
			}
		}()
	}
	if hs.macAt.IsZero() && hs.loading {
		return nil, ""
	}
	return append([]protocol.CalEvent(nil), hs.macEvs...), hs.macErr
}

// mergeEvents sorts events and drops the copies a meeting gets when it's in both the Calendar
// app and an ICS feed, keeping the one with a meeting link.
func mergeEvents(evs []protocol.CalEvent, from, to time.Time) []protocol.CalEvent {
	sort.SliceStable(evs, func(i, j int) bool {
		if evs[i].Start != evs[j].Start {
			return evs[i].Start < evs[j].Start
		}
		return evs[i].Link != "" && evs[j].Link == ""
	})
	seen := map[string]bool{}
	out := []protocol.CalEvent{}
	for _, e := range evs {
		if e.End <= from.Unix() || e.Start >= to.Unix() {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(e.Title)) + "|" + time.Unix(e.Start, 0).Format(time.RFC3339)
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, e)
	}
	return out
}

// coverArt fetches a cover through the hub (the tablet's page only loads images from the hub)
// and returns it as a data: URL. Only Spotify, YouTube, SoundCloud, Bandcamp and Apple image hosts are fetched.
func (h *Hub) coverArt(ctx context.Context, raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || !(u.Host == "i.scdn.co" || strings.HasSuffix(u.Host, ".scdn.co") || strings.HasSuffix(u.Host, ".spotifycdn.com") || u.Host == "i.ytimg.com" || strings.HasSuffix(u.Host, ".googleusercontent.com") || strings.HasSuffix(u.Host, ".sndcdn.com") || strings.HasSuffix(u.Host, ".bcbits.com") || strings.HasSuffix(u.Host, ".mzstatic.com")) {
		return ""
	}
	h.home.mu.Lock()
	if a, ok := h.home.arts[raw]; ok {
		h.home.mu.Unlock()
		return a.data
	}
	h.home.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", raw, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	ct := resp.Header.Get("Content-Type")
	if resp.StatusCode != 200 || !(ct == "image/jpeg" || ct == "image/png" || ct == "image/webp") {
		return ""
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20+1))
	if err != nil || len(b) > 1<<20 {
		return ""
	}
	d := "data:" + ct + ";base64," + base64.StdEncoding.EncodeToString(b)
	h.home.mu.Lock()
	if h.home.arts == nil {
		h.home.arts = map[string]artEntry{}
	}
	if len(h.home.arts) >= 16 { // a few machines' covers; drop the oldest
		oldest := ""
		for k, a := range h.home.arts {
			if oldest == "" || a.at.Before(h.home.arts[oldest].at) {
				oldest = k
			}
		}
		delete(h.home.arts, oldest)
	}
	h.home.arts[raw] = artEntry{data: d, at: time.Now()}
	h.home.mu.Unlock()
	return d
}

func (h *Hub) Home(ctx context.Context, machine, haveArt string, haveIcons []string, quick bool) protocol.Home {
	now := time.Now()
	from := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	to := from.AddDate(0, 0, homeDays)

	evs, problems := h.Integrations.Events()
	mac, macErr := h.macCalendar()
	if macErr != "" {
		problems = append(problems, "Calendar app: "+macErr)
	}
	evs = mergeEvents(append(evs, mac...), from, to)

	links := map[string]string{}
	for i := range evs {
		if evs[i].Link != "" {
			links[evs[i].ID] = evs[i].Link
			evs[i].HasLink = true
			evs[i].Link = ""
		}
	}
	h.home.mu.Lock()
	h.home.links = links
	h.home.mu.Unlock()

	out := protocol.Home{Events: evs, Problems: problems, Weather: h.Integrations.Weather()}
	res, err := h.nowPlaying(ctx, machine, quick)
	h.prefetchOthers(machine)
	switch {
	case err == nil:
		var np protocol.NowPlaying
		if json.Unmarshal(res, &np) == nil {
			out.Volume, np.Volume = np.Volume, nil
			out.Unread = h.unread(ctx, machine, np.Badges, haveIcons)
			h.rememberShown(machine, out.Unread)
			np.Badges = nil
		}
		if np.State != "" {
			if np.Art == "" && np.Player == "Music" && np.Title != "" {
				np.Art = h.musicCover(np.Artist, np.Title)
			}
			if np.Art != "" {
				sum := sha256.Sum256([]byte(np.Art))
				if key := hex.EncodeToString(sum[:8]); key == haveArt {
					out.ArtKey = key
				} else if strings.HasPrefix(np.Art, "data:") {
					// Pictures the agent made itself: a video's current frame, or a Music cover.
					if strings.HasPrefix(np.Art, "data:image/jpeg;base64,") && len(np.Art) < 1<<20 {
						out.ArtKey, out.ArtData = key, np.Art
					}
				} else if d := h.coverArt(ctx, np.Art); d != "" {
					out.ArtKey, out.ArtData = key, d
				}
				out.ArtLive = out.ArtKey != "" && np.Live
				np.Art, np.Live = "", false
			}
			out.Now = &np
		}
		out.Media = true
	case unsupported(err):
	default:
		out.Media = h.online(machine) // the media keys may still work
	}
	return out
}

func (h *Hub) online(machine string) bool {
	if machine == LocalID {
		return true
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	m := h.machines[machine]
	return m != nil && m.send != nil
}

func (h *Hub) homeJoin(ctx context.Context, machine, id string) error {
	h.home.mu.Lock()
	link := h.home.links[id]
	h.home.mu.Unlock()
	if link == "" {
		return errors.New("that event has no meeting link")
	}
	_, err := h.Call(ctx, machine, protocol.MethodAction, protocol.ActionParams{Action: protocol.Action{Type: "open_url", URL: link}})
	return err
}

// musicCover finds the cover of a Music track that the app doesn't share (streamed tracks that
// aren't in the library) on Apple's public iTunes Search API: free, no account, and it only
// receives the artist and title. A result is used only when both match, so a wrong cover never
// shows. Answers, including "not found", are kept for an hour.
func (h *Hub) musicCover(artist, title string) string {
	key := strings.ToLower(artist + "\x00" + title)
	h.home.mu.Lock()
	defer h.home.mu.Unlock()
	if l, ok := h.home.lookups[key]; ok && (l.pending || time.Since(l.at) < time.Hour) {
		return l.url
	}
	if h.home.lookups == nil || len(h.home.lookups) > 500 {
		h.home.lookups = map[string]lookup{}
	}
	h.home.lookups[key] = lookup{pending: true}
	// Search in the background so the tablet's request isn't held up; the next poll picks it up.
	go func() {
		found := ""
		for _, term := range []string{artist + " " + title, title} {
			if found = h.itunesSearch(context.Background(), term, artist, title); found != "" {
				break
			}
		}
		h.home.mu.Lock()
		h.home.lookups[key] = lookup{url: found, at: time.Now()}
		h.home.mu.Unlock()
	}()
	return ""
}

func (h *Hub) itunesSearch(ctx context.Context, term, artist, title string) string {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	q := url.Values{"term": {term}, "entity": {"song"}, "limit": {"25"}}
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://itunes.apple.com/search?"+q.Encode(), nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	var r struct {
		Results []struct {
			ArtistName, TrackName, ArtworkURL100 string
		} `json:"results"`
	}
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&r) != nil {
		return ""
	}
	for _, x := range r.Results {
		if sameSong(x.ArtistName, x.TrackName, artist, title) && x.ArtworkURL100 != "" {
			return strings.Replace(x.ArtworkURL100, "100x100bb", "600x600bb", 1)
		}
	}
	return ""
}

// sameSong reports whether a search result is the track playing: the title matches (ignoring
// case and a trailing "(feat. …)" or " - Single"-style suffix) and one of the playing artists
// appears in the result's artist.
func sameSong(gotArtist, gotTitle, artist, title string) bool {
	norm := func(s string) string {
		s = strings.ToLower(strings.TrimSpace(s))
		if i := strings.IndexAny(s, "(["); i > 0 {
			s = strings.TrimSpace(s[:i])
		}
		return s
	}
	if norm(gotTitle) != norm(title) || norm(title) == "" {
		return false
	}
	got := strings.ToLower(gotArtist)
	for _, a := range strings.FieldsFunc(strings.ToLower(artist), func(r rune) bool { return r == '&' || r == ',' }) {
		a = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(a), "feat."))
		if a != "" && strings.Contains(got, a) {
			return true
		}
	}
	return false
}

// unreadApps are the apps whose Dock badge means unread messages. Other badges (updates,
// downloads) are left out. Names are matched without regard to case, and by prefix so
// "Microsoft Teams (work or school)" counts as Teams.
var unreadApps = []string{"mail", "microsoft outlook", "outlook", "microsoft teams", "teams", "slack", "messages",
	"whatsapp", "telegram", "discord", "signal", "spark", "airmail", "thunderbird"}

func isUnreadApp(name string) bool {
	n := strings.ToLower(name)
	for _, a := range unreadApps {
		if n == a || strings.HasPrefix(n, a+" ") {
			return true
		}
	}
	return false
}

// unread turns the agent's Dock badges into the Dashboard's list, in a stable order, with each
// app's icon attached the first time (the tablet keeps it).
func (h *Hub) unread(ctx context.Context, machine string, badges map[string]string, have []string) []protocol.Unread {
	var out []protocol.Unread
	for app, count := range badges {
		if count = strings.TrimSpace(count); count == "" || !isUnreadApp(app) {
			continue
		}
		u := protocol.Unread{App: app, Count: count}
		if !slices.Contains(have, app) {
			u.Icon = h.appIconURL(ctx, machine, app)
		}
		out = append(out, u)
	}
	slices.SortFunc(out, func(a, b protocol.Unread) int { return strings.Compare(strings.ToLower(a.App), strings.ToLower(b.App)) })
	return out
}

// appIconURL is an app's icon as a data: URL, from the machine that runs it, cached.
func (h *Hub) appIconURL(ctx context.Context, machine, app string) string {
	key := "unread:" + machine + ":" + app
	if v, ok := h.icons.Load(key); ok {
		return v.(string)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	raw, err := h.Call(ctx, machine, protocol.MethodIcon, protocol.IconParams{App: app})
	if err != nil {
		return ""
	}
	var png []byte
	if json.Unmarshal(raw, &png) != nil || len(png) == 0 || len(png) > 512<<10 {
		return ""
	}
	d := "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
	h.icons.Store(key, d)
	return d
}

// rememberShown keeps the names of the unread apps a machine's Dashboard just listed.
func (h *Hub) rememberShown(machine string, us []protocol.Unread) {
	names := make([]string, 0, len(us))
	for _, u := range us {
		names = append(names, u.App)
	}
	h.home.mu.Lock()
	defer h.home.mu.Unlock()
	if h.home.shown == nil {
		h.home.shown = map[string][]string{}
	}
	h.home.shown[machine] = names
}

// homeOpen opens an app from the Dashboard's unread list. The tablet sends a name, and only a
// name the hub itself listed for that machine is opened, exactly as listed: anything else
// (another app, or a path that some systems would run as a program) is refused.
func (h *Hub) homeOpen(ctx context.Context, machine, app string) error {
	h.home.mu.Lock()
	// A name with a path separator is never an app from the Dock; on Windows it would be run as
	// a program, so it's refused whatever the list says.
	ok := isUnreadApp(app) && !strings.ContainsAny(app, `\/`) && slices.Contains(h.home.shown[machine], app)
	h.home.mu.Unlock()
	if !ok {
		return errors.New("not an app from the unread list")
	}
	_, err := h.Call(ctx, machine, protocol.MethodAction, protocol.ActionParams{Action: protocol.Action{Type: "open_app", App: app}})
	return err
}
