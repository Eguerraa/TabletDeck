package integrations

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Outlook-style feed: Windows time-zone name, weekly series with one skipped and one moved
// occurrence, an all-day event, a cancelled meeting and a one-off Google Meet in UTC.
const sampleICS = "BEGIN:VCALENDAR\r\n" +
	"VERSION:2.0\r\nPRODID:-//Microsoft Corporation//Outlook 16.0 MIMEDIR//EN\r\n" +
	"BEGIN:VEVENT\r\nUID:weekly-1\r\nSUMMARY:Team sync\r\n" +
	"DTSTART;TZID=W. Europe Standard Time:20261130T100000\r\n" +
	"DTEND;TZID=W. Europe Standard Time:20261130T103000\r\n" +
	"RRULE:FREQ=WEEKLY;BYDAY=MO;COUNT=5\r\n" +
	"EXDATE;TZID=W. Europe Standard Time:20261214T100000\r\n" +
	"DESCRIPTION:Join: https://teams.microsoft.com/l/meetup-join/19%3ameeting_abc%40thread.v2/0?context=x\\nThanks\r\n" +
	"END:VEVENT\r\n" +
	"BEGIN:VEVENT\r\nUID:weekly-1\r\nSUMMARY:Team sync (moved)\r\n" +
	"RECURRENCE-ID;TZID=W. Europe Standard Time:20261207T100000\r\n" +
	"DTSTART;TZID=W. Europe Standard Time:20261207T140000\r\n" +
	"DTEND;TZID=W. Europe Standard Time:20261207T143000\r\n" +
	"LOCATION:https://us02web.zoom.us/j/123456789?pwd=abc\r\n" +
	"END:VEVENT\r\n" +
	"BEGIN:VEVENT\r\nUID:allday\r\nSUMMARY:Holiday\r\nDTSTART;VALUE=DATE:20261208\r\nDTEND;VALUE=DATE:20261209\r\nEND:VEVENT\r\n" +
	"BEGIN:VEVENT\r\nUID:cancelled\r\nSUMMARY:Cancelled thing\r\nSTATUS:CANCELLED\r\nDTSTART:20261208T120000Z\r\nDTEND:20261208T130000Z\r\nEND:VEVENT\r\n" +
	"BEGIN:VEVENT\r\nUID:meet\r\nSUMMARY:Design review\\, round 2\r\nDTSTART:20261208T090000Z\r\nDTEND:20261208T100000Z\r\n" +
	"DESCRIPTION:Meet: https://meet.google.com/abc-defg-hij\r\nEND:VEVENT\r\n" +
	"END:VCALENDAR\r\n"

func TestParseMeetings(t *testing.T) {
	berlin, _ := time.LoadLocation("Europe/Berlin")
	from := time.Date(2026, 12, 7, 0, 0, 0, 0, berlin)
	to := time.Date(2026, 12, 22, 0, 0, 0, 0, berlin)
	ms, err := parseMeetings(strings.NewReader(sampleICS), from, to)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range ms {
		got = append(got, m.Start.In(berlin).Format("Jan 2 15:04")+" "+m.Title)
	}
	want := []string{"Dec 7 14:00 Team sync (moved)", "Dec 8 10:00 Design review, round 2", "Dec 21 10:00 Team sync"}
	if strings.Join(got, " | ") != strings.Join(want, " | ") {
		t.Fatalf("meetings:\n got  %v\n want %v", got, want)
	}
	if !strings.HasPrefix(ms[0].Link, "https://us02web.zoom.us/j/123456789") {
		t.Errorf("moved meeting link: %q", ms[0].Link)
	}
	if ms[1].Link != "https://meet.google.com/abc-defg-hij" {
		t.Errorf("meet link: %q", ms[1].Link)
	}
	if !strings.HasPrefix(ms[2].Link, "https://teams.microsoft.com/l/meetup-join/") || strings.Contains(ms[2].Link, `\n`) {
		t.Errorf("teams link: %q", ms[2].Link)
	}

	// During the moved meeting, and 10 minutes before the next one.
	during := time.Date(2026, 12, 7, 14, 10, 0, 0, berlin)
	v := meetingVars(ms, during)
	if v["now.active"] != true || v["now.title"] != "Team sync (moved)" || v["now.ends_in_min"] != 20.0 {
		t.Errorf("now vars: %v", v)
	}
	if v["next.title"] != "Design review, round 2" || v["next.start"] != "10:00" {
		t.Errorf("next vars: %v", v)
	}
	if m, ok := joinTarget(ms, during); !ok || m.Title != "Team sync (moved)" {
		t.Errorf("join during: %v %v", m.Title, ok)
	}
	before := time.Date(2026, 12, 8, 9, 50, 0, 0, berlin)
	if m, ok := joinTarget(ms, before); !ok || m.Title != "Design review, round 2" {
		t.Errorf("join 10 min before: %v %v", m.Title, ok)
	}
	if _, ok := joinTarget(ms, time.Date(2026, 12, 8, 8, 0, 0, 0, berlin)); ok {
		t.Error("nothing to join 2 hours before")
	}
}

