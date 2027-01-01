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
	{"channel_search", "Search this topic by keyword or #ID. scope=channel searches reusable group knowledge and stage snapshots; returns JSON items with knowledge_id, source topic and exact artifact reference. Paginate with limit/offset; include_history=true also finds replaced records. Read one knowledge detail by knowledge_id (without text).", "text? scope? knowledge_id? limit? offset? include_history?", "chat"},
	{"workspace_get", "Get task owners, status, results and unresolved blockers or decisions. Default 12, max 50 per section.", "limit?", "workspace"},
	{"member_list", "List enabled members and availability. Supply target handle for skills, optionally filtered by text.", "target? text?", ""},
	{"member_dispatch", "Use assign_review to wake the sender for acceptance after the assignee replies. followup queues instructions immediately for the next available turn without interrupting. notify only publishes, even with immediate=true. ask, assign and verify (patch id) wait for sender turn end unless immediate=true.", "target text mode? immediate? id? version?", "relay"},
	{"task_report", "Report update/complete for your assignment id, block/decision for missing input, or pass/fail/blocked for a verification assignment id. Direct questions only need a final answer.", "status text id?", ""},
	{"artifact_publish", "Share an immutable project file, unified patch or HTML demo bundle up to 16 MiB. kind=html_bundle accepts a dedicated static directory (index.html) or an HTML entrypoint with literal relative assets. HTML paths default to a bundle; use kind=file for a standalone file. Dynamic/external resources are not fetched.", "path kind? name? text?", "files"},
	{"artifact_read", "List files or read by id in this topic. For cross-topic group knowledge artifacts use knowledge_id from channel_search(scope=channel), without id/version; it resolves the exact saved version. Download requires a destination filename. For image use message id and 1-based version.", "action? id? version? path? patches_only? knowledge_id?", "files"},
	{"cron_manage", "Manage CodeBay Go persistent daemon scheduled tasks (cron jobs) for this channel that survive window close and restart. Actions: list, create, update, toggle, delete, run_now, runs. Schedule supports 5-field cron or @hourly/@daily/@weekly/@monthly/@every 30m.", "action job_id? name? schedule? text? mode? timezone? enabled? overlap? limit?", "cron"},
	{"member_manage", "Inspect, create, or update channel members and global bot profiles (roles, persona, skills, engine, model, workdir). Actions: get, create, update, profiles, create_profile, update_profile. Handles are auto-generated and immutable after creation (use display_name/name to rename). Permission settings (auto_approve, permission_mode) are read-only and deletion is disabled.", "action member_id? target? profile_id? handle? display_name? name? agent_kind? model? thought_level? member_kind? role_kind? remote? work_dir? role? persona? skill_mode? skills? enabled? compact_percent? text?", ""},
	{"topic_manage", "List, create, update, or assign tasks inside isolated topics of this channel (e.g. spin up a dedicated bug/feature/investigate topic and assign members to work there). Actions: list, create, assign, update.", "action topic_id? title? kind? description? done_means? status? target? targets? text? immediate? limit?", ""},
}

var choices = map[string][]string{
	"channel_messages.mode":     {"recent", "unread", "sync", "get", "reply"},
	"channel_search.scope":      {"topic", "channel"},
	"member_dispatch.mode":      {"ask", "assign", "notify", "followup", "assign_review", "verify"},
	"task_report.status":        {"update", "complete", "block", "decision", "pass", "fail", "blocked"},
	"artifact_publish.kind":     {"file", "patch", "html_bundle"},
	"artifact_read.action":      {"list", "read", "diff", "download", "image"},
	"cron_manage.action":        {"list", "create", "update", "toggle", "delete", "run_now", "runs"},
	"cron_manage.mode":          {"main", "isolated"},
	"cron_manage.overlap":       {"skip", "allow"},
	"member_manage.action":      {"get", "create", "update", "profiles", "create_profile", "update_profile"},
	"member_manage.agent_kind":  {"claudeCode", "codex", "openCode", "deepSeek", "antigravity", "omp"},
	"member_manage.member_kind": {"exec", "design", "judge"},
	"member_manage.skill_mode":  {"auto", "manual", "off"},
	"topic_manage.action":       {"list", "create", "assign", "update"},
	"topic_manage.kind":         {"general", "feature", "bug", "investigate"},
	"topic_manage.status":       {"open", "resolved"},
}

