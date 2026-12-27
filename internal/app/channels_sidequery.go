package app

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/sidequery"
)

var errSideRPCUnsupported = errors.New("side query rpc unsupported")

type sideExchange struct {
	question, answer string
	member           channels.Member
}

type channelSideDialog struct {
	previous *sidequery.FollowUp
	history  []sideExchange
	problem  string

	pages                  int
	channel, topic, member string
	question               string
	result                 string
	busy                   bool
	collapsed              bool
	focusPending           bool
	cancel                 context.CancelFunc
	requestID              string
	last                   sidequery.Request
}

// daemonSnapshotRuntime adapts the daemon's channels.runtime.snapshot payload
// to sidequery's read-only runtime interface when connected to an older daemon
// that does not yet expose channels.side.* RPCs.
type daemonSnapshotRuntime struct {
	mu   sync.RWMutex
	snap channelRuntimeSnapshot
}

func (r *daemonSnapshotRuntime) Update(snap channelRuntimeSnapshot) {
	r.mu.Lock()
	r.snap = snap
	r.mu.Unlock()
}

func (r *daemonSnapshotRuntime) SideRuntime(_, topicID, memberID string) channels.SideRuntime {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := channels.SideRuntime{State: channels.MemberIdle}
	if ts, ok := r.snap.Topics[topicID]; ok {
		if m, ok := ts.Members[memberID]; ok {
			out.State = m.State
			out.MessageID = m.ActiveMsgID
			out.StartedAt = m.StartedAt
			out.Queued = m.Queued
			out.ToolCount = m.ToolCount
			out.Activity = sideActivityFromTool(m.ActiveTool)
			out.Task = m.ActiveTask
			out.ActiveToolName = m.ActiveTool
			if (out.State == channels.MemberIdle || out.State == channels.MemberError) && !m.UnavailableUntil.IsZero() && time.Now().Before(m.UnavailableUntil) {
				out.State = channels.MemberQuota
			}
		}
	}
	return out
}

func (r *daemonSnapshotRuntime) IsTopicPaused(topicID string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if ts, ok := r.snap.Topics[topicID]; ok {
		return ts.Paused
	}
	return false
}

func sideActivityFromTool(activeTool string) string {
	s := strings.ToLower(strings.TrimSpace(activeTool))
	if s == "" {
		return ""
	}
	switch s {
	case "read", "search", "edit", "execute", "think", "fetch":
		return s
	default:
		return "tool"
	}
}

func isMethodNotFound(err error) bool {
	if err == nil {
		return false
	}
	var pe *protocol.Error
	if errors.As(err, &pe) && pe.Code == protocol.CodeMethodNotFound {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "method_not_found") || strings.Contains(msg, "unknown method")
}

func (a *App) ensureChannelSideQuery(cid, tid string) *channelSideDialog {
	if a.channels == nil || isDraftTopicID(tid) || tid == "" {
		return nil
	}
	if d := a.channels.sideDialog; d != nil && d.channel == cid && d.topic == tid {
		return d
	}
	if old := a.channels.sideDialog; old != nil && old.cancel != nil {
		old.cancel()
	}
	d := &channelSideDialog{channel: cid, topic: tid}
	a.channels.sideDialog = d
	return d
}

func (a *App) openChannelSideQuery(cid, tid, member, question string) *channelSideDialog {
	if a.channels == nil {
		return nil
	}
	if isDraftTopicID(tid) || tid == "" {
		a.err = t("请先选择已有话题", "Select an existing topic first")
		return nil
	}
	d := a.ensureChannelSideQuery(cid, tid)
	if d == nil {
		return nil
	}
	if !d.busy && member != "" {
		d.member = member
	}
	if question != "" {
		d.question = question
	}
	d.collapsed = false
	d.focusPending = true
	a.dockCollapsed = false
	a.channels.dock.workOpen = false
	a.channels.dock.memberID = ""
	a.notifyChannelsUI()
	a.refreshModel()
	return d
}

func (a *App) closeChannelSideQuery() {
	if a.channels == nil || a.channels.sideDialog == nil {
		return
	}
	d := a.channels.sideDialog
	if d.cancel != nil {
		d.cancel()
	}
	a.channels.sideDialog = nil
	a.channels.refocus = true
	a.notifyChannelsUI()
}

