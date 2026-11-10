package dshembed

import "testing"

func TestParseTokenLine(t *testing.T) {
	tests := []struct {
		name string
		line string
		want tokenAnnouncement
		ok   bool
	}{
		{
			name: "announcement",
			line: "dsh web: http://127.0.0.1:55795/?token=Wt52KZNsVzcQ2tZHEhheefUZfaWatopZLjJMMkNg6W0",
			want: tokenAnnouncement{URL: "http://127.0.0.1:55795/?token=Wt52KZNsVzcQ2tZHEhheefUZfaWatopZLjJMMkNg6W0", Port: 55795},
			ok:   true,
		},
		{
			name: "surrounding whitespace",
			line: "  dsh web: http://127.0.0.1:1234/?token=a_b-c \r\n",
			want: tokenAnnouncement{URL: "http://127.0.0.1:1234/?token=a_b-c", Port: 1234},
			ok:   true,
		},
		{
			name: "noise before the announcement",
			line: "codesign_util.cc:79 task_name_for_pid: Unable to find task name for pid 4242: (os/kern) failure (5)",
			ok:   false,
		},
		{
			name: "announcement embedded in another message",
			line: "see dsh web: http://127.0.0.1:1234/?token=abc for details",
			ok:   false,
		},
		{
			name: "plain url without the prefix",
			line: "http://127.0.0.1:1234/?token=abc",
			ok:   false,
		},
		{
			name: "https is not the host",
			line: "dsh web: https://127.0.0.1:1234/?token=abc",
			ok:   false,
		},
		{
			name: "non-loopback host",
			line: "dsh web: http://0.0.0.0:1234/?token=abc",
			ok:   false,
		},
		{
			name: "missing token",
			line: "dsh web: http://127.0.0.1:1234/",
			ok:   false,
		},
		{
			name: "empty token",
			line: "dsh web: http://127.0.0.1:1234/?token=",
			ok:   false,
		},
		{
			name: "port zero",
			line: "dsh web: http://127.0.0.1:0/?token=abc",
			ok:   false,
		},
		{
			name: "port out of range",
			line: "dsh web: http://127.0.0.1:65536/?token=abc",
			ok:   false,
		},
		{
			name: "trailing path",
			line: "dsh web: http://127.0.0.1:1234/hello?token=abc",
			ok:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := parseTokenLine(tt.line)
			if ok != tt.ok {
				t.Fatalf("parseTokenLine(%q) ok = %v, want %v", tt.line, ok, tt.ok)
			}
			if !tt.ok {
				return
			}
			if got != tt.want {
				t.Fatalf("parseTokenLine(%q) = %+v, want %+v", tt.line, got, tt.want)
			}
		})
	}
}
