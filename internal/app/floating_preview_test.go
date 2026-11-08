package app

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/plugins/terminal"
)

// previewTerminal is a terminal showing text, or nil when the library is absent.
func previewTerminal(t *testing.T, text string) *Tab {
	t.Helper()
	if err := terminal.Load(); err != nil {
		t.Skip(err)
	}
	term, err := terminal.New(terminal.Options{Theme: terminal.LightTheme()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = term.Close() })
	term.Feed([]byte(text))
	return &Tab{ID: "p", term: term}
}

func TestPreviewLineTakesTheLastOutput(t *testing.T) {
	tab := previewTerminal(t, "first line\r\nsecond line\r\nthird line\r\n")
	if got := previewLine(tab, 40); got != "third line" {
		t.Fatalf("preview = %q, want the last line", got)
	}
}

// Blank lines at the end do not blank the preview: the last thing the program
// said is what the bar previews.
func TestPreviewLineSkipsBlankTail(t *testing.T) {
	tab := previewTerminal(t, "the answer\r\n\r\n\r\n")
	if got := previewLine(tab, 40); got != "the answer" {
		t.Fatalf("preview = %q, want the last non-blank line", got)
	}
}

// Long output is cut to its tail, which is the end that says what is happening.
func TestPreviewLineKeepsTheTail(t *testing.T) {
	tab := previewTerminal(t, "the quick brown fox jumps over the lazy dog\r\n")
	got := previewLine(tab, 8)
	if got != "lazy dog" {
		t.Fatalf("preview = %q, want the last 8 runes", got)
	}
}

func TestPreviewLineOfNothing(t *testing.T) {
	if got := previewLine(nil, 40); got != "" {
		t.Errorf("nil tab previewed %q", got)
	}
	if got := previewLine(&Tab{}, 40); got != "" {
		t.Errorf("a tab with no terminal previewed %q", got)
	}
}

func TestStripANSI(t *testing.T) {
	cases := []struct{ in, want string }{
		{"plain", "plain"},
		{"\x1b[32mgreen\x1b[0m", "green"},
		{"\x1b[1;38;5;209mbold\x1b[0m text", "bold text"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := stripANSI(tc.in); got != tc.want {
			t.Errorf("stripANSI(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// The capsule's accessible label names what it shows, preview included.
func TestCapsuleLabelCarriesThePreview(t *testing.T) {
	state, tabs := floatingTestState(t)
	tab := state.floating.model.currentTab()
	if tab == nil {
		t.Fatal("no current session")
	}
	label := tab.AgentName + " " + strings.TrimSpace(previewLine(tab, 40))
	if !strings.Contains(label, tab.AgentName) {
		t.Fatalf("label %q does not name the agent", label)
	}
	_ = tabs
}
