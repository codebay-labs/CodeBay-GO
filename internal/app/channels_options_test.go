package app

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/remotecache"
	"github.com/egoist/mygo/ui"
)

func TestMemberOptionsColdStart(tst *testing.T) {
	a, _, _, mac := policyTestApp(tst, nil)
	server := &startServer{started: make(chan map[string]any, 1), closed: make(chan string, 1)}
	attachFakeDaemon(tst, a, server)
	a.openEditMemberModal(mac)
	st := a.channels
	st.memModalAgentsHost = "local"
	st.memModalAgentInstalls = map[string]string{mac.AgentKind: "fake"}
	tt := ui.NewTester(a.channelsModals, 900, 750)
	tt.Frame()
	click := func(label string) {
		tst.Helper()
		if err := tt.Click(label); err != nil {
			tst.Fatalf("click %s: %v; %v", label, err, tt.Texts())
		}
		tt.Frame()
	}
	if !tt.HasText("运行权限模式") || !tt.HasText("默认模型配置") || !tt.HasText("思考等级") {
		tst.Fatal(tt.Texts())
	}
	click("加载选项")
	var id string
	select {
	case args := <-server.started:
		id, _ = args["id"].(string)
		if !strings.HasPrefix(id, "chan:options-") || args["prompt"] != nil || args["cwd"] != mac.WorkDir {
			tst.Fatalf("unexpected option request: %v", args)
		}
	case <-time.After(2 * time.Second):
		tst.Fatal("no options session started")
	}
	meta := acpservice.MetaEvent{ID: id, Config: []acp.ConfigOption{
		{ID: "model", CurrentValue: "demo", Options: []acp.ConfigValue{{Value: "demo", Name: "Demo model"}}},
		{ID: "reasoning_effort", Category: "thought_level", CurrentValue: "medium", Options: []acp.ConfigValue{{Value: "low", Name: "Low"}, {Value: "high", Name: "High"}}},
		{ID: "access", Category: "mode", Options: []acp.ConfigValue{{Value: "ask", Name: "Ask"}, {Value: "plan", Name: "Plan"}}},
	}}
	payload, _ := json.Marshal(meta)
	a.applyAgentEvent(protocol.Event{Type: protocol.EventAgentMeta, Payload: payload})
	select {
	case closed := <-server.closed:
		if closed != id {
			tst.Fatalf("closed wrong session: %v", closed)
		}
	case <-time.After(2 * time.Second):
		tst.Fatal("options session leaked")
	}
	tt.Frame()
	click("默认（跟随 Agent）")
	click("Demo model")
	click("跟随模型默认")
	click("High")
	click("跟随默认设置")
	click("计划模式")
	click("保存更新")
	saved, err := st.store.GetMember(mac.ID)
	if err != nil || saved.Model != "demo" || saved.ThoughtLevel != "high" || saved.PermissionMode != "plan" {
		tst.Fatalf("member options not saved: %+v %v", saved, err)
	}
	a.openEditMemberModal(saved)
	tt.Frame()
	if !tt.HasText("计划模式") || !tt.HasText("demo") || !tt.HasText("high") {
		tst.Fatalf("saved options hidden: %v", tt.Texts())
	}
}

