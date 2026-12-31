package policy

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDesignArtifactsAreScopedToRealWorkspace(t *testing.T) {
	root := filepath.Join(t.TempDir(), "workspace")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".docs/shared/task/demo"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, ".docs/shared/task/demo/escape")); err != nil {
		t.Skip(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "linked-repo")); err != nil {
		t.Fatal(err)
	}
	rules := []Rule{{Deny: CapWrite, DesignOnly: true}, {Deny: CapExec, DesignOnly: true}}
	cases := []struct {
		kind, title, raw string
		paths            []string
		allowed          bool
	}{
		{"edit", "File", `{"file_path":".docs/shared/task/demo/index.html"}`, nil, true},
		{"edit", "File", `{"file_path":"sample-repo/.docs/shared/task/demo/index.html"}`, nil, true},
		{"create", "File", "", []string{"sample-repo/.docs/shared/task/demo/index.html", "sample-repo/.docs/shared/task/demo/style.css", "sample-repo/.docs/shared/task/demo/app.ts", "sample-repo/.docs/shared/task/demo/data.json"}, true},
		{"edit", "File", "", []string{filepath.Join(root, "sample-repo/.docs/shared/task/demo/index.html")}, true},
		{"edit", "File", "", []string{"sample-repo/.docs/shared/task/source/main.js"}, false},
		{"edit", "File", "", []string{"sample-repo/docs/demo/index.html"}, false},
		{"edit", "File", "", []string{".private/sample-repo/.docs/shared/task/demo/index.html"}, false},
		{"edit", "File", "", []string{"secrets/sample-repo/.docs/shared/task/demo/index.html"}, false},
		{"edit", "File", "", []string{"sample-repo/.docs/shared/task/demo/node_modules/index.js"}, false},
		{"edit", "File", "", []string{"sample-repo/.docs/shared/task/demo/.env"}, false},
		{"edit", "File", "", []string{"sample-repo/.docs/shared/task/demo/auth.json"}, false},
		{"edit", "File", "", []string{"sample-repo/.docs/shared/task/demo/AGENTS.md"}, false},
		{"edit", "File", "", []string{"linked-repo/.docs/shared/task/demo/index.html"}, false},
		{"edit", "File", "", []string{filepath.Join(outside, "sample-repo/.docs/shared/task/demo/index.html")}, false},

		{"create", "File", "", []string{filepath.Join(root, ".docs/shared/task/demo/style.css"), ".docs/shared/task/demo/app.js", ".docs/shared/task/demo/data.json", ".docs/shared/task/demo/icon.svg"}, true},
		{"edit", "File", "", []string{"docs/spec.md"}, true},
		{"edit", "File", "", []string{"README.md"}, true},
		{"edit", "File", "", []string{"src/index.html"}, false},
		{"edit", "File", "", []string{"package.json"}, false},
		{"edit", "File", "", []string{".docs/shared/task/demo/.env"}, false},
		{"edit", "File", "", []string{".docs/shared/task/demo/escape/app.js"}, false},
		{"edit", "File", "", []string{".docs/shared/task/demo/../../../../../outside.js"}, false},
		{"edit", "File", "", []string{filepath.Join(outside, ".docs/shared/task/demo/index.html")}, false},
		{"edit", "File", `{"path":"src/main.go"}`, []string{".docs/shared/task/demo/index.html"}, false},
		{"delete", "File", "", []string{".docs/shared/task/demo"}, false},
		{"delete", "File", "", []string{".docs/shared/task/demo/index.html"}, true},
		{"execute", "shell", `{"command":"python3 -c 'write()'"}`, nil, false},
		{"edit", "File", `{"command":"touch src/main.go","path":".docs/shared/task/demo/index.html"}`, nil, false},
		{"execute", "shell", `{"command":"ls -la"}`, nil, true},
		{"execute", "shell", `{"command":"cat x > .docs/shared/task/demo/index.html"}`, nil, false},
		{"read", "File", `{"path":"src/main.go"}`, nil, true},
	}
	for _, c := range cases {
		t.Run(c.kind+c.title+c.raw+joinPaths(c.paths), func(t *testing.T) {
			if got := CheckScopedTool(rules, "", root, c.title, c.kind, []byte(c.raw), c.paths, false); (got == nil) != c.allowed {
				t.Fatalf("allowed=%v, denial=%+v", c.allowed, got)
			}
		})
	}
	if got := CheckScopedTool(append([]Rule{{Deny: CapWrite, Why: "explicit"}}, rules...), "", root, "File", "edit", nil, []string{".docs/shared/task/demo/index.html"}, false); got == nil || got.Why != "explicit" {
		t.Fatalf("custom policy lost precedence: %+v", got)
	}
}
func joinPaths(paths []string) string {
	if len(paths) > 0 {
		return paths[0]
	}
	return ""
}
