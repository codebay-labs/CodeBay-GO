package channelmcp

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/htmlbundle"
)

func TestPublishHTMLBundlePreflightAndExactLegacy(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "demo"), 0700); err != nil {
		t.Fatal(err)
	}
	raw := []byte(`<link rel="stylesheet" href="app.css"><img src="https://external.invalid/blocked">`)
	if err := os.WriteFile(filepath.Join(root, "demo", "index.html"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "demo", "app.css"), []byte("body{color:#123}"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, path, kind, wantKind string
		wantBundle                 bool
	}{
		{"automatic-entry", "demo/index.html", "", htmlbundle.Kind, true},
		{"explicit-directory", "demo", htmlbundle.Kind, htmlbundle.Kind, true},
		{"legacy-file", "demo/index.html", "file", "file", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			res := withFiles(root, Call{Name: "artifact_publish", Args: Args{Path: tc.path, Kind: tc.kind}}, func(c Call) Result {
				calls++
				if c.Args.Kind != tc.wantKind {
					t.Fatalf("kind=%s", c.Args.Kind)
				}
				if calls == 1 {
					if c.Name != "check.artifact_publish" || len(c.Data) != 0 {
						t.Fatal("preflight leaked asset bytes")
					}
					return Result{Text: "allowed"}
				}
				if tc.wantBundle {
					b, err := htmlbundle.Open(c.Data)
					if err != nil || !bytes.Equal(b.Assets["index.html"], raw) || len(b.Assets["app.css"]) == 0 {
						t.Fatalf("missing immutable assets: %v", err)
					}
				} else if !bytes.Equal(c.Data, raw) {
					t.Fatal("explicit standalone HTML changed")
				}
				return Result{Text: "published"}
			})
			if calls != 2 || res.Error != "" || !strings.Contains(res.Text, "published") {
				t.Fatalf("publication unsuccessful: %+v", res)
			}
			if tc.wantBundle && !strings.Contains(res.Text, "Preview warning:") {
				t.Fatal("external resource warning lost")
			}
		})
	}
	calls := 0
	res := withFiles(root, Call{Name: "artifact_publish", Args: Args{Kind: htmlbundle.Kind, Path: "missing.html"}}, func(c Call) Result {
		calls++
		if len(c.Data) != 0 {
			t.Fatal("preflight read file")
		}
		return Result{Error: "forbidden"}
	})
	if calls != 1 || res.Error != "forbidden" {
		t.Fatal("denied publication attempted capture")
	}
	if err := Validate(Call{Name: "artifact_publish", Args: Args{Path: "demo", Kind: htmlbundle.Kind}}); err != nil {
		t.Fatal(err)
	}
}
