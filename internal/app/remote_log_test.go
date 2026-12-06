package app

import (
	"strings"
	"testing"
)

func TestRemoteLogForHostKeepsItsEntriesAndContinuation(t *testing.T) {
	data := strings.Join([]string{
		"2026-12-05T18:00:00+08:00 [cc] bootstrap start",
		"2026-12-05T18:00:01+08:00 [other] not mine",
		"2026-12-05T18:00:02+08:00 [cc] bootstrap failed: dial",
		"daemon.log tail:",
		"listen tcp: refused",
		"2026-12-05T18:00:03+08:00 [other] still not mine",
		"",
	}, "\n")

	got := remoteLogForHost(data, "cc")
	want := strings.Join([]string{
		"2026-12-05T18:00:00+08:00 [cc] bootstrap start",
		"2026-12-05T18:00:02+08:00 [cc] bootstrap failed: dial",
		"daemon.log tail:",
		"listen tcp: refused",
	}, "\n")
	if got != want {
		t.Fatalf("remoteLogForHost = %q, want %q", got, want)
	}
}

func TestRemoteLogHeaderIgnoresContinuationLines(t *testing.T) {
	continuation := "2026-12-05T18:00:02 dial failed"
	if remoteLogHeader(continuation) {
		t.Fatalf("continuation line was taken for a header: %q", continuation)
	}
	if !remoteLogHeader("2026-12-05T18:00:00+08:00 [cc] bootstrap start") {
		t.Fatal("header line was not recognized")
	}
}
