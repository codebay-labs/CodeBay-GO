package channelmcp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestChannelMCPReplayAfterLostReply(t *testing.T) {
	var b Broker
	var r Router
	var calls atomic.Int64
	var drop atomic.Bool
	r.Bind("member", func(_ Ticket, c Call) Result { calls.Add(1); return Result{Data: c.Data} })
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	rpc := func(_ string, p, out any) error {
		f := p.(Frame)
		if f.Push && f.Offset == chunk && !drop.Swap(true) {
			return errors.New("temporary disconnect")
		}
		raw, _ := json.Marshal(f)
		v, err := b.Exchange(ctx, raw)
		if err != nil || out == nil {
			return err
		}
		*out.(*Frame) = v.(Frame)
		return nil
	}
	emit := func(_ string, p any) { raw, _ := json.Marshal(p); r.Dispatch(raw, rpc) }
	result := b.call(ctx, Ticket{ID: "member", Turn: 1}, true, Call{Data: make([]byte, 2*chunk)}, emit)
	if !drop.Load() || calls.Load() != 1 || len(result.Data) != 2*chunk {
		t.Fatal(result.Error, calls.Load(), len(result.Data))
	}
}
func TestChannelMCPFilesRootAndDigest(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	os.WriteFile(filepath.Join(outside, "private"), []byte("private"), 0600)
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skip(err)
	}
	for _, p := range []string{"../private", "/etc/private", ".hidden", "link/private"} {
		r := withFiles(root, Call{Name: "artifact_publish", Args: Args{Path: p}}, func(c Call) Result {
			if c.Name != "check.artifact_publish" {
				t.Fatal("escaped file root")
			}
			return Result{}
		})
		if r.Error == "" {
			t.Fatal(p)
		}
	}
	save := func(data, digest string) Result {
		return withFiles(root, Call{Name: "artifact_read", Args: Args{Action: "download", ID: 1, Path: "report"}}, func(Call) Result { return Result{Data: []byte(data), Digest: digest} })
	}
	if save("one", "bad").Error == "" || save("one", Hash([]byte("one"))).Error != "" || save("two", Hash([]byte("two"))).Error == "" {
		t.Fatal("expected verified non-overwriting download")
	}
}

func TestChannelMCPPublishRequiresPermissionBeforeRead(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "report"), []byte("not shared"), 0600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	res := withFiles(root, Call{Name: "artifact_publish", Args: Args{Path: "report"}}, func(c Call) Result {
		calls++
		if c.Name != "check.artifact_publish" || len(c.Data) > 0 {
			t.Fatal("file transferred before authorization")
		}
		return Result{Error: "disabled"}
	})
	if calls != 1 || res.Error != "disabled" {
		t.Fatal(res, calls)
	}
}

