package acpservice

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/agentsqlite"
)

// opencodeHistoryUpdates folds an OpenCode transcript into replay updates.
// OpenCode 2.x answers session/load and session/resume with config only and
// never replays past messages, so a reopened tab would stay empty without
// reading the on-disk store — the same gap dshHistoryUpdates covers for DSH.
// ponytail: v2 session_message only; a 1.x store replays over ACP itself, and
// the caller skips this fold whenever the load already produced entries.
func opencodeHistoryUpdates(home, id string) []acp.Update {
	root := filepath.Join(home, ".local", "share", "opencode")
	if xdg := os.Getenv("XDG_DATA_HOME"); xdg != "" {
		root = filepath.Join(xdg, "opencode")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	db, err := agentsqlite.OpenReadOnly(ctx, filepath.Join(root, "opencode.db"))
	if err != nil {
		return nil
	}
	defer db.Close()
	rows, err := db.Query(ctx, "SELECT type, data FROM session_message WHERE session_id = ? ORDER BY seq", id)
	if err != nil {
		return nil
	}
	var out []acp.Update
	for _, row := range rows {
		out = append(out, opencodeMessageUpdates(agentsqlite.Text(row, "type"), agentsqlite.Text(row, "data"))...)
	}
	return out
}

// opencodeMessageUpdates turns one session_message row into replay chunks.
// Only the conversation rows matter; idle / model-switched / system are host
// state, and an assistant's reasoning, text and tool parts ride in content.
func opencodeMessageUpdates(kind, raw string) []acp.Update {
	switch kind {
	case "user":
		var data struct {
			Text string `json:"text"`
		}
		if json.Unmarshal([]byte(raw), &data) != nil || data.Text == "" {
			return nil
		}
		return []acp.Update{chunkUpdate("user_message_chunk", data.Text)}
	case "assistant":
		var data struct {
			Content []struct {
				Type  string          `json:"type"`
				Text  string          `json:"text"`
				ID    string          `json:"id"`
				Name  string          `json:"name"`
				State json.RawMessage `json:"state"`
			} `json:"content"`
		}
		if json.Unmarshal([]byte(raw), &data) != nil {
			return nil
		}
		var out []acp.Update
		for _, b := range data.Content {
			switch b.Type {
			case "reasoning":
				out = append(out, chunkUpdate("agent_thought_chunk", b.Text))
			case "text":
				out = append(out, chunkUpdate("agent_message_chunk", b.Text))
			case "tool":
				out = append(out, opencodeToolUpdates(b.ID, b.Name, b.State)...)
			}
		}
		return out
	}
	return nil
}

// opencodeToolUpdates replays one embedded tool part as a call plus its result,
// wrapping output the way the fold reads it: {type:"content", content:block}.
func opencodeToolUpdates(id, name string, stateRaw json.RawMessage) []acp.Update {
	if id == "" {
		return nil
	}
	var state struct {
		Status  string          `json:"status"`
		Input   json.RawMessage `json:"input"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	_ = json.Unmarshal(stateRaw, &state)
	call := acp.Update{SessionUpdate: "tool_call", ToolCallID: id, Title: name, Status: "pending"}
	if json.Valid(state.Input) {
		call.RawInput = state.Input
	}
	out := []acp.Update{call}
	status := "completed"
	switch state.Status {
	case "error", "failed":
		status = "failed"
	case "running", "pending":
		status = "in_progress"
	}
	type block struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	type item struct {
		Type    string `json:"type"`
		Content block  `json:"content"`
	}
	items := make([]item, 0, len(state.Content))
	for _, b := range state.Content {
		if b.Type == "text" {
			items = append(items, item{Type: "content", Content: block{Type: "text", Text: b.Text}})
		}
	}
	raw, err := json.Marshal(items)
	if err != nil {
		return out
	}
	return append(out, acp.Update{SessionUpdate: "tool_call_update", ToolCallID: id, Status: status, Content: raw})
}
