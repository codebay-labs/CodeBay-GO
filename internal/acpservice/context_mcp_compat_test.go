package acpservice

import "testing"

func TestDeepSeekContextMCPStdioShape(t *testing.T) {
	source := map[string]any{"type": "stdio", "name": "codebay-context", "command": "fixture", "args": []string{"--context-mcp"}, "env": []string{}}
	got := contextMCPForAgent("deepSeek", source)
	if _, ok := got["type"]; ok {
		t.Fatal("DSH stdio declaration must omit type")
	}
	if got["command"] != "fixture" || source["type"] != "stdio" {
		t.Fatal("MCP command or caller-owned config changed")
	}
	if contextMCPForAgent("deepSeek", map[string]any{"type": "http", "url": "http://127.0.0.1/fixture"})["type"] != "http" || contextMCPForAgent("deepSeek", map[string]any{"type": "sse"})["type"] != "sse" {
		t.Fatal("non-stdio transport changed")
	}
	if contextMCPForAgent("codex", source)["type"] != "stdio" {
		t.Fatal("non-DSH adapter behavior changed")
	}
}
