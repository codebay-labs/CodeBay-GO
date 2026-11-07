package app

import "github.com/codebay-labs/codebay-go/internal/agentsession"

// agentKind casts a stored kind string, for the mark colour test.
func agentKind(kind string) agentsession.AgentKind { return agentsession.AgentKind(kind) }
