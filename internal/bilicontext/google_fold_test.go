package bilicontext

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestGoogleFoldLoaderScope(t *testing.T) {
	root := t.TempDir()
	chunks := filepath.Join(root, "dist", "chunks")
	if err := os.MkdirAll(chunks, 0755); err != nil {
		t.Fatal(err)
	}
	rt := RuntimeInfo{PkgRoot: root}
	for _, version := range []string{"0.1.219", "0.1.220"} {
		if err := os.WriteFile(filepath.Join(root, "package.json"), []byte(`{"version":"`+version+`"}`), 0600); err != nil {
			t.Fatal(err)
		}
		if version == "0.1.219" {
			if len(googleFoldArgs(rt)) > 0 {
				t.Fatal("missing kernel must be ignored")
			}
			if err := os.WriteFile(filepath.Join(chunks, googleKernel), nil, 0600); err != nil {
				t.Fatal(err)
			}
		}
		if (len(googleFoldArgs(rt)) > 0) != (version == "0.1.219") {
			t.Fatalf("unexpected loader for %s", version)
		}
	}
}

func TestGoogleFoldIntegrity(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	if major, err := probeNodeMajor(ctx, node); err != nil || major < MinNodeMajor {
		t.Skip("requires Node 22")
	}
	run := func(t *testing.T, flags []string, args ...string) {
		t.Helper()
		cmd := exec.CommandContext(ctx, node, append(append(flags, "testdata/google_fold.mjs"), args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %.1200s", err, out)
		}
	}
	run(t, nil)
	t.Run("installed", func(t *testing.T) {
		root := os.Getenv("CODEBAY_TEST_BILI_ROOT")
		if root == "" {
			t.Skip("set CODEBAY_TEST_BILI_ROOT to the installed 0.1.219 package")
		}
		flags := googleFoldArgs(RuntimeInfo{PkgRoot: root})
		if len(flags) == 0 {
			t.Fatal("missing compatibility loader")
		}
		run(t, nil, root, "baseline")
		run(t, flags, root, "protected")
	})
}
