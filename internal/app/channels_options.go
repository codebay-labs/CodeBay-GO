package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// An explicit refresh opens an empty ACP session, never a channel turn.
type memberOptionsState struct {
	key, id, err string
	cancel       context.CancelFunc
	catalog      agentCatalog
	loaded       bool
	ready        bool
}

func (o *memberOptionsState) stop() {
	if o.cancel != nil {
		o.cancel()
	}
	o.id = ""
	o.cancel = nil
}

func (st *channelsState) memberEndpoint() channels.Member {
	return channels.Member{ChannelID: st.memModalChannelID, ID: st.memModalEditID, AgentKind: st.memModalAgent, Remote: strings.TrimSpace(st.memModalRemote), WorkDir: strings.TrimSpace(st.memModalWorkDir)}
}

func (a *App) refreshMemberOptions(st *channelsState, m channels.Member) {
	o := &st.memberOptions
	o.stop()
	ctx, cancel := context.WithTimeout(context.Background(), 65*time.Second)
	id := fmt.Sprintf("chan:options-%d", time.Now().UnixNano())
	o.id, o.cancel, o.err, o.ready = id, cancel, "", false
	fail := func(err error) {
		a.post(func() {
			if o.id == id {
				o.stop()
				o.err = err.Error()
				a.notifyChannelsUI()
			}
		})
	}
	agent, err := launch.Builtin(launch.Kind(m.AgentKind))
	if err != nil {
		o.stop()
		o.err = err.Error()
		a.notifyChannelsUI()
		return
	}
	a.notifyChannelsUI()
	project := projects.Project{ID: "ch:" + m.ChannelID, Name: a.memberModalTargetChannel(st).ProjectKey, Path: m.WorkDir, Remote: m.Remote}
	req := a.launchRequest(agent, project, m.WorkDir)
	settings := a.agentSettingsFor(project, m.AgentKind)
	env := a.proxyEnvironment()
	go func() {
		client, backend, err := a.channelClientForRemote(m.Remote)
		if err != nil {
			fail(err)
			return
		}
		var argv []string
		if m.Remote != "" {
			argv, err = a.resolveRemoteACP(backend, req)
			env = nil
		} else {
			argv, err = agent.ACPCommand(settings)
		}
		if err != nil {
			fail(err)
			return
		}
		if ctx.Err() == nil {
			err = client.callRPC(protocol.MethodAgentStart, acpservice.StartParams{ID: id, ProjectID: project.ID, Agent: m.AgentKind, Cwd: m.WorkDir, Argv: argv, Env: env, Version: "1"}, nil)
			if err != nil {
				fail(err)
				return
			}
			defer client.callRPC(protocol.MethodAgentClose, map[string]any{"id": id}, nil)
			<-ctx.Done()
		}
		if ctx.Err() == context.DeadlineExceeded {
			fail(fmt.Errorf("%s", t("获取选项超时，请重试。", "Loading options timed out. Please retry.")))
		}
	}()
}

func (a *App) memberOptionsEvent(id string, ev protocol.Event) {
	st := a.channels
	if st == nil || st.memberOptions.id != id {
		return
	}
	o := &st.memberOptions
	switch ev.Type {
	case protocol.EventAgentMeta:
		var meta acpservice.MetaEvent
		if json.Unmarshal(ev.Payload, &meta) != nil {
			return
		}
		if !o.ready && len(meta.Config) == 0 && len(meta.Modes) == 0 {
			return
		}
		o.catalog = agentCatalog{At: time.Now().Unix(), Config: meta.Config, Modes: meta.Modes, CurrentMode: meta.CurrentMode}
		if raw, err := json.Marshal(o.catalog); err == nil && a.remoteCache != nil {
			a.remoteCache.Put("member-options", o.key, string(raw))
		}
		o.loaded = true
		o.stop()
		a.notifyChannelsUI()
	case protocol.EventAgentStatus:
		var status acpservice.StatusEvent
		if json.Unmarshal(ev.Payload, &status) != nil {
			return
		}
		if status.Status == acpservice.StatusReady {
			o.ready = true
		}
		if status.Status != acpservice.StatusFailed {
			return
		}
		o.err = status.Error
		if o.err == "" {
			o.err = t("无法启动 Agent。", "Could not start agent.")
		}
		o.stop()
		a.notifyChannelsUI()
	case protocol.EventAgentRequest, protocol.EventAgentElicit, protocol.EventAgentExit:
		o.err = t("未能读取选项，请先在 Agent 会话中完成初始化。", "Initialize the agent in a session before loading options.")
		o.stop()
		a.notifyChannelsUI()
	}
}

