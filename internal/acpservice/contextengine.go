package acpservice

import "context"

const ContextEngineBuiltin = "builtin"

// ContextRouteOptions configures one live session route on the built-in
// context engine.
type ContextRouteOptions struct {
	SessionID  string
	ProviderID string
	Agent      string
	Protocol   string
	WorkDir    string
	Model      string
	Window     int
	MaxOutput  int
	// Tools reports whether the recovery MCP server is expected to be attached.
	Tools bool
}

// ContextRouteUpdate carries fields learned after the process starts.
type ContextRouteUpdate struct {
	ProviderID string
	Model      string
	Window     int
	MaxOutput  int
	// Tools nil leaves the flag unchanged.
	Tools *bool
}

// ContextRoute is one authorized loopback route bound to a session and
// upstream. BindURL may be called more than once (for example for a Vertex
// override) and must keep the route tied to the session.
type ContextRoute interface {
	BindURL(upstream, protocol string) (string, error)
	MCPServer() map[string]any
}

// ContextMITMInfo is implemented by engines that also expose an HTTPS CONNECT
// proxy with generated CA files.
type ContextMITMInfo interface {
	MITMTarget() (proxyOrigin, rootCA, combinedCA string, ok bool)
}

// ContextUsageQuery selects the turns whose last main request usage is read.
type ContextUsageQuery struct {
	SessionID  string
	ProviderID string
	Start      int64
	End        int64
}

// ContextReading reports the last main request input/output and optional
// compression/recovery counters for a turn.
type ContextReading struct {
	Folds        int
	StorageBytes int64
	Health       string
	Reason       string
	ProxyUsage   string
	Window       int

	Input       uint64
	Output      uint64
	Compression int
	Recovery    int
}

// ContextEngine is the daemon-side built-in context engine surface used by
// the ACP service. The concrete implementation lives in internal/contextengine
// and is adapted by the daemon.
type ContextEngine interface {
	OpenRoute(ctx context.Context, opts ContextRouteOptions) (ContextRoute, error)
	UpdateRoute(sessionID string, opts ContextRouteUpdate) error
	CloseRoute(sessionID string)
	Usage(ctx context.Context, q ContextUsageQuery) ContextReading
	Close() error
}

// ResolveChannelContextEngine returns the engine for a managed session.
func ResolveChannelContextEngine(enabled bool) string {
	if enabled {
		return ContextEngineBuiltin
	}
	return ""
}
