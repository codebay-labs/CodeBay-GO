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
	key, remote, agentKind, id, err string
	cancel                          context.CancelFunc
	catalog                         agentCatalog
	loaded                          bool
	ready                           bool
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
	o.key = memberOptionsCacheKey(m.Remote, m.AgentKind)
	o.remote = strings.TrimSpace(m.Remote)
	o.agentKind = strings.TrimSpace(m.AgentKind)
	o.id, o.cancel, o.err, o.ready = id, cancel, "", false
	selectedModel := strings.TrimSpace(st.memModalModel)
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
			err = client.callRPC(protocol.MethodAgentStart, acpservice.StartParams{ID: id, ProjectID: project.ID, Agent: m.AgentKind, Cwd: m.WorkDir, Argv: argv, Env: env, Model: selectedModel, Version: "1"}, nil)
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
		o.catalog = a.saveMemberOptionsCache(o.remote, o.agentKind, agentCatalog{
			At: time.Now().Unix(), Config: meta.Config, Modes: meta.Modes, CurrentMode: meta.CurrentMode, Commands: meta.Commands,
		})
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
	thoughts         []acp.ConfigValue
	modelThoughts    map[string][]acp.ConfigValue
	modes            []channelModeChoice
	current, pending string
}

func matchConfigOption(opts []acp.ConfigValue, keywords []string) string {
	for _, kw := range keywords {
		for _, opt := range opts {
			hay := strings.ToLower(opt.Value + " " + opt.Name)
			if strings.Contains(hay, kw) {
				return opt.Value
			}
		}
	}
	return ""
}

// matchDefaultModelForRole suggests an agent-advertised model and thought level
// matching a built-in trade when the owner has not picked one manually.
func matchDefaultModelForRole(role channels.RoleKind, models, thoughts []acp.ConfigValue) (model, thought string) {
	switch channels.NormalizeRoleKind(role) {
	case channels.RoleDev:
		model = matchConfigOption(models, []string{"opus", "codex", "sonnet", "gpt-5", "pro", "claude-3-7"})
		thought = matchConfigOption(thoughts, []string{"high", "xhigh", "medium"})
	case channels.RoleReview, channels.RoleDebug:
		model = matchConfigOption(models, []string{"opus", "o3", "o1", "reasoning", "pro", "sonnet", "codex"})
		thought = matchConfigOption(thoughts, []string{"high", "xhigh", "medium"})
	case channels.RoleDesign:
		model = matchConfigOption(models, []string{"opus", "sonnet", "gemini", "pro", "claude"})
		thought = matchConfigOption(thoughts, []string{"medium", "high"})
	case channels.RoleBuild, channels.RoleOps:
		model = matchConfigOption(models, []string{"haiku", "flash", "mini", "fast", "sonnet"})
		thought = matchConfigOption(thoughts, []string{"low", "medium"})
	}
	return model, thought
}

func catalogThoughtsForModel(cat agentCatalog, selectedModel string) []acp.ConfigValue {
	if selectedModel != "" && len(cat.ModelThoughts[selectedModel]) > 0 {
		return cat.ModelThoughts[selectedModel]
	}
	thought, _ := acp.FindConfig(cat.Config, "thought_level")
	return thought.Options
}