func TestMemberSaveUpdatesEveryLiveTopic(tst *testing.T) {
	a, ch, vm, mac := policyTestApp(tst, nil)
	server := &startServer{memberUpdates: make(chan protocol.Request, 16)}
	attachFakeDaemon(tst, a, server)
	st := a.channels
	for _, topic := range []string{ch.Topics[0].ID, "second"} {
		s := a.channelSession(ch.ID, topic, mac.ID, "")
		s.started = true
		s.agentKind = mac.AgentKind
		s.modes = []acp.ModeOption{{ID: "ask"}, {ID: "plan"}}
		s.config = []acp.ConfigOption{
			{ID: "provider-model", Category: "model", Options: []acp.ConfigValue{{Value: "model-a"}}},
			{ID: "effort", Category: "thought_level", Options: []acp.ConfigValue{{Value: "high"}}},
		}
	}
	a.channelSession(ch.ID, "third", vm.ID, "vm121").started = true
	a.openEditMemberModal(mac)
	st.memModalAutoApprove = true
	st.memModalMode = "plan"
	st.memModalModel = "model-a"
	st.memModalThought = "high"
	if !a.commitMemberModal() {
		tst.Fatal(st.memModalErr)
	}
	seen := map[string]map[string]string{}
	order := map[string][]string{}
	for range 8 {
		select {
		case r := <-server.memberUpdates:
			var p struct {
				ID      string
				Config  string `json:"config_id"`
				Value   string
				Enabled bool
			}
			if err := json.Unmarshal(r.Params, &p); err != nil {
				tst.Fatal(err)
			}
			if seen[p.ID] == nil {
				seen[p.ID] = map[string]string{}
			}
			if r.Method == protocol.MethodAgentAutoApprove && p.Enabled {
				seen[p.ID]["auto"] = "enabled"
			} else {
				seen[p.ID][p.Config] = p.Value
				order[p.ID] = append(order[p.ID], p.Config)
			}
		case <-time.After(2 * time.Second):
			tst.Fatalf("missing live updates: %v", seen)
		}
	}
	for _, topic := range []string{ch.Topics[0].ID, "second"} {
		key := channels.SessionKey(ch.ID, topic, mac.ID)
		got := seen[key]
		if got["auto"] != "enabled" || got["mode"] != "plan" || got["provider-model"] != "model-a" || got["thought_level"] != "high" {
			tst.Fatalf("wrong updates: %v", seen)
		}
		if len(order[key]) < 2 || order[key][0] != "provider-model" || order[key][1] != "thought_level" {
			tst.Fatalf("expected model before thought_level: %v", order[key])
		}
	}
	st.activeTopicID = "new-topic"
	if cat := a.memberCatalog(st, st.memberEndpoint()); len(cat.models) != 1 || len(cat.thoughts) != 1 || len(cat.modes) != 2 || cat.current != "" || cat.pending != "" {
		tst.Fatalf("wrong fallback options: %+v", cat)
	}
	st.memModalAgent = "codex"
	if cat := a.memberCatalog(st, st.memberEndpoint()); len(cat.models) > 0 || len(cat.thoughts) > 0 || len(cat.modes) > 0 {
		tst.Fatal("another engine's settings were offered")
	}
}

