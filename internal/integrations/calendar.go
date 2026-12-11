package integrations

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
	// Time-zone data inside the program: Windows has no zone database unless Go is installed,
	// so feeds with TZID=Europe/Berlin and the like couldn't be placed in time on a Windows hub.
	_ "time/tzdata"

	ics "github.com/arran4/golang-ical"
	"github.com/teambition/rrule-go"

	"tabletdeck/internal/meetlink"
	"tabletdeck/internal/protocol"
	"tabletdeck/internal/redact"
)

// Calendar reads ICS feeds (Outlook, Google, iCloud "publish calendar" links) on the hub and
// shows the current and next meeting, with a Join button for Teams/Zoom/Meet/Webex links.
func init() {
	register(Spec{
		Type:        "calendar",
		Name:        "Next meeting",
		Description: "Shows your current and next meeting from a calendar link (ICS), with a Join button that opens the Teams, Zoom, Meet or Webex link on a computer. Outlook: Settings → Calendar → Shared calendars → Publish a calendar → ICS. Google: calendar settings → Secret address in iCal format. The link is private: it is stored as a secret.",
		Settings: []Field{
			{Key: "ics_url", Label: "Calendar ICS link", Type: "secret"},
			{Key: "ics_url_2", Label: "Second calendar (optional)", Type: "secret"},
			{Key: "ics_url_3", Label: "Third calendar (optional)", Type: "secret"},
			{Key: "machine", Label: "Open meeting links on", Type: "string", Placeholder: "local", Help: "local, or the name of another machine"},
			{Key: "refreshMin", Label: "Reload calendars every (minutes)", Type: "number", Placeholder: "5"},
		},
		Actions:   []ActionSpec{{Name: "join", Label: "Join current or next meeting"}},
		Variables: []string{"now.title", "now.ends_in_min", "now.active", "next.title", "next.start", "next.in_min", "next.has_link", "today_left"},
		New:       func() Integration { return &calendar{} },
	})
}

type meeting struct {
	Title string
	Start time.Time
	End   time.Time
	Link  string
	UID   string
}

type calendar struct {
	mu       sync.Mutex
	meetings []meeting
	machine  string
	env      *Env
}

func meetingLink(fields ...string) string { return meetlink.Find(fields...) }

func (c *calendar) Run(ctx context.Context, env *Env) error {
	var cfg struct {
		Machine    string `json:"machine"`
		RefreshMin int    `json:"refreshMin"`
	}
	_ = json.Unmarshal(env.Settings, &cfg)
	if cfg.RefreshMin < 1 {
		cfg.RefreshMin = 5
	}
	if cfg.Machine == "" {
		cfg.Machine = "local"
	}
	var urls []string
	for _, k := range []string{"ics_url", "ics_url_2", "ics_url_3"} {
		if u := strings.TrimSpace(env.Secrets[k]); u != "" {
			if strings.HasPrefix(strings.ToLower(u), "webcal://") {
				u = "https://" + u[len("webcal://"):]
			}
			urls = append(urls, u)
		}
	}
	if len(urls) == 0 {
		err := errors.New("no calendar link set")
		env.SetError(err)
		return err
	}
	c.mu.Lock()
	c.env, c.machine = env, cfg.Machine
	c.mu.Unlock()

	every := time.Duration(cfg.RefreshMin) * time.Minute
	reload := time.NewTicker(every)
	tick := time.NewTicker(20 * time.Second)
	defer reload.Stop()
	defer tick.Stop()
	var retry retrier
	defer retry.stop()
	load := func() <-chan time.Time {
		var feeds [][]meeting
		var errs []string
		now := time.Now()
		for i, u := range urls {
			ms, err := fetchMeetings(ctx, u, now.Add(-12*time.Hour), now.Add(7*24*time.Hour))
			if err != nil {
				errs = append(errs, fmt.Sprintf("calendar %d: %v", i+1, err))
				continue
			}
			feeds = append(feeds, ms)
		}
		all := mergeFeeds(feeds)
		c.mu.Lock()
		if len(errs) < len(urls) || c.meetings == nil { // keep the last good list if every feed failed
			c.meetings = all
		}
		c.mu.Unlock()
		if len(errs) > 0 {
			env.SetError(errors.New(strings.Join(errs, "; ")))
		} else {
			env.SetError(nil)
		}
		return retry.next(len(errs) > 0, every)
	}
	again := load()
	c.publish(time.Now())
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-reload.C:
			again = load()
			c.publish(time.Now())
		case <-again:
			again = load()
			c.publish(time.Now())
		case <-tick.C:
			c.publish(time.Now())
		}
	}
}