func (a *App) runChannelSideQuery(d *channelSideDialog, r sidequery.Request) {
	st := a.channels
	if d == nil || st.sideDialog != d || d.busy {
		return
	}
	r.ChannelID, r.TopicID = d.channel, d.topic
	r.RequestID = rand.Text()
	if r.Target != "" {
		r.MemberID = ""
	} else if r.MemberID == "" && d.member != "" {
		if ch, err := st.store.GetChannel(d.channel); err == nil {
			if m, ok := ch.MemberByID(d.member); ok && m.Enabled {
				r.MemberID = d.member
			} else {
				d.member = ""
			}
		} else {
			r.MemberID = d.member
		}
	}
	if r.ReplyTo == 0 {
		r.ReplyTo = st.quotes[d.topic].id
	}
	ctx, cancel := context.WithCancel(context.Background())
	d.cancel = cancel
	d.requestID = r.RequestID
	if r.Kind == "btw" {
		r.Previous = d.previous
	}
	d.previous = nil
	d.last = r
	d.last.Previous = nil
	d.pages = 0
	d.problem = ""
	ask := r.Question
	if r.Kind == "progress" {
		ask = t("查看进度", "Progress")
	}
	if r.Target != "" {
		ask = "@" + r.Target + " " + ask
	}
	var who channels.Member
	if ch, _, ok := a.activeTopic(); ok && ch.ID == d.channel {
		who, _ = ch.MemberByID(r.MemberID)
		if r.Target != "" {
			who = channelMentionMember(ch, r.Target)
		}
	}
	d.history = append(d.history, sideExchange{question: ask, member: who})
	if len(d.history) > 30 {
		d.history = append([]sideExchange(nil), d.history[len(d.history)-30:]...)
	}
	d.busy = true
	d.result = ""

	daemon, daemonSide, rpc := st.daemonBacked, st.daemonSideQuery, a.agentRPC
	cachedSnap := st.daemonRuntime
	if !daemon && st.sideEngine == nil && st.store != nil && st.hub != nil {
		st.sideEngine = sidequery.New(st.store, st.hub, a.settingsStore)
	}
	if daemon && st.sideDaemonEngine == nil && st.store != nil {
		st.sideDaemonRuntime = &daemonSnapshotRuntime{snap: cachedSnap}
		st.sideDaemonEngine = sidequery.New(st.store, st.sideDaemonRuntime, a.settingsStore)
	}
	localEngine := st.sideEngine
	daemonRuntime := st.sideDaemonRuntime
	daemonFallbackEngine := st.sideDaemonEngine

	go func() {
		var res sidequery.Result
		var err error
		markDaemonSideUnsupported := false

		if daemon && daemonSide && rpc != nil {
			res, err = desktopSideRPC(ctx, rpc, r)
			if errors.Is(err, errSideRPCUnsupported) {
				markDaemonSideUnsupported = true
				daemonSide = false
				err = nil
			}
		}
		if daemon && !daemonSide {
			if daemonFallbackEngine == nil || daemonRuntime == nil {
				err = errors.New(t("旁路查询不可用，请检查或升级后台服务", "Side queries unavailable; check or upgrade the daemon"))
			} else {
				snap := cachedSnap
				if rpc != nil {
					var fresh channelRuntimeSnapshot
					if rpc.callRPC(protocol.MethodChannelsRuntimeSnapshot, map[string]any{}, &fresh) == nil {
						snap = fresh
					}
				}
				daemonRuntime.Update(snap)
				res, err = daemonFallbackEngine.Query(ctx, sidequery.Principal{Key: "desktop"}, r)
			}
		} else if !daemon {
			if localEngine == nil {
				err = errors.New(t("查询服务不可用", "Query service unavailable"))
			} else {
				res, err = localEngine.Query(ctx, sidequery.Principal{Key: "desktop"}, r)
			}
		} else if rpc == nil {
			err = errors.New(t("后台服务未连接", "Daemon disconnected"))
		}
		cancel()
		a.post(func() {
			if a.channels == st && markDaemonSideUnsupported {
				st.daemonSideQuery = false
			}
			if a.channels != st || st.sideDialog != d || d.requestID != r.RequestID {
				return
			}
			d.busy = false
			if err != nil {
				d.result = err.Error()
			} else {
				d.result = res.Text()
				if r.Kind == "btw" && !res.Changed && res.Answer != "" && len(res.Members) == 1 {
					m := res.Members[0]
					d.previous = &sidequery.FollowUp{MemberID: m.MemberID, SnapshotID: m.SnapshotID, Question: r.Question, Answer: res.Answer}
				}
				if len(res.Members) == 1 {
					if ch, _, ok := a.activeTopic(); ok && ch.ID == d.channel {
						if member, found := ch.MemberByID(res.Members[0].MemberID); found {
							d.history[len(d.history)-1].member = member
						}
					}
				}
				d.pages = res.Pages
				if res.Pages > 1 {
					d.last.Page = res.Page
				}
			}
			d.cancel = nil
			d.history[len(d.history)-1].answer = d.result
		})
	}()
}