func TestMemberOptionsCachedByHostAndAgent(tst *testing.T) {
	a, ch, _, mac := policyTestApp(tst, nil)
	cache, err := remotecache.Open(filepath.Join(tst.TempDir(), "remote-cache.sqlite"))
	if err != nil {
		tst.Fatal(err)
	}
	defer cache.Close()
	a.remoteCache = cache

	// Store an entry older than the 15-minute cover TTL for local + mac.AgentKind.
	oldAt := time.Now().Add(-48 * time.Hour).Unix()
	a.saveMemberOptionsCache("", mac.AgentKind, agentCatalog{
		At: oldAt,
		Config: []acp.ConfigOption{
			{ID: "model", Category: "model", CurrentValue: "gemini-neon", Options: []acp.ConfigValue{
				{Value: "gemini-neon", Name: "Gemini Neon"},
				{Value: "gemini-lite", Name: "Gemini Lite"},
			}},
			{ID: "effort", Category: "thought_level", CurrentValue: "high", Options: []acp.ConfigValue{
				{Value: "low", Name: "Low"},
				{Value: "high", Name: "High"},
				{Value: "xhigh", Name: "XHigh"},
			}},
			{ID: "mode", Category: "mode", CurrentValue: "auto", Options: []acp.ConfigValue{
				{Value: "auto", Name: "Auto"},
				{Value: "plan", Name: "Plan"},
			}},
		},
		ModelThoughts: map[string][]acp.ConfigValue{
			"gemini-lite": {{Value: "low", Name: "Low"}},
		},
	})

	// A different member in a different WorkDir on the same host + agent must hit the local cache.
	otherDir := filepath.Join(tst.TempDir(), "another-repo")
	m2, err := a.channels.store.AddMember(channels.Member{
		ChannelID: ch.ID, Handle: "dev2", DisplayName: "Dev2",
		AgentKind: mac.AgentKind, WorkDir: otherDir, Enabled: true,
	})
	if err != nil {
		tst.Fatal(err)
	}
	a.openEditMemberModal(m2)
	st := a.channels
	choices := a.memberCatalog(st, st.memberEndpoint())
	if len(choices.models) != 2 || len(choices.thoughts) != 3 || len(choices.modes) != 2 {
		tst.Fatalf("expected persisted host+agent cache across workdirs: %+v", choices)
	}

	// Selecting gemini-lite switches thought choices to its model-specific options.
	st.memModalModel = "gemini-lite"
	choices = a.memberCatalog(st, st.memberEndpoint())
	if len(choices.thoughts) != 1 || choices.thoughts[0].Value != "low" {
		tst.Fatalf("expected model-specific thoughts for gemini-lite: %+v", choices.thoughts)
	}

	// A different host or different agent must not reuse local + mac.AgentKind cache.
	st.memModalRemote = "vm121"
	if remoteChoices := a.memberCatalog(st, st.memberEndpoint()); len(remoteChoices.models) > 0 || len(remoteChoices.modes) > 0 {
		tst.Fatalf("remote host reused local cache: %+v", remoteChoices)
	}
	st.memModalRemote = ""
	st.memModalAgent = "codex"
	if otherAgent := a.memberCatalog(st, st.memberEndpoint()); len(otherAgent.models) > 0 || len(otherAgent.modes) > 0 {
		tst.Fatalf("different agent reused cache: %+v", otherAgent)
	}

	// Live channel session EventAgentMeta must populate the host+agent cache.
	sess := a.channelSession(ch.ID, ch.Topics[0].ID, mac.ID, "vm121")
	sess.agentKind = "codex"
	metaPayload, _ := json.Marshal(acpservice.MetaEvent{
		ID: channels.SessionKey(ch.ID, ch.Topics[0].ID, mac.ID),
		Config: []acp.ConfigOption{
			{ID: "model", Category: "model", CurrentValue: "o3", Options: []acp.ConfigValue{{Value: "o3", Name: "o3"}}},
			{ID: "effort", Category: "thought_level", CurrentValue: "high", Options: []acp.ConfigValue{{Value: "high", Name: "High"}}},
		},
		Modes: []acp.ModeOption{{ID: "ask", Name: "Ask"}},
	})
	if !a.applyChannelAgentEvent(protocol.Event{Type: protocol.EventAgentMeta, Payload: metaPayload}) {
		tst.Fatal("channel meta event was not handled")
	}
	st.memModalRemote = "vm121"
	st.memModalAgent = "codex"
	st.memModalModel = ""
	if got := a.memberCatalog(st, st.memberEndpoint()); len(got.models) != 1 || len(got.thoughts) != 1 || len(got.modes) != 1 {
		tst.Fatalf("live meta did not populate host+agent cache: %+v", got)
	}
}

