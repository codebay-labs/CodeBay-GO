package app

import (
	"context"
	"encoding/json"
	"github.com/codebay-labs/codebay-go/internal/lsp"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"testing"
	"time"
)

func TestHostMirrorRejectsLateCallbacks(t *testing.T) {
	a := &App{}
	const host = "dev-server"
	a.applyHostStatus(host, protocol.HostStatus{Host: host, Attempt: 4, Connected: true})
	a.applyHostStatus(host, protocol.HostStatus{Host: host, Attempt: 3, Connecting: true})
	if a.remoteStates[host].connecting {
		t.Fatal("old status overwrote live connection")
	}
	send := func(kind string, attempt uint64, key string) {
		data, _ := json.Marshal(hostAuthPayload{Host: host, Attempt: attempt, ChallengeID: key})
		a.applyHostEvent(protocol.Event{Type: kind, Payload: data})
	}
	send(protocol.EventHostAuthRequired, 5, "fresh")
	send(protocol.EventHostAuthResolved, 4, "old")
	if !a.remotePasswordPrompt(host) {
		t.Fatal("old resolution closed new challenge")
	}
	a.remoteStates[host].declined = true
	a.remoteStates[host].askPassword = false
	send(protocol.EventHostAuthFailed, 5, "fresh")
	send(protocol.EventHostAuthRequired, 5, "fresh")
	if a.remotePasswordPrompt(host) {
		t.Fatal("canceled prompt reopened")
	}
}

func TestLSPDocumentFlushBeforeNavigation(t *testing.T) {
	a := &App{}
	calls := make(chan string, 4)
	a.SetLocalRPC(func(ctx context.Context, method string, params, out any) error {
		p := params.(map[string]any)
		if p["workspace"] != "/project" || p["path"] != "/project/example.go" {
			t.Errorf("bad target %v", p)
		}
		calls <- method
		if method == protocol.MethodLSPDefinition {
			out.(*protocol.LSPLocationsResult).Locations = []protocol.LSPLocation{{URI: "file:///project/example.go"}}
		}
		return nil
	})
	doc := &rpcDocument{app: a, workspace: "/project", path: "/project/example.go"}
	if err := doc.DidChange("", 2, "package example"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	result, err := doc.Definition(ctx, "", lsp.Position{})
	if err != nil || len(result) != 1 {
		t.Fatalf("definition: %v, %v", result, err)
	}
	if <-calls != protocol.MethodLSPDocumentChange || <-calls != protocol.MethodLSPDefinition {
		t.Fatal("query ran before shadow update")
	}
}