func TestToolsForEightAndDynamicPruning(t *testing.T) {
	all := toolsFor(&capabilities{SharedChat: true, SharedWorkspace: true, SharedFiles: true, Relay: true})
	if len(all) != 10 {
		t.Fatalf("expected 10 consolidated tools, got %d", len(all))
	}
	minimal := toolsFor(&capabilities{})
	names := map[string]bool{}
	var memberManage map[string]any
	var topicManage map[string]any
	for _, raw := range minimal {
		m := raw.(map[string]any)
		names[m["name"].(string)] = true
		if m["name"].(string) == "member_manage" {
			memberManage = m
		}
		if m["name"].(string) == "topic_manage" {
			topicManage = m
		}
	}
	if len(names) != 4 || !names["member_list"] || !names["task_report"] || !names["member_manage"] || !names["topic_manage"] {
		t.Fatalf("unexpected minimal tool list: %v", names)
	}
	if memberManage == nil {
		t.Fatal("member_manage missing when all capability flags are false")
	}
	if topicManage == nil {
		t.Fatal("topic_manage missing when all capability flags are false")
	}
	props := memberManage["inputSchema"].(map[string]any)["properties"].(map[string]any)
	skillsProp, ok := props["skills"].(map[string]any)
	if !ok || skillsProp["type"] != "array" {
		t.Fatalf("member_manage.skills schema = %+v", props["skills"])
	}
	items, ok := skillsProp["items"].(map[string]any)
	if !ok || items["type"] != "string" {
		t.Fatalf("member_manage.skills items = %+v", skillsProp["items"])
	}
	compactProp, ok := props["compact_percent"].(map[string]any)
	if !ok || compactProp["type"] != "integer" {
		t.Fatalf("member_manage.compact_percent schema = %+v", props["compact_percent"])
	}
	for _, op := range specs {
		if op.name == "member_manage" && op.cap != "" {
			t.Fatalf("member_manage cap = %q, want empty for default-on", op.cap)
		}
		if op.name == "topic_manage" && op.cap != "" {
			t.Fatalf("topic_manage cap = %q, want empty for default-on", op.cap)
		}
	}
	topicProps := topicManage["inputSchema"].(map[string]any)["properties"].(map[string]any)
	targetsProp, ok := topicProps["targets"].(map[string]any)
	if !ok || targetsProp["type"] != "array" {
		t.Fatalf("topic_manage.targets schema = %+v", topicProps["targets"])
	}
	targetItems, ok := targetsProp["items"].(map[string]any)
	if !ok || targetItems["type"] != "string" {
		t.Fatalf("topic_manage.targets items = %+v", targetsProp["items"])
	}
	for _, name := range []string{"workspace_add_fact", "workspace_note", "workspace_get_conclusion", "member_skills", "channel_reply", "channel_read", "verify", "verify_report", "verify_request", "artifact_download", "change_publish", "task_create"} {
		if err := Validate(Call{Name: name, Args: Args{Text: "ok"}}); err == nil || !strings.Contains(err.Error(), "unknown tool") {
			t.Fatalf("old tool still recognized: %s", name)
		}
	}
	for _, call := range []Call{
		{Name: "channel_messages", Args: Args{Mode: "reply", Text: "reply"}},
		{Name: "member_dispatch", Args: Args{Mode: "verify", Target: "qa", Text: "check"}},
		{Name: "member_dispatch", Args: Args{Mode: "typo", Target: "qa", Text: "check"}},
		{Name: "task_report", Args: Args{Status: "pass", Text: "ok"}},
	} {
		if err := Validate(call); err == nil {
			t.Fatalf("invalid call accepted: %v", call)
		}
	}
}

// Exercise the same broker with both a local hub and an SSH owner. Include
// discovery, resource reads/sync and file preflights, not just tools/list.
func TestChannelMCPRoutesEveryOperation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var b Broker
	var r Router
	b.SetDirectHandler(func(_ Ticket, c Call) Result { return Result{Text: "local:" + c.Name} })
	r.Bind("remote", func(tk Ticket, c Call) Result {
		if tk.Attempt != "run" || tk.Turn != 42 || tk.ID != "remote" {
			return Result{Error: "incorrect session or turn"}
		}
		return Result{Text: "owner:" + c.Name}
	})
	emit := func(_ string, p any) {
		raw, _ := json.Marshal(p)
		r.Dispatch(raw, func(_ string, v, out any) error {
			data, _ := json.Marshal(v)
			got, err := b.Exchange(ctx, data)
			if err == nil && out != nil {
				*out.(*Frame) = got.(Frame)
			}
			return err
		})
	}
	names := []string{"_capabilities", "check.artifact_publish"}
	for _, op := range specs {
		names = append(names, op.name)
	}
	for _, name := range names {
		if got := b.call(ctx, Ticket{ID: "remote", Turn: 42, Attempt: "run"}, true, Call{Name: name}, emit); got.Text != "owner:"+name {
			t.Fatalf("remote %s: %+v", name, got)
		}
		if got := b.call(ctx, Ticket{ID: "local", Turn: 42, Attempt: "run"}, false, Call{Name: name}, nil); got.Text != "local:"+name {
			t.Fatalf("local %s: %+v", name, got)
		}
	}
}

