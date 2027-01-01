package app

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/workspace"
	"github.com/egoist/mygo/ui"
)

// TestReadmeChannelsScreens renders the shipping UI against an isolated fictional
// team. No model, SSH machine, live database or user's conversation is contacted.
func TestReadmeChannelsScreens(tst *testing.T) {
	dir := os.Getenv("CODEBAY_README_CHANNEL_DIR")
	if dir == "" {
		tst.Skip("opt-in public README screenshot fixture")
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		tst.Fatal(err)
	}
	settingsTestHome(tst)
	root, project := dockTestRepo(tst)
	project.Name = "Harbor Studio"
	a := dockTestApp(tst, project, root)
	h := mountChannelsDaemon(tst, a, &stubChannelDriver{})
	now := time.Now()
	check := func(err error) {
		tst.Helper()
		if err != nil {
			tst.Fatal(err)
		}
	}
	roles := []struct {
		name, handle, agent, avatar, host, role string
		kind                                    channels.MemberKind
		roleKind                                channels.RoleKind
	}{
		{"架构师 Nova", "nova", "codex", "portrait:12", "", "技术方案、API 设计", channels.MemberDesign, channels.RoleDesign},
		{"高级开发 Atlas", "atlas", "claudeCode", "portrait:14", "build-node", "服务实现、代码变更", channels.MemberExec, channels.RoleDev},
		{"测试专家 Pico", "pico", "deepSeek", "portrait:3", "qa-node", "回归与边界排查", channels.MemberExec, channels.RoleDebug},
		{"设计师 Echo", "echo", "antigravity", "portrait:8", "", "独立原型、UI 设计", channels.MemberDesign, channels.RoleDesign},
		{"验收官 Milo", "milo", "openCode", "portrait:7", "", "只读评审与验收", channels.MemberJudge, channels.RoleReview},
	}
	profiles := make([]channels.MemberProfile, len(roles))
	for i, r := range roles {
		var err error
		path := root
		if r.host != "" {
			path = "/srv/harbor"
		}
		profiles[i], err = h.store.CreateMemberProfile(channels.MemberProfile{Handle: r.handle, Name: r.name, AgentKind: r.agent, Avatar: r.avatar, Remote: r.host, WorkDir: path, Role: r.role, Kind: r.kind, RoleKind: r.roleKind, SkillMode: channels.SkillOff})
		check(err)
	}
	createGroup := func(id, name, avatar string, pinned bool, selected []int, topics []channels.Topic) channels.Channel {
		members := []channels.Member{}
		for _, i := range selected {
			p := profiles[i]
			members = append(members, channels.Member{ID: fmt.Sprintf("%s-%s", id, p.Handle), Handle: p.Handle, DisplayName: p.Name, Avatar: p.Avatar, AgentKind: p.AgentKind, Remote: p.Remote, WorkDir: p.WorkDir, Role: p.Role, Kind: p.Kind, RoleKind: p.RoleKind, ProfileID: p.ID, SkillMode: channels.SkillOff, Enabled: true})
		}
		ch, err := h.store.CreateChannel(channels.Channel{ID: id, ProjectKey: project.Name, Name: name, Avatar: avatar, Pinned: pinned, Description: "示例项目多 Agent 协作", Members: members, Topics: topics, LeadMemberID: members[0].ID})
		check(err)
		return ch
	}
	topic := func(id, title string, kind channels.TopicKind, main bool) channels.Topic {
		return channels.Topic{ID: id, Title: title, Kind: kind, Status: channels.TopicOpen, IsMain: main}
	}
	team := createGroup("harbor-dev", "Harbor 研发", "text:ring:5", true, []int{0, 1, 2, 3, 4}, []channels.Topic{
		topic("harbor-main", "默认对话", channels.TopicGeneral, true),
		{ID: "harbor-retry", Title: "订单回调与幂等改造", Kind: channels.TopicFeature, Status: channels.TopicOpen, DoneMeans: "重复回调不会重复扣减库存，重试可取消；设计 Demo 可交互预览。"},
		topic("harbor-login", "登录重试退避", channels.TopicBug, false),
		topic("harbor-queue", "队列积压排查", channels.TopicInvestigate, false),
	})
	design := createGroup("studio-design", "产品设计", "text:ring:1", true, []int{3, 0, 4}, []channels.Topic{topic("design-main", "默认对话", channels.TopicGeneral, true), topic("design-dashboard", "客户运营工作台", channels.TopicFeature, false), topic("design-icons", "品牌与交互规范", channels.TopicGeneral, false)})
	qa := createGroup("studio-qa", "质量保障", "text:ring:3", true, []int{2, 4, 1}, []channels.Topic{topic("qa-main", "默认对话", channels.TopicGeneral, true), topic("qa-regression", "多端自动化回归", channels.TopicInvestigate, false), topic("qa-permission", "权限边界校验", channels.TopicBug, false)})
	ops := createGroup("studio-ops", "基础设施", "group:9", true, []int{1, 0, 2}, []channels.Topic{topic("ops-main", "默认对话", channels.TopicGeneral, true), topic("ops-deploy", "灰度发布与回滚", channels.TopicFeature, false)})
	appendMsg := func(ch channels.Channel, tid string, member *channels.Member, body string, trigger int64, ago time.Duration, tools ...channels.ToolSummary) channels.Message {
		m := channels.Message{ChannelID: ch.ID, TopicID: tid, SenderType: channels.SenderUser, SenderName: "产品负责人", Status: channels.MessageDone, Text: body, TriggerID: trigger, CreatedAt: now.Add(-ago), Source: channels.SourceCodeBayUI, Tools: tools}
		if member != nil {
			m.SenderType = channels.SenderMember
			m.SenderID = member.ID
			m.SenderName = member.Label()
			m.SenderHandle = member.Handle
			m.SenderKind = member.AgentKind
			m.SenderRemote = member.Remote
		}
		out, err := h.store.AppendMessage(m)
		check(err)
		return out
	}
	for _, g := range []channels.Channel{team, design, qa, ops} {
		for idx, t := range g.Topics {
			if t.ID == "harbor-retry" {
				continue
			}
			m := g.Members[idx%len(g.Members)]
			u := appendMsg(g, t.ID, nil, "同步本阶段进度，给出下一步安排。", 0, time.Duration(65+idx*13)*time.Minute)
			appendMsg(g, t.ID, &m, "已整理完成当前任务与后续验收项。", u.ID, time.Duration(55+idx*13)*time.Minute)
		}
	}
	for i := 0; i < 3; i++ {
		dm, err := h.store.FindOrCreateDMByProfile(profiles[i])
		check(err)
		check(h.store.SetChannelPinned(dm.ID, i == 0))
		top, _ := dm.MainTopic()
		m, _ := dm.DMMember()
		appendMsg(dm, top.ID, &m, []string{"架构评审已整理，建议先验证接口契约。", "工作树已就绪，下一轮继续实现。", "回归通过，等待确认发布。"}[i], 0, time.Duration(40+i*18)*time.Minute)
	}
	tRetry, _ := team.TopicByID("harbor-retry")
	pick := func(handle string) channels.Member {
		for _, m := range team.Members {
			if m.Handle == handle {
				return m
			}
		}
		tst.Fatalf("member %s missing", handle)
		return channels.Member{}
	}
	nova, atlas, pico, echo, milo := pick("nova"), pick("atlas"), pick("pico"), pick("echo"), pick("milo")
	u := appendMsg(team, tRetry.ID, nil, "@Nova 设计订单回调的指数退避和幂等方案，@Atlas 实现后请 @Pico 做回归，最后交给 @Milo 验收。", 0, 17*time.Minute)
	reply := appendMsg(team, tRetry.ID, &nova, "方案确认：**幂等键 + 指数退避 + 有界重试**。\n\n- 首次等待 1 秒，最大间隔 30 秒。\n- 重复事件使用同一幂等键。\n- `context.Context` 取消时立即停止重试。", u.ID, 14*time.Minute, channels.ToolSummary{CallID: "read-a", Name: "Read", Kind: "read", Status: "completed", Detail: "docs/architecture.md"})
	dev := appendMsg(team, tRetry.ID, &atlas, "已完成服务端实现，调用方无需改变。提交了重试策略与回调幂等检查。", reply.ID, 12*time.Minute, channels.ToolSummary{CallID: "edit-a", Name: "Edit", Kind: "edit", Status: "completed", Detail: "internal/orders/retry.go"}, channels.ToolSummary{CallID: "edit-b", Name: "Edit", Kind: "edit", Status: "completed", Detail: "internal/api/callback.go"})
	diff := []byte("diff --git a/internal/orders/retry.go b/internal/orders/retry.go\n--- a/internal/orders/retry.go\n+++ b/internal/orders/retry.go\n@@ -12,1 +12,2 @@\n- return time.Second\n+ delay := time.Second << attempt\n+ return min(delay, 30*time.Second)\n")
	hash := fmt.Sprintf("%x", sha256.Sum256(diff))
	check(h.store.PutDeliverable(channels.Deliverable{ID: "harbor-dev-audit", ChannelID: team.ID, TopicID: tRetry.ID, MessageID: dev.ID, RequestMessageID: u.ID, RequestTitle: u.Text, RequestCreatedAt: u.CreatedAt.UnixMilli(), MemberID: atlas.ID, Author: atlas.Label(), Host: atlas.Remote, Workdir: atlas.WorkDir, Kind: "turn", Title: "指数退避与幂等实现", Status: "done", Coverage: "complete", CreatedAt: dev.CreatedAt.UnixMilli(), Version: 1, Changes: []channels.DeliverableChange{{Path: "internal/orders/retry.go", Operation: "modified", Added: 18, Removed: 4, PatchBlob: hash, Attribution: "observed"}}}, map[string][]byte{hash: diff}))
	q := appendMsg(team, tRetry.ID, &pico, "完成回归验证：正常回调、重复投递、超时重试和取消全部通过。", dev.ID, 8*time.Minute, channels.ToolSummary{CallID: "test-a", Name: "Run go test", Kind: "execute", Status: "completed", Command: "go test ./internal/orders ./internal/api", Output: "ok example.com/harbor/internal/orders\nok example.com/harbor/internal/api"})
	check(h.store.PutDeliverable(channels.Deliverable{ID: "harbor-qa-audit", ChannelID: team.ID, TopicID: tRetry.ID, MessageID: q.ID, RequestMessageID: u.ID, RequestTitle: u.Text, RequestCreatedAt: u.CreatedAt.UnixMilli(), MemberID: pico.ID, Author: pico.Label(), Host: pico.Remote, Kind: "turn", Title: "回归验收", Status: "done", Coverage: "complete", CreatedAt: q.CreatedAt.UnixMilli(), Version: 1, Tests: []channels.DeliverableTest{{Name: "go test ./internal/orders ./internal/api", Status: "passed", Output: "24 tests passed"}}}, nil))
	appendMsg(team, tRetry.ID, &milo, "验收通过。退避上限、取消及幂等性均符合约定。", q.ID, 7*time.Minute)
	// This separate demand uses the real dispatch/publish path with a stub ACP driver.
	_, err := h.hub.SendUserMessageWithMentions(context.Background(), team.ID, tRetry.ID, "@Echo 生成订单重试监控工作台的 HTML 原型与完整资源包，提供可直接预览的交付物。", []string{echo.ID}, nil)
	check(err)
	h.settle()
	ticket := channelmcp.Ticket{ID: channels.SessionKey(team.ID, tRetry.ID, echo.ID), Turn: h.hub.MemberStatus(team.ID, tRetry.ID, echo.ID).ActiveMsgID}
	html := []byte("<!doctype html><html><head><meta charset=utf-8><style>body{font:16px system-ui;background:#f1f6ff;color:#123;padding:32px}button{background:#176adb;color:white;border:0;border-radius:12px;padding:12px}</style></head><body><h1>Harbor 订单监控</h1><p>待重试 12 · 成功 98% · 失败 2</p><button onclick=\"this.textContent='已刷新'\">刷新状态</button></body></html>")
	var archive bytes.Buffer
	zipper := zip.NewWriter(&archive)
	entry, e := zipper.Create("index.html")
	check(e)
	_, e = entry.Write(html)
	check(e)
	check(zipper.Close())
	for _, f := range []struct {
		name string
		data []byte
	}{{"harbor-orders.html", html}, {"harbor-orders.zip", archive.Bytes()}} {
		r := h.hub.ChannelTool("", ticket, channelmcp.Call{Name: "artifact_publish", Args: channelmcp.Args{Path: f.name}, Data: f.data})
		if r.Error != "" {
			tst.Fatal(r.Error)
		}
	}
	h.hub.OnTurnDone(context.Background(), team.ID, tRetry.ID, echo.ID, "监控工作台原型与完整资源包已交付。界面包含重试趋势、幂等状态、异常回调列表，支持静态交互预览。\n\n• HTML：可直接预览的完整原型。\n• ZIP：完整资源归档。\n• 下一阶段可在群聊知识库复用此原型。")
	h.settle()
	for _, entry := range []struct {
		title, content string
		kind           channels.KnowledgeKind
	}{{"订单回调契约", "回调使用 Idempotency-Key 保证同一事件不会重复处理。", channels.KnowledgeConvention}, {"重试边界", "指数退避最大 30 秒，取消由 context 控制。", channels.KnowledgeArchitecture}, {"测试验收基线", "覆盖正常回调、重复投递、超时重试与取消。", channels.KnowledgeDecision}} {
		_, e := h.store.AddKnowledge(channels.KnowledgeItem{ChannelID: team.ID, TopicID: tRetry.ID, SourceMsgID: u.ID, Title: entry.title, Content: entry.content, Kind: entry.kind})
		check(e)
	}
	h.refreshChannelsCache(team.ID, tRetry.ID)
	h.selectTopic(team.ID, tRetry.ID)
	a.switchMode(workspace.Channels)
	a.dockCollapsed = false
	a.dockWidth = 440
	a.dockSt().widthRestored = true
	a.ForceLightForRender()
	tt := ui.NewTester(a.View, 1536, 1000)
	tt.Frame()
	capture := func(name string) {
		tst.Helper()
		f, err := os.Create(filepath.Join(dir, name+".png"))
		check(err)
		check(png.Encode(f, tt.Image()))
		check(f.Close())
	}
	if !tt.HasText("订单回调与幂等改造") || !tt.HasText("Harbor 研发") || !tt.HasText("产品设计") {
		tst.Fatal(tt.Texts())
	}
	capture("channels-collab")
	check(tt.Click(t("阶段成果", "Deliverables")))
	waitForCondition(tst, tt, func() bool {
		d := a.channels.dock.deliverables
		return d != nil && d.loaded && len(d.items) >= 2 && tt.HasText("harbor-orders.html")
	}, "rich stage list")
	capture("stage-deliverables")
	a.openDeliverableTask(team, tRetry, u.ID, u.Text)
	waitForCondition(tst, tt, func() bool {
		d := a.channels.dock.deliverables
		return d != nil && d.focus != nil && d.focus.item != nil && d.stage != nil && d.stage.loaded && len(d.stage.items) >= 4
	}, "rich stage collaboration and audit")
	capture("stage-evidence")
	check(tt.Click(t("群聊知识", "Group knowledge")))
	waitForCondition(tst, tt, func() bool { v := a.channels.dock.knowledgeView; return v != nil && v.loaded && len(v.items) >= 3 }, "rich knowledge")
	capture("group-knowledge")
}