func desktopSideRPC(ctx context.Context, rpc *agentClient, r sidequery.Request) (sidequery.Result, error) {
	if err := rpc.callRPC(protocol.MethodChannelsSideStart, r, nil); err != nil {
		if isMethodNotFound(err) {
			return sidequery.Result{}, errSideRPCUnsupported
		}
		return sidequery.Result{}, err
	}
	defer func() {
		_ = rpc.callRPC(protocol.MethodChannelsSideCancel, map[string]string{"RequestID": r.RequestID}, nil)
	}()
	tick := time.NewTicker(150 * time.Millisecond)
	defer tick.Stop()
	timeout := time.NewTimer(23 * time.Second)
	defer timeout.Stop()
	for {
		select {
		case <-ctx.Done():
			return sidequery.Result{}, ctx.Err()
		case <-timeout.C:
			return sidequery.Result{}, errors.New(t("查询超时", "Query timed out"))
		case <-tick.C:
		}
		var status sidequery.JobStatus
		if err := rpc.callRPC(protocol.MethodChannelsSidePoll, map[string]string{"RequestID": r.RequestID}, &status); err != nil {
			return sidequery.Result{}, err
		}
		if status.Done {
			if status.Error != "" {
				return sidequery.Result{}, errors.New(status.Error)
			}
			return status.Result, nil
		}
	}
}

