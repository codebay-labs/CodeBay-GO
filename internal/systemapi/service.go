// Package systemapi answers the handshake: what this daemon is, what it can do,
// and which events a client may subscribe to.
package systemapi

import (
	"context"
	"encoding/json"
	"os"
	"time"

	codebay "github.com/codebay-labs/codebay-go"
	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/rpc"
)

// BuildStamp returns the sha256 hash of the current executable. The
// implementation lives in the shared root package so UI clients do not need to
// import this daemon-side service package.
func BuildStamp() string { return codebay.BuildStamp() }

// Service answers ping, version, describe and events.subscribe.
type Service struct {
	registry   *rpc.Registry
	hub        *rpc.Hub
	version    uint8
	instanceID string
	startedAt  int64
}

func New(registry *rpc.Registry, hub *rpc.Hub, version uint8) *Service {
	return NewWithInstance(registry, hub, version, protocol.NewInstanceID())
}

// NewWithInstance builds the handshake service bound to the daemon's instance
// id, so daemon.describe advertises the same generation as the event envelope.
func NewWithInstance(registry *rpc.Registry, hub *rpc.Hub, version uint8, instanceID string) *Service {
	if instanceID == "" {
		instanceID = protocol.NewInstanceID()
	}
	return &Service{
		registry:   registry,
		hub:        hub,
		version:    version,
		instanceID: instanceID,
		startedAt:  time.Now().Unix(),
	}
}

// InstanceID returns the daemon process generation advertised in describe.
func (s *Service) InstanceID() string { return s.instanceID }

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
	protocol.EventAuthScopeRevoked,
	protocol.EventQuotaChanged,
	protocol.EventSettingsChanged,
	protocol.EventProjectsChanged,
	protocol.EventWorkspaceChanged,
	protocol.EventTabsChanged,
	protocol.EventDiffnotesChanged,
	protocol.EventHostStatus,
	protocol.EventHostProgress,
	protocol.EventHostAuthRequired,
	protocol.EventHostAuthFailed,
	protocol.EventHostAuthResolved,
	protocol.EventHostAuthClosed,
	protocol.EventHostLog,
	protocol.EventLSPDiagnostics,
	protocol.EventLSPStatus,
	protocol.EventLSPInstall,
	protocol.EventVFSStatusChanged,
	channelmcp.Event,
}

// Describe answers describe: the terminal protocol version, coarse caps, every
// method and every event. A client reads this before it draws anything.
func (s *Service) Describe(ctx context.Context, _ json.RawMessage) (any, error) {
	caller, _ := protocol.CallerFromContext(ctx)
	return protocol.DescribeResult{
		Protocol:           s.version,
		ProtocolVersion:    protocol.ControlProtocolVersion,
		SchemaVersion:      protocol.ContractSchemaVersion,
		InstanceID:         s.instanceID,
		Capabilities:       []string{"rpc", "events", "terminal.data", "files", "git", "agents", "agent.acp", "ai", "context.engine", "host.lifecycle.ownedClose"},
		Methods:            s.registry.Methods(),
		Events:             append([]string(nil), Events...),
		Build:              BuildStamp(),
		Version:            codebay.Version,
		PID:                os.Getpid(),
		StartedAt:          s.startedAt,
		GrantedScopes:      protocol.GrantedScopesForCaller(caller),
		MaxFrameBytes:      protocol.MaxFrameBytes,
		MinSupportedClient: protocol.MinSupportedClient,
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