type memberChoices struct {
	models           []acp.ConfigValue
	modes            []channelModeChoice
	current, pending string
}

func (a *App) memberCatalog(st *channelsState, m channels.Member) memberChoices {
	o := &st.memberOptions
	key := catalogKey(m.Remote, m.AgentKind, m.WorkDir)
	if o.key != key {
		o.stop()
		cached, ok := a.loadCatalog(m.Remote, m.AgentKind, m.WorkDir)
		if raw, found := a.remoteCache.Get("member-options", key); found {
			var saved agentCatalog
			if json.Unmarshal([]byte(raw), &saved) == nil && saved.At >= cached.At && time.Since(time.Unix(saved.At, 0)) < catalogFreshFor {
				cached, ok = saved, true
			}
		}
		*o = memberOptionsState{key: key, catalog: cached, loaded: ok}
	}
	model, _ := acp.FindConfig(o.catalog.Config, "model")
	_, _, modes := memberModeChoices(o.catalog.Config, o.catalog.Modes, o.catalog.CurrentMode)
	result := memberChoices{models: model.Options, modes: modes}
	if m.ID == "" {
		return result
	}
	ch, old, ok := a.memberModalEditing(st)
	if !ok || old.EndpointChanged(m) {
		return result
	}
	topicID := a.memberModalTopicID(st, ch)
	// Prefer this topic. Other topics can supply options, never the active mode.
	_, current, liveModes, pending := a.channelMemberModeOptions(ch.ID, topicID, m.ID)
	if len(liveModes) > 0 {
		result.modes, result.current, result.pending = liveModes, current, pending
	}
	st.sessMu.Lock()
	defer st.sessMu.Unlock()
	live := st.sessions[channels.SessionKey(ch.ID, topicID, m.ID)]
	if live != nil {
		if opt, ok := acp.FindConfig(live.config, "model"); ok && len(opt.Options) > 0 {
			result.models = opt.Options
		}
	}
	if len(result.models) == 0 || len(result.modes) == 0 {
		for _, s := range st.sessions {
			if s == live || !s.started || s.memberID != m.ID || s.channelID != ch.ID || s.remote != m.Remote {
				continue
			}
			if len(result.models) == 0 {
				opt, _ := acp.FindConfig(s.config, "model")
				result.models = opt.Options
			}
			if len(result.modes) == 0 {
				_, _, result.modes = memberModeChoices(s.config, s.modes, s.currentMode)
			}
			if len(result.models) > 0 && len(result.modes) > 0 {
				break
			}
		}
	}
	return result
}

