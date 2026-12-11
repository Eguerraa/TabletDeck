package integrations

import (
	"strings"
	"testing"
	"time"
)

// icsFeed wraps VEVENT lines in a calendar. Lines are joined with CRLF, as feeds send them.
func icsFeed(lines ...string) string {
	return "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//test//EN\r\n" + strings.Join(lines, "\r\n") + "\r\nEND:VCALENDAR\r\n"
}

// Tricky feeds (#65): each case lists the meetings expected in the window, as
// "Jan 2 15:04 Title" in the zone the case reads them in.
func TestParseMeetingsTrickyCases(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name     string
		feed     string
		from, to time.Time
		in       *time.Location
		want     []string
	}{
		{
			// Summer time ends on Oct 25 2026 in Berlin: the meeting stays at 10:00 local,
			// so it moves by an hour in UTC.
			name: "weekly series across a DST change",
			feed: icsFeed("BEGIN:VEVENT", "UID:dst", "SUMMARY:Standup",
				"DTSTART;TZID=Europe/Berlin:20261019T100000", "DTEND;TZID=Europe/Berlin:20261019T101500",
				"RRULE:FREQ=WEEKLY;BYDAY=MO;COUNT=3", "END:VEVENT"),
			from: time.Date(2026, 10, 18, 0, 0, 0, 0, berlin), to: time.Date(2026, 11, 8, 0, 0, 0, 0, berlin),
			in:   berlin,
			want: []string{"Oct 19 10:00 Standup", "Oct 26 10:00 Standup", "Nov 2 10:00 Standup"},
		},
		{
			name: "weekly series across a DST change, read in UTC",
			feed: icsFeed("BEGIN:VEVENT", "UID:dst", "SUMMARY:Standup",
				"DTSTART;TZID=Europe/Berlin:20261019T100000", "DTEND;TZID=Europe/Berlin:20261019T101500",
				"RRULE:FREQ=WEEKLY;BYDAY=MO;COUNT=3", "END:VEVENT"),
			from: time.Date(2026, 10, 18, 0, 0, 0, 0, berlin), to: time.Date(2026, 11, 8, 0, 0, 0, 0, berlin),
			in:   time.UTC,
			want: []string{"Oct 19 08:00 Standup", "Oct 26 09:00 Standup", "Nov 2 09:00 Standup"},
		},
		{
			// UNTIL is in UTC while the series is in Berlin time: 10:00 Berlin is 09:00Z, so
			// the occurrence exactly at UNTIL is the last one.
			name: "UNTIL in UTC against a zoned series",
			feed: icsFeed("BEGIN:VEVENT", "UID:until", "SUMMARY:Daily",
				"DTSTART;TZID=Europe/Berlin:20261207T100000", "DTEND;TZID=Europe/Berlin:20261207T103000",
				"RRULE:FREQ=DAILY;UNTIL=20261209T090000Z", "END:VEVENT"),
			from: time.Date(2026, 12, 6, 0, 0, 0, 0, berlin), to: time.Date(2026, 12, 14, 0, 0, 0, 0, berlin),
			in:   berlin,
			want: []string{"Dec 7 10:00 Daily", "Dec 8 10:00 Daily", "Dec 9 10:00 Daily"},
		},
		{
			name: "UNTIL in UTC that falls before the last local occurrence",
			feed: icsFeed("BEGIN:VEVENT", "UID:until2", "SUMMARY:Daily",
				"DTSTART;TZID=Europe/Berlin:20261207T100000", "DTEND;TZID=Europe/Berlin:20261207T103000",
				"RRULE:FREQ=DAILY;UNTIL=20261209T085959Z", "END:VEVENT"),
			from: time.Date(2026, 12, 6, 0, 0, 0, 0, berlin), to: time.Date(2026, 12, 14, 0, 0, 0, 0, berlin),
			in:   berlin,
			want: []string{"Dec 7 10:00 Daily", "Dec 8 10:00 Daily"},
		},
		{
			// Some servers write EXDATE in UTC even when the series has a TZID.
			name: "EXDATE in UTC against a zoned series",
			feed: icsFeed("BEGIN:VEVENT", "UID:exutc", "SUMMARY:Sync",
				"DTSTART;TZID=Europe/Berlin:20261207T100000", "DTEND;TZID=Europe/Berlin:20261207T103000",
				"RRULE:FREQ=DAILY;COUNT=3", "EXDATE:20261208T090000Z", "END:VEVENT"),
			from: time.Date(2026, 12, 6, 0, 0, 0, 0, berlin), to: time.Date(2026, 12, 14, 0, 0, 0, 0, berlin),
			in:   berlin,
			want: []string{"Dec 7 10:00 Sync", "Dec 9 10:00 Sync"},
		},
		{
			name: "several EXDATEs in one property",
			feed: icsFeed("BEGIN:VEVENT", "UID:exlist", "SUMMARY:Sync",
				"DTSTART;TZID=Europe/Berlin:20261207T100000", "DTEND;TZID=Europe/Berlin:20261207T103000",
				"RRULE:FREQ=DAILY;COUNT=4", "EXDATE;TZID=Europe/Berlin:20261207T100000,20261209T100000", "END:VEVENT"),
			from: time.Date(2026, 12, 6, 0, 0, 0, 0, berlin), to: time.Date(2026, 12, 14, 0, 0, 0, 0, berlin),
			in:   berlin,
			want: []string{"Dec 8 10:00 Sync", "Dec 10 10:00 Sync"},
		},
		{
			// As with RDATE: an EXDATE value this can't read doesn't lose the others. A DATE
			// removes that day's occurrence, and a time with no zone is in the series' zone.
			name: "EXDATE forms",
			feed: icsFeed("BEGIN:VEVENT", "UID:exf", "SUMMARY:Sync",
				"DTSTART;TZID=Europe/Berlin:20261207T100000", "DTEND;TZID=Europe/Berlin:20261207T103000",
				"RRULE:FREQ=DAILY;COUNT=5", "EXDATE;TZID=Europe/Berlin:20261207T100000,garbage",
				"EXDATE;VALUE=DATE:20261208", "EXDATE:20261209T100000", "END:VEVENT"),
			from: time.Date(2026, 12, 6, 0, 0, 0, 0, berlin), to: time.Date(2026, 12, 14, 0, 0, 0, 0, berlin),
			in:   berlin,
			want: []string{"Dec 10 10:00 Sync", "Dec 11 10:00 Sync"},
		},
		{
			// A single occurrence cancelled with an override (Google does this) disappears,
			// and the rest of the series stays.
			name: "cancelled override",
			feed: icsFeed("BEGIN:VEVENT", "UID:cx", "SUMMARY:1:1",
				"DTSTART;TZID=Europe/Berlin:20261207T150000", "DTEND;TZID=Europe/Berlin:20261207T153000",
				"RRULE:FREQ=WEEKLY;COUNT=3", "END:VEVENT",
				"BEGIN:VEVENT", "UID:cx", "SUMMARY:1:1", "STATUS:CANCELLED",
				"RECURRENCE-ID;TZID=Europe/Berlin:20261214T150000",
				"DTSTART;TZID=Europe/Berlin:20261214T150000", "DTEND;TZID=Europe/Berlin:20261214T153000", "END:VEVENT"),
			from: time.Date(2026, 12, 6, 0, 0, 0, 0, berlin), to: time.Date(2026, 12, 28, 0, 0, 0, 0, berlin),
			in:   berlin,
			want: []string{"Dec 7 15:00 1:1", "Dec 21 15:00 1:1"},
		},
		{
			// An override of another series' UID must not touch this one.
			name: "override only replaces its own series",
			feed: icsFeed("BEGIN:VEVENT", "UID:a", "SUMMARY:A",
				"DTSTART;TZID=Europe/Berlin:20261207T150000", "DTEND;TZID=Europe/Berlin:20261207T153000",
				"RRULE:FREQ=DAILY;COUNT=2", "END:VEVENT",
				"BEGIN:VEVENT", "UID:b", "SUMMARY:B moved", "RECURRENCE-ID;TZID=Europe/Berlin:20261208T150000",
				"DTSTART;TZID=Europe/Berlin:20261208T170000", "DTEND;TZID=Europe/Berlin:20261208T173000", "END:VEVENT"),
			from: time.Date(2026, 12, 6, 0, 0, 0, 0, berlin), to: time.Date(2026, 12, 14, 0, 0, 0, 0, berlin),
			in:   berlin,
			want: []string{"Dec 7 15:00 A", "Dec 8 15:00 A", "Dec 8 17:00 B moved"},
		},
		{
			// RANGE=THISANDFUTURE moves this occurrence and every later one (RFC 5545 3.8.4.4):
			// here from 10:00 to 11:00, with the override's title.
			name: "RANGE=THISANDFUTURE",
			feed: icsFeed("BEGIN:VEVENT", "UID:taf", "SUMMARY:Planning",
				"DTSTART;TZID=Europe/Berlin:20261207T100000", "DTEND;TZID=Europe/Berlin:20261207T103000",
				"RRULE:FREQ=WEEKLY;COUNT=4", "END:VEVENT",
				"BEGIN:VEVENT", "UID:taf", "SUMMARY:Planning (later)",
				"RECURRENCE-ID;RANGE=THISANDFUTURE;TZID=Europe/Berlin:20261214T100000",
				"DTSTART;TZID=Europe/Berlin:20261214T110000", "DTEND;TZID=Europe/Berlin:20261214T120000", "END:VEVENT"),
			from: time.Date(2026, 12, 6, 0, 0, 0, 0, berlin), to: time.Date(2027, 1, 4, 0, 0, 0, 0, berlin),
			in: berlin,
			want: []string{"Dec 7 10:00 Planning", "Dec 14 11:00 Planning (later)",
				"Dec 21 11:00 Planning (later)", "Dec 28 11:00 Planning (later)"},
		},
		{
			// A later single override still wins over a THISANDFUTURE one before it.
			name: "single override after RANGE=THISANDFUTURE",
			feed: icsFeed("BEGIN:VEVENT", "UID:taf2", "SUMMARY:Planning",
				"DTSTART;TZID=Europe/Berlin:20261207T100000", "DTEND;TZID=Europe/Berlin:20261207T103000",
				"RRULE:FREQ=WEEKLY;COUNT=4", "END:VEVENT",
				"BEGIN:VEVENT", "UID:taf2", "SUMMARY:Planning (later)",
				"RECURRENCE-ID;RANGE=THISANDFUTURE;TZID=Europe/Berlin:20261214T100000",
				"DTSTART;TZID=Europe/Berlin:20261214T110000", "DTEND;TZID=Europe/Berlin:20261214T120000", "END:VEVENT",
				"BEGIN:VEVENT", "UID:taf2", "SUMMARY:Planning", "STATUS:CANCELLED",
				"RECURRENCE-ID;TZID=Europe/Berlin:20261221T100000",
				"DTSTART;TZID=Europe/Berlin:20261221T100000", "DTEND;TZID=Europe/Berlin:20261221T103000", "END:VEVENT"),
			from: time.Date(2026, 12, 6, 0, 0, 0, 0, berlin), to: time.Date(2027, 1, 4, 0, 0, 0, 0, berlin),
			in:   berlin,
			want: []string{"Dec 7 10:00 Planning", "Dec 14 11:00 Planning (later)", "Dec 28 11:00 Planning (later)"},
		},
		{
			// The window starts after Monday's occurrence, but it moved to Tuesday.
			name: "RANGE=THISANDFUTURE moves an occurrence into the window",
			feed: icsFeed("BEGIN:VEVENT", "UID:taf3", "SUMMARY:Planning",
				"DTSTART;TZID=Europe/Berlin:20261207T100000", "DTEND;TZID=Europe/Berlin:20261207T103000",
				"RRULE:FREQ=WEEKLY;BYDAY=MO;COUNT=4", "END:VEVENT",
				"BEGIN:VEVENT", "UID:taf3", "SUMMARY:Planning (Tuesdays)",
				"RECURRENCE-ID;RANGE=THISANDFUTURE;TZID=Europe/Berlin:20261214T100000",
				"DTSTART;TZID=Europe/Berlin:20261215T100000", "DTEND;TZID=Europe/Berlin:20261215T103000", "END:VEVENT"),
			from: time.Date(2026, 12, 22, 0, 0, 0, 0, berlin), to: time.Date(2026, 12, 23, 0, 0, 0, 0, berlin),
			in:   berlin,
			want: []string{"Dec 22 10:00 Planning (Tuesdays)"},
		},
		{
			// Moved a day earlier: Monday's occurrence leaves the window, the next one enters it.
			name: "RANGE=THISANDFUTURE moves occurrences earlier",
			feed: icsFeed("BEGIN:VEVENT", "UID:taf4", "SUMMARY:Planning",
				"DTSTART;TZID=Europe/Berlin:20261207T100000", "DTEND;TZID=Europe/Berlin:20261207T103000",
				"RRULE:FREQ=WEEKLY;BYDAY=MO;COUNT=4", "END:VEVENT",
				"BEGIN:VEVENT", "UID:taf4", "SUMMARY:Planning (Sundays)",
				"RECURRENCE-ID;RANGE=THISANDFUTURE;TZID=Europe/Berlin:20261214T100000",
				"DTSTART;TZID=Europe/Berlin:20261213T100000", "DTEND;TZID=Europe/Berlin:20261213T103000", "END:VEVENT"),
			from: time.Date(2026, 12, 27, 0, 0, 0, 0, berlin), to: time.Date(2026, 12, 28, 0, 0, 0, 0, berlin),
			in:   berlin,
			want: []string{"Dec 27 10:00 Planning (Sundays)"},
		},
		{
			// RDATE adds occurrences to a series, in its own zone or in UTC.
			name: "RDATE added to a series",
			feed: icsFeed("BEGIN:VEVENT", "UID:rd", "SUMMARY:Review",
				"DTSTART;TZID=Europe/Berlin:20261207T100000", "DTEND;TZID=Europe/Berlin:20261207T110000",
				"RRULE:FREQ=WEEKLY;COUNT=2", "RDATE;TZID=Europe/Berlin:20261209T160000", "RDATE:20261210T080000Z",
				"END:VEVENT"),
			from: time.Date(2026, 12, 6, 0, 0, 0, 0, berlin), to: time.Date(2026, 12, 20, 0, 0, 0, 0, berlin),
			in:   berlin,
			want: []string{"Dec 7 10:00 Review", "Dec 9 16:00 Review", "Dec 10 09:00 Review", "Dec 14 10:00 Review"},
		},
		{
			// A value this can't read is skipped, not every RDATE with it. A PERIOD counts from
			// its start, a DATE is at the series' time, a time with no zone is in the series' zone.
			name: "RDATE forms",
			feed: icsFeed("BEGIN:VEVENT", "UID:rdf", "SUMMARY:Review",
				"DTSTART;TZID=Europe/Berlin:20261207T100000", "DTEND;TZID=Europe/Berlin:20261207T110000",
				"RDATE;TZID=Europe/Berlin:20261208T100000,garbage",
				"RDATE;VALUE=PERIOD:20261209T120000Z/20261209T130000Z",
				"RDATE;VALUE=DATE:20261210", "RDATE:20261211T150000", "END:VEVENT"),
			from: time.Date(2026, 12, 6, 0, 0, 0, 0, berlin), to: time.Date(2026, 12, 20, 0, 0, 0, 0, berlin),
			in: berlin,
			want: []string{"Dec 7 10:00 Review", "Dec 8 10:00 Review", "Dec 9 13:00 Review",
				"Dec 10 10:00 Review", "Dec 11 15:00 Review"},
		},
		{
			// Without an RRULE the event happens at DTSTART and on each RDATE.
			name: "RDATE without an RRULE",
			feed: icsFeed("BEGIN:VEVENT", "UID:rd2", "SUMMARY:Workshop",
				"DTSTART;TZID=Europe/Berlin:20261207T100000", "DTEND;TZID=Europe/Berlin:20261207T120000",
				"RDATE;TZID=Europe/Berlin:20261208T100000,20261210T140000", "END:VEVENT"),
			from: time.Date(2026, 12, 6, 0, 0, 0, 0, berlin), to: time.Date(2026, 12, 20, 0, 0, 0, 0, berlin),
			in:   berlin,
			want: []string{"Dec 7 10:00 Workshop", "Dec 8 10:00 Workshop", "Dec 10 14:00 Workshop"},
		},
		{
			name: "RDATE removed by EXDATE and moved by an override",
			feed: icsFeed("BEGIN:VEVENT", "UID:rd3", "SUMMARY:Workshop",
				"DTSTART;TZID=Europe/Berlin:20261207T100000", "DTEND;TZID=Europe/Berlin:20261207T120000",
				"RDATE;TZID=Europe/Berlin:20261208T100000,20261210T140000",
				"EXDATE;TZID=Europe/Berlin:20261208T100000", "END:VEVENT",
				"BEGIN:VEVENT", "UID:rd3", "SUMMARY:Workshop (moved)",
				"RECURRENCE-ID;TZID=Europe/Berlin:20261210T140000",
				"DTSTART;TZID=Europe/Berlin:20261211T140000", "DTEND;TZID=Europe/Berlin:20261211T160000", "END:VEVENT"),
			from: time.Date(2026, 12, 6, 0, 0, 0, 0, berlin), to: time.Date(2026, 12, 20, 0, 0, 0, 0, berlin),
			in:   berlin,
			want: []string{"Dec 7 10:00 Workshop", "Dec 11 14:00 Workshop (moved)"},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			ms, err := parseMeetings(strings.NewReader(c.feed), c.from, c.to)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, m := range ms {
				got = append(got, m.Start.In(c.in).Format("Jan 2 15:04")+" "+m.Title)
			}
			if strings.Join(got, " | ") != strings.Join(c.want, " | ") {
				t.Fatalf("meetings:\n got  %v\n want %v", got, c.want)
			}
		})
	}
}