func TestChannelMCPStdioSurface(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var broker Broker
	broker.SetDirectHandler(func(ticket Ticket, call Call) Result {
		if ticket.Attempt != "turn7" {
			return Result{Error: "missing attempt"}
		}
		switch call.Name {
		case "_capabilities":
			return Result{Text: `{"shared_chat":true,"shared_workspace":true,"shared_files":true,"relay":true,"cron":true}`}
		case "channel_messages":
			return Result{Text: call.Args.Mode}
		}
		return Result{Error: "unexpected call"}
	})
	config, err := broker.Open(ctx, "fixture", t.TempDir(), false, func() (int64, string) { return 7, "turn7" }, nil)
	if err != nil {
		t.Fatal(err)
	}
	socket := config[0]["args"].([]string)[1]
	input := strings.NewReader(`{"id":1,"method":"tools/list"}
{"id":2,"method":"resources/read","params":{"uri":"codebay://topic/events"}}
{"id":3,"method":"tools/call","params":{"name":"workspace_note","arguments":{"kind":"fact","text":"no"}}}
{"id":4,"method":"tools/call","params":{"name":"workspace_get","arguments":{"section":"conclusion"}}}
{"id":5,"method":"tools/call","params":{"name":"channel_messages","arguments":{"mode":"sync","after":6}}}
`)
	var out strings.Builder
	Serve(socket, input, &out)
	decoder := json.NewDecoder(strings.NewReader(out.String()))
	for id := 1; id <= 5; id++ {
		var response struct {
			ID     int
			Result struct {
				Tools             []struct{ Name string }
				Contents, Content []struct{ Text string }
				IsError           bool
			}
		}
		if err := decoder.Decode(&response); err != nil || response.ID != id {
			t.Fatal(err, response)
		}
		r := response.Result
		switch id {
		case 1:
			var names []string
			for _, tool := range r.Tools {
				names = append(names, tool.Name)
			}
			if strings.Join(names, ",") != "channel_messages,channel_search,workspace_get,member_list,member_dispatch,task_report,artifact_publish,artifact_read,cron_manage,member_manage,topic_manage" {
				t.Fatal(names)
			}
		case 2:
			if len(r.Contents) != 1 || r.Contents[0].Text != "recent" {
				t.Fatal(r)
			}
		case 3, 4:
			if !r.IsError || len(r.Content) != 1 || !strings.Contains(r.Content[0].Text, "unknown") {
				t.Fatal(r)
			}
		case 5:
			if r.IsError || len(r.Content) != 1 || r.Content[0].Text != "sync" {
				t.Fatal(r)
			}
		}
	}
}

func TestValidateCronManage(t *testing.T) {
	enabled := false
	bad := []Call{
		{Name: "cron_manage", Args: Args{Action: "create", Name: "日报"}},
		{Name: "cron_manage", Args: Args{Action: "toggle", JobID: "cron_1"}},
		{Name: "cron_manage", Args: Args{Action: "delete"}},
		{Name: "cron_manage", Args: Args{Action: "update"}},
	}
	for _, c := range bad {
		if err := Validate(c); err == nil {
			t.Errorf("expected Validate(%+v) error", c)
		}
	}
	good := []Call{
		{Name: "cron_manage", Args: Args{Action: "list"}},
		{Name: "cron_manage", Args: Args{Action: "create", Name: "日报", Schedule: "0 9 * * *", Text: "总结改动"}},
		{Name: "cron_manage", Args: Args{Action: "toggle", JobID: "cron_1", Enabled: &enabled}},
		{Name: "cron_manage", Args: Args{Action: "runs", Limit: 10}},
	}
	for _, c := range good {
		if err := Validate(c); err != nil {
			t.Errorf("unexpected Validate(%+v) error: %v", c, err)
		}
	}
}

