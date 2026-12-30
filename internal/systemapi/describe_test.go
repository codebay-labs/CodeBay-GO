package systemapi

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/rpc"
)

func TestDescribeLocalCallerNegotiation(t *testing.T) {
	instanceID := "0123456789abcdef0123456789abcdef"
	svc := NewWithInstance(rpc.NewRegistry(), rpc.NewHub(), 2, instanceID)
	ctx := protocol.WithCaller(context.Background(), &protocol.CallerContext{Kind: protocol.CallerLocalIPC})
	got, err := svc.Describe(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	result := got.(protocol.DescribeResult)
	if result.InstanceID != instanceID {
		t.Fatalf("instance_id = %q, want %q", result.InstanceID, instanceID)
	}
	if result.ProtocolVersion != protocol.ControlProtocolVersion || result.SchemaVersion != protocol.ContractSchemaVersion {
		t.Fatalf("negotiation = protocol %d schema %q", result.ProtocolVersion, result.SchemaVersion)
	}
	if result.MaxFrameBytes != protocol.MaxFrameBytes || result.MinSupportedClient != protocol.MinSupportedClient {
		t.Fatalf("limits = %d / %q", result.MaxFrameBytes, result.MinSupportedClient)
	}
	if !reflect.DeepEqual(result.GrantedScopes, []string{protocol.ScopeLocalAdmin}) {
		t.Fatalf("local granted_scopes = %v, want [local-admin]", result.GrantedScopes)
	}
}

func TestDescribePairedCallerUsesAuthoritativeScopes(t *testing.T) {
	reg := rpc.NewRegistry()
	hub := rpc.NewHub()
	svc := NewWithInstance(reg, hub, 2, "instance-a")
	validator := func(deviceID string) (rpc.DeviceSnapshot, bool) {
		if deviceID != "dev-1" {
			return rpc.DeviceSnapshot{}, false
		}
		return rpc.DeviceSnapshot{
			DeviceID: "dev-1",
			Scopes:   []string{protocol.ScopeChatRead, protocol.ScopeRuntimeRead},
			ScopeRev: 7,
			Paired:   true,
		}, true
	}
	reg.RegisterWithMeta(protocol.MethodDaemonDescribe, rpc.PublicMeta(true), svc.Describe)
	reg.Use(rpc.AuthMiddleware(reg, validator))

	// A paired client claiming local-admin in its request context must only see
	// the scopes resolved from authoritative storage.
	ctx := protocol.WithCaller(context.Background(), &protocol.CallerContext{
		Kind:     protocol.CallerPairedDevice,
		DeviceID: "dev-1",
		Scopes:   []string{protocol.ScopeLocalAdmin, protocol.ScopeTerminalUse},
		ScopeRev: 7,
	})
	raw, err := json.Marshal(map[string]any{"id": "1", "method": protocol.MethodDaemonDescribe})
	if err != nil {
		t.Fatal(err)
	}
	out := reg.Handle(ctx, raw)
	var resp struct {
		Result protocol.DescribeResult `json:"result"`
		Error  *protocol.Error         `json:"error"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Error != nil {
		t.Fatalf("describe failed: %+v", resp.Error)
	}
	if resp.Result.InstanceID != "instance-a" {
		t.Fatalf("instance_id = %q, want instance-a", resp.Result.InstanceID)
	}
	want := []string{protocol.ScopeChatRead, protocol.ScopeRuntimeRead}
	if !reflect.DeepEqual(resp.Result.GrantedScopes, want) {
		t.Fatalf("granted_scopes = %v, want authoritative %v", resp.Result.GrantedScopes, want)
	}
}

func TestDescribeCatalogIncludesScopeRevokedAndChannelMCP(t *testing.T) {
	svc := newService()
	got, err := svc.Describe(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	events := got.(protocol.DescribeResult).Events
	want := map[string]bool{protocol.EventAuthScopeRevoked: false, protocol.EventChannelMCP: false}
	for _, event := range events {
		if _, ok := want[event]; ok {
			want[event] = true
		}
	}
	for event, found := range want {
		if !found {
			t.Fatalf("describe event catalog missing %q", event)
		}
	}
}
