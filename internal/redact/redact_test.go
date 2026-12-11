package redact

import (
	"errors"
	"net/url"
	"strings"
	"testing"
)

func TestURLs(t *testing.T) {
	for in, want := range map[string]string{
		`Get "https://outlook.office365.com/owa/calendar/abc123/secret/calendar.ics": dial tcp: i/o timeout`: `Get "https://outlook.office365.com/…": dial tcp: i/o timeout`,
		`Post "https://discord.com/api/webhooks/123/TOKEN": EOF`:                                             `Post "https://discord.com/…": EOF`,
		`calendar 1: Get "https://p01-caldav.icloud.com/published/2/XYZ?x=1": HTTP 404`:                      `calendar 1: Get "https://p01-caldav.icloud.com/…": HTTP 404`,
		`ntfy: https://ntfy.sh/my-secret-topic refused`:                                                      `ntfy: https://ntfy.sh/… refused`,
		`connect to http://192.168.1.5:8123 failed`:                                                          `connect to http://192.168.1.5:8123 failed`,
		`no link here`:                   `no link here`,
		`see (https://example.com/a/b).`: `see (https://example.com/…).`,
	} {
		if got := URLs(in); got != want {
			t.Errorf("URLs(%q)\n got %q\nwant %q", in, got, want)
		}
	}
}

func TestErrorKeepsTheCause(t *testing.T) {
	cause := errors.New(`Get "https://example.com/secret": boom`)
	err := Error(cause)
	if strings.Contains(err.Error(), "secret") || !errors.Is(err, cause) {
		t.Fatalf("got %q, Is=%v", err, errors.Is(err, cause))
	}
	if Error(nil) != nil {
		t.Fatal("nil error became non-nil")
	}
}

func TestNetErrorDropsTheURL(t *testing.T) {
	for _, raw := range []string{"outlook.example.com/s3cr3t.ics", "https://example.com/s3cr3t.ics"} {
		u, _ := url.Parse(raw)
		cause := &url.Error{Op: "Get", URL: u.String(), Err: errors.New("unsupported protocol scheme \"\"")}
		err := NetError(cause)
		if strings.Contains(err.Error(), "s3cr3t") || !errors.Is(err, cause) {
			t.Errorf("%s: got %q", raw, err)
		}
	}
}
