package hostrouter

import (
	"time"

	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/channelmcp"
)

// defaultRemoteInputTTL bounds how long a pending approval or elicitation
// forwarded from a remote daemon stays actionable.
const defaultRemoteInputTTL = 30 * time.Minute

// remoteSession tracks one channel member session hosted on a remote daemon.
// Mutable fields are guarded by Router.mu.
type remoteSession struct {
	host           string
	topicID        string
	cwd            string
	started        bool
	billionContext bool
	attempt        string
	requests       []acpservice.PendingInput
	elicitations   []acpservice.PendingInput
}

// bindSessionMCP routes channel MCP tool calls for sessionKey to OnTool with
// the host that owns the session.
func (r *Router) bindSessionMCP(link *hostLink, host, sessionKey string) {
	if link == nil || link.mcp == nil || r.opts.OnTool == nil {
		return
	}
	link.mcp.Bind(sessionKey, func(ticket channelmcp.Ticket, call channelmcp.Call) channelmcp.Result {
		return r.opts.OnTool(host, ticket, call)
	})
}
