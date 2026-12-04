package hub

import (
	"testing"
	"time"

	"tabletdeck/internal/protocol"
)

func TestMergeEvents(t *testing.T) {
	day := time.Date(2026, 12, 4, 0, 0, 0, 0, time.Local)
	at := func(h, m int) int64 { return day.Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute).Unix() }
	evs := []protocol.CalEvent{
		{ID: "mac1", Title: "Standup", Start: at(9, 30), End: at(9, 45)},
		{ID: "ics1", Title: "standup ", Start: at(9, 30), End: at(9, 45), Link: "https://teams.microsoft.com/l/meetup-join/x"},
		{ID: "old", Title: "Yesterday", Start: at(-5, 0), End: at(-4, 0)},
		{ID: "late", Title: "Day after", Start: at(49, 0), End: at(50, 0)},
		{ID: "early", Title: "Gym", Start: at(7, 0), End: at(8, 0)},
	}
	got := mergeEvents(evs, day, day.AddDate(0, 0, 2))
	if len(got) != 2 || got[0].ID != "early" || got[1].ID != "ics1" {
		t.Fatalf("got %+v", got)
	}
}

func TestUnsupported(t *testing.T) {
	if !unsupported(errString("not supported on this OS yet")) || unsupported(errString("offline")) || unsupported(nil) {
		t.Fatal("unsupported() misread an error")
	}
}

type errString string

func (e errString) Error() string { return string(e) }

func TestPressReply(t *testing.T) {
	if pressReply(protocol.PressResult{}) != nil {
		t.Error("an empty press result should send nothing")
	}
	for _, pr := range []protocol.PressResult{
		{Page: "Apps"},
		{Mirror: &protocol.MirrorButton{Machine: "local", App: "Safari"}},
		{Mirror: &protocol.MirrorButton{Machine: "local", Browser: true, URL: "https://example.com"}},
	} {
		if pressReply(pr) == nil {
			t.Errorf("press result %+v was dropped", pr)
		}
	}
}

func TestSameSong(t *testing.T) {
	for _, c := range []struct {
		gotArtist, gotTitle, artist, title string
		want                               bool
	}{
		{"oskar med k & Haley Joelle", "i think i'm addicted", "oskar med k & Haley Joelle", "i think i'm addicted", true},
		{"MA:RK", "Feel It (Extended Mix)", "MA:RK & Aiko", "Feel It", true},
		{"all things break", "dots", "MA:RK & Aiko", "dots", false}, // same title, other artist
		{"MA:RK", "Feel Something", "MA:RK & Aiko", "Feel It", false},
		{"Someone", "", "Someone", "", false},
	} {
		if got := sameSong(c.gotArtist, c.gotTitle, c.artist, c.title); got != c.want {
			t.Errorf("sameSong(%q, %q, %q, %q) = %v", c.gotArtist, c.gotTitle, c.artist, c.title, got)
		}
	}
}

func TestIsUnreadApp(t *testing.T) {
	for app, want := range map[string]bool{
		"Mail": true, "Microsoft Outlook": true, "Microsoft Teams (work or school)": true, "Slack": true,
		"WhatsApp": true, "App Store": false, "System Settings": false, "Mailplane": false,
	} {
		if got := isUnreadApp(app); got != want {
			t.Errorf("isUnreadApp(%q) = %v, want %v", app, got, want)
		}
	}
}
