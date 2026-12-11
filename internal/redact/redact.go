// Package redact removes secrets from text that's shown or logged.
package redact

import (
	"errors"
	"net/url"
	"regexp"
	"strings"
)

var urlRe = regexp.MustCompile(`(?i)\b(https?|wss?)://[^\s"'<>]+`)

// URLs shortens every web address in s to its scheme and host. Private calendar links,
// webhook URLs and ntfy topics carry their secret in the path or query, and Go's HTTP errors
// quote the whole address ("Get \"https://…/secret.ics\": dial tcp …"), so errors shown on
// the tablet, in the admin page or in logs keep only "https://host/…".
func URLs(s string) string {
	return urlRe.ReplaceAllStringFunc(s, func(m string) string {
		trimmed := strings.TrimRight(m, ".,;:)")
		tail := m[len(trimmed):] // punctuation after the link stays
		u, err := url.Parse(trimmed)
		if err != nil || u.Host == "" {
			return "<link>" + tail
		}
		short := u.Scheme + "://" + u.Host
		if u.Path != "" && u.Path != "/" || u.RawQuery != "" {
			short += "/…"
		}
		return short + tail
	})
}

// NetError drops the address from an HTTP client error. Go's *url.Error quotes the whole
// request URL ("Get \"…\": …"), whatever its scheme, so matching links in the text isn't
// enough: a link typed without https:// would come through whole. The cause stays reachable
// with errors.Is and errors.As.
func NetError(err error) error {
	if err == nil {
		return nil
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		return redacted{URLs(ue.Op + ": " + ue.Err.Error()), err}
	}
	return Error(err)
}

// Error is URLs for an error's text; nil stays nil.
func Error(err error) error {
	if err == nil {
		return nil
	}
	return redacted{URLs(err.Error()), err}
}

type redacted struct {
	msg string
	err error
}

func (r redacted) Error() string { return r.msg }
func (r redacted) Unwrap() error { return r.err }
