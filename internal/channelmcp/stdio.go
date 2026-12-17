package channelmcp

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

type spec struct{ name, desc, fields string }

var specs = []spec{
	{"channel_read", "Read recent topic messages. With after, read forward by publication cursor.", "after? limit?"},
	{"channel_get_unread", "Read messages after your acknowledged turn. Does not advance the cursor.", "limit?"},
	{"channel_get_message", "Read a specific message by ID, including image references.", "id"},
	{"channel_search", "Search the topic by keyword or #ID.", "text"},
	{"channel_reply", "Post a public update quoting a message. No wake-up.", "id text"},
	{"channel_sync", "Read ordered messages, evidence and artifacts after an event cursor. Set wait to long poll (seconds, max 20).", "after? limit? wait?"},
	{"workspace_get", "Read the current shared findings, scope, digest and tasks.", ""},
	{"workspace_add_fact", "Publish a sourced finding to this topic.", "text"},
	{"workspace_add_hypothesis", "Publish a hypothesis to investigate.", "text"},
	{"workspace_invalidate", "Withdraw a finding or hypothesis by source message ID with a reason.", "id text"},
	{"workspace_add_evidence", "Share an evidence summary. For local files use artifact_publish.", "text"},
	{"workspace_get_conclusion", "Read the current digest and conclusions.", ""},
	{"member_list", "List enabled members and capabilities.", ""},
	{"member_skills", "Look up one member’s recommended skills and descriptions by handle. Optional text filters skills.", "target text?"},
	{"member_status", "Read member activity and pending counts.", ""},
	{"member_notify", "Notify a member in the log without starting work.", "target text"},
	{"member_ask", "Request a specific answer from a member. Do not repeat requests.", "target text"},
	{"member_assign", "Delegate one action to another member.", "target text"},
	{"task_list", "Read current tasks and blockers.", ""},
	{"task_create", "Assign a new task. The dispatch message ID identifies it.", "target text"},
	{"task_update", "Post progress on your assigned task by dispatch ID.", "id text"},
	{"task_complete", "Record your result for a dispatch ID.", "id text"},
	{"task_block", "Record a blocker on your current task and stop relays.", "text"},
	{"task_request_decision", "Ask the owner once and stop relays.", "text"},
	{"artifact_publish", "Publish a non-hidden file from your project, up to 16 MiB. Reuse name to version your own file.", "path name? text?"},
	{"artifact_list", "List shared file versions, authors, hashes and descriptions.", ""},
	{"artifact_read", "Read a file version by numeric artifact ID. Text, image or base64.", "id version?"},
	{"artifact_download", "Save a file to codebay-inbox/<path> on this machine. Supply a new basename only.", "id path version?"},
	{"artifact_diff", "Compare a text version to the preceding version.", "id version?"},
	{"change_publish", "Share an existing unified Git diff or patch from your project, without applying it.", "path name? text?"},
	{"change_list", "List delivered patches with versions and hashes.", ""},
	{"verify_request", "Ask a member to verify an exact patch version by artifact ID. No automatic apply.", "target id version? text"},
	{"verify_report", "Report pass, fail or blocked for your assigned verification dispatch ID, with evidence.", "id status text"},
	{"image_read", "Read a chat image by message ID and 1-based image index in version.", "id version?"},
}

func tools() []any {
	var out []any
	for _, s := range specs {
		props := map[string]any{}
		required := []string{}
		for _, field := range strings.Fields(s.fields) {
			k := strings.TrimSuffix(field, "?")
			if k == field {
				required = append(required, k)
			}
			typ := "string"
			switch k {
			case "id", "version", "limit", "after", "wait":
				typ = "integer"
			}
			props[k] = map[string]any{"type": typ}
		}
		out = append(out, map[string]any{"name": s.name, "description": s.desc, "inputSchema": map[string]any{"type": "object", "properties": props, "required": required, "additionalProperties": false}})
	}
	return out
}

func Validate(c Call) error {
	for _, s := range specs {
		if s.name != c.Name {
			continue
		}
		raw, _ := json.Marshal(c.Args)
		var args map[string]any
		_ = json.Unmarshal(raw, &args)
		for _, field := range strings.Fields(s.fields) {
			if !strings.HasSuffix(field, "?") && strings.TrimSpace(fmt.Sprint(args[field])) == "" {
				return fmt.Errorf("missing %s", field)
			}
			if !strings.HasSuffix(field, "?") && args[field] == nil {
				return fmt.Errorf("missing %s", field)
			}
			delete(args, strings.TrimSuffix(field, "?"))
		}
		if len(args) > 0 || c.Args.ID < 0 || c.Args.After < 0 || c.Args.Version < 0 || c.Args.Wait < 0 || len(c.Args.Text) > 32768 || len(c.Args.Name) > 256 {
			return fmt.Errorf("invalid arguments")
		}
		return nil
	}
	return fmt.Errorf("unknown tool %q", c.Name)
}

