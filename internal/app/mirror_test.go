package app

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
)

// TestMirrorViewShowsSession proves a second view shows the session's screen
// without owning it: the authoritative terminal keeps receiving output.
func TestMirrorViewShowsSession(t *testing.T) {
	src, err := terminal.New(terminal.Options{Conn: newFrameConn(nil), ResizeByConn: true})
	if err != nil {
		t.Fatalf("session terminal: %v", err)
	}
	defer src.Close()
	src.Resize(40, 10)
	src.Feed([]byte("hello mirror\r\nsecond line\r\n"))

	tab := &Tab{ID: "tab-mirror", term: src}
	view, err := tab.Attach()
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	defer view.Close()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(view.Term().Text(), "hello mirror") {
			// The session must still own the screen after mirroring.
			if !strings.Contains(src.Text(), "second line") {
				t.Fatalf("session lost its screen: %q", src.Text())
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("mirror view never showed the session: %q", view.Term().Text())
}
