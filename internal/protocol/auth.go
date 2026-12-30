package protocol

import (
	"context"
	"sort"
)

// CallerKind identifies the transport that delivered a control-plane call.
type CallerKind string

const (
	// CallerLocalIPC is the unix socket (or named pipe) owned by the current OS user.
	CallerLocalIPC CallerKind = "local-ipc"
	// CallerPairedDevice is a remote mobile/desktop client paired with this daemon.
	CallerPairedDevice CallerKind = "paired-device"
	// CallerOptionalToken is an explicitly enabled loopback TCP/WebSocket caller.
	CallerOptionalToken CallerKind = "optional-token"
)

// Mobile permission scopes. Capabilities that permanently stay on the host
// (pairing, daemon operations, credentials, local settings) are never assignable
// to paired devices.
const (
	ScopeLocalAdmin     = "local-admin"
	ScopeChatRead       = "chat:read"
	ScopeChatSend       = "chat:send"
	ScopeRuntimeRead    = "runtime:read"
	ScopeRuntimeControl = "runtime:control"
	ScopeMembersRead    = "members:read"
	ScopeMembersWrite   = "members:write"
	ScopeProfilesRead   = "profiles:read"
	ScopeProfilesWrite  = "profiles:write"
	ScopeWorkspaceRead  = "workspace:read"
	ScopeQuotaRead      = "quota:read"
	ScopeFilesRead      = "files:read"
	ScopeFilesWrite     = "files:write"
	ScopeGitRead        = "git:read"
	ScopeGitWrite       = "git:write"
	ScopeTerminalUse    = "terminal:use"
)

// allScopes is the closed catalog of scopes the daemon understands.
var allScopes = map[string]struct{}{
	ScopeLocalAdmin:     {},
	ScopeChatRead:       {},
	ScopeChatSend:       {},
	ScopeRuntimeRead:    {},
	ScopeRuntimeControl: {},
	ScopeMembersRead:    {},
	ScopeMembersWrite:   {},
	ScopeProfilesRead:   {},
	ScopeProfilesWrite:  {},
	ScopeWorkspaceRead:  {},
	ScopeQuotaRead:      {},
	ScopeFilesRead:      {},
	ScopeFilesWrite:     {},
	ScopeGitRead:        {},
	ScopeGitWrite:       {},
	ScopeTerminalUse:    {},
}

// defaultMobileScopes are open to every paired device without individual
// approval: chatting plus read-only runtime/member/profile/workspace/quota views.
var defaultMobileScopes = []string{
	ScopeChatRead,
	ScopeChatSend,
	ScopeRuntimeRead,
	ScopeMembersRead,
	ScopeProfilesRead,
	ScopeWorkspaceRead,
	ScopeQuotaRead,
}

// CallerContext is the authenticated identity attached to a request context.
// Handlers must treat it as an immutable snapshot: never mutate Scopes in place.
type CallerContext struct {
	Kind      CallerKind `json:"kind"`
	DeviceID  string     `json:"device_id,omitempty"`
	Scopes    []string   `json:"scopes,omitempty"`
	ScopeRev  uint64     `json:"scope_rev,omitempty"`
	Transport string     `json:"transport,omitempty"`
}

type callerContextKey struct{}

// WithCaller returns a child context carrying a defensive copy of caller.
func WithCaller(ctx context.Context, caller *CallerContext) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, callerContextKey{}, caller.Clone())
}

// CallerFromContext extracts the caller snapshot, if any.
func CallerFromContext(ctx context.Context) (*CallerContext, bool) {
	if ctx == nil {
		return nil, false
	}
	caller, ok := ctx.Value(callerContextKey{}).(*CallerContext)
	if !ok || caller == nil {
		return nil, false
	}
	return caller.Clone(), true
}

// Clone returns a deep copy so context snapshots cannot be mutated by callers.
func (c *CallerContext) Clone() *CallerContext {
	if c == nil {
		return nil
	}
	out := &CallerContext{Kind: c.Kind, DeviceID: c.DeviceID, ScopeRev: c.ScopeRev, Transport: c.Transport}
	if len(c.Scopes) > 0 {
		out.Scopes = append([]string(nil), c.Scopes...)
	}
	return out
}

// HasScope reports whether the caller holds scope.
func (c *CallerContext) HasScope(scope string) bool {
	if c == nil {
		return false
	}
	for _, s := range c.Scopes {
		if s == scope {
			return true
		}
	}
	return false
}

// MissingScopes returns the scopes required by the caller that are not held.
func (c *CallerContext) MissingScopes(required []string) []string {
	var missing []string
	for _, scope := range required {
		if !c.HasScope(scope) {
			missing = append(missing, scope)
		}
	}
	return missing
}

// IsRestricted reports whether the caller is a paired device whose permissions
// must be enforced on both RPC and chat-triggered execution paths.
func (c *CallerContext) IsRestricted() bool {
	return c != nil && c.Kind == CallerPairedDevice
}

// DefaultMobileScopes returns the seven scopes granted to paired devices by default.
func DefaultMobileScopes() []string {
	return append([]string(nil), defaultMobileScopes...)
}

// IsAssignableMobileScope reports whether a paired device may be granted scope.
// local-admin and unknown scopes are always rejected.
func IsAssignableMobileScope(scope string) bool {
	if scope == ScopeLocalAdmin {
		return false
	}
	_, ok := allScopes[scope]
	return ok
}

// AllMobileScopes returns the sorted catalog of scopes that can be assigned to
// a paired device. local-admin is excluded.
func AllMobileScopes() []string {
	out := make([]string, 0, len(allScopes)-1)
	for scope := range allScopes {
		if IsAssignableMobileScope(scope) {
			out = append(out, scope)
		}
	}
	sort.Strings(out)
	return out
}

// IsKnownScope reports whether scope belongs to the closed scope catalog.
func IsKnownScope(scope string) bool {
	_, ok := allScopes[scope]
	return ok
}

// NormalizeScopes returns a sorted, de-duplicated copy of scopes.
func NormalizeScopes(scopes []string) []string {
	if len(scopes) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(scopes))
	out := make([]string, 0, len(scopes))
	for _, scope := range scopes {
		if _, ok := seen[scope]; ok {
			continue
		}
		seen[scope] = struct{}{}
		out = append(out, scope)
	}
	sort.Strings(out)
	return out
}
