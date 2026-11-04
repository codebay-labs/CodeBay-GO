// Package agentscan reads agent transcripts: timestamps, bounded transcript
// heads, path membership and the adapter-shared heuristic scanner.
package agentscan

import (
	"math"
	"strings"
	"time"
)

// Agent files mix ISO-8601 variants: whole or fractional seconds, numeric
// offset or literal Z. One layout covers all four because a fractional second
// is optional when parsed.
var isoTimestampLayouts = []string{
	"2006-01-02T15:04:05.999999999Z07:00",
	"2006-01-02T15:04:05Z07:00",
}

// ParseTimestamp reads an ISO-8601 timestamp; false for empty or unrecognized
// input.
func ParseTimestamp(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	for _, layout := range isoTimestampLayouts {
		if when, err := time.Parse(layout, raw); err == nil {
			return when, true
		}
	}
	return time.Time{}, false
}

// UnixTimestamp reads seconds or milliseconds: above 1e12 counts as
// milliseconds, because 1e12 seconds is year 33658.
func UnixTimestamp(value float64) time.Time {
	if value > 1e12 {
		value /= 1e3
	}
	seconds := math.Trunc(value)
	return time.Unix(int64(seconds), int64(math.Round((value-seconds)*1e9)))
}
