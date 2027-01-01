package acpservice

import "github.com/codebay-labs/codebay-go/internal/launch"

// DSH's ACP session/new standard stdio declarations are discriminated by an
// absent type field; preserve the provider-specific shape on other adapters.
func contextMCPForAgent(agent string, server map[string]any) map[string]any {
	if launch.Kind(agent) != launch.DeepSeek || server["type"] != "stdio" {
		return server
	}
	out := make(map[string]any, len(server)-1)
	for k, v := range server {
		if k != "type" {
			out[k] = v
		}
	}
	return out
}
