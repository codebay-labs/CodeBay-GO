package app

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/acp"
)

// png1x1 is a decodable one-pixel picture for the cache check.
const png1x1 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="

// TestAgentImageRowDecodesOnce pins the hang fix: a chat picture is decoded on
// its first frame and reused afterwards, not re-decoded on every frame.
func TestAgentImageRowDecodesOnce(t *testing.T) {
	a := &App{palette: Light()}
	tab := &Tab{}
	images := []acp.Image{{Data: png1x1}}
	tester := ui.NewTester(func(c *ui.Context) {
		a.agentImageRow(c, tab, 3, 0, images)
	}, 200, 160)
	src := tab.agentImages[[2]int{3, 0}]
	if src == nil {
		t.Fatal("first frame did not cache the decoded picture")
	}
	tester.Frame()
	if tab.agentImages[[2]int{3, 0}] != src {
		t.Fatal("second frame re-decoded the picture instead of reusing the cache")
	}
}
