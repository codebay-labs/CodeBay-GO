package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/lsp"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// filesRPCCall is one files.* call captured at the app's daemon boundary.
type filesRPCCall struct {
	method string
	params map[string]any
}

// filesRPCCapture records the params an adapter hands to the RPC layer and
// forwards the call to a next hop (the in-process daemon or a fake).
type filesRPCCapture struct {
	mu    sync.Mutex
	calls []filesRPCCall
	next  localRPCFunc
}

func (c *filesRPCCapture) call(ctx context.Context, method string, params, out any) error {
	c.mu.Lock()
	copied := map[string]any{}
	if m, ok := params.(map[string]any); ok {
		for k, v := range m {
			copied[k] = v
		}
	}
	c.calls = append(c.calls, filesRPCCall{method: method, params: copied})
	next := c.next
	c.mu.Unlock()
	if next == nil {
		return errLocalDaemonUnavailable
	}
	return next(ctx, method, params, out)
}

func (c *filesRPCCapture) snapshot() []filesRPCCall {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]filesRPCCall, len(c.calls))
	copy(out, c.calls)
	return out
}

func (c *filesRPCCall) stringParam(t *testing.T, key string) string {
	t.Helper()
	raw, ok := c.params[key]
	if !ok {
		t.Fatalf("%s params missing %q: %v", c.method, key, c.params)
	}
	value, ok := raw.(string)
	if !ok {
		t.Fatalf("%s params[%q] = %T, want string", c.method, key, raw)
	}
	return value
}

// TestFilesForLocalProjectUsesDaemonRPC drives every fileService method for a
// local project through the in-process daemon and checks each request carries
// an explicit empty host and the execution-side directory.
func TestFilesForLocalProjectUsesDaemonRPC(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "hello.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	d := isolateDaemonData(t)
	capture := &filesRPCCapture{next: d.call}
	a := &App{projectList: []projects.Project{{ID: "p1", Name: "my-app", Path: root}}, activeProject: "p1"}
	a.localRPCFn = capture.call
	svc := a.filesFor("p1")
	ctx := context.Background()

	text, err := svc.Read(ctx, root, "hello.txt")
	if err != nil || text.Text != "hello" {
		t.Fatalf("Read = %q, %v; want hello", text.Text, err)
	}
	if _, ok := svc.(daemonFiles); !ok {
		t.Fatalf("filesFor = %T, want daemonFiles", svc)
	}

	b64, err := svc.ReadBase64(ctx, root, "hello.txt")
	if err != nil || b64 != "aGVsbG8=" {
		t.Fatalf("ReadBase64 = %q, %v; want aGVsbG8=", b64, err)
	}

	entries, err := svc.ListDir(ctx, root, "")
	if err != nil || len(entries) == 0 || entries[0].Name != "hello.txt" {
		t.Fatalf("ListDir = %v, %v; want hello.txt", entries, err)
	}

	tree, err := svc.List(ctx, root)
	if err != nil || len(tree.Paths) == 0 {
		t.Fatalf("List = %v, %v; want at least hello.txt", tree, err)
	}

	matches, err := svc.Search(ctx, root, "hello", nil)
	if err != nil || len(matches.Name) == 0 {
		t.Fatalf("Search = %v, %v; want a name match", matches, err)
	}

	info, err := svc.Stat(ctx, root, "hello.txt")
	if err != nil || info.Name != "hello.txt" || info.Dir {
		t.Fatalf("Stat = %+v, %v; want hello.txt file", info, err)
	}

	if err := svc.Write(ctx, root, "new.txt", "fresh"); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if err := svc.Mkdir(ctx, root, "sub"); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}
	if err := svc.Copy(ctx, root, "hello.txt", "copy.txt"); err != nil {
		t.Fatalf("Copy: %v", err)
	}
	if err := svc.Rename(ctx, root, "copy.txt", "moved.txt"); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if err := svc.Remove(ctx, root, "moved.txt"); err != nil {
		t.Fatalf("Remove: %v", err)
	}

	calls := capture.snapshot()
	if len(calls) != 11 {
		t.Fatalf("captured %d calls, want 11", len(calls))
	}
	for i := range calls {
		call := &calls[i]
		if host := call.stringParam(t, "host"); host != "" {
			t.Errorf("%s host = %q, want empty for a local project", call.method, host)
		}
		if dir := call.stringParam(t, "directory"); dir != root {
			t.Errorf("%s directory = %q, want %q", call.method, dir, root)
		}
	}
}

