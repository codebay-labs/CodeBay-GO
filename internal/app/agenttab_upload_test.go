package app

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/projects"
)

// TestSharedMirrorAttachmentZeroCopy: a file already inside the shared mirror
// maps to its remote path without any transfer.
func TestSharedMirrorAttachmentZeroCopy(t *testing.T) {
	mirror := t.TempDir()
	if err := os.MkdirAll(filepath.Join(mirror, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(mirror, "sub", "f.txt")
	if err := os.WriteFile(local, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := &App{}
	project := projects.Project{ID: "p1", Path: "/srv/mnt", Remote: "h", Shared: true, LocalMirror: mirror}
	got, err := a.uploadAttachment(context.Background(), project, local)
	if err != nil {
		t.Fatal(err)
	}
	if got != "/srv/mnt/sub/f.txt" {
		t.Fatalf("mirror mapping = %q", got)
	}
}

// TestAgentAddFilesLocalImageOnRemoteTabRidesAsData: a Mac picture attached to
// a remote tab rides inline base64 -- it must not be fetched from the server
// nor left a Mac path the agent cannot read.
func TestAgentAddFilesLocalImageOnRemoteTabRidesAsData(t *testing.T) {
	dir := t.TempDir()
	local := filepath.Join(dir, "shot.png")
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(local, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	a := &App{projectList: []projects.Project{{ID: "p1", Path: "/srv/x", Remote: "h"}}, activeProject: "p1"}
	tab := &Tab{ProjectID: "p1"}
	a.agentAddFiles(tab, []string{local})
	waitFor(t, func() bool { return len(tab.agentAttachments) == 1 }, "picture never attached")
	att := tab.agentAttachments[0]
	if !att.IsImage || att.Data == "" {
		t.Fatalf("picture not inline: %+v", att)
	}
}

// TestAgentAddFilesRemoteFileUploadsNotMacPath: a Mac file on a remote tab must
// go through the upload, never attach a file:// path to this machine. With no
// tunnel up the upload fails loud and nothing is attached.
func TestAgentAddFilesRemoteFileUploadsNotMacPath(t *testing.T) {
	src := filepath.Join(t.TempDir(), "note.txt")
	if err := os.WriteFile(src, []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := &App{projectList: []projects.Project{{ID: "p1", Path: "/srv/x", Remote: "h"}}, activeProject: "p1"}
	tab := &Tab{ProjectID: "p1"}
	a.agentAddFiles(tab, []string{src})
	waitFor(t, func() bool { return a.status != "" }, "upload outcome never reported")
	if len(tab.agentAttachments) != 0 {
		t.Fatalf("Mac path attached to remote tab: %+v", tab.agentAttachments)
	}
	if !strings.Contains(a.status, "上传失败") {
		t.Fatalf("status = %q, want an upload failure", a.status)
	}
}