func TestMemberManageValidation(t *testing.T) {
	strPtr := func(s string) *string { return &s }
	intPtr := func(i int) *int { return &i }
	skillsPtr := func(s []string) *[]string { return &s }
	bad := []Call{
		{Name: "member_manage", Args: Args{Action: "delete"}},
		{Name: "member_manage", Args: Args{Action: "get"}},
		{Name: "member_manage", Args: Args{Action: "create"}},
		{Name: "member_manage", Args: Args{Action: "update"}},
		{Name: "member_manage", Args: Args{Action: "create_profile"}},
		{Name: "member_manage", Args: Args{Action: "update_profile"}},
		{Name: "member_manage", Args: Args{Action: "create", Handle: "helper", AgentKind: "bogus"}},
		{Name: "member_manage", Args: Args{Action: "create_profile", Name: "helper", AgentKind: "bogus"}},
		{Name: "member_manage", Args: Args{Action: "create", Handle: "helper", MemberKind: "bogus"}},
		{Name: "member_manage", Args: Args{Action: "create_profile", Name: "helper", SkillMode: "bogus"}},
		{Name: "member_manage", Args: Args{Action: "update", MemberID: "mem_1", Role: strPtr(strings.Repeat("r", 4097))}},
		{Name: "member_manage", Args: Args{Action: "update", MemberID: "mem_1", Persona: strPtr(strings.Repeat("p", 16385))}},
		{Name: "member_manage", Args: Args{Action: "create", Handle: strings.Repeat("h", 129)}},
		{Name: "member_manage", Args: Args{Action: "create", Handle: "helper", DisplayName: strings.Repeat("d", 257)}},
		{Name: "member_manage", Args: Args{Action: "create", Handle: "helper", WorkDir: strings.Repeat("w", 513)}},
		{Name: "member_manage", Args: Args{Action: "update", MemberID: "mem_1", Model: strPtr(strings.Repeat("m", 257))}},
		{Name: "member_manage", Args: Args{Action: "update", MemberID: "mem_1", ThoughtLevel: strPtr(strings.Repeat("t", 129))}},
		{Name: "member_manage", Args: Args{Action: "update", MemberID: "mem_1", RoleKind: strPtr(strings.Repeat("k", 129))}},
		{Name: "member_manage", Args: Args{Action: "update", MemberID: "mem_1", Remote: strPtr(strings.Repeat("x", 257))}},
		{Name: "member_manage", Args: Args{Action: "update", MemberID: "mem_1", CompactPercent: intPtr(-1)}},
		{Name: "member_manage", Args: Args{Action: "update", MemberID: "mem_1", CompactPercent: intPtr(100)}},
		{Name: "member_manage", Args: Args{Action: "update", MemberID: "mem_1", Skills: skillsPtr(make([]string, 101))}},
		{Name: "member_manage", Args: Args{Action: "update", MemberID: "mem_1", Skills: skillsPtr([]string{strings.Repeat("s", 129)})}},
		{Name: "member_manage", Args: Args{Action: "update", MemberID: "mem_1", Handle: "renamed"}},
		{Name: "member_manage", Args: Args{Action: "update_profile", ProfileID: "prof_1", Handle: "renamed"}},
	}
	for _, c := range bad {
		if err := Validate(c); err == nil {
			t.Errorf("expected Validate(%+v) error", c)
		}
	}
	good := []Call{
		{Name: "member_manage", Args: Args{Action: "get", MemberID: "mem_1"}},
		{Name: "member_manage", Args: Args{Action: "get", Target: "helper"}},
		{Name: "member_manage", Args: Args{Action: "profiles"}},
		{Name: "member_manage", Args: Args{Action: "profiles", Text: "helper"}},
		{Name: "member_manage", Args: Args{Action: "create", Handle: "helper"}},
		{Name: "member_manage", Args: Args{Action: "create", DisplayName: "Helper Bot"}},
		{Name: "member_manage", Args: Args{Action: "create", ProfileID: "prof_1"}},
		{Name: "member_manage", Args: Args{Action: "update", MemberID: "mem_1", CompactPercent: intPtr(0)}},
		{Name: "member_manage", Args: Args{Action: "update", Target: "helper", CompactPercent: intPtr(99)}},
		{Name: "member_manage", Args: Args{Action: "create_profile", Name: "helper"}},
		{Name: "member_manage", Args: Args{Action: "create_profile", DisplayName: "helper"}},
		{Name: "member_manage", Args: Args{Action: "update_profile", ProfileID: "prof_1", Skills: skillsPtr([]string{})}},
		{Name: "member_manage", Args: Args{Action: "update", MemberID: "mem_1", Model: strPtr(""), ThoughtLevel: strPtr(""), Role: strPtr(""), Persona: strPtr("")}},
	}
	for _, c := range good {
		if err := Validate(c); err != nil {
			t.Errorf("unexpected Validate(%+v) error: %v", c, err)
		}
	}
	empty := []string{}
	clearRaw, err := json.Marshal(Args{Action: "update", MemberID: "mem_1", Skills: &empty})
	if err != nil || !strings.Contains(string(clearRaw), `"skills":[]`) {
		t.Fatalf("explicit empty skills must be serialized for clearing: %s %v", clearRaw, err)
	}
	omitRaw, err := json.Marshal(Args{Action: "update", MemberID: "mem_1"})
	if err != nil || strings.Contains(string(omitRaw), `"skills"`) {
		t.Fatalf("omitted skills must not be serialized: %s %v", omitRaw, err)
	}
}

