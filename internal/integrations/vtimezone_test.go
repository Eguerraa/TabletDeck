package integrations

import (
	"strings"
	"testing"
	"time"

	ics "github.com/arran4/golang-ical"
)

// Outlook writes zones it can't name as "Customized Time Zone" with its own rules (#64).
// These rules are US Eastern: -0500, with daylight time (-0400) from the second Sunday of
// March to the first Sunday of November.
const customZoneICS = "BEGIN:VCALENDAR\r\nVERSION:2.0\r\n" +
	"BEGIN:VTIMEZONE\r\nTZID:Customized Time Zone\r\n" +
	"BEGIN:STANDARD\r\nDTSTART:16010101T020000\r\nTZOFFSETFROM:-0400\r\nTZOFFSETTO:-0500\r\n" +
	"RRULE:FREQ=YEARLY;INTERVAL=1;BYDAY=1SU;BYMONTH=11\r\nEND:STANDARD\r\n" +
	"BEGIN:DAYLIGHT\r\nDTSTART:16010101T020000\r\nTZOFFSETFROM:-0500\r\nTZOFFSETTO:-0400\r\n" +
	"RRULE:FREQ=YEARLY;INTERVAL=1;BYDAY=2SU;BYMONTH=3\r\nEND:DAYLIGHT\r\n" +
	"END:VTIMEZONE\r\n" +
	"BEGIN:VEVENT\r\nUID:w\r\nSUMMARY:Weekly\r\n" +
	"DTSTART;TZID=Customized Time Zone:20270301T090000\r\n" +
	"DTEND;TZID=Customized Time Zone:20270301T093000\r\n" +
	"RRULE:FREQ=WEEKLY;BYDAY=MO;COUNT=4\r\n" +
	"EXDATE;TZID=Customized Time Zone:20270308T090000\r\n" +
	"END:VEVENT\r\n" +
	"BEGIN:VEVENT\r\nUID:w\r\nSUMMARY:Weekly (moved)\r\n" +
	"RECURRENCE-ID;TZID=Customized Time Zone:20270315T090000\r\n" +
	"DTSTART;TZID=Customized Time Zone:20270315T110000\r\n" +
	"DTEND;TZID=Customized Time Zone:20270315T113000\r\n" +
	"END:VEVENT\r\n" +
	"BEGIN:VEVENT\r\nUID:x\r\nSUMMARY:Unknown zone\r\n" +
	"DTSTART;TZID=Nowhere Standard Time:20270302T120000\r\n" +
	"DTEND;TZID=Nowhere Standard Time:20270302T130000\r\n" +
	"END:VEVENT\r\n" +
	"END:VCALENDAR\r\n"