// mergeFeeds joins the meetings of several calendars, sorted by start. A meeting found in more
// than one calendar (an invite in both the work and the personal calendar) is kept once (#66):
// it's the same meeting when it starts at the same moment and has the same UID, or, since a
// copied invite may get a new UID, the same title. Meetings within one calendar are never
// merged, as a calendar can hold two different events with the same title and time.
func mergeFeeds(feeds [][]meeting) []meeting {
	type key struct {
		at int64
		id string
	}
	var all []meeting
	var feedOf []int        // which calendar each meeting in all came from
	seen := map[key][]int{} // -> indexes in all
	for f, ms := range feeds {
		used := map[int]bool{} // meetings of earlier calendars this one already matched
		for _, m := range ms {
			// The UID first: it's the surer match, and a title match taken first could use up
			// the meeting a later copy matches by UID.
			var keys []key
			if m.UID != "" {
				keys = append(keys, key{m.Start.UnixNano(), "u:" + m.UID})
			}
			keys = append(keys, key{m.Start.UnixNano(), "t:" + strings.ToLower(strings.Join(strings.Fields(m.Title), " "))})
			dup := -1
		find:
			for _, k := range keys {
				for _, i := range seen[k] {
					if feedOf[i] != f && !used[i] {
						dup = i
						break find
					}
				}
			}
			if dup >= 0 {
				used[dup] = true
				if all[dup].Link == "" && m.Link != "" {
					all[dup].Link = m.Link
				}
				continue
			}
			all = append(all, m)
			feedOf = append(feedOf, f)
			for _, k := range keys {
				seen[k] = append(seen[k], len(all)-1)
			}
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].Start.Before(all[j].Start) })
	return all
}

