package app

import "testing"

func TestFileIconResolution(t *testing.T) {
	cases := []struct{ name, want string }{
		{"main.go", "file_type_go"},
		{"README.md", "file_type_markdown"},
		{"package.json", "file_type_npm"},
		{"Dockerfile", "file_type_docker"},
		{"photo.PNG", "file_type_image"},
		{"no-such-file.zzz", ""},
	}
	for _, c := range cases {
		if got := fileIconResource(c.name, true); got != c.want {
			t.Errorf("fileIconResource(%q) = %q, want %q", c.name, got, c.want)
		}
	}
	if FileIcon("Makefile", false, false, true) == nil {
		t.Fatal("makefile override did not resolve")
	}
	if got := folderIconResource("node_modules", false); got == "" {
		t.Fatal("a known folder has no resource")
	}
	if FileIcon("main.go", false, false, true) == nil {
		t.Fatal("go icon did not parse")
	}
	if AgentIcon("claudeCode") == nil {
		t.Fatal("claude icon did not parse")
	}
	if AgentIcon("unknown") != nil {
		t.Fatal("unknown agent should have no icon")
	}
}