func TestMemberOptionsRefreshPreservesScroll(tst *testing.T) {
	a, _, _, mac := policyTestApp(tst, nil)
	cache, err := remotecache.Open(filepath.Join(tst.TempDir(), "scroll-cache.sqlite"))
	if err != nil {
		tst.Fatal(err)
	}
	defer cache.Close()
	a.remoteCache = cache
	a.saveMemberOptionsCache("", mac.AgentKind, agentCatalog{
		At: time.Now().Unix(),
		Config: []acp.ConfigOption{
			{ID: "model", Category: "model", Options: []acp.ConfigValue{{Value: "m1", Name: "Model 1"}}},
		},
		Modes: []acp.ModeOption{{ID: "ask", Name: "Ask"}},
	})
	server := &startServer{started: make(chan map[string]any, 1), closed: make(chan string, 1)}
	attachFakeDaemon(tst, a, server)
	a.openEditMemberModal(mac)
	st := a.channels
	st.memModalAgentsHost = "local"
	st.memModalAgentInstalls = map[string]string{mac.AgentKind: "fake"}

	// Compact height forces vertical scrolling inside the member modal body.
	tt := ui.NewTester(a.channelsModals, 680, 400)
	tt.Frame()
	scroll := st.memberModalScroll(0)
	if scroll.MaxY() <= 0 {
		tst.Fatalf("expected scrollable modal body, got maxY=%v", scroll.MaxY())
	}
	targetY := min(scroll.MaxY(), float32(120))
	scroll.ScrollTo(0, targetY)
	tt.Frame()
	beforeY := scroll.Y()
	if beforeY < targetY-1 {
		tst.Fatalf("scroll did not move before refresh: got %v want >= %v", beforeY, targetY-1)
	}

	if err := tt.Click("刷新选项"); err != nil {
		tst.Fatalf("click refresh: %v; %v", err, tt.Texts())
	}
	tt.Frame()
	if got := scroll.Y(); got < beforeY-1 {
		tst.Fatalf("scroll reset when starting refresh: got %v, before %v", got, beforeY)
	}

	var id string
	select {
	case args := <-server.started:
		id, _ = args["id"].(string)
	case <-time.After(2 * time.Second):
		tst.Fatal("refresh did not start options session")
	}
	metaPayload, _ := json.Marshal(acpservice.MetaEvent{
		ID: id,
		Config: []acp.ConfigOption{
			{ID: "model", Category: "model", CurrentValue: "m1", Options: []acp.ConfigValue{{Value: "m1", Name: "Model 1"}, {Value: "m2", Name: "Model 2"}}},
			{ID: "effort", Category: "thought_level", CurrentValue: "high", Options: []acp.ConfigValue{{Value: "low", Name: "Low"}, {Value: "high", Name: "High"}}},
		},
		Modes: []acp.ModeOption{{ID: "ask", Name: "Ask"}, {ID: "plan", Name: "Plan"}},
	})
	a.applyAgentEvent(protocol.Event{Type: protocol.EventAgentMeta, Payload: metaPayload})
	select {
	case <-server.closed:
	case <-time.After(2 * time.Second):
		tst.Fatal("options session did not close")
	}
	tt.Frame()
	if got := scroll.Y(); got < beforeY-1 {
		tst.Fatalf("scroll reset after refresh completed: got %v, before %v", got, beforeY)
	}
}

func TestMatchDefaultModelForRole(tst *testing.T) {
	models := []acp.ConfigValue{
		{Value: "claude-opus-4", Name: "Opus 4"},
		{Value: "claude-sonnet-4", Name: "Sonnet 4"},
		{Value: "claude-haiku-4", Name: "Haiku 4"},
	}
	thoughts := []acp.ConfigValue{
		{Value: "low", Name: "Low"},
		{Value: "medium", Name: "Medium"},
		{Value: "high", Name: "High"},
	}
	if m, th := matchDefaultModelForRole(channels.RoleDev, models, thoughts); m != "claude-opus-4" || th != "high" {
		tst.Fatalf("dev = (%q, %q)", m, th)
	}
	if m, th := matchDefaultModelForRole(channels.RoleBuild, models, thoughts); m != "claude-haiku-4" || th != "low" {
		tst.Fatalf("build = (%q, %q)", m, th)
	}
	if m, th := matchDefaultModelForRole(channels.RoleDesign, models, thoughts); m != "claude-opus-4" || th != "medium" {
		tst.Fatalf("design = (%q, %q)", m, th)
	}
	if m, th := matchDefaultModelForRole(channels.RoleDebug, models, thoughts); m != "claude-opus-4" || th != "high" {
		tst.Fatalf("debug = (%q, %q)", m, th)
	}
}
