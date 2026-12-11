package integrations

import (
	"bytes"
	"encoding/binary"
	"sort"
	"strconv"
	"strings"
	"time"

	ics "github.com/arran4/golang-ical"
	"github.com/teambition/rrule-go"
)

// feedZones builds a time.Location for each VTIMEZONE in the feed, from its STANDARD and
// DAYLIGHT rules. Outlook writes zones it has no standard name for ("Customized Time Zone")
// this way, and Go can't load them by name.
func feedZones(cal *ics.Calendar) map[string]*time.Location {
	out := map[string]*time.Location{}
	for _, tz := range cal.Timezones() {
		p := tz.GetProperty(ics.ComponentPropertyTzid)
		if p == nil || p.Value == "" {
			continue
		}
		if loc := zoneFromRules(p.Value, tz.Components); loc != nil {
			out[p.Value] = loc
		}
	}
	return out
}

type zoneChange struct {
	at       int64 // Unix seconds
	offset   int   // seconds east of UTC from then on
	daylight bool
}

// Transitions are computed up to this year. TZif version 1 holds 32-bit times, which end in 2038.
const zoneLastYear = 2037

// maxOnsets caps the changes taken from one STANDARD or DAYLIGHT rule (1970-2037 is 68).
const maxOnsets = 100

func zoneFromRules(name string, parts []ics.Component) *time.Location {
	var changes []zoneChange
	first := 0
	firstAt := int64(1) << 62
	for _, c := range parts {
		var base *ics.ComponentBase
		daylight := false
		switch v := c.(type) {
		case *ics.Standard:
			base = &v.ComponentBase
		case *ics.Daylight:
			base, daylight = &v.ComponentBase, true
		default:
			continue
		}
		from, ok1 := icsOffset(base, ics.PropertyTzoffsetfrom)
		to, ok2 := icsOffset(base, ics.PropertyTzoffsetto)
		ds := base.GetProperty(ics.ComponentPropertyDtStart)
		if !ok1 || !ok2 || ds == nil {
			continue
		}
		// DTSTART is a wall-clock time in the offset that applied before the change (RFC 5545
		// doesn't allow UTC here; such a value is skipped rather than misread).
		start, err := time.ParseInLocation("20060102T150405", ds.Value, time.UTC)
		if err != nil {
			continue
		}
		onsets := []time.Time{start}
		if rr := base.GetProperty(ics.ComponentPropertyRrule); rr != nil {
			// Time zones change once or twice a year: only yearly rules are expanded, and at
			// most maxOnsets times, so a feed can't make the hub compute millions of changes.
			if opt, err := rrule.StrToROptionInLocation(rr.Value, time.UTC); err == nil && opt.Freq == rrule.YEARLY &&
				// The time of day comes from DTSTART. BYHOUR and the like (which Outlook never
				// writes) would make rrule-go build millions of candidates for one year.
				len(opt.Byhour) == 0 && len(opt.Byminute) == 0 && len(opt.Bysecond) == 0 &&
				len(opt.Byyearday) <= 4 && len(opt.Byweekno) <= 4 && len(opt.Bysetpos) <= 4 {
				// Outlook starts its rules in 1601, and rrule-go stops after a few hundred
				// years, so begin in 1970 (the earliest a TZif time needs), on a year the rule
				// still falls on.
				opt.Dtstart = start
				if start.Year() < 1970 {
					step := max(opt.Interval, 1)
					years := (1970 - start.Year() + step - 1) / step * step
					opt.Dtstart = start.AddDate(years, 0, 0)
				}
				if rule, err := rrule.NewRRule(*opt); err == nil {
					onsets = onsets[:0]
					next := rule.Iterator()
					end := time.Date(zoneLastYear, 12, 31, 0, 0, 0, 0, time.UTC)
					for len(onsets) < maxOnsets {
						t, ok := next()
						if !ok || t.After(end) {
							break
						}
						onsets = append(onsets, t)
					}
				}
			} else {
				continue
			}
		}
		for _, p := range base.Properties {
			if p.IANAToken != string(ics.ComponentPropertyRdate) {
				continue
			}
			for _, v := range strings.Split(p.Value, ",") {
				if len(onsets) >= 2*maxOnsets {
					break
				}
				if t, err := time.ParseInLocation("20060102T150405", strings.TrimSpace(v), time.UTC); err == nil {
					onsets = append(onsets, t)
				}
			}
		}
		for _, w := range onsets {
			at := w.Unix() - int64(from)
			changes = append(changes, zoneChange{at, to, daylight})
			if at < firstAt {
				firstAt, first = at, from
			}
		}
	}
	if len(changes) == 0 {
		return nil
	}
	sort.Slice(changes, func(i, j int) bool { return changes[i].at < changes[j].at })
	// TZif v1 can't hold changes before 1901: the latest of those sets the starting offset.
	for len(changes) > 0 && changes[0].at < -1<<31 {
		first = changes[0].offset
		changes = changes[1:]
	}
	loc, err := time.LoadLocationFromTZData(name, tzif(first, changes))
	if err != nil {
		return nil
	}
	return loc
}

// icsOffset reads a TZOFFSETFROM or TZOFFSETTO value such as "-0500" or "+053000".
func icsOffset(c *ics.ComponentBase, p ics.Property) (int, bool) {
	prop := c.GetProperty(ics.ComponentProperty(p))
	if prop == nil {
		return 0, false
	}
	v := strings.TrimSpace(prop.Value)
	if len(v) != 5 && len(v) != 7 || (v[0] != '+' && v[0] != '-') {
		return 0, false
	}
	h, err1 := strconv.Atoi(v[1:3])
	m, err2 := strconv.Atoi(v[3:5])
	s := 0
	var err3 error
	if len(v) == 7 {
		s, err3 = strconv.Atoi(v[5:7])
	}
	if err1 != nil || err2 != nil || err3 != nil || h > 23 || m > 59 || s > 59 {
		return 0, false
	}
	off := h*3600 + m*60 + s
	if v[0] == '-' {
		off = -off
	}
	return off, true
}

// tzif encodes the changes as TZif version 1 data, the format time.LoadLocationFromTZData
// reads. Type 0 is the offset before the first change.
func tzif(initial int, changes []zoneChange) []byte {
	type info struct {
		off int
		dst bool
	}
	types := []info{{initial, false}}
	index := func(i info) byte {
		for n, t := range types {
			if t == i {
				return byte(n)
			}
		}
		types = append(types, i)
		return byte(len(types) - 1)
	}
	var times []int32
	var idx []byte
	for _, c := range changes {
		if c.at < -1<<31 || c.at > 1<<31-1 || len(types) > 250 {
			continue
		}
		times = append(times, int32(c.at))
		idx = append(idx, index(info{c.offset, c.daylight}))
	}
	var b bytes.Buffer
	b.WriteString("TZif")
	b.Write(make([]byte, 16)) // version 1, reserved
	for _, n := range []int{0, 0, 0, len(times), len(types), 1} {
		binary.Write(&b, binary.BigEndian, uint32(n))
	}
	binary.Write(&b, binary.BigEndian, times)
	b.Write(idx)
	for _, t := range types {
		binary.Write(&b, binary.BigEndian, int32(t.off))
		dst := byte(0)
		if t.dst {
			dst = 1
		}
		b.Write([]byte{dst, 0})
	}
	b.WriteByte(0) // one empty abbreviation
	return b.Bytes()
}