func TestTopicManageValidation(t *testing.T) {
	strPtr := func(s string) *string { return &s }
	targetsPtr := func(s []string) *[]string { return &s }
	manyTargets := make([]string, 21)
	for i := range manyTargets {
		manyTargets[i] = "dev-a"
	}
	bad := []Call{
		{Name: "topic_manage", Args: Args{}},
		{Name: "topic_manage", Args: Args{Action: "delete", TopicID: "top_1"}},
		{Name: "topic_manage", Args: Args{Action: "list", Status: "archived"}},
		{Name: "topic_manage", Args: Args{Action: "create"}},
		{Name: "topic_manage", Args: Args{Action: "create", Title: "   "}},
		{Name: "topic_manage", Args: Args{Action: "create", Title: "ok", Kind: "chore"}},
		{Name: "topic_manage", Args: Args{Action: "create", Title: "ok", Target: "dev-a"}},
		{Name: "topic_manage", Args: Args{Action: "create", Title: "ok", Targets: targetsPtr([]string{"dev-a"})}},
		{Name: "topic_manage", Args: Args{Action: "create", Title: strings.Repeat("t", 257)}},
		{Name: "topic_manage", Args: Args{Action: "create", Title: "ok", Description: strPtr(strings.Repeat("d", 4097))}},
		{Name: "topic_manage", Args: Args{Action: "create", Title: "ok", DoneMeans: strPtr(strings.Repeat("m", 2049))}},
		{Name: "topic_manage", Args: Args{Action: "create", Title: "ok", Text: "work", Targets: targetsPtr(manyTargets)}},
		{Name: "topic_manage", Args: Args{Action: "create", Title: "ok", Text: "work", Targets: targetsPtr([]string{strings.Repeat("x", 129)})}},
		{Name: "topic_manage", Args: Args{Action: "assign", Text: "work", Target: "dev-a"}},
		{Name: "topic_manage", Args: Args{Action: "assign", TopicID: "top_1", Target: "dev-a"}},
		{Name: "topic_manage", Args: Args{Action: "assign", TopicID: "top_1", Text: "work"}},
		{Name: "topic_manage", Args: Args{Action: "assign", TopicID: "top_1", Text: "work", Targets: targetsPtr([]string{})}},
		{Name: "topic_manage", Args: Args{Action: "update"}},
		{Name: "topic_manage", Args: Args{Action: "update", TopicID: "top_1", Kind: "chore"}},
		{Name: "topic_manage", Args: Args{Action: "update", TopicID: "top_1", Status: "archived"}},
	}
	for _, c := range bad {
		if err := Validate(c); err == nil {
			t.Errorf("expected Validate(%+v) error", c)
		}
	}
	good := []Call{
		{Name: "topic_manage", Args: Args{Action: "list"}},
		{Name: "topic_manage", Args: Args{Action: "list", Status: "open", Text: "login", Limit: 10}},
		{Name: "topic_manage", Args: Args{Action: "create", Title: "fix login timeout"}},
		{Name: "topic_manage", Args: Args{Action: "create", Title: "fix login timeout", Kind: "bug", Description: strPtr("details"), DoneMeans: strPtr("tests pass")}},
		{Name: "topic_manage", Args: Args{Action: "create", Title: "fix login timeout", Target: "dev-a", Text: "investigate"}},
		{Name: "topic_manage", Args: Args{Action: "create", Title: "fix login timeout", Targets: targetsPtr([]string{"dev-a", "qa-b"}), Text: "investigate"}},
		{Name: "topic_manage", Args: Args{Action: "assign", TopicID: "top_1", Text: "work", Target: "dev-a"}},
		{Name: "topic_manage", Args: Args{Action: "assign", TopicID: "top_1", Text: "work", Targets: targetsPtr([]string{"dev-a", "qa-b"}), Immediate: true}},
		{Name: "topic_manage", Args: Args{Action: "update", TopicID: "top_1"}},
		{Name: "topic_manage", Args: Args{Action: "update", TopicID: "top_1", Title: "renamed", Kind: "feature", Description: strPtr(""), DoneMeans: strPtr(""), Status: "resolved"}},
	}
	for _, c := range good {
		if err := Validate(c); err != nil {
			t.Errorf("unexpected Validate(%+v) error: %v", c, err)
		}
	}
}
