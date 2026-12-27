package channelmcp

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"
)

type spec struct{ name, desc, fields, cap string }

// The advertised surface is also the complete public allowlist.
var specs = []spec{
	{"channel_messages", "Read recent messages, get by id, fetch unread, sync after a cursor (wait up to 20s), or reply to a different message with id and text. Final answers are delivered automatically.", "mode? id? after? limit? wait? text?", "chat"},
	{"channel_search", "Search this topic by keyword or #ID, or search user-saved group knowledge with scope=channel.", "text scope?", "chat"},
	{"workspace_get", "Get task owners, status, results and unresolved blockers or decisions. Default 12, max 50 per section.", "limit?", "workspace"},
	{"member_list", "List enabled members and availability. Supply target handle for skills, optionally filtered by text.", "target? text?", ""},
	{"member_dispatch", "Use assign_review to wake the sender for acceptance after the assignee replies. followup queues instructions immediately for the next available turn without interrupting. notify only publishes, even with immediate=true. ask, assign and verify (patch id) wait for sender turn end unless immediate=true.", "target text mode? immediate? id? version?", "relay"},
	{"task_report", "Report update/complete for your assignment id, block/decision for missing input, or pass/fail/blocked for a verification assignment id. Direct questions only need a final answer.", "status text id?", ""},
	{"artifact_publish", "Share a project file or unified patch up to 16 MiB.", "path kind? name? text?", "files"},
	{"artifact_read", "List files or read by id. Download requires a destination filename. For image use message id and 1-based version.", "action? id? version? path? patches_only?", "files"},
}

var choices = map[string][]string{
	"channel_messages.mode": {"recent", "unread", "sync", "get", "reply"},
	"channel_search.scope":  {"topic", "channel"},
	"member_dispatch.mode":  {"ask", "assign", "notify", "followup", "assign_review", "verify"},
	"task_report.status":    {"update", "complete", "block", "decision", "pass", "fail", "blocked"},
	"artifact_publish.kind": {"file", "patch"},
	"artifact_read.action":  {"list", "read", "diff", "download", "image"},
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
			prop := map[string]any{"type": typ}
			key := s.name + "." + k
			if values := choices[key]; values != nil {
				if caps != nil && !caps.SharedFiles {
					if key == "member_dispatch.mode" {
						values = values[:len(values)-1]
					}
					if key == "task_report.status" {
						values = values[:4]
					}
				}
				if caps != nil && !caps.SharedChat && key == "artifact_read.action" {
					values = values[:4]
				}
				prop["enum"] = values
			}
			props[k] = prop
		}
		out = append(out, map[string]any{"name": s.name, "description": s.desc, "inputSchema": map[string]any{"type": "object", "properties": props, "required": required, "additionalProperties": false}})
	}
	return out
}

func Validate(c Call) error {
	idx := slices.IndexFunc(specs, func(s spec) bool { return s.name == c.Name })
	if idx < 0 {
		return fmt.Errorf("unknown tool %q", c.Name)
	}
	s := specs[idx]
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
		key := strings.TrimSuffix(field, "?")
		if v, ok := args[key]; ok {
			if options := choices[c.Name+"."+key]; options != nil && !slices.Contains(options, fmt.Sprint(v)) {
				return fmt.Errorf("invalid %s", key)
			}
		}
		delete(args, key)
	}
	if len(args) > 0 || c.Args.ID < 0 || c.Args.After < 0 || c.Args.Version < 0 || c.Args.Wait < 0 || c.Args.Limit < 0 || len(c.Args.Text) > 32768 || len(c.Args.Name) > 256 {
		return fmt.Errorf("invalid arguments")
	}
	a := c.Args
	switch c.Name {
	case "channel_messages":
		if a.Mode == "reply" && (a.ID <= 0 || strings.TrimSpace(a.Text) == "") {
			return fmt.Errorf("reply requires id and text")
		}
		if a.Mode == "get" && a.ID <= 0 {
			return fmt.Errorf("get requires id")
		}
		if a.Mode != "reply" && a.Text != "" {
			return fmt.Errorf("text requires mode=reply")
		}
		if a.Mode != "reply" && a.Mode != "get" && a.ID != 0 {
			return fmt.Errorf("id requires mode=get or reply")
		}
	case "member_list":
		if a.Text != "" && a.Target == "" {
			return fmt.Errorf("skill filtering requires target")
		}
	case "member_dispatch":
		if a.Mode == "verify" && a.ID <= 0 {
			return fmt.Errorf("verification requires patch id")
		}
		if a.Mode != "verify" && (a.ID != 0 || a.Version != 0) {
			return fmt.Errorf("patch fields require mode=verify")
		}
	case "task_report":
		if a.Status != "decision" && a.Status != "block" && a.ID <= 0 {
			return fmt.Errorf("assignment id required")
		}
	case "artifact_read":
		if a.Action != "list" && a.ID <= 0 {
			return fmt.Errorf("id required")
		}
		if a.Action == "download" && a.Path == "" {
			return fmt.Errorf("download filename required")
		}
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
				r := localCall(socket, Call{Name: "channel_messages", Args: Args{Mode: "recent", Limit: 50}})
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
							r := localCall(socket, Call{Name: "channel_messages", Args: Args{Mode: "sync", After: cursor, Wait: 15}})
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
