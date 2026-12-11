package integrations

import (
	"strings"
	"testing"
	"time"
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
