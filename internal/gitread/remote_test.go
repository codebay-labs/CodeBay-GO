package gitread

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

type scanFixture struct {
	calls  int
	failAt int
	err    error
}

func (f *scanFixture) ReadDir(ctx context.Context, p string) ([]fs.DirEntry, error) {
	f.calls++
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if f.failAt == f.calls {
		return nil, f.err
	}
	return os.ReadDir(p)
}
func (f *scanFixture) Stat(ctx context.Context, p string) (fs.FileInfo, error) { return os.Stat(p) }

func TestRemoteDiscovery58ReposOneListingPerDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX remote path fixture")
	}
	root := t.TempDir()
	for i := 0; i < 58; i++ {
		dir := filepath.Join(root, fmt.Sprintf("repo-%02d", i))
		if err := os.MkdirAll(filepath.Join(dir, ".git"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dir, "nested", ".git"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(root, "node_modules", "ignored", ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(outside, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "outside")); err != nil {
		t.Fatal(err)
	}
	fixture := &scanFixture{}
	reader := Reader{RemoteFS: fixture}
	repos, err := reader.DiscoverRemoteRepos(context.Background(), root, 3, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(repos) != 58 || fixture.calls != 59 {
		t.Fatalf("got repos=%d requests=%d, want 58 and 59", len(repos), fixture.calls)
	}
	fixture.calls = 0
	fixture.failAt = 2
	fixture.err = protocol.Errorf(protocol.CodeHostUnavailable, "fixture drop")
	repos, err = reader.DiscoverRemoteRepos(context.Background(), root, 3, nil, nil)
	if !errors.Is(err, fixture.err) || repos != nil || fixture.calls != 2 {
		t.Fatalf("failure swallowed: repos=%d err=%v calls=%d", len(repos), err, fixture.calls)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	fixture.calls = 0
	if _, err := reader.DiscoverRemoteRepos(ctx, root, 3, nil, nil); !errors.Is(err, context.Canceled) || fixture.calls != 0 {
		t.Fatalf("cancel not respected: %v calls=%d", err, fixture.calls)
	}
}
