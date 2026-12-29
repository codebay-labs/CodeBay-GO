// Package systemapi answers the handshake: what this daemon is, what it can do,
// and which events a client may subscribe to.
package systemapi

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"time"

	codebay "github.com/codebay-labs/codebay-go"
	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/rpc"
)

// buildStamp hashes this daemon's own binary once: an upgrade replaces the file
// under the running process, so later reads could see the new bytes or a deleted
// inode. An empty stamp reads as "older than any bundle" and retires the daemon.
var buildStamp = sync.OnceValue(func() string {
	path, err := os.Executable()
	if err != nil {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256(data))
})

// BuildStamp returns the sha256 hash of the current executable.
func BuildStamp() string { return buildStamp() }

// Service answers ping, version, describe and events.subscribe.
type Service struct {
	registry  *rpc.Registry
	hub       *rpc.Hub
	version   uint8
	startedAt int64
}

func New(registry *rpc.Registry, hub *rpc.Hub, version uint8) *Service {
	return &Service{
		registry:  registry,
		hub:       hub,
		version:   version,
		startedAt: time.Now().Unix(),
	}
}

// Events is every event type this daemon publishes.
var Events = []string{
	protocol.EventSessionCreated,
	protocol.EventSessionTitle,
	protocol.EventSessionAttention,
	protocol.EventSessionExit,
	protocol.EventAgentEntry,
	protocol.EventAgentAppend,
	protocol.EventAgentSnapshot,
	protocol.EventAgentStatus,
	protocol.EventAgentRequest,
	protocol.EventAgentExit,
	protocol.EventAgentMeta,
	protocol.EventAgentChanges,
	protocol.EventAgentQueue,
	protocol.EventAgentElicit,
	protocol.EventAgentStderr,
	protocol.EventAgentPolicy,
	protocol.EventChannelEvent,
	protocol.EventChannelApproval,
	protocol.EventChannelInputClosed,
	protocol.EventChannelPolicy,
	protocol.EventCronRun,
	protocol.EventCronChanged,
	channelmcp.Event,
}

// Describe answers describe: the terminal protocol version, coarse caps, every
// method and every event. A client reads this before it draws anything.
func (s *Service) Describe(context.Context, json.RawMessage) (any, error) {
	return protocol.DescribeResult{
		Protocol:     s.version,
		Capabilities: []string{"rpc", "events", "terminal.data", "files", "git", "agents", "agent.acp", "ai", "context.engine"},
		Methods:      s.registry.Methods(),
		Events:       append([]string(nil), Events...),
		Build:        buildStamp(),
		Version:      codebay.Version,
		PID:          os.Getpid(),
		StartedAt:    s.startedAt,
	}, nil
}

// Subscribe answers events.subscribe for the calling connection. The handler
// cannot see the connection id, so the daemon wraps this call; the method here
// exists for the describe contract and tests.
func (s *Service) Subscribe(_ context.Context, raw json.RawMessage) (any, error) {
	var params protocol.SubscribeParams
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &params); err != nil {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
		}
	}
	kinds := params.Kinds
	known := map[string]bool{}
	for _, event := range Events {
		known[event] = true
	}
	for _, kind := range kinds {
		if !known[kind] {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "unknown event %q", kind)
		}
	}
	if len(kinds) == 0 {
		kinds = append([]string(nil), Events...)
	}
	return protocol.SubscribeResult{Kinds: kinds}, nil
}

// Hub gives the daemon's handler the subscription table to write into.
func (s *Service) Hub() *rpc.Hub { return s.hub }
