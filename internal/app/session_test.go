package app

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

// TestShellTabPrints walks a real shell through a tab: open it, type a command,
// and wait for its output.
func TestShellTabPrints(t *testing.T) {
	sessions := NewSessions(func(fn func()) { fn() }, func() terminal.Options { return terminal.Options{} })
	tab, err := sessions.OpenShell("/tmp")
	if err != nil {
		t.Fatalf("open shell: %v", err)
	}
	defer sessions.CloseAll()

	tester := ui.NewTester(func(c *ui.Context) {
		terminal.View(c, tab.Term()).Fill()
	}, 640, 400)
	for i := 0; i < 5; i++ {
		tester.Frame()
	}

	tab.Term().Send([]byte("echo codebay-go-test\n"))
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		tester.Frame()
		if strings.Contains(tab.Term().Text(), "codebay-go-test") {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("shell never printed the marker: %q", tab.Term().Text())
}