// An occurrence keeps the series' length across a DST change: a 15-minute meeting stays 15
// minutes on both sides.
func TestSeriesKeepsItsLengthAcrossDST(t *testing.T) {
	berlin, _ := time.LoadLocation("Europe/Berlin")
	feed := icsFeed("BEGIN:VEVENT", "UID:dst", "SUMMARY:Standup",
		"DTSTART;TZID=Europe/Berlin:20261019T100000", "DTEND;TZID=Europe/Berlin:20261019T101500",
		"RRULE:FREQ=WEEKLY;BYDAY=MO;COUNT=3", "END:VEVENT")
	ms, err := parseMeetings(strings.NewReader(feed), time.Date(2026, 10, 18, 0, 0, 0, 0, berlin), time.Date(2026, 11, 8, 0, 0, 0, 0, berlin))
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range ms {
		if d := m.End.Sub(m.Start); d != 15*time.Minute {
			t.Errorf("%s: lasts %v", m.Start.In(berlin), d)
		}
	}
}

// A zone nobody can name (not IANA, not a Windows name, no VTIMEZONE in the feed) falls back
// to this computer's time instead of dropping the event.
func TestUnknownZoneUsesLocalTime(t *testing.T) {
	feed := icsFeed("BEGIN:VEVENT", "UID:mars", "SUMMARY:Rover check",
		"DTSTART;TZID=Mars/Olympus_Mons:20261208T100000", "DTEND;TZID=Mars/Olympus_Mons:20261208T110000",
		"END:VEVENT")
	from := time.Date(2026, 12, 7, 0, 0, 0, 0, time.Local)
	to := time.Date(2026, 12, 10, 0, 0, 0, 0, time.Local)
	ms, err := parseMeetings(strings.NewReader(feed), from, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) != 1 {
		t.Fatalf("got %d meetings, want 1", len(ms))
	}
	want := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)
	if !ms[0].Start.Equal(want) || ms[0].End.Sub(ms[0].Start) != time.Hour {
		t.Errorf("got %v–%v, want %v for an hour", ms[0].Start, ms[0].End, want)
	}
}