func TestCustomTimeZone(t *testing.T) {
	from := time.Date(2027, 2, 28, 0, 0, 0, 0, time.UTC)
	to := time.Date(2027, 4, 1, 0, 0, 0, 0, time.UTC)
	ms, err := parseMeetings(strings.NewReader(customZoneICS), from, to)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range ms {
		got = append(got, m.Title+" "+m.Start.UTC().Format("01-02 15:04"))
	}
	want := []string{
		"Weekly 03-01 14:00", // EST, -0500
		"Unknown zone " + time.Date(2027, 3, 2, 12, 0, 0, 0, time.Local).UTC().Format("01-02 15:04"),
		"Weekly (moved) 03-15 15:00", // EDT after March 14, -0400
		"Weekly 03-22 13:00",         // 9:00 EDT
	}
	// 03-08 is excluded (EXDATE), 03-15 is replaced by the moved one.
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("got\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

func zoneOf(t *testing.T, vtz string) *time.Location {
	t.Helper()
	cal, err := ics.ParseCalendar(strings.NewReader("BEGIN:VCALENDAR\r\nVERSION:2.0\r\n" + vtz + "END:VCALENDAR\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range feedZones(cal) {
		return l
	}
	t.Fatal("no zone built")
	return nil
}

func offsetAt(l *time.Location, y int, m time.Month, d int) int {
	_, off := time.Date(y, m, d, 12, 0, 0, 0, time.UTC).In(l).Zone()
	return off / 3600
}

// Southern hemisphere: daylight time spans the new year.
func TestSouthernZone(t *testing.T) {
	l := zoneOf(t, "BEGIN:VTIMEZONE\r\nTZID:Custom Sydney\r\n"+
		"BEGIN:STANDARD\r\nDTSTART:16010101T030000\r\nTZOFFSETFROM:+1100\r\nTZOFFSETTO:+1000\r\nRRULE:FREQ=YEARLY;BYDAY=1SU;BYMONTH=4\r\nEND:STANDARD\r\n"+
		"BEGIN:DAYLIGHT\r\nDTSTART:16010101T020000\r\nTZOFFSETFROM:+1000\r\nTZOFFSETTO:+1100\r\nRRULE:FREQ=YEARLY;BYDAY=1SU;BYMONTH=10\r\nEND:DAYLIGHT\r\n"+
		"END:VTIMEZONE\r\n")
	if got := offsetAt(l, 2027, time.January, 15); got != 11 {
		t.Errorf("January: +%d, want +11", got)
	}
	if got := offsetAt(l, 2027, time.July, 15); got != 10 {
		t.Errorf("July: +%d, want +10", got)
	}
}

// A fixed zone written as one STANDARD from 1601 whose TZOFFSETFROM differs from TZOFFSETTO.
func TestFixedZoneFrom1601(t *testing.T) {
	l := zoneOf(t, "BEGIN:VTIMEZONE\r\nTZID:Fixed\r\n"+
		"BEGIN:STANDARD\r\nDTSTART:16010101T000000\r\nTZOFFSETFROM:+0100\r\nTZOFFSETTO:+0300\r\nEND:STANDARD\r\n"+
		"END:VTIMEZONE\r\n")
	if got := offsetAt(l, 2026, time.June, 1); got != 3 {
		t.Errorf("+%d, want +3", got)
	}
}

// A feed can't make the hub expand a rule into millions of changes.
func TestZoneRuleIsBounded(t *testing.T) {
	cal, _ := ics.ParseCalendar(strings.NewReader("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VTIMEZONE\r\nTZID:Busy\r\n" +
		"BEGIN:STANDARD\r\nDTSTART:19700101T000000\r\nTZOFFSETFROM:+0000\r\nTZOFFSETTO:+0100\r\nRRULE:FREQ=SECONDLY\r\nEND:STANDARD\r\n" +
		"BEGIN:DAYLIGHT\r\nDTSTART:19700101T000000\r\nTZOFFSETFROM:+0100\r\nTZOFFSETTO:+0000\r\nRRULE:FREQ=YEARLY;BYMONTH=1,2,3,4,5,6,7,8,9,10,11,12;BYMONTHDAY=1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21,22,23,24,25,26,27,28\r\nEND:DAYLIGHT\r\n" +
		"END:VTIMEZONE\r\n" +
		"BEGIN:VTIMEZONE\r\nTZID:Busier\r\n" +
		"BEGIN:STANDARD\r\nDTSTART:19700101T000000\r\nTZOFFSETFROM:+0000\r\nTZOFFSETTO:+0100\r\nRRULE:FREQ=YEARLY;BYHOUR=0,1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21,22,23;BYMINUTE=0,1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21,22,23,24,25,26,27,28,29,30,31,32,33,34,35,36,37,38,39,40,41,42,43,44,45,46,47,48,49,50,51,52,53,54,55,56,57,58,59\r\nEND:STANDARD\r\n" +
		"END:VTIMEZONE\r\nEND:VCALENDAR\r\n"))
	start := time.Now()
	feedZones(cal)
	if d := time.Since(start); d > time.Second {
		t.Fatalf("took %v", d)
	}
}
