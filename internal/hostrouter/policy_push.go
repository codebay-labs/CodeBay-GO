package hostrouter

import (
	"context"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/policy"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// SetPolicies forwards a channel policy update to a daemon-managed remote
// session. The remote daemon runs the same channelsapi implementation, so it
// accepts the local acpservice agent.setPolicies payload shape.
//
// A missing or dead tunnel is not an error: that session is already offline and
// its next turn picks up the latest channel policies from the store.
func (r *Router) SetPolicies(_ context.Context, remote, sessionKey string, policies []policy.Rule, policyHost string) error {
	if r == nil {
		return nil
	}
	host := strings.TrimSpace(remote)
	if host == "" || strings.TrimSpace(sessionKey) == "" {
		return nil
	}
	link := r.getLink(host)
	if link == nil {
		return nil
	}
	return link.callRPC(protocol.MethodAgentSetPolicies, acpservice.SetPoliciesParams{
		ID:         sessionKey,
		Policies:   policies,
		PolicyHost: policyHost,
	}, nil)
}
