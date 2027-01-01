package protocol

import (
	"encoding/json"
	"strings"
)

// EventChannelMCP mirrors channelmcp.Event. It is declared here so the wire
// visibility policy stays independent of the channelmcp package.
const EventChannelMCP = "agent.channelMCP"

// EventVisibility describes which callers may observe a published event.
type EventVisibility struct {
	// RequiredScope is the paired-device scope needed to observe the event.
	RequiredScope string
	// LocalOnly events are never delivered to paired devices.
	LocalOnly bool
	// DeviceScoped events are delivered only to the device named in the payload.
	DeviceScoped bool
	// Known is false for event types absent from the published catalog. Unknown
	// events fail closed for paired devices.
	Known bool
}

// EventPolicy classifies an event type according to the cross-platform contract:
//
//	channel.*                          -> chat:read
//	agent.* / session.* / cron.*       -> runtime:read
//	channelmcp.Event                   -> local only
//	auth.scope_revoked                 -> local only, or the matching device
//	unknown                            -> denied to paired devices
func EventPolicy(typ string) EventVisibility {
	switch typ {
	case EventChannelMCP:
		return EventVisibility{LocalOnly: true, Known: true}
	case EventAuthScopeRevoked:
		return EventVisibility{LocalOnly: true, DeviceScoped: true, Known: true}
	case EventQuotaChanged:
		return EventVisibility{RequiredScope: ScopeQuotaRead, Known: true}
	case EventSettingsChanged, EventProjectsChanged, EventWorkspaceChanged,
		EventTabsChanged, EventDiffnotesChanged,
		EventHostMesh, EventHostStatus, EventHostProgress, EventHostAuthRequired,
		EventHostAuthFailed, EventHostAuthResolved, EventHostAuthClosed,
		EventHostLog, EventLSPDiagnostics, EventLSPStatus, EventLSPInstall,
		EventVFSStatusChanged:
		return EventVisibility{LocalOnly: true, Known: true}
	}
	switch {
	case strings.HasPrefix(typ, "channel."):
		return EventVisibility{RequiredScope: ScopeChatRead, Known: true}
	case strings.HasPrefix(typ, "agent."),
		strings.HasPrefix(typ, "session."),
		strings.HasPrefix(typ, "cron."):
		return EventVisibility{RequiredScope: ScopeRuntimeRead, Known: true}
	}
	return EventVisibility{}
}

// EventVisibleTo reports whether caller is allowed to receive one event. Local
// IPC sees everything; loopback-token callers are trusted for regular domain
// events but local-only events stay unreachable, matching AuthMiddleware's
// LocalOnly rule; paired devices are filtered per event and fail closed on
// unknown event types.
func EventVisibleTo(caller *CallerContext, typ string, payload json.RawMessage) bool {
	if caller == nil {
		return false
	}
	switch caller.Kind {
	case CallerLocalIPC:
		return true
	case CallerOptionalToken:
		policy := EventPolicy(typ)
		return policy.Known && !policy.LocalOnly
	case CallerPairedDevice:
		// The paired-device event path is always filtered from storage-backed
		// scopes, never from request-supplied values.
	default:
		return false
	}
	policy := EventPolicy(typ)
	if !policy.Known || policy.LocalOnly && !policy.DeviceScoped {
		return false
	}
	if policy.DeviceScoped {
		if caller.DeviceID == "" {
			return false
		}
		var probe struct {
			DeviceID string `json:"device_id"`
		}
		if len(payload) == 0 || json.Unmarshal(payload, &probe) != nil {
			return false
		}
		return probe.DeviceID != "" && probe.DeviceID == caller.DeviceID
	}
	return caller.HasScope(policy.RequiredScope)
}

// GrantedScopesForCaller resolves the authoritative scope list to advertise in
// daemon.describe for caller.
func GrantedScopesForCaller(caller *CallerContext) []string {
	if caller == nil {
		return []string{}
	}
	switch caller.Kind {
	case CallerLocalIPC:
		return []string{ScopeLocalAdmin}
	case CallerPairedDevice:
		return append([]string(nil), caller.Scopes...)
	default:
		return []string{}
	}
}