// TestFilesForRemoteProjectCarriesHost proves remote projects name their host
// in every files.* request while keeping the execution-side project path.
func TestFilesForRemoteProjectCarriesHost(t *testing.T) {
	root := "/work/my-app"
	capture := &filesRPCCapture{next: func(_ context.Context, _ string, _ any, out any) error {
		if text, ok := out.(*files.Text); ok {
			*text = files.Text{Path: "cmd/main.go", Text: "package main"}
		}
		return nil
	}}
	a := &App{projectList: []projects.Project{{ID: "p2", Name: "remote-app", Path: root, Remote: "dev-server"}}}
	a.localRPCFn = capture.call

	text, err := a.filesFor("p2").Read(context.Background(), root, "cmd/main.go")
	if err != nil || text.Text != "package main" {
		t.Fatalf("Read = %q, %v; want package main", text.Text, err)
	}
	if err := a.filesFor("p2").Write(context.Background(), root, "cmd/main.go", "package main\n"); err != nil {
		t.Fatalf("Write: %v", err)
	}

	calls := capture.snapshot()
	if len(calls) != 2 {
		t.Fatalf("captured %d calls, want 2", len(calls))
	}
	for i := range calls {
		call := &calls[i]
		if host := call.stringParam(t, "host"); host != "dev-server" {
			t.Errorf("%s host = %q, want dev-server", call.method, host)
		}
		if dir := call.stringParam(t, "directory"); dir != root {
			t.Errorf("%s directory = %q, want %q", call.method, dir, root)
		}
		if path := call.stringParam(t, "path"); path != "cmd/main.go" {
			t.Errorf("%s path = %q, want cmd/main.go", call.method, path)
		}
	}
}

// TestFilesRPCNotFoundMapsToErrNotFound checks that the daemon's not_found code
// keeps the files.ErrNotFound contract callers rely on.
func TestFilesRPCNotFoundMapsToErrNotFound(t *testing.T) {
	root := t.TempDir()
	isolateDaemonData(t)
	a := &App{projectList: []projects.Project{{ID: "p1", Name: "my-app", Path: root}}}
	wireTestRPC(t, a)
	svc := a.filesFor("p1")
	ctx := context.Background()

	if _, err := svc.Stat(ctx, root, "missing.txt"); !errors.Is(err, files.ErrNotFound) {
		t.Errorf("Stat missing err = %v, want files.ErrNotFound", err)
	}
	if err := svc.Copy(ctx, root, "missing.txt", "copy.txt"); !errors.Is(err, files.ErrNotFound) {
		t.Errorf("Copy missing err = %v, want files.ErrNotFound", err)
	}
}

// TestFilesFailClosedWithoutDaemon proves an unreachable daemon never falls
// back to reading this machine's disk, and unknown projects fail before any
// RPC or filesystem touch.
func TestFilesFailClosedWithoutDaemon(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "hello.txt"), []byte("local-only"), 0o644); err != nil {
		t.Fatal(err)
	}
	calls := 0
	a := &App{
		projectList: []projects.Project{{ID: "p1", Name: "my-app", Path: root}},
		localRPCFn: func(context.Context, string, any, any) error {
			calls++
			return errLocalDaemonUnavailable
		},
	}
	ctx := context.Background()

	text, err := a.filesFor("p1").Read(ctx, root, "hello.txt")
	if !errors.Is(err, errLocalDaemonUnavailable) {
		t.Fatalf("Read without daemon err = %v, want %v", err, errLocalDaemonUnavailable)
	}
	if text.Text != "" {
		t.Fatalf("Read without daemon returned local text %q", text.Text)
	}
	if calls != 1 {
		t.Fatalf("daemon calls = %d, want 1", calls)
	}

	before := calls
	if _, err := a.filesFor("missing").Read(ctx, root, "hello.txt"); !errors.Is(err, errProjectUnavailable) {
		t.Fatalf("unknown project Read err = %v, want %v", err, errProjectUnavailable)
	}
	if err := a.filesFor("missing").Write(ctx, root, "hello.txt", "overwritten"); !errors.Is(err, errProjectUnavailable) {
		t.Fatalf("unknown project Write err = %v, want %v", err, errProjectUnavailable)
	}
	if calls != before {
		t.Fatalf("unknown project issued %d daemon calls, want none", calls-before)
	}
	raw, err := os.ReadFile(filepath.Join(root, "hello.txt"))
	if err != nil || string(raw) != "local-only" {
		t.Fatalf("local file after failed writes = %q, %v; want untouched", raw, err)
	}
}

