package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// imageFake answers files.read with a base64 payload, as the remote daemon would.
type imageFake struct{ data string }

func (f imageFake) Handle(_ string, frame ipc.Frame) ([]ipc.Frame, error) {
	if frame.Type == ipc.TypeHello {
		welcome, _ := json.Marshal(map[string]any{"version": ipc.ProtocolVersion, "epoch": 1})
		return []ipc.Frame{{Type: ipc.TypeWelcome, Payload: welcome}}, nil
	}
	if frame.Type != ipc.TypeRPC {
		return nil, nil
	}
	var req protocol.Request
	if err := json.Unmarshal(frame.Payload, &req); err != nil {
		return nil, nil
	}
	var result any = map[string]any{}
	if req.Method == protocol.MethodFilesRead {
		result = files.Text{Path: "pic.png", Binary: true, Data: f.data}
	}
	return []ipc.Frame{{Type: ipc.TypeRPC, Payload: protocol.EncodeResponse(req.ID, result, nil)}}, nil
}

// TestAgentAddFilesRemoteImageRidesAsImageBlock proves a remote picture is
// fetched over the daemon and attached as image payload, not a bare file link.
func TestAgentAddFilesRemoteImageRidesAsImageBlock(t *testing.T) {
	png := []byte{0x89, 'P', 'N', 'G', 0, 1}
	// A unix socket path has a ~104 byte ceiling; t.TempDir names this test too long.
	dir, err := os.MkdirTemp("", "cbimg")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := dir + "/d.sock"
	listener, err := ipc.Listen(socket, imageFake{data: base64.StdEncoding.EncodeToString(png)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	transport := newDaemonTransport(func(ctx context.Context) (*daemonClient, error) {
		return dialDaemon(ctx, socket)
	})
	project := projects.Project{ID: "p1", Name: "K", Path: "/srv/keban", Remote: "cc"}
	a := &App{
		projectList: []projects.Project{project},
		remotes:     map[string]*remoteBackend{"cc": {host: "cc", transport: transport}},
	}
	wireTestHostRoute(a)
	tab := &Tab{ID: "t1", ProjectID: "p1"}
	a.agentAddFiles(tab, []string{"/srv/keban/pic.png"})
	deadline := time.Now().Add(3 * time.Second)
	var atts []agentAttachment
	for len(atts) == 0 && time.Now().Before(deadline) {
		a.stateMu.Lock()
		atts = append([]agentAttachment(nil), tab.agentAttachments...)
		a.stateMu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	if len(atts) != 1 {
		t.Fatal("the remote picture never arrived as an attachment")
	}
	att := atts[0]
	if !att.IsImage || att.MimeType != "image/png" || att.Data != base64.StdEncoding.EncodeToString(png) {
		t.Fatalf("attachment = %+v, want an image block payload", att)
	}
}
