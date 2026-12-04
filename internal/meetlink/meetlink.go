// Package meetlink finds Teams, Zoom, Meet and Webex links in calendar event text.
package meetlink

import (
	"regexp"
	"strings"
)

var re = regexp.MustCompile(`https://[^\s"<>\\]*(?:teams\.microsoft\.com/l/meetup-join|teams\.live\.com/meet|zoom\.us/(?:j|my|w)/|meet\.google\.com/[a-z]|webex\.com/(?:meet|join|wbxmjs|[a-z0-9.]+/j\.php)|whereby\.com/|chime\.aws/)[^\s"<>\\]*`)

// Find returns the first meeting link in the fields, or "".
func Find(fields ...string) string {
	for _, f := range fields {
		f = strings.NewReplacer(`\n`, " ", `\,`, ",", `\;`, ";").Replace(f)
		if m := re.FindString(f); m != "" {
			return strings.TrimRight(m, ".,;)>")
		}
	}
	return ""
}