func (a *App) channelSideQueryPanel(channelID, topicID string) {
	d := a.ensureChannelSideQuery(channelID, topicID)
	if d == nil {
		return
	}
	p, c := a.channelDockPalette(), ui.Current()
	ui.Column().Key("ch-side-dock:"+topicID).Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0), style.Padding(12), style.Gap(9)).Children(func() {
		watchUI(func() string {
			if d.member == "" {
				return ""
			}
			return fmt.Sprint(d.member, ":", a.channels.revision, ":", a.channelMemberRuntime(channelID, topicID, d.member).State)
		}, func(_ string) {
			ch, _, _ := a.activeTopic()
			m, ok := ch.MemberByID(d.member)
			ui.Row().Style(style.Width(style.Fill), style.Gap(7), style.Align(style.Center), style.NoShrink(true)).Children(func() {
				name := t("自动识别", "Auto")
				if ok && m.Enabled {
					name = "@" + m.Label()
					a.memberAgentAvatar(m.Avatar, m.AgentKind, 30, true)
				}
				btn := ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Height(30), style.Gap(5), style.Align(style.Center), style.Radius(6), style.Hover(style.Background(p.Hover))).Label(t("选择提问对象", "Select target member"))
				btn.Children(func() {
					ui.Text(name).Style(style.FontSize(13), style.FontWeight(600), style.TextColor(p.Ink), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
					ui.Icon(Chrome("chevron-down")).Style(style.Width(12), style.Height(12), style.TextColor(p.Muted))
				})
				btn.PopoverMenuButton(func(menu *ui.Menu) {
					menu.Item(t("自动识别", "Auto")).Checked(d.member == "").OnClick(func() { d.member = "" })
					for _, member := range ch.Members {
						if member.Enabled {
							menu.Item("@" + member.Label()).Checked(d.member == member.ID).OnClick(func() { d.member = member.ID })
						}
					}
				})
				if ok && m.Enabled {
					label, col := memberStateBadge(a.channelMemberRuntime(channelID, topicID, m.ID).State, p)
					ui.Text("● "+label).Style(style.FontSize(11), style.TextColor(col), style.NoShrink(true))
				}
			})
		})
		ui.Text(t("提问不会打断当前任务", "Questions won’t interrupt the task")).Style(style.FontSize(11.5), style.TextColor(p.Muted))
		ui.ScrollView().Key("ch-side-res:"+topicID).FollowEnd().TrackScroll(a.scrollState("ch-side-res:"+topicID)).Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill), style.Gap(10)).Children(func() {
			watchUI(func() string { return d.requestID + d.result }, func(_ string) {
				for _, item := range d.history {
					ui.Row().Style(style.Width(style.Fill), style.NoShrink(true), style.Padding(0, 0, 0, 24), style.Justify(style.End)).Children(func() {
						ui.Text(item.question).Style(style.FontSize(13), style.MinWidth(0), style.TextColor(p.Ink), style.Padding(8, 10), style.Radius(11), style.Background(hexaAlpha(p.Brand, 0.11))).Selectable()
					})
					ui.Row().Style(style.Width(style.Fill), style.NoShrink(true), style.Gap(6), style.Align(style.Start)).Children(func() {
						if m := item.member; m.ID != "" {
							a.memberAgentAvatar(m.Avatar, m.AgentKind, 23, true)
						}
						answer := item.answer
						if answer == "" {
							answer = t("正在查询…", "Checking…")
						}
						ui.Text(answer).Style(style.MinWidth(0), style.FontSize(12.5), style.TextColor(p.Ink), style.Radius(11), style.Padding(8, 10), style.Background(p.SideFill)).Selectable()
					})
				}
			})
		})
		watchUI(func() string { return d.requestID + d.result + d.problem }, func(_ string) {
			if d.problem != "" {
				ui.Text(d.problem).Style(style.FontSize(11), style.TextColor(p.Red))
			}
			ui.Row().Style(style.Width(style.Fill), style.NoShrink(true), style.Gap(5), style.Align(style.Center), style.Wrap(true)).Children(func() {
				action := func(label string, fn func()) {
					ui.ButtonBase().Label(label).Style(style.Padding(4, 5), style.Radius(5), style.Hover(style.Background(p.Hover))).OnClick(fn).Children(func() { ui.Text(label).Style(style.FontSize(11.5), style.TextColor(p.Muted)) })
				}
				if d.busy {
					action(t("取消查询", "Cancel"), func() {
						if d.cancel != nil {
							d.cancel()
							d.cancel = nil
						}
						d.requestID = ""
						d.busy = false
						d.result = t("查询已取消", "Query cancelled")
						d.history[len(d.history)-1].answer = d.result
					})
					return
				}
				action(t("查看进度", "Progress"), func() { a.runChannelSideQuery(d, sidequery.Request{Kind: "progress"}) })
				action(t("AI 解读进度", "AI summary"), func() {
					a.runChannelSideQuery(d, sidequery.Request{
						Kind:     "btw",
						Question: t("当前执行到哪一步了？请简明总结已完成、正在做和有无报错阻塞", "What step is this on? Briefly summarize what's done, in progress, and any errors or blockers"),
					})
				})
				if d.last.Kind == "progress" && d.pages > 1 {
					if d.last.Page > 0 {
						action(t("上一页", "Prev"), func() { r := d.last; r.Page--; a.runChannelSideQuery(d, r) })
					}
					if d.last.Page+1 < d.pages {
						action(t("下一页", "Next"), func() { r := d.last; r.Page++; a.runChannelSideQuery(d, r) })
					}
				}
				ui.Spacer()
				if d.result != "" {
					action(t("复制", "Copy"), func() {
						c.WriteClipboard(d.result)
						c.AddToast(ui.Toast{ID: "channel-copy-sidequery", Title: t("内容已复制", "Copied"), Type: "success"})
					})
					action(t("清空", "Clear"), func() {
						d.history = nil
						d.previous = nil
						d.result = ""
						d.problem = ""
						d.last = sidequery.Request{}
						d.pages = 0
					})
				}
			})
		})
		ui.Row().Style(style.Width(style.Fill), style.NoShrink(true), style.Padding(6, 8), style.Align(style.Center), style.Radius(12), style.Background(p.Surface), style.BorderWidth(1), style.BorderColor(p.Edge)).Children(func() {
			question := bindUI(&d.question)
			input := ui.TextAreaBase(question)
			input.Lines(1, 4).Placeholder(t("问个问题…", "Ask a question…")).Key("ch-side-input:"+topicID).Style(style.Grow(1), style.MinWidth(0), style.FontSize(13))
			if d.focusPending {
				d.focusPending = false
				input.AutoFocus()
			}
			submit := func() {
				text := strings.TrimSpace(question.Peek())
				if d.busy || text == "" {
					return
				}
				cmd, ok, problem := channels.ParseSideCommand(text)
				if !ok {
					cmd, _, problem = channels.ParseSideCommand("/btw " + text)
				}
				if problem != "" {
					d.problem = problem
					return
				}
				a.runChannelSideQuery(d, sidequery.FromCommand("", channelID, topicID, cmd))
				question.Set("")
				d.question = ""
				input.Focus()
			}
			input.OnTextKey(func(k ui.TextKey) bool {
				if k.Key == ui.KeyEnter && k.Mods == 0 {
					submit()
					return true
				}
				return false
			})
			watchUI(func() bool { return !d.busy && strings.TrimSpace(d.question) != "" }, func(enabled bool) {
				col := p.Faint
				if enabled {
					col = p.Brand
				}
				ui.ButtonBase().Label(t("提问", "Ask")).Disabled(!enabled).Style(style.Width(26), style.Height(26), style.Align(style.Center), style.Justify(style.Center)).OnClick(submit).Children(func() {
					ui.Icon(Chrome("arrow-up-send")).Style(style.Width(17), style.Height(17), style.TextColor(col))
				})
			})
		})
	})
}
