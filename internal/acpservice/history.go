package acpservice

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/klauspost/compress/zstd"
)

// dshModel is the last model/selection a transcript recorded: the model the
// conversation actually ran on, plus the thinking effort when it carried one.
type dshModel struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Effort   string `json:"reasoningEffort"`
}

// dshHistory folds a DeepSeek Harness transcript into replay updates and its
// last model selection. DSH's session/resume restores agent state but never
// replays past events, so a reopened tab would stay empty without reading the
// on-disk log; the selection comes from the same pass because a resume starts
// on the profile's default model rather than the conversation's own.
func dshHistory(home, id string) ([]acp.Update, dshModel) {
	var sel dshModel
	matches, _ := filepath.Glob(filepath.Join(home, ".dsh", "sessions", "*", id, "session.v4.jsonl.zstd"))
	if len(matches) == 0 {
		return nil, sel
	}
	f, err := os.Open(matches[0])
	if err != nil {
		return nil, sel
	}
	defer f.Close()
	zr, err := zstd.NewReader(f, zstd.WithDecoderConcurrency(1))
	if err != nil {
		return nil, sel
	}
	defer zr.Close()
	var out []acp.Update
	dec := json.NewDecoder(zr)
	for {
		var ev dshEvent
		if err := dec.Decode(&ev); err != nil {
			break // EOF, or a torn tail line after a crash
		}
		if ev.Type == "model/selection" {
			var next dshModel
			if json.Unmarshal(ev.Data, &next) == nil && next.Provider != "" && next.Model != "" {
				sel = next
			}
			continue
		}
		out = append(out, ev.updates()...)
	}
	return out, sel
}

// dshEvent is one line of the session.v4.jsonl log; only the conversation
// events matter, the rest (sandbox, approval, inbox splices…) is host state.
type dshEvent struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}

func (ev dshEvent) updates() []acp.Update {
	switch ev.Type {
	case "user/message":
		var data struct {
			Content json.RawMessage `json:"content"`
			Source  struct {
				Kind string `json:"kind"`
			} `json:"source"`
		}
		if json.Unmarshal(ev.Data, &data) != nil || data.Source.Kind != "user" {
			return nil // injected context (reminders, skills…) is not the user's voice
		}
		return []acp.Update{{SessionUpdate: "user_message_chunk", Content: data.Content}}
	case "assistant/message":
		var data struct {
			Message struct {
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(ev.Data, &data) != nil {
			return nil
		}
		var out []acp.Update
		for _, b := range data.Message.Content {
			switch b.Type {
			case "reasoning":
				out = append(out, chunkUpdate("agent_thought_chunk", b.Text))
			case "text":
				out = append(out, chunkUpdate("agent_message_chunk", b.Text))
			}
		}
		return out
	case "tool/call":
		var data struct {
			CallID    string `json:"callId"`
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		}
		if json.Unmarshal(ev.Data, &data) != nil || data.CallID == "" {
			return nil
		}
		u := acp.Update{SessionUpdate: "tool_call", ToolCallID: data.CallID, Title: data.Name, Status: "pending"}
		if json.Valid([]byte(data.Arguments)) {
			u.RawInput = json.RawMessage(data.Arguments)
		}
		return []acp.Update{u}
	case "tool/result":
		var data struct {
			ToolCallID string            `json:"toolCallId"`
			Content    []json.RawMessage `json:"content"`
		}
		if json.Unmarshal(ev.Data, &data) != nil || data.ToolCallID == "" {
			return nil
		}
		// The fold reads tool output from {type:"content", content:block} items.
		type item struct {
			Type    string          `json:"type"`
			Content json.RawMessage `json:"content"`
		}
		items := make([]item, 0, len(data.Content))
		for _, block := range data.Content {
			items = append(items, item{Type: "content", Content: block})
		}
		raw, err := json.Marshal(items)
		if err != nil {
			return nil
		}
		return []acp.Update{{SessionUpdate: "tool_call_update", ToolCallID: data.ToolCallID, Status: "completed", Content: raw}}
	}
	return nil
}

func chunkUpdate(kind, text string) acp.Update {
	raw, _ := json.Marshal(struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}{Type: "text", Text: text})
	return acp.Update{SessionUpdate: kind, Content: raw}
}
