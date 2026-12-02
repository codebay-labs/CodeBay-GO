package app

import "testing"

func TestAgentRelPath(t *testing.T) {
	root := "/Users/wu/xiaoduo/01.workspace/ecrobot"
	cases := []struct {
		path     string
		want     string
		external bool
	}{
		{root + "/message-receiver/docs/guide.md", "message-receiver/docs/guide.md", false},
		{root + "/CLAUDE.md", "CLAUDE.md", false},
		{"message-receiver/docs/guide.md", "message-receiver/docs/guide.md", false},
		{"/etc/passwd", "/etc/passwd", true},
		{root + "/../../elsewhere/x.go", "/Users/wu/xiaoduo/01.workspace/ecrobot/../../elsewhere/x.go", true},
		{"../outside.go", "../outside.go", true},
	}
	for _, c := range cases {
		got, ext := agentRelPath(root, c.path)
		if ext != c.external {
			t.Fatalf("%q: external=%v want %v", c.path, ext, c.external)
		}
		if !ext && got != c.want {
			t.Fatalf("%q: got %q want %q", c.path, got, c.want)
		}
	}
}