func (a *App) memberOptionsSection(st *channelsState, width float32) {
	p := a.palette
	member := st.memberEndpoint()
	choices := a.memberCatalog(st, member)
	modes, current, pending := choices.modes, choices.current, choices.pending
	o := &st.memberOptions
	ui.Column().Style(style.Width(style.Fill), style.Gap(7)).Children(func() {
		memberSectionTitle(p, t("模型与权限", "Model & permissions"), func() {
			label := t("刷新选项", "Refresh options")
			if len(modes) == 0 && len(choices.models) == 0 {
				label = t("加载选项", "Load options")
			}
			if o.id != "" {
				label = t("加载中…", "Loading…")
			}
			button := ui.Button(label).Style(style.FontSize(10.5)).Disabled(o.id != "" || member.WorkDir == "").Tooltip(t("启动临时会话读取选项，不发送消息。", "Read settings from a temporary session without sending a message."))
			button.OnClick(func() {
				a.refreshMemberOptions(st, member)
			})
		})
		cols := 2
		if width < 480 {
			cols = 1
		}
		ui.Box().Style(style.Width(style.Fill), style.Columns(style.Repeat(cols, style.Fr(1))), style.Gap(12)).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.MinWidth(0), style.Gap(4)).Children(func() {
				ui.Text(t("默认模型配置", "Default model")).Style(style.FontSize(11), style.TextColor(p.Muted))
				a.memberModelPicker(st, choices.models)
			})
			ui.Column().Style(style.Width(style.Fill), style.MinWidth(0), style.Gap(4)).Children(func() {
				ui.Text(t("运行权限模式", "Permission mode")).Style(style.FontSize(11), style.TextColor(p.Muted))
				fallback := t("跟随默认设置", "Use default")
				label := fallback
				if st.memModalMode != "" {
					label = permissionModeLabel(st.memModalMode, "")
				}
				for _, v := range modes {
					if v.ID == st.memModalMode {
						label = v.Name
					}
				}
				memberOptionButton(p, label, func(menu *ui.Menu) {
					menu.Item(fallback).Checked(st.memModalMode == "").OnClick(func() {
						st.memModalMode = ""
					})
					for _, v := range modes {
						menu.Item(v.Name).ID("member-mode:" + v.ID).Checked(st.memModalMode == v.ID).OnClick(func() {
							st.memModalMode = v.ID
						})
					}
				})
			})
		})
		hint := t("保存后更新成员配置，运行中的权限变更在下轮生效。", "Save to apply. Permission changes during a turn take effect next turn.")
		if current != "" && st.memModalMode == "" {
			hint = fmt.Sprintf(t("Agent 当前模式为%s。保存后更新配置，运行中的权限变更在下轮生效。", "Agent mode: %s. Save to apply. Mode changes during a turn take effect next turn."), permissionModeLabel(current, ""))
		}
		if len(modes) == 0 || len(choices.models) == 0 {
			hint = t("选项不全时可加载 Agent 的配置，无需发送消息。", "Load available settings without sending a message.")
			if o.loaded {
				hint = t("部分选项未由 Agent 提供，可刷新后重试。", "Some options were not advertised by the agent. Try refreshing.")
			}
		}
		if _, saved, editing := a.memberModalEditing(st); editing && ((saved.PermissionMode != "" && st.memModalMode == "") || (saved.Model != "" && st.memModalModel == "")) {
			hint = t("恢复默认设置会在新会话生效，已有会话保留当前值。", "Defaults apply to new sessions. Existing sessions retain their current values.")
		}
		if pending != "" {
			hint = fmt.Sprintf(t("下轮切换为%s。", "Next turn: %s."), permissionModeLabel(pending, ""))
		}
		if member.WorkDir == "" {
			hint = t("请先填写项目目录。", "Enter a project directory first.")
		}
		color := p.Muted
		if o.err != "" {
			hint = o.err
			color = p.Red
		}
		ui.Text(hint).Style(style.FontSize(10.5), style.Width(style.Fill), style.MaxLines(2), style.TextColor(color)).Tooltip(hint)
	})
}