const uri = "codebay://topic/events"

type packet struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params struct {
		Protocol string          `json:"protocolVersion"`
		URI      string          `json:"uri"`
		Name     string          `json:"name"`
		Args     json.RawMessage `json:"arguments"`
	} `json:"params"`
}
type obj = map[string]any

// Serve implements newline-delimited JSON-RPC. Subscription polling is
// independent of calls so tools remain usable while the topic is quiet.
func Serve(socket string, in io.Reader, out io.Writer) {
	var mu sync.Mutex
	send := func(o obj) { mu.Lock(); defer mu.Unlock(); o["jsonrpc"] = "2.0"; _ = json.NewEncoder(out).Encode(o) }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var unsubscribe context.CancelFunc
	defer func() {
		if unsubscribe != nil {
			unsubscribe()
		}
	}()
	scanner := bufio.NewScanner(in)
	scanner.Buffer(nil, 1<<20)
	for scanner.Scan() {
		var p packet
		if json.Unmarshal(scanner.Bytes(), &p) != nil {
			send(obj{"id": nil, "error": obj{"code": -32700, "message": "invalid JSON"}})
			continue
		}
		if len(p.ID) == 0 {
			continue
		}
		answer := obj{"id": p.ID}
		var result any = obj{}
		switch p.Method {
		case "initialize":
			v := p.Params.Protocol
			switch v {
			case "2024-11-05", "2025-03-26", "2025-06-18", "2025-11-25":
			default:
				v = "2025-06-18"
			}
			result = obj{"protocolVersion": v, "capabilities": obj{"tools": obj{}, "resources": obj{"subscribe": true}}, "serverInfo": obj{"name": "codebay-channel", "version": "1.0.0"}}
		case "ping":
		case "tools/list":
			result = obj{"tools": tools()}
		case "resources/list":
			result = obj{"resources": []obj{{"uri": uri, "name": "Channel events", "mimeType": "application/json"}}}
		case "resources/templates/list":
			result = obj{"resourceTemplates": []any{}}
		case "resources/read", "resources/subscribe", "resources/unsubscribe":
			if p.Params.URI != uri {
				answer["error"] = obj{"code": -32002, "message": "unknown resource"}
				break
			}
			if p.Method == "resources/read" {
				r := localCall(socket, Call{Name: "channel_read", Args: Args{Limit: 50}})
				if r.Error != "" {
					answer["error"] = obj{"code": -32603, "message": r.Error}
				} else {
					result = obj{"contents": []obj{{"uri": uri, "mimeType": "application/json", "text": r.Text}}}
				}
			} else {
				if unsubscribe != nil {
					unsubscribe()
					unsubscribe = nil
				}
				if p.Method == "resources/subscribe" {
					sub, stop := context.WithCancel(ctx)
					unsubscribe = stop
					go func() {
						defer stop()
						var cursor int64
						for sub.Err() == nil {
							r := localCall(socket, Call{Name: "channel_sync", Args: Args{After: cursor, Wait: 15}})
							if sub.Err() != nil {
								return
							}
							if r.Error != "" {
								time.Sleep(3 * time.Second)
								continue
							}
							if r.Cursor > cursor {
								cursor = r.Cursor
								send(obj{"method": "notifications/resources/updated", "params": obj{"uri": uri}})
							}
						}
					}()
				}
			}
		case "tools/call":
			c := Call{Name: p.Params.Name}
			var err error
			if len(p.Params.Args) > 0 {
				dec := json.NewDecoder(strings.NewReader(string(p.Params.Args)))
				dec.DisallowUnknownFields()
				err = dec.Decode(&c.Args)
			}
			if err == nil {
				err = Validate(c)
			}
			var r Result
			if err != nil {
				r.Error = err.Error()
			} else {
				r = localCall(socket, c)
			}
			content := obj{"type": "text", "text": r.Text}
			if r.Error != "" {
				content["text"] = r.Error
			} else if len(r.Data) > 0 {
				if strings.HasPrefix(r.Mime, "image/") {
					content = obj{"type": "image", "mimeType": r.Mime, "data": base64.StdEncoding.EncodeToString(r.Data)}
				} else {
					content["text"] = base64.StdEncoding.EncodeToString(r.Data)
				}
			}
			result = obj{"content": []obj{content}, "isError": r.Error != ""}
		default:
			answer["error"] = obj{"code": -32601, "message": "unknown method"}
		}
		if answer["error"] == nil {
			answer["result"] = result
		}
		send(answer)
	}
}