func (a *App) memberCatalog(st *channelsState, m channels.Member) memberChoices {
	o := &st.memberOptions
	remote := strings.TrimSpace(m.Remote)
	agentKind := strings.TrimSpace(m.AgentKind)
	key := memberOptionsCacheKey(remote, agentKind)
	if o.key != key {
		o.stop()
		cached, ok := a.loadMemberOptionsCache(remote, agentKind)
		if cover, coverOK := a.loadCatalog(remote, agentKind, m.WorkDir); coverOK && (!ok || cover.At > cached.At) {
			cached = mergeAgentCatalog(cached, cover)
			ok = true
		}
		*o = memberOptionsState{key: key, remote: remote, agentKind: agentKind, catalog: cached, loaded: ok}
	}
	selectedModel := strings.TrimSpace(st.memModalModel)
	model, _ := acp.FindConfig(o.catalog.Config, "model")
	_, _, modes := memberModeChoices(o.catalog.Config, o.catalog.Modes, o.catalog.CurrentMode)
	result := memberChoices{
		models:        model.Options,
		thoughts:      catalogThoughtsForModel(o.catalog, selectedModel),
		modelThoughts: o.catalog.ModelThoughts,
		modes:         modes,
	}

	var live *channelMemberSession
	ch, old, editing := a.memberModalEditing(st)
	if m.ID != "" && editing && !old.EndpointChanged(m) {
		topicID := a.memberModalTopicID(st, ch)
		// Prefer this topic. Other topics can supply options, never the active mode.
		_, current, liveModes, pending := a.channelMemberModeOptions(ch.ID, topicID, m.ID)
		if len(liveModes) > 0 {
			result.modes, result.current, result.pending = liveModes, current, pending
		}
		st.sessMu.Lock()
		live = st.sessions[channels.SessionKey(ch.ID, topicID, m.ID)]
		if live != nil {
			if opt, ok := acp.FindConfig(live.config, "model"); ok && len(opt.Options) > 0 {
				result.models = opt.Options
				if thought, tok := acp.FindConfig(live.config, "thought_level"); tok && len(thought.Options) > 0 {
					if selectedModel == "" || selectedModel == opt.CurrentValue || len(result.thoughts) == 0 {
						result.thoughts = thought.Options
					}
				}
			} else if thought, tok := acp.FindConfig(live.config, "thought_level"); tok && len(thought.Options) > 0 && len(result.thoughts) == 0 {
				result.thoughts = thought.Options
			}
		}
		st.sessMu.Unlock()
	}

	if len(result.models) == 0 || len(result.thoughts) == 0 || len(result.modes) == 0 {
		st.sessMu.Lock()
		for _, s := range st.sessions {
			if s == live || !s.started {
				continue
			}
			sameHost := strings.TrimSpace(s.remote) == remote
			sameAgent := (s.agentKind != "" && strings.TrimSpace(s.agentKind) == agentKind) ||
				(s.agentKind == "" && m.ID != "" && editing && !old.EndpointChanged(m) && s.memberID == m.ID && s.channelID == ch.ID)
			if !sameHost || !sameAgent {
				continue
			}
			if len(result.models) == 0 {
				opt, _ := acp.FindConfig(s.config, "model")
				result.models = opt.Options
			}
			if len(result.thoughts) == 0 {
				if opt, ok := acp.FindConfig(s.config, "thought_level"); ok && len(opt.Options) > 0 {
					result.thoughts = opt.Options
				}
			}
			if len(result.modes) == 0 {
				_, _, result.modes = memberModeChoices(s.config, s.modes, s.currentMode)
			}
			if len(result.models) > 0 && len(result.thoughts) > 0 && len(result.modes) > 0 {
				break
			}
		}
		st.sessMu.Unlock()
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
			if len(modes) == 0 && len(choices.models) == 0 && len(choices.thoughts) == 0 {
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
		if width < 420 {
			cols = 1
		}
		ui.Box().Style(style.Width(style.Fill), style.Columns(style.Repeat(cols, style.Fr(1))), style.Gap(12)).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.MinWidth(0), style.Gap(4)).Children(func() {
				a.memberFieldLabel(st, t("默认模型配置", "Default model"), "model")
				a.memberModelPicker(st, choices)
			})
			ui.Column().Style(style.Width(style.Fill), style.MinWidth(0), style.Gap(4)).Children(func() {
				a.memberFieldLabel(st, t("思考等级", "Thinking level"), "thought_level")
				a.memberThoughtPicker(st, choices.thoughts)
			})
			ui.Column().Style(style.Width(style.Fill), style.MinWidth(0), style.Gap(4)).Children(func() {
				a.memberFieldLabel(st, t("运行权限模式", "Permission mode"), "permission_mode", "auto_approve")
				fallback := t("跟随默认设置", "Use default")
				autoLabel := t("自动放行单次工具调用", "Auto-approve tool calls")
				label := fallback
				if st.memModalAutoApprove && st.memModalMode == "" {
					label = autoLabel
				} else if st.memModalMode != "" {
					label = permissionModeLabel(st.memModalMode, "")
				}
				for _, v := range modes {
					if v.ID == st.memModalMode {
						label = v.Name
					}
				}
				memberOptionButton(p, label, func(menu *ui.Menu) {
					menu.Item(fallback).Checked(st.memModalMode == "" && !st.memModalAutoApprove).OnClick(func() {
						st.memModalMode = ""
						st.memModalAutoApprove = false
					})
					menu.Item(autoLabel).ID("member-mode:auto_approve").Checked(st.memModalAutoApprove && st.memModalMode == "").OnClick(func() {
						st.memModalMode = ""
						st.memModalAutoApprove = true
					})
					for _, v := range modes {
						menu.Item(v.Name).ID("member-mode:" + v.ID).Checked(st.memModalMode == v.ID).OnClick(func() {
							st.memModalMode = v.ID
							st.memModalAutoApprove = false
						})
					}
				})
			})
			ui.Column().Style(style.Width(style.Fill), style.MinWidth(0), style.Gap(4)).Children(func() {
				compactTitle := t("自动压缩上下文", "Auto-compact context")
				a.memberFieldLabel(st, compactTitle, "compact_percent")
				curCompact := channels.NormalizeCompactPercent(st.memModalCompactPercent)
				displayLabel := channelCompactPercentLabel(curCompact)
				if st.memModalBillionContext {
					displayLabel = t("由上下文引擎接管", "Managed by context engine")
					ui.Row().
						Label(compactTitle).
						Tooltip(t("已开启超长上下文，自动压缩由上下文引擎接管，无法修改阈值", "Long context is enabled; auto-compaction is managed by the context engine and cannot be changed")).
						Style(style.Height(30), style.Width(style.Fill), style.Padding(0, 9), style.Radius(7), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.Hairline), style.Align(style.Center)).
						Children(func() {
							ui.Text(displayLabel).Style(style.FontSize(11.5), style.TextColor(p.Muted), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
						})
				} else {
					memberOptionButtonWithLabel(p, compactTitle, displayLabel, func(menu *ui.Menu) {
						for _, percent := range channelCompactPercentOptions {
							pct := percent
							menu.Item(channelCompactPercentLabel(pct)).ID(fmt.Sprintf("member-compact:%d", pct)).Checked(curCompact == pct).OnClick(func() {
								st.memModalCompactPercent = pct
							})
						}
					})
				}
			})
		})
		biliHost := strings.TrimSpace(st.memModalRemote)
		a.ensureBiliStatus(biliHost, false)
		watchUI(func() string {
			return fmt.Sprintf("%d|%s|%t|%s", a.biliGen, strings.TrimSpace(st.memModalRemote), st.memModalBillionContext, a.biliEngineForHost(st.memModalRemote))
		}, func(string) {
			curHost := strings.TrimSpace(st.memModalRemote)
			biliReady := a.biliHostReady(curHost)
			biliEnabled := st.memModalBillionContext
			ui.Row().Key("member-opt-bili-context").Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8), style.Padding(2, 0)).Children(func() {
				ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
					ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
						ui.Text(t("超长上下文", "Long Context")).Style(style.FontSize(11.5), style.FontWeight(500), style.TextColor(p.Ink))
						a.memberOverrideChip(st, "billion_context")
					})
					subtitle := t("使用该机器已安装的 billion-context 代理增量折叠历史（启用后自动停用 /compact）", "Uses billion-context installed on this machine for incremental folding (disables /compact)")
					if a.biliBuiltinSelected(curHost) {
						subtitle = t("使用内置上下文引擎增量折叠历史（启用后自动停用 /compact）", "Uses the built-in context engine for incremental folding (disables /compact)")
					}
					subColor := p.Muted
					if !biliReady {
						subtitle = t("需先在对应机器上安装 billion-context 后才能开启", "Install billion-context on this machine before enabling")
						if st.memModalBillionContext {
							subColor = p.Amber
						}
					}
					ui.Text(subtitle).Style(style.FontSize(10.5), style.TextColor(subColor), style.Width(style.Fill))
				})
				if biliReady || st.memModalBillionContext {
					a.switchControl(&biliEnabled).Label(t("切换超长上下文", "Toggle Billion Context")).OnChange(func() {
						if !st.memModalBillionContext {
							if err := a.ensureContextEngineDefault(curHost); err != nil {
								st.memModalErr = err.Error()
								return
							}
							if !a.biliHostReady(curHost) {
								return
							}
						}
						st.memModalErr = ""
						st.memModalBillionContext = !st.memModalBillionContext
					})
				}
				if !biliReady {
					a.settingsSmallButton(t("前往机器安装", "Install on machine"), "plain").OnClick(func() {
						a.openAgentSettingsFor(curHost)
					})
				}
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
		if _, saved, editing := a.memberModalEditing(st); editing && ((saved.PermissionMode != "" && st.memModalMode == "") || (saved.Model != "" && st.memModalModel == "") || (saved.ThoughtLevel != "" && st.memModalThought == "")) {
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

var channelCompactPercentOptions = []int{0, 50, 60, 70, 75, 80, 85, 90, 95}

func channelCompactPercentLabel(percent int) string {
	percent = channels.NormalizeCompactPercent(percent)
	if percent == 0 {
		return t("关闭", "Off")
	}
	return fmt.Sprintf(t("超过 %d%%", "Above %d%%"), percent)
}

func memberOptionButton(p Palette, label string, menu func(*ui.Menu)) {
	memberOptionButtonWithLabel(p, label, label, menu)
}

func memberOptionButtonWithLabel(p Palette, a11yLabel, displayLabel string, menu func(*ui.Menu)) {
	btn := ui.Row().Style(style.Height(30), style.Width(style.Fill), style.Gap(6), style.Padding(0, 9), style.Radius(7), style.BorderWidth(1), style.BorderColor(p.Hairline), style.Align(style.Center)).Label(a11yLabel).Tooltip(displayLabel)
	btn.Style(style.Hover(style.Background(p.Hover)))
	btn.Children(func() {
		ui.Text(displayLabel).Style(style.FontSize(11.5), style.TextColor(p.Ink), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
		ui.Icon(Chrome("chevron-down")).Style(style.Width(12), style.Height(12), style.TextColor(p.Muted), style.NoShrink(true))
	})
	btn.PopoverMenuButton(menu)
}

// A member can have a running session in several topics. Push the saved
// changes to each, keeping the daemon authoritative for pending approvals.
func (a *App) pushMemberSettings(old, m channels.Member) {
	st := a.channels
	type change struct {
		key                        string
		session                    *channelMemberSession
		modelID, thoughtID, modeID string
		request                    *agentPendingRequest
		syncAuto                   bool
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
		if m.ThoughtLevel != "" && (m.ThoughtLevel != old.ThoughtLevel || m.Model != old.Model) {
			if opt, ok := acp.FindConfig(s.config, "thought_level"); ok && tg.modelID == "" {
				tg.thoughtID = opt.ID
			} else if tg.modelID != "" {
				// Model switches can reshape thought_level options on the daemon;
				// resolve by category after the model RPC completes.
				tg.thoughtID = "thought_level"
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
		if tg.syncAuto || kindChanged || tg.modelID != "" || tg.thoughtID != "" || tg.modeID != "" {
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
			for _, opt := range []acpservice.SetConfigParams{
				{ID: tg.key, ConfigID: tg.modelID, Value: m.Model},
				{ID: tg.key, ConfigID: tg.thoughtID, Value: m.ThoughtLevel},
				{ID: tg.key, ConfigID: tg.modeID, Value: m.PermissionMode},
			} {
				if opt.ConfigID != "" {
					if err := client.callRPC(protocol.MethodAgentSetConfig, opt, nil); err != nil {
						report(err)
					}
				}
			}
		}
	}()
}
