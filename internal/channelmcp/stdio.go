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

type spec struct{ name, desc, fields, cap string }

// specs is the compact 12-tool orthogonal surface exposed in tools/list.
var specs = []spec{
	{"channel_messages", "Read topic messages. mode: recent|unread|sync|get. Use wait (max 20s) for sync long polling.", "mode? id? after? limit? wait?", "chat"},
	{"channel_search", "Search messages or channel knowledge by keyword or #ID. scope: topic|channel.", "text scope?", "chat"},
	{"channel_reply", "Quote a different message for a separate update. Your final answer is already delivered to the requester. Never repeat it here.", "id text", "chat"},
	{"workspace_get", "Read shared findings, scope, digest and tasks. section: all|conclusion|tasks.", "section?", "workspace"},
	{"workspace_note", "Record or withdraw a workspace note. kind: fact|hypothesis|evidence|invalidate|conclusion.", "kind text id?", "workspace"},
	{"member_list", "List enabled members with status, queue counts and capabilities.", "", ""},
	{"member_skills", "Look up one member's recommended skills and descriptions by handle.", "target text?", ""},
	{"member_dispatch", "Send a request/assignment/notification to another member. mode: ask|assign|notify. Defaults to turn-end commit unless immediate=true.", "target text mode? immediate?", "relay"},
	{"task_report", "update|complete require id of a dispatch assigned to you. Answer direct user requests in final text. block|decision stop relay.", "status text id?", ""},
	{"artifact_publish", "Publish a project file or unified patch (up to 16 MiB). kind: file|patch.", "path kind? name? text?", "files"},
	{"artifact_read", "List, read, diff, download or fetch image artifacts. action: list|read|diff|download|image.", "action? id? version? path? patches_only?", "files"},
	{"verify", "Request or report patch verification. action: request|report.", "action id target? version? status? text", "files"},
}

// legacySpecs retains validation for the pre-consolidation tool names without
// advertising them in tools/list.
var legacySpecs = []spec{
	{"channel_read", "", "after? limit?", "chat"},
	{"channel_get_unread", "", "limit?", "chat"},
	{"channel_get_message", "", "id", "chat"},
	{"channel_sync", "", "after? limit? wait?", "chat"},
	{"workspace_add_fact", "", "text", "workspace"},
	{"workspace_add_hypothesis", "", "text", "workspace"},
	{"workspace_invalidate", "", "id text", "workspace"},
	{"workspace_add_evidence", "", "text", "workspace"},
	{"workspace_get_conclusion", "", "", "workspace"},
	{"member_status", "", "", ""},
	{"member_notify", "", "target text", "relay"},
	{"member_ask", "", "target text", "relay"},
	{"member_assign", "", "target text", "relay"},
	{"task_list", "", "", "workspace"},
	{"task_create", "", "target text", "relay"},
	{"task_update", "", "id text", ""},
	{"task_complete", "", "id text", ""},
	{"task_block", "", "text", ""},
	{"task_request_decision", "", "text", ""},
	{"artifact_list", "", "", "files"},
	{"artifact_download", "", "id path version?", "files"},
	{"artifact_diff", "", "id version?", "files"},
	{"change_publish", "", "path name? text?", "files"},
	{"change_list", "", "", "files"},
	{"verify_request", "", "target id version? text", "files"},
	{"verify_report", "", "id status text", "files"},
	{"image_read", "", "id version?", "files"},
}

type capabilities struct {
	SharedChat      bool `json:"shared_chat"`
	SharedWorkspace bool `json:"shared_workspace"`
	SharedFiles     bool `json:"shared_files"`
	Relay           bool `json:"relay"`
}

func toolsFor(caps *capabilities) []any {
	var out []any
	for _, s := range specs {
		if caps != nil {
			switch s.cap {
			case "chat":
				if !caps.SharedChat {
					continue
				}
			case "workspace":
				if !caps.SharedWorkspace {
					continue
				}
			case "files":
				if !caps.SharedFiles {
					continue
				}
			case "relay":
				if !caps.Relay {
					continue
				}
			}
		}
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
			case "immediate", "patches_only":
				typ = "boolean"
			}
			props[k] = map[string]any{"type": typ}
		}
		out = append(out, map[string]any{"name": s.name, "description": s.desc, "inputSchema": map[string]any{"type": "object", "properties": props, "required": required, "additionalProperties": false}})
	}
	return out
}

func Validate(c Call) error {
	if c.Name == "_capabilities" {
		return nil
	}
	lookup := func(list []spec) (spec, bool) {
		for _, s := range list {
			if s.name == c.Name {
				return s, true
			}
		}
		return spec{}, false
	}
	s, ok := lookup(specs)
	if !ok {
		s, ok = lookup(legacySpecs)
	}
	if !ok {
		return fmt.Errorf("unknown tool %q", c.Name)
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
			var caps *capabilities
			if r := localCall(socket, Call{Name: "_capabilities"}); r.Error == "" && r.Text != "" {
				var parsed capabilities
				if json.Unmarshal([]byte(r.Text), &parsed) == nil {
					caps = &parsed
				}
			}
			result = obj{"tools": toolsFor(caps)}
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