// A failed fetch must not quote the calendar link: it's a secret, and the error is shown on the
// tablet and in the admin page. Each case used to produce an error with the whole link in it.
func TestCalendarErrorHidesTheLink(t *testing.T) {
	hangUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, _, _ := w.(http.Hijacker).Hijack()
		c.Close() // "EOF", which Go reports with the full URL
	}))
	defer hangUp.Close()
	for _, link := range []string{
		hangUp.URL + "/owa/calendar/s3cr3t/calendar.ics",
		"outlook.example.com/owa/calendar/s3cr3t/calendar.ics", // pasted without https://
		"feed://outlook.example.com/owa/calendar/s3cr3t/calendar.ics",
	} {
		_, err := fetchMeetings(context.Background(), link, time.Now(), time.Now().Add(time.Hour))
		if err == nil || strings.Contains(err.Error(), "s3cr3t") {
			t.Errorf("%s: got %v", link, err)
		}
	}
}

// A meeting in two calendars counts once; different meetings, and two events with the same
// title and time inside one calendar, are all kept (#66).
func TestMergeFeedsDropsCrossFeedDuplicates(t *testing.T) {
	at := func(h int) time.Time { return time.Date(2026, 12, 8, h, 0, 0, 0, time.UTC) }
	work := []meeting{
		{Title: "Planning", Start: at(9), End: at(10), UID: "abc"},
		{Title: "Lunch", Start: at(12), End: at(13), UID: "w-lunch"},
		{Title: "Office hours", Start: at(15), End: at(16), UID: "oh-1"},
		{Title: "Office hours", Start: at(15), End: at(16), UID: "oh-2"},
	}
	personal := []meeting{
		{Title: "Planning (forwarded)", Start: at(9), End: at(10), UID: "abc", Link: "https://meet.example/x"}, // same UID
		{Title: "  lunch ", Start: at(12), End: at(13), UID: "p-lunch"},                                        // same title, new UID
		{Title: "Lunch", Start: at(14), End: at(15), UID: "p-lunch-2"},                                         // same title, other time
		{Title: "Office hours", Start: at(15), End: at(16), UID: "oh-copy"},                                    // matches only one of the two
		{Title: "Dentist", Start: at(11), End: at(12), UID: "dentist"},
	}
	got := mergeFeeds([][]meeting{work, personal})
	var titles []string
	for _, m := range got {
		titles = append(titles, m.Start.Format("15")+" "+m.Title)
	}
	want := "09 Planning|11 Dentist|12 Lunch|14 Lunch|15 Office hours|15 Office hours"
	if strings.Join(titles, "|") != want {
		t.Fatalf("got  %s\nwant %s", strings.Join(titles, "|"), want)
	}
	if got[0].Link != "https://meet.example/x" {
		t.Errorf("the copy's meeting link should fill in a missing one: %q", got[0].Link)
	}
	now := at(8)
	if v := meetingVars(got, now); v["today_left"] != float64(6) {
		t.Errorf("today_left = %v, want 6", v["today_left"])
	}
}

// A title match doesn't take the meeting a later copy matches by UID.
func TestMergeFeedsPrefersUID(t *testing.T) {
	at := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	work := []meeting{{Title: "Sync", Start: at, UID: "u1"}, {Title: "Sync", Start: at, UID: "u2"}}
	personal := []meeting{{Title: "Sync", Start: at, UID: "u2"}, {Title: "Sync (moved)", Start: at, UID: "u1"}}
	if got := mergeFeeds([][]meeting{work, personal}); len(got) != 2 {
		t.Fatalf("got %d meetings, want 2: %+v", len(got), got)
	}
}
