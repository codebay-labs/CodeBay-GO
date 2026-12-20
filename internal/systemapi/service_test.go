package systemapi

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	codebay "github.com/codebay-labs/codebay-go"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/rpc"
)

func newService() *Service {
	registry := rpc.NewRegistry()
	registry.Register("ping", func(context.Context, json.RawMessage) (any, error) { return nil, nil })
	return New(registry, rpc.NewHub(), 2)
}

func TestDescribeListsMethodsAndEvents(t *testing.T) {
	got, err := newService().Describe(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	result := got.(protocol.DescribeResult)
	if result.Protocol == 0 {
		t.Fatal("protocol version not reported")
	}
	if len(result.Methods) != 1 || result.Methods[0] != "ping" {
		t.Fatalf("methods %v", result.Methods)
	}
	if len(result.Events) != len(Events) {
		t.Fatalf("events %v", result.Events)
	}
	if len(result.Build) != 64 {
		t.Fatalf("build stamp = %q, want the sha256 of this binary", result.Build)
	}
	if result.Version == "" || result.Version != codebay.Version {
		t.Fatalf("version = %q, want %q", result.Version, codebay.Version)
	}
	if result.PID != os.Getpid() {
		t.Fatalf("pid = %d, want %d", result.PID, os.Getpid())
	}
	if result.StartedAt <= 0 {
		t.Fatalf("started_at = %d, want > 0", result.StartedAt)
	}
}

func TestSubscribeDefaultsToEveryEvent(t *testing.T) {
	got, err := newService().Subscribe(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.(protocol.SubscribeResult).Kinds) != len(Events) {
		t.Fatalf("kinds %+v", got)
	}
}

func TestSubscribeRejectsUnknownEvent(t *testing.T) {
	body := json.RawMessage(`{"kinds":["nope"]}`)
	if _, err := newService().Subscribe(context.Background(), body); err == nil {
		t.Fatal("unknown event accepted")
	}
}

func TestSubscribeKeepsRequestedKinds(t *testing.T) {
	body := json.RawMessage(`{"kinds":["session.exit"]}`)
	got, err := newService().Subscribe(context.Background(), body)
	if err != nil {
		t.Fatal(err)
	}
	kinds := got.(protocol.SubscribeResult).Kinds
	if len(kinds) != 1 || kinds[0] != "session.exit" {
		t.Fatalf("kinds %v", kinds)
	}
}
