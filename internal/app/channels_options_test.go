package app

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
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
	if !tt.HasText("运行权限模式") || !tt.HasText("默认模型配置") {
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
		{ID: "model", Options: []acp.ConfigValue{{Value: "demo", Name: "Demo model"}}},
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
	if err := tt.ChooseMenuItem("Demo model"); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	click("跟随默认设置")
	if err := tt.ChooseMenuItem("计划模式"); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	click("保存更新")
	saved, err := st.store.GetMember(mac.ID)
	if err != nil || saved.Model != "demo" || saved.PermissionMode != "plan" {
		tst.Fatalf("member options not saved: %+v %v", saved, err)
	}
	a.openEditMemberModal(saved)
	tt.Frame()
	if !tt.HasText("计划模式") || !tt.HasText("demo") {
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
		s.modes = []acp.ModeOption{{ID: "ask"}, {ID: "plan"}}
		s.config = []acp.ConfigOption{{ID: "provider-model", Category: "model", Options: []acp.ConfigValue{{Value: "model-a"}}}}
	}
	a.channelSession(ch.ID, "third", vm.ID, "vm121").started = true
	a.openEditMemberModal(mac)
	st.memModalAutoApprove = true
	st.memModalMode = "plan"
	st.memModalModel = "model-a"
	if !a.commitMemberModal() {
		tst.Fatal(st.memModalErr)
	}
	seen := map[string]map[string]string{}
	for range 6 {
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
			}
		case <-time.After(2 * time.Second):
			tst.Fatalf("missing live updates: %v", seen)
		}
	}
	for _, topic := range []string{ch.Topics[0].ID, "second"} {
		got := seen[channels.SessionKey(ch.ID, topic, mac.ID)]
		if got["auto"] != "enabled" || got["mode"] != "plan" || got["provider-model"] != "model-a" {
			tst.Fatalf("wrong updates: %v", seen)
		}
	}
	st.activeTopicID = "new-topic"
	if cat := a.memberCatalog(st, st.memberEndpoint()); len(cat.models) != 1 || len(cat.modes) != 2 || cat.current != "" || cat.pending != "" {
		tst.Fatalf("wrong fallback options: %+v", cat)
	}
	st.memModalAgent = "codex"
	if cat := a.memberCatalog(st, st.memberEndpoint()); len(cat.models) > 0 || len(cat.modes) > 0 {
		tst.Fatal("another engine's settings were offered")
	}
}