type capabilities struct {
	SharedChat      bool `json:"shared_chat"`
	SharedWorkspace bool `json:"shared_workspace"`
	SharedFiles     bool `json:"shared_files"`
	Relay           bool `json:"relay"`
	Cron            bool `json:"cron"`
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
			case "cron":
				if !caps.Cron {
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
			case "id", "version", "limit", "after", "wait", "offset":
				typ = "integer"
			case "compact_percent":
				typ = "integer"
			case "immediate", "patches_only", "enabled", "include_history":
				typ = "boolean"
			}
			prop := map[string]any{"type": typ}
			if k == "skills" || k == "targets" {
				prop = map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
			}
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
	if len(args) > 0 || c.Args.ID < 0 || c.Args.After < 0 || c.Args.Version < 0 || c.Args.Wait < 0 || c.Args.Limit < 0 || c.Args.Offset < 0 || c.Args.Offset > 1000 || len(c.Args.Text) > 32768 || len(c.Args.Name) > 256 {
		return fmt.Errorf("invalid arguments")
	}
	a := c.Args
	if len(a.KnowledgeID) > 128 || strings.TrimSpace(a.KnowledgeID) != a.KnowledgeID || strings.ContainsAny(a.KnowledgeID, "\x00\r\n") {
		return fmt.Errorf("invalid knowledge_id")
	}
	if len(a.Handle) > 128 || len(a.DisplayName) > 256 || len(a.WorkDir) > 512 {
		return fmt.Errorf("invalid arguments")
	}
	if a.Model != nil && len(*a.Model) > 256 {
		return fmt.Errorf("invalid model")
	}
	if a.ThoughtLevel != nil && len(*a.ThoughtLevel) > 128 {
		return fmt.Errorf("invalid thought_level")
	}
	if a.RoleKind != nil && len(*a.RoleKind) > 128 {
		return fmt.Errorf("invalid role_kind")
	}
	if a.Remote != nil && len(*a.Remote) > 256 {
		return fmt.Errorf("invalid remote")
	}
	if a.Role != nil && len(*a.Role) > 4096 {
		return fmt.Errorf("invalid role")
	}
	if a.Persona != nil && len(*a.Persona) > 16384 {
		return fmt.Errorf("invalid persona")
	}
	if a.CompactPercent != nil && (*a.CompactPercent < 0 || *a.CompactPercent > 99) {
		return fmt.Errorf("invalid compact_percent")
	}
	if a.Skills != nil {
		if len(*a.Skills) > 100 {
			return fmt.Errorf("too many skills")
		}
		for _, skill := range *a.Skills {
			if len(skill) > 128 {
				return fmt.Errorf("invalid skill")
			}
		}
	}
	if len(a.Title) > 256 {
		return fmt.Errorf("invalid title")
	}
	if a.Description != nil && len(*a.Description) > 4096 {
		return fmt.Errorf("invalid description")
	}
	if a.DoneMeans != nil && len(*a.DoneMeans) > 2048 {
		return fmt.Errorf("invalid done_means")
	}
	if a.Targets != nil {
		if len(*a.Targets) > 20 {
			return fmt.Errorf("too many targets")
		}
		for _, target := range *a.Targets {
			if len(target) > 128 {
				return fmt.Errorf("invalid target")
			}
		}
	}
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
	case "channel_search":
		if a.Scope == "channel" {
			if a.KnowledgeID != "" {
				if strings.TrimSpace(a.Text) != "" || a.Limit != 0 || a.Offset != 0 || a.IncludeHistory {
					return fmt.Errorf("knowledge_id selects one detail; omit query and pagination")
				}
			} else if strings.TrimSpace(a.Text) == "" || a.Limit > 20 {
				return fmt.Errorf("channel knowledge search requires text and at most 20 items")
			}
		} else if strings.TrimSpace(a.Text) == "" || a.KnowledgeID != "" || a.IncludeHistory || a.Offset != 0 || a.Limit != 0 {
			return fmt.Errorf("knowledge fields require scope=channel")
		}
	case "artifact_read":
		if a.KnowledgeID != "" {
			if a.ID != 0 || a.Version != 0 || a.PatchesOnly || a.Action != "" && a.Action != "read" && a.Action != "download" {
				return fmt.Errorf("knowledge_id selects one exact artifact for read or download")
			}
			if a.Action != "download" && a.Path != "" {
				return fmt.Errorf("path requires download")
			}
		} else if a.Action != "list" && a.ID <= 0 {
			return fmt.Errorf("id required")
		}
		if a.Action == "download" && a.Path == "" {
			return fmt.Errorf("download filename required")
		}
	case "cron_manage":
		switch a.Action {
		case "create":
			if strings.TrimSpace(a.Name) == "" || strings.TrimSpace(a.Schedule) == "" || strings.TrimSpace(a.Text) == "" {
				return fmt.Errorf("create requires name, schedule, and text")
			}
		case "update":
			if strings.TrimSpace(a.JobID) == "" {
				return fmt.Errorf("update requires job_id")
			}
		case "toggle":
			if strings.TrimSpace(a.JobID) == "" || a.Enabled == nil {
				return fmt.Errorf("toggle requires job_id and enabled")
			}
		case "delete", "run_now":
			if strings.TrimSpace(a.JobID) == "" {
				return fmt.Errorf("%s requires job_id", a.Action)
			}
		}
	case "member_manage":
		switch a.Action {
		case "get":
			if strings.TrimSpace(a.MemberID) == "" && strings.TrimSpace(a.Target) == "" {
				return fmt.Errorf("get requires member_id or target")
			}
		case "create":
			if strings.TrimSpace(a.DisplayName) == "" && strings.TrimSpace(a.Name) == "" && strings.TrimSpace(a.ProfileID) == "" && strings.TrimSpace(a.Handle) == "" {
				return fmt.Errorf("create requires display_name, name, or profile_id")
			}
		case "update":
			if strings.TrimSpace(a.MemberID) == "" && strings.TrimSpace(a.Target) == "" {
				return fmt.Errorf("update requires member_id or target")
			}
			if strings.TrimSpace(a.Handle) != "" {
				return fmt.Errorf("handle cannot be modified after creation")
			}
		case "create_profile":
			if strings.TrimSpace(a.Name) == "" && strings.TrimSpace(a.DisplayName) == "" {
				return fmt.Errorf("create_profile requires name or display_name")
			}
		case "update_profile":
			if strings.TrimSpace(a.ProfileID) == "" {
				return fmt.Errorf("update_profile requires profile_id")
			}
			if strings.TrimSpace(a.Handle) != "" {
				return fmt.Errorf("handle cannot be modified after creation")
			}
		}
	case "topic_manage":
		switch a.Action {
		case "list":
		case "create":
			if strings.TrimSpace(a.Title) == "" {
				return fmt.Errorf("create requires title")
			}
			if strings.TrimSpace(a.Target) != "" || (a.Targets != nil && len(*a.Targets) > 0) {
				if strings.TrimSpace(a.Text) == "" {
					return fmt.Errorf("create with targets requires text")
				}
			}
		case "assign":
			if strings.TrimSpace(a.TopicID) == "" || strings.TrimSpace(a.Text) == "" ||
				(strings.TrimSpace(a.Target) == "" && (a.Targets == nil || len(*a.Targets) == 0)) {
				return fmt.Errorf("assign requires topic_id, text, and target or targets")
			}
		case "update":
			if strings.TrimSpace(a.TopicID) == "" {
				return fmt.Errorf("update requires topic_id")
			}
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