// TestReadExternalTextUsesLocalDaemonRPC covers the outside-project reader
// path: the daemon is rooted at the file's own folder and the returned text
// keeps the original absolute path.
func TestReadExternalTextUsesLocalDaemonRPC(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(path, []byte("one\ntwo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	d := isolateDaemonData(t)
	capture := &filesRPCCapture{next: d.call}
	a := &App{localRPCFn: capture.call}

	text, err := a.readExternalText(context.Background(), path)
	if err != nil || text.Path != path || text.Text != "one\ntwo\n" || text.Binary {
		t.Fatalf("readExternalText = %+v, %v", text, err)
	}
	calls := capture.snapshot()
	if len(calls) != 1 {
		t.Fatalf("captured %d calls, want 1", len(calls))
	}
	call := &calls[0]
	if call.method != protocol.MethodFilesRead {
		t.Errorf("method = %q, want %q", call.method, protocol.MethodFilesRead)
	}
	if host := call.stringParam(t, "host"); host != "" {
		t.Errorf("host = %q, want empty", host)
	}
	if got := call.stringParam(t, "directory"); got != dir {
		t.Errorf("directory = %q, want %q", got, dir)
	}
	if got := call.stringParam(t, "path"); got != "notes.txt" {
		t.Errorf("path = %q, want notes.txt", got)
	}
	if got, _ := call.params["base64"].(bool); !got {
		t.Errorf("base64 = %v, want true", call.params["base64"])
	}
}

// TestApplyWorkspaceEditWritesThroughDaemonRPC covers the rename/quick-fix
// path: closed project files are read and written by the daemon rather than
// through local os.* calls.
func TestApplyWorkspaceEditWritesThroughDaemonRPC(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "helper.go")
	original := "package p\n\nfunc oldName() {}\n"
	if err := os.WriteFile(path, []byte(original), 0o640); err != nil {
		t.Fatal(err)
	}
	d := isolateDaemonData(t)
	capture := &filesRPCCapture{next: d.call}
	a := &App{projectList: []projects.Project{{ID: "p1", Name: "my-app", Path: root}}}
	a.localRPCFn = capture.call

	edit := lsp.WorkspaceEdit{Changes: map[string][]lsp.TextEdit{
		lsp.DocumentURI(path): {{
			Range: lsp.Range{
				Start: lsp.Position{Line: 2, Character: 5},
				End:   lsp.Position{Line: 2, Character: 12},
			},
			NewText: "newName",
		}},
	}}
	done := make(chan error, 1)
	a.applyWorkspaceEdit(edit, func(count int, err error) {
		if err == nil && count != 1 {
			err = errors.New("unexpected edit count")
		}
		done <- err
	})
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("applyWorkspaceEdit: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("applyWorkspaceEdit never finished")
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(raw), "package p\n\nfunc newName() {}\n"; got != want {
		t.Fatalf("file after edit = %q, want %q", got, want)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o640 {
		t.Errorf("mode after edit = %o, want 640", info.Mode().Perm())
	}

	calls := capture.snapshot()
	if len(calls) != 2 {
		t.Fatalf("captured %d calls, want read+write", len(calls))
	}
	if calls[0].method != protocol.MethodFilesRead || calls[1].method != protocol.MethodFilesWrite {
		t.Fatalf("methods = [%s %s], want files.read files.write", calls[0].method, calls[1].method)
	}
	for i := range calls {
		call := &calls[i]
		if host := call.stringParam(t, "host"); host != "" {
			t.Errorf("%s host = %q, want empty", call.method, host)
		}
		if dir := call.stringParam(t, "directory"); dir != root {
			t.Errorf("%s directory = %q, want %q", call.method, dir, root)
		}
		if got := call.stringParam(t, "path"); got != "helper.go" {
			t.Errorf("%s path = %q, want helper.go", call.method, got)
		}
	}
	if got, _ := calls[1].params["text"].(string); got != "package p\n\nfunc newName() {}\n" {
		t.Errorf("write text = %q, want edited content", got)
	}
}

// TestApplyWorkspaceEditRejectsOutsideProject checks that a rename never
// reaches files outside the active project and leaves them untouched.
func TestApplyWorkspaceEditRejectsOutsideProject(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	path := filepath.Join(outside, "helper.go")
	const original = "package p\n\nfunc oldName() {}\n"
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	calls := 0
	a := &App{
		projectList:   []projects.Project{{ID: "p1", Name: "my-app", Path: root}},
		activeProject: "p1",
		localRPCFn: func(context.Context, string, any, any) error {
			calls++
			return nil
		},
	}
	edit := lsp.WorkspaceEdit{Changes: map[string][]lsp.TextEdit{
		lsp.DocumentURI(path): {{
			Range: lsp.Range{
				Start: lsp.Position{Line: 2, Character: 5},
				End:   lsp.Position{Line: 2, Character: 12},
			},
			NewText: "newName",
		}},
	}}
	var gotErr error
	done := make(chan struct{})
	a.applyWorkspaceEdit(edit, func(_ int, err error) {
		gotErr = err
		close(done)
	})
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("applyWorkspaceEdit never finished")
	}
	if gotErr == nil {
		t.Fatal("applyWorkspaceEdit = nil error, want outside-project rejection")
	}
	if calls != 0 {
		t.Fatalf("daemon calls = %d, want none for a rejected target", calls)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != original {
		t.Fatalf("outside file after rejected edit = %q, want untouched", raw)
	}
}

// TestUsageLinesReadsThroughDaemonRPC covers the references popup's usage text:
// places inside the project use the project's file service and outside places
// use the local daemon rooted at their own directory.
func TestUsageLinesReadsThroughDaemonRPC(t *testing.T) {
	root := t.TempDir()
	projectFile := filepath.Join(root, "main.go")
	if err := os.WriteFile(projectFile, []byte("package p\n\nfunc target() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "lib.go")
	if err := os.WriteFile(outsideFile, []byte("target()\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	d := isolateDaemonData(t)
	capture := &filesRPCCapture{next: d.call}
	project := projects.Project{ID: "p1", Name: "my-app", Path: root}
	a := &App{projectList: []projects.Project{project}, activeProject: "p1"}
	a.localRPCFn = capture.call

	usages := []readerUsage{
		{Path: projectFile, Line: 3, Column: 6},
		{Path: outsideFile, Line: 1, Column: 1},
	}
	a.usageLines(context.Background(), usages, "target", a.filesForProject(project), root)

	if usages[0].File != "main.go" || usages[0].Before != "func " || usages[0].Match != "target" || usages[0].After != "() {}" {
		t.Errorf("project usage = %+v, want split around target", usages[0])
	}
	if usages[1].File != "lib.go" || usages[1].Before != "" || usages[1].Match != "target" || usages[1].After != "()" {
		t.Errorf("outside usage = %+v, want split around target", usages[1])
	}

	calls := capture.snapshot()
	if len(calls) != 2 {
		t.Fatalf("captured %d calls, want 2", len(calls))
	}
	want := []struct{ dir, path string }{
		{root, "main.go"},
		{outsideDir, "lib.go"},
	}
	for i, w := range want {
		call := &calls[i]
		if call.method != protocol.MethodFilesRead {
			t.Errorf("call %d method = %q, want %q", i, call.method, protocol.MethodFilesRead)
		}
		if host := call.stringParam(t, "host"); host != "" {
			t.Errorf("call %d host = %q, want empty", i, host)
		}
		if got := call.stringParam(t, "directory"); got != w.dir {
			t.Errorf("call %d directory = %q, want %q", i, got, w.dir)
		}
		if got := call.stringParam(t, "path"); got != w.path {
			t.Errorf("call %d path = %q, want %q", i, got, w.path)
		}
	}
}

// TestPreviewMarkdownImageUsesDaemonRPC covers the markdown preview image
// path: relative images load off-frame through files.read base64 rather than a
// direct local os.ReadFile.
func TestPreviewMarkdownImageUsesDaemonRPC(t *testing.T) {
	root := t.TempDir()
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "pic.png"), picture.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	d := isolateDaemonData(t)
	capture := &filesRPCCapture{next: d.call}
	a := &App{
		projectList:   []projects.Project{{ID: "p1", Name: "my-app", Path: root}},
		activeProject: "p1",
		previewPath:   "README.md",
	}
	a.localRPCFn = capture.call

	var firstErr error
	a.post(func() {
		_, firstErr = a.loadPreviewImageForMarkdown("pic.png")
	})
	if firstErr != nil {
		t.Fatalf("loadPreviewImageForMarkdown: %v", firstErr)
	}

	var loaded bool
	var loadErr error
	waitFor(t, func() bool {
		a.post(func() {
			_, loaded = a.mdImages["pic.png"]
			loadErr = a.mdImageErr["pic.png"]
		})
		return loaded || loadErr != nil
	}, "markdown image never loaded")
	if loadErr != nil {
		t.Fatalf("markdown image load error: %v", loadErr)
	}
	if !loaded {
		t.Fatal("markdown image was not cached")
	}

	calls := capture.snapshot()
	if len(calls) != 1 {
		t.Fatalf("captured %d calls, want 1", len(calls))
	}
	call := &calls[0]
	if call.method != protocol.MethodFilesRead {
		t.Errorf("method = %q, want %q", call.method, protocol.MethodFilesRead)
	}
	if host := call.stringParam(t, "host"); host != "" {
		t.Errorf("host = %q, want empty", host)
	}
	if dir := call.stringParam(t, "directory"); dir != root {
		t.Errorf("directory = %q, want %q", dir, root)
	}
	if got := call.stringParam(t, "path"); got != "pic.png" {
		t.Errorf("path = %q, want pic.png", got)
	}
	if got, _ := call.params["base64"].(bool); !got {
		t.Errorf("base64 = %v, want true", call.params["base64"])
	}
}

// TestReadProjectImageFallsBackToBoundedPreview: a picture too large for one
// RPC frame still opens via the daemon's bounded preview, never local disk.
func TestReadProjectImageFallsBackToBoundedPreview(t *testing.T) {
	root := t.TempDir()
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	var calls []string
	a := &App{}
	a.localRPCFn = func(_ context.Context, method string, params, out any) error {
		calls = append(calls, method)
		if method == protocol.MethodFilesRead {
			return protocol.Errorf(protocol.CodePayloadTooLarge, "frame limit")
		}
		if method != protocol.MethodFilesPreview {
			return protocol.Errorf(protocol.CodeMethodNotFound, "unexpected %s", method)
		}
		preview, ok := out.(*files.Preview)
		if !ok {
			return protocol.Errorf(protocol.CodeInternal, "unexpected out %T", out)
		}
		*preview = files.Preview{Kind: "image", Data: base64.StdEncoding.EncodeToString(picture.Bytes())}
		return nil
	}
	p := projects.Project{ID: "p1", Name: "my-app", Path: root}
	data, err := a.readProjectImage(p, "pic.png")
	if err != nil {
		t.Fatalf("readProjectImage: %v", err)
	}
	if !bytes.Equal(data, picture.Bytes()) {
		t.Fatal("preview image bytes were not returned")
	}
	if len(calls) != 2 || calls[0] != protocol.MethodFilesRead || calls[1] != protocol.MethodFilesPreview {
		t.Fatalf("calls = %v, want read then preview", calls)
	}
}

// TestReadProjectImageAtUsesWorkspaceDirectory covers Agent tabs whose
// workspace is a worktree or subdirectory of the project: the image read is
// rooted at the workspace, not at the project root.
func TestReadProjectImageAtUsesWorkspaceDirectory(t *testing.T) {
	workspace := "/work/my-app/.worktrees/feature"
	var calls []filesRPCCall
	a := &App{}
	a.localRPCFn = func(_ context.Context, method string, params, out any) error {
		copied := map[string]any{}
		if m, ok := params.(map[string]any); ok {
			for k, v := range m {
				copied[k] = v
			}
		}
		calls = append(calls, filesRPCCall{method: method, params: copied})
		if text, ok := out.(*files.Text); ok {
			*text = files.Text{Data: base64.StdEncoding.EncodeToString([]byte("png-bytes"))}
		}
		return nil
	}
	p := projects.Project{ID: "p1", Name: "my-app", Path: "/work/my-app"}
	data, err := a.readProjectImageAt(p, workspace, "assets/pic.png")
	if err != nil {
		t.Fatalf("readProjectImageAt: %v", err)
	}
	if string(data) != "png-bytes" {
		t.Fatalf("data = %q, want png-bytes", data)
	}
	if len(calls) != 1 {
		t.Fatalf("captured %d calls, want 1", len(calls))
	}
	if host := calls[0].stringParam(t, "host"); host != "" {
		t.Errorf("host = %q, want empty", host)
	}
	if dir := calls[0].stringParam(t, "directory"); dir != workspace {
		t.Errorf("directory = %q, want %q", dir, workspace)
	}
	if path := calls[0].stringParam(t, "path"); path != "assets/pic.png" {
		t.Errorf("path = %q, want assets/pic.png", path)
	}
}
