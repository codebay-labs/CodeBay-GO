package files

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/pkg/sftp"
)

// Real protocol packets over net.Pipe: no SSH host, shell, or network access.
type gatedSFTPServerConn struct {
	net.Conn
	block   atomic.Bool
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (c *gatedSFTPServerConn) Write(p []byte) (int, error) {
	if c.block.Load() {
		c.once.Do(func() { close(c.started) })
		<-c.release
	}
	return c.Conn.Write(p)
}

func remoteFixture(t *testing.T) (*RemoteService, *gatedSFTPServerConn) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX remote fixture uses host POSIX paths")
	}
	local, remote := net.Pipe()
	gated := &gatedSFTPServerConn{Conn: remote, started: make(chan struct{}), release: make(chan struct{})}
	server, err := sftp.NewServer(gated, sftp.ReadOnly())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); _ = server.Serve() }()
	client, err := sftp.NewClientPipe(local, local, sftp.MaxConcurrentRequestsPerFile(4))
	if err != nil {
		close(gated.release)
		_ = local.Close()
		_ = remote.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		close(gated.release)
		_ = local.Close()
		_ = remote.Close()
		_ = client.Close()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("SFTP fixture server did not exit")
		}
	})
	return NewRemote(client), gated
}

func rpcRead(s *RemoteService, ctx context.Context, method string, args any) (any, error) {
	raw, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	return s.ReadRPC(ctx, method, raw)
}

func rpcCode(t *testing.T, err error, code string) {
	t.Helper()
	var pe *protocol.Error
	if !errors.As(err, &pe) || pe.Code != code {
		t.Fatalf("got %v, wanted RPC code %s", err, code)
	}
}

func TestRemoteSFTPReadParityAndJail(t *testing.T) {
	s, _ := remoteFixture(t)
	ctx := context.Background()
	root := t.TempDir()
	outside := t.TempDir()
	write(t, filepath.Join(root, "src", "main.go"), "package main\n")
	write(t, filepath.Join(root, ".git", "config"), "internal")
	write(t, filepath.Join(root, ".hidden"), "visible")
	write(t, filepath.Join(outside, "secret"), "outside")
	if err := os.Symlink("src", filepath.Join(root, "inside")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("loop", filepath.Join(root, "loop")); err != nil {
		t.Fatal(err)
	}
	list, err := rpcRead(s, ctx, protocol.MethodFilesListDir, map[string]string{"directory": root})
	if err != nil {
		t.Fatal(err)
	}
	want := []Entry{{Name: ".hidden"}, {Name: "escape"}, {Name: "inside", Dir: true}, {Name: "loop"}, {Name: "src", Dir: true}}
	if !reflect.DeepEqual(list, want) {
		t.Fatalf("list got %#v want %#v", list, want)
	}
	readPath := func(p string) (any, error) {
		return rpcRead(s, ctx, protocol.MethodFilesRead, map[string]string{"directory": root, "path": p})
	}
	value, err := readPath("inside/main.go")
	if err != nil {
		t.Fatal(err)
	}
	if value.(Text).Text != "package main\n" || value.(Text).Path != "inside/main.go" || value.(Text).ModTime == 0 {
		t.Fatalf("unexpected text metadata: %#v", value)
	}
	value, err = rpcRead(s, ctx, protocol.MethodFilesStat, map[string]string{"directory": root, "path": "src/main.go"})
	if err != nil || value.(Info).Size != int64(len("package main\n")) {
		t.Fatalf("unexpected stat %#v %v", value, err)
	}
	for _, p := range []string{"../secret", "src/../src/main.go", "escape/secret", filepath.Join(outside, "secret"), "loop"} {
		_, err := readPath(p)
		rpcCode(t, err, protocol.CodeInvalidParams)
	}
	_, err = readPath("missing")
	rpcCode(t, err, protocol.CodeNotFound)
	_, err = rpcRead(s, ctx, protocol.MethodFilesWrite, map[string]string{"directory": root, "path": "src/main.go", "text": "mutated"})
	rpcCode(t, err, protocol.CodeInvalidParams)
	value, err = readPath("src/main.go")
	if err != nil || value.(Text).Text != "package main\n" {
		t.Fatal("read-only adapter modified fixture")
	}
}

func TestRemoteSFTPPreviewAndPayloadLimit(t *testing.T) {
	s, _ := remoteFixture(t)
	ctx := context.Background()
	root := t.TempDir()
	write(t, filepath.Join(root, "main.txt"), strings.Repeat("example line\n", 800))
	var imageBytes bytes.Buffer
	if err := png.Encode(&imageBytes, image.NewRGBA(image.Rect(0, 0, 32, 48))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "image.png"), imageBytes.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	preview := func(p string, offset int) (Preview, error) {
		value, err := rpcRead(s, ctx, protocol.MethodFilesPreview, PreviewRequest{Roots: []string{root}, Path: p, Offset: offset})
		if err != nil {
			return Preview{}, err
		}
		return value.(Preview), nil
	}
	text, err := preview(filepath.Join(root, "main.txt"), 301)
	if err != nil || text.Kind != "text" || text.StartLine != 301 || !text.HasMore || text.NextOffset <= 301 {
		t.Fatalf("unexpected text preview %#v %v", text, err)
	}
	img, err := preview("image.png", 0)
	if err != nil || img.Kind != "image" || img.Width != 32 || img.Height != 48 || img.Data != base64.StdEncoding.EncodeToString(imageBytes.Bytes()) {
		t.Fatalf("unexpected image preview %#v %v", img, err)
	}
	value, err := rpcRead(s, ctx, protocol.MethodFilesRead, map[string]any{"directory": root, "path": "image.png", "base64": true})
	if err != nil || value.(Text).Data != img.Data {
		t.Fatalf("base64 mismatch %#v %v", value, err)
	}
	f, err := os.Create(filepath.Join(root, "large.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if err = f.Truncate(MaxAttachmentBytes + 1); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	_, err = rpcRead(s, ctx, protocol.MethodFilesRead, map[string]any{"directory": root, "path": "large.bin", "base64": true})
	rpcCode(t, err, protocol.CodePayloadTooLarge)
	// Preview and stat never traverse to an outside symlink.
	outside := t.TempDir()
	write(t, filepath.Join(outside, "private.txt"), "not in project")
	if err := os.Symlink(filepath.Join(outside, "private.txt"), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	_, err = preview("link", 0)
	rpcCode(t, err, protocol.CodeInvalidParams)
	_, err = rpcRead(s, ctx, protocol.MethodFilesStat, map[string]string{"directory": root, "path": "link"})
	rpcCode(t, err, protocol.CodeInvalidParams)
}

func TestRemoteSFTPCancelBlockedResponse(t *testing.T) {
	s, gated := remoteFixture(t)
	root := t.TempDir()
	gated.block.Store(true)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := rpcRead(s, ctx, protocol.MethodFilesListDir, map[string]string{"directory": root})
		done <- err
	}()
	select {
	case <-gated.started:
	case <-time.After(time.Second):
		t.Fatal("SFTP operation did not reach blocked response")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v wanted cancellation", err)
		}
	case <-time.After(time.Second):
		t.Fatal("canceled blocked SFTP call did not return")
	}
}
