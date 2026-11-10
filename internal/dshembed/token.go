package dshembed

import (
	"regexp"
	"strconv"
	"strings"
)

// tokenLine is the single stdout line the web host prints once it is listening:
//
//	dsh web: http://127.0.0.1:<port>/?token=<base64url>
//
// The line is anchored: the host also prints an unrelated codesign error on
// macOS, and a URL that merely appears inside another message is not an
// announcement.
var tokenLine = regexp.MustCompile(`^dsh web: (http://127\.0\.0\.1:(\d+)/\?token=[A-Za-z0-9_-]+)$`)

// tokenAnnouncement is a parsed host announcement: the URL to exchange and the
// port it listens on.
type tokenAnnouncement struct {
	URL  string
	Port int
}

// parseTokenLine reports the token URL and its port when line is a host
// announcement. Surrounding whitespace and a trailing carriage return are
// tolerated because the host's stdout may be a pipe with platform line endings.
func parseTokenLine(line string) (tokenAnnouncement, bool) {
	match := tokenLine.FindStringSubmatch(strings.TrimSpace(line))
	if match == nil {
		return tokenAnnouncement{}, false
	}
	port, err := strconv.Atoi(match[2])
	if err != nil || port <= 0 || port > 65535 {
		return tokenAnnouncement{}, false
	}
	return tokenAnnouncement{URL: match[1], Port: port}, true
}