func memberOptionButton(p Palette, label string, menu func(*ui.Menu)) {
	btn := ui.Row().Style(style.Height(30), style.Width(style.Fill), style.Gap(6), style.Padding(0, 9), style.Radius(7), style.BorderWidth(1), style.BorderColor(p.Hairline), style.Align(style.Center)).Label(label).Tooltip(label)
	btn.Style(style.Hover(style.Background(p.Hover)))
	btn.Children(func() {
		ui.Text(label).Style(style.FontSize(11.5), style.TextColor(p.Ink), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
		ui.Icon(Chrome("chevron-down")).Style(style.Width(12), style.Height(12), style.TextColor(p.Muted), style.NoShrink(true))
	})
	btn.PopoverMenuButton(menu)
}

// A member can have a running session in several topics. Push the saved
// changes to each, keeping the daemon authoritative for pending approvals.
func (a *App) pushMemberSettings(old, m channels.Member) {
	st := a.channels
	type change struct {
		key             string
		session         *channelMemberSession
		modelID, modeID string
		request         *agentPendingRequest
		syncAuto        bool
	}
	var changes []change
	autoChanged := old.AutoApprove != m.AutoApprove
	kindChanged := old.Kind != m.Kind
	var ch channels.Channel
	if kindChanged {
		var err error
		ch, err = st.store.GetChannel(m.ChannelID)
		if err != nil {
			a.err = err.Error()
			return
		}
	}
	st.sessMu.Lock()
	for key, s := range st.sessions {
		if !s.started || s.channelID != m.ChannelID || s.memberID != m.ID {
			continue
		}
		tg := change{key: key, session: s, request: s.request, syncAuto: autoChanged || s.autoApprove != m.AutoApprove}
		if m.Model != "" && m.Model != old.Model {
			if opt, ok := acp.FindConfig(s.config, "model"); ok {
				tg.modelID = opt.ID
			}
		}
		if m.PermissionMode != "" && m.PermissionMode != old.PermissionMode {
			id, _, options := memberModeChoices(s.config, s.modes, s.currentMode)
			for _, v := range options {
				if v.ID == m.PermissionMode {
					tg.modeID = id
					break
				}
			}
		}
		if tg.syncAuto || kindChanged || tg.modelID != "" || tg.modeID != "" {
			changes = append(changes, tg)
		}
	}
	st.sessMu.Unlock()
	if len(changes) == 0 {
		return
	}
	// Serialize saves so an older switch cannot arrive after a newer one.
	prev := st.settingsPushed
	done := make(chan struct{})
	st.settingsPushed = done
	go func() {
		defer close(done)
		if prev != nil {
			<-prev
		}
		client, _, err := a.channelClientForRemote(m.Remote)
		report := func(err error) {
			a.post(func() {
				a.err = fmt.Sprintf(t("成员配置已保存，同步到会话失败：%v", "Member saved but session update failed: %v"), err)
			})
		}
		if err != nil {
			report(err)
			return
		}
		for _, tg := range changes {
			st.sessMu.Lock()
			live := st.sessions[tg.key] == tg.session && tg.session.started
			st.sessMu.Unlock()
			if !live {
				continue
			}
			if kindChanged {
				if err := client.callRPC(protocol.MethodAgentSetPolicies, acpservice.SetPoliciesParams{ID: tg.key, Policies: memberPolicies(ch, m), PolicyHost: m.Remote}, nil); err != nil {
					report(err)
					continue
				}
			}
			if tg.syncAuto {
				var result struct {
					Pending *int `json:"pending_requests"`
				}
				if err := client.callRPC(protocol.MethodAgentAutoApprove, acpservice.AutoApproveParams{ID: tg.key, Enabled: m.AutoApprove}, &result); err != nil {
					report(err)
				} else if m.AutoApprove && result.Pending != nil && *result.Pending == 0 && tg.request != nil {
					st.sessMu.Lock()
					s := tg.session
					if st.sessions[tg.key] == s && s.request == tg.request {
						s.request = nil
						s.requestPending = 0
					}
					st.sessMu.Unlock()
				}
			}
			for _, opt := range []acpservice.SetConfigParams{{ID: tg.key, ConfigID: tg.modelID, Value: m.Model}, {ID: tg.key, ConfigID: tg.modeID, Value: m.PermissionMode}} {
				if opt.ConfigID != "" {
					if err := client.callRPC(protocol.MethodAgentSetConfig, opt, nil); err != nil {
						report(err)
					}
				}
			}
		}
	}()
}
