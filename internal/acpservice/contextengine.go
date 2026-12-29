package acpservice

import "context"

// Context engine names accepted in StartParams.ContextEngine. An empty value
// keeps the legacy billion-context behavior so older callers and executors
// stay compatible; new callers choose explicitly.
const (
	ContextEngineBuiltin = "builtin"
	ContextEngineBillion = "billion-context"
)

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

// ContextEngineSettingKey is the host settings key selecting the engine used
// for members with long-context enabled. Empty means legacy for old callers.
const ContextEngineSettingKey = "contextEngine"

// ContextEngineFromValues extracts a validated engine selection from settings.
func ContextEngineFromValues(values map[string]any) string {
	v, _ := values[ContextEngineSettingKey].(string)
	switch v {
	case ContextEngineBuiltin, ContextEngineBillion:
		return v
	}
	return ""
}

// ValidContextEngine reports whether engine is one of the named engines.
func ValidContextEngine(engine string) bool {
	return engine == ContextEngineBuiltin || engine == ContextEngineBillion
}

// ResolveChannelContextEngine picks the engine for a member turn. Resumes keep
// the engine recorded for their provider session; pre-tracking sessions used
// the legacy billion-context path. Fresh sessions follow the host setting and
// default to the legacy engine when the host never chose one.
func ResolveChannelContextEngine(enabled bool, resumeID, recorded, hostSetting string) string {
	if !enabled {
		return ""
	}
	if resumeID != "" {
		if recorded != "" {
			return recorded
		}
		return ContextEngineBillion
	}
	if hostSetting == ContextEngineBuiltin {
		return ContextEngineBuiltin
	}
	return ContextEngineBillion
}