func fetchMeetings(ctx context.Context, url string, from, to time.Time) ([]meeting, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil || (req.URL.Scheme != "http" && req.URL.Scheme != "https") {
		return nil, errors.New("bad calendar link: it should start with https://")
	}
	req.Header.Set("User-Agent", "TabletDeck")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		// Go's error quotes the whole link, and a calendar link is a secret.
		return nil, shortNetErr(redact.NetError(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return parseMeetings(io.LimitReader(resp.Body, 20<<20), from, to)
}

// unknownZones are the time zones already reported in the log as unknown.
var unknownZones sync.Map

// parseMeetings expands an ICS feed into meetings that overlap [from, to].
// It handles time zones (including Windows names from Outlook), RRULE, RDATE, EXDATE,
// moved occurrences (RECURRENCE-ID, with RANGE=THISANDFUTURE) and skips all-day and
// cancelled events.
func parseMeetings(r io.Reader, from, to time.Time) ([]meeting, error) {
	// Times are read after parsing, so the mapper can use the feed's own VTIMEZONEs.
	var zones map[string]*time.Location
	zoneFor := func(tzid string) *time.Location {
		if loc := ics.WindowsTimezoneToIANA(tzid); loc != nil {
			return loc
		}
		if loc, err := time.LoadLocation(tzid); err == nil && tzid != "" && !strings.EqualFold(tzid, "local") {
			return loc
		}
		if loc := zones[tzid]; loc != nil {
			return loc
		}
		// A zone nobody can name: this computer's time is closer than dropping the event.
		if _, seen := unknownZones.LoadOrStore(tzid, true); !seen {
			log.Printf("calendar: unknown time zone %q, using this computer's time for its events", tzid)
		}
		return time.Local
	}
	cal, err := ics.ParseCalendarWithOptions(r, ics.WithTimezoneMapper(zoneFor))
	if err != nil {
		return nil, fmt.Errorf("not a valid calendar: %w", err)
	}
	zones = feedZones(cal)
	type key struct {
		uid string
		at  int64
	}
	moved := map[key]bool{}
	// A RANGE=THISANDFUTURE override changes its occurrence and every later one: they move by
	// the same amount and take the override's length, title and links (RFC 5545 3.8.4.4).
	type future struct {
		rid   time.Time
		shift time.Duration
		dur   time.Duration
		e     *ics.VEvent
		hide  bool // cancelled or all-day from here on
	}
	futures := map[string][]future{}
	var out []meeting
	events := cal.Events()

	text := func(e *ics.VEvent, p ics.ComponentProperty) string {
		if v := e.GetProperty(p); v != nil {
			return v.Value
		}
		return ""
	}
	allDay := func(e *ics.VEvent) bool {
		p := e.GetProperty(ics.ComponentPropertyDtStart)
		if p == nil {
			return true
		}
		if v, ok := p.ICalParameters["VALUE"]; ok && len(v) > 0 && strings.EqualFold(v[0], "DATE") {
			return true
		}
		return len(p.Value) == 8
	}
	build := func(e *ics.VEvent, start, end time.Time) meeting {
		return meeting{
			Title: strings.NewReplacer(`\,`, ",", `\;`, ";", `\n`, " ").Replace(text(e, ics.ComponentPropertySummary)),
			Start: start, End: end, UID: text(e, ics.ComponentPropertyUniqueId),
			Link: meetingLink(text(e, ics.ComponentPropertyUrl), text(e, ics.ComponentPropertyLocation),
				text(e, "X-MICROSOFT-SKYPETEAMSMEETINGURL"), text(e, "X-GOOGLE-CONFERENCE"), text(e, ics.ComponentPropertyDescription)),
		}
	}
	overlaps := func(s, e time.Time) bool { return e.After(from) && s.Before(to) }

	// First pass: moved/changed single occurrences replace the original instance.
	for _, e := range events {
		rid, err := e.GetRecurrenceID()
		if err != nil {
			continue
		}
		uid := text(e, ics.ComponentPropertyUniqueId)
		moved[key{uid, rid.Unix()}] = true
		hide := allDay(e) || strings.EqualFold(text(e, ics.ComponentPropertyStatus), "CANCELLED")
		s, err1 := e.GetStartAt()
		en, err2 := e.GetEndAt()
		if err1 == nil && (err2 != nil || !en.After(s)) {
			en = s.Add(30 * time.Minute)
		}
		if p := e.GetProperty(ics.ComponentPropertyRecurrenceId); p != nil {
			if r := p.ICalParameters["RANGE"]; len(r) > 0 && strings.EqualFold(r[0], "THISANDFUTURE") && (hide || err1 == nil) {
				f := future{rid: rid, e: e, hide: hide}
				if !hide {
					f.shift, f.dur = s.Sub(rid), en.Sub(s)
				}
				futures[uid] = append(futures[uid], f)
			}
		}
		if hide || err1 != nil {
			continue
		}
		if overlaps(s, en) {
			out = append(out, build(e, s, en))
		}
	}
	for _, fs := range futures {
		sort.Slice(fs, func(i, j int) bool { return fs[i].rid.Before(fs[j].rid) })
	}
	for _, e := range events {
		if _, err := e.GetRecurrenceID(); err == nil || allDay(e) || strings.EqualFold(text(e, ics.ComponentPropertyStatus), "CANCELLED") {
			continue
		}
		start, err := e.GetStartAt()
		if err != nil {
			continue
		}
		end, err := e.GetEndAt()
		if err != nil || !end.After(start) {
			end = start.Add(30 * time.Minute)
		}
		dur := end.Sub(start)
		uid := text(e, ics.ComponentPropertyUniqueId)
		fs := futures[uid]
		// How far a THISANDFUTURE override can move an occurrence into the window: a later
		// one from before it, an earlier one from after it.
		var pad time.Duration
		for _, f := range fs {
			pad = max(pad, f.shift+f.dur, -f.shift)
		}
		var starts []time.Time
		if rr := e.GetProperty(ics.ComponentPropertyRrule); rr != nil {
			opt, err := rrule.StrToROptionInLocation(rr.Value, start.Location())
			if err != nil {
				continue
			}
			opt.Dtstart = start
			rule, err := rrule.NewRRule(*opt)
			if err != nil {
				continue
			}
			starts = rule.Between(from.Add(-dur-pad), to.Add(pad), true)
		} else {
			starts = []time.Time{start}
		}
		starts = append(starts, eventDates(e, ics.ComponentPropertyRdate, start, zoneFor)...)
		ex := map[int64]bool{}
		for _, t := range eventDates(e, ics.ComponentPropertyExdate, start, zoneFor) {
			ex[t.Unix()] = true
		}
		seen := map[int64]bool{}
		for _, s := range starts {
			if ex[s.Unix()] || moved[key{uid, s.Unix()}] || seen[s.Unix()] {
				continue
			}
			seen[s.Unix()] = true
			src, ns, ne := e, s, s.Add(dur)
			for i := len(fs) - 1; i >= 0; i-- {
				if f := fs[i]; f.rid.Before(s) {
					if f.hide {
						src = nil
					} else {
						src, ns = f.e, s.Add(f.shift)
						ne = ns.Add(f.dur)
					}
					break
				}
			}
			if src != nil && overlaps(ns, ne) {
				out = append(out, build(src, ns, ne))
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start.Before(out[j].Start) })
	return out, nil
}

// eventDates reads an event's RDATEs or EXDATEs. Each value is read on its own, so one this
// can't read doesn't lose the others. A PERIOD counts from its start; a DATE is at the series'
// time of day; a time without TZID or Z is in the series' zone.
func eventDates(e *ics.VEvent, prop ics.ComponentProperty, start time.Time, zoneFor func(string) *time.Location) []time.Time {
	var out []time.Time
	for _, p := range e.GetProperties(prop) {
		loc := start.Location()
		if tz := p.ICalParameters["TZID"]; len(tz) == 1 {
			loc = zoneFor(tz[0])
		}
		for _, v := range strings.Split(p.Value, ",") {
			v, _, _ = strings.Cut(strings.TrimSpace(v), "/")
			var t time.Time
			var err error
			switch {
			case len(v) == 8:
				t, err = time.ParseInLocation("20060102", v, start.Location())
				if err == nil {
					h, m, s := start.Clock()
					t = time.Date(t.Year(), t.Month(), t.Day(), h, m, s, 0, start.Location())
				}
			case strings.HasSuffix(v, "Z"):
				t, err = time.ParseInLocation("20060102T150405Z", v, time.UTC)
			default:
				t, err = time.ParseInLocation("20060102T150405", v, loc)
			}
			if err == nil {
				out = append(out, t)
			}
		}
	}
	return out
}

// vars computes the variables for a moment in time.
func meetingVars(ms []meeting, now time.Time) map[string]any {
	v := map[string]any{"now.active": false, "next.has_link": false}
	var cur, next *meeting
	left := 0
	endOfDay := time.Date(now.Year(), now.Month(), now.Day(), 23, 59, 59, 0, now.Location())
	for i := range ms {
		m := &ms[i]
		if !m.Start.After(now) && m.End.After(now) {
			if cur == nil || (cur.Link == "" && m.Link != "") {
				cur = m
			}
		}
		if m.Start.After(now) {
			if next == nil {
				next = m
			}
			if m.Start.Before(endOfDay) {
				left++
			}
		}
	}
	v["today_left"] = float64(left)
	if cur != nil {
		v["now.active"] = true
		v["now.title"] = cur.Title
		v["now.ends_in_min"] = float64(int(cur.End.Sub(now).Minutes() + 0.5))
		v["now.has_link"] = cur.Link != ""
	}
	if next != nil {
		v["next.title"] = next.Title
		v["next.start"] = next.Start.In(now.Location()).Format("15:04")
		v["next.in_min"] = float64(int(next.Start.Sub(now).Minutes() + 0.5))
		v["next.has_link"] = next.Link != ""
	}
	return v
}

func (c *calendar) publish(now time.Time) {
	c.mu.Lock()
	ms := append([]meeting(nil), c.meetings...)
	env := c.env
	c.mu.Unlock()
	env.SetVars(meetingVars(ms, now.Local()))
}

// joinTarget picks the meeting to join: the current one with a link, else one starting
// within 15 minutes.
func joinTarget(ms []meeting, now time.Time) (meeting, bool) {
	for _, m := range ms {
		if m.Link != "" && !m.Start.After(now) && m.End.After(now) {
			return m, true
		}
	}
	for _, m := range ms {
		if m.Link != "" && m.Start.After(now) && m.Start.Sub(now) <= 15*time.Minute {
			return m, true
		}
	}
	return meeting{}, false
}

func (c *calendar) Act(ctx context.Context, action string, _ json.RawMessage) error {
	if action != "join" {
		return ErrUnknownAction
	}
	c.mu.Lock()
	ms := append([]meeting(nil), c.meetings...)
	env, machine := c.env, c.machine
	c.mu.Unlock()
	m, ok := joinTarget(ms, time.Now())
	if !ok {
		return errors.New("no meeting with a link now or in the next 15 minutes")
	}
	env.Logf("joining %q", m.Title)
	return env.RunAction(ctx, machine, protocol.Action{Type: "open_url", URL: m.Link})
}

// Events lists the meetings from the start of today, for the tablet's home screen.
func (c *calendar) Events() []protocol.CalEvent {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	from := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	var out []protocol.CalEvent
	for _, m := range c.meetings {
		if !m.End.After(from) {
			continue
		}
		out = append(out, protocol.CalEvent{
			ID:    fmt.Sprintf("ics:%x", sha256.Sum256([]byte(fmt.Sprint(m.Title, m.Start.Unix(), m.Link))))[:20],
			Title: m.Title, Start: m.Start.Unix(), End: m.End.Unix(), Link: m.Link,
		})
	}
	return out
}
