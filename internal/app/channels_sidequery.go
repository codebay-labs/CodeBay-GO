package app

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/sidequery"
)

type channelSideDialog struct {
	pages                  int
	channel, topic, member string
	question               string
	result                 string
	busy                   bool
	cancel                 context.CancelFunc
	requestID              string
	last                   sidequery.Request
}

func (a *App) openChannelSideQuery(cid, tid, member, question string) *channelSideDialog {
	if a.channels == nil {
		return nil
	}
	if isDraftTopicID(tid) || tid == "" {
		a.err = t("请先选择已有话题", "Select an existing topic first")
		return nil
	}
	a.closeChannelSideQuery()
	d := &channelSideDialog{channel: cid, topic: tid, member: member, question: question}
	a.channels.sideDialog = d
	a.notifyChannelsUI()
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
	} else if r.MemberID == "" {
		r.MemberID = d.member
	}
	if r.ReplyTo == 0 {
		r.ReplyTo = st.quotes[d.topic].id
	}
	ctx, cancel := context.WithCancel(context.Background())
	d.cancel = cancel
	d.requestID = r.RequestID
	d.last = r
	d.busy = true
	d.result = ""
	a.notifyChannelsUI()
	daemon, rpc := st.daemonBacked, a.agentRPC
	if !daemon && st.sideEngine == nil && st.store != nil && st.hub != nil {
		st.sideEngine = sidequery.New(st.store, st.hub, nil)
	}
	engine := st.sideEngine
	go func() {
		var res sidequery.Result
		var err error
		if daemon {
			if rpc == nil {
				err = errors.New(t("后台服务未连接", "Daemon disconnected"))
			} else {
				res, err = desktopSideRPC(ctx, rpc, r)
			}
		} else if engine == nil {
			err = errors.New(t("查询服务不可用", "Query service unavailable"))
		} else {
			res, err = engine.Query(ctx, sidequery.Principal{Key: "desktop"}, r)
		}
		cancel()
		a.post(func() {
			if a.channels != st || st.sideDialog != d || d.requestID != r.RequestID {
				return
			}
			d.busy = false
			if err != nil {
				d.result = err.Error()
			} else {
				d.result = res.Text()
				d.pages = res.Pages
				if res.Pages > 1 {
					d.last.Page = res.Page
				}
			}
			a.notifyChannelsUI()
		})
	}()
}
func desktopSideRPC(ctx context.Context, rpc *agentClient, r sidequery.Request) (sidequery.Result, error) {
	if err := rpc.callRPC(protocol.MethodChannelsSideStart, r, nil); err != nil {
		return sidequery.Result{}, fmt.Errorf("%s", t("旁路查询不可用，请检查或升级后台服务", "Side queries unavailable; check or upgrade the daemon"))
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
func (a *App) channelSideQueryModal() {
	watchUI(func() *channelSideDialog {
		if a.channels == nil {
			return nil
		}
		return a.channels.sideDialog
	}, func(d *channelSideDialog) {
		st := a.channels
		if d == nil {
			return
		}
		open := ui.NewSignal(true)
		p := a.palette
		c := ui.Current()
		ui.OnFrame(func(ui.Frame) bool {
			if st.sideDialog == d && (st.activeID != d.channel || st.activeTopicID != d.topic) {
				a.closeChannelSideQuery()
				open.Set(false)
				return false
			}
			return st.sideDialog == d
		})
		ui.Dialog(open, func(panel ui.Element) {
			ui.Column().Style(style.Width(520), style.Gap(10)).Children(func() {
				ui.Text(t("旁路提问", "Side question")).Style(style.FontSize(16), style.FontWeight(600), style.TextColor(p.Ink))
				ui.Text(t("只读 · 原任务继续执行 · 不加入任务队列", "Read-only · Current task continues · No queue")).Style(style.FontSize(12), style.TextColor(p.Muted))
				if d.member != "" {
					if ch, err := st.store.GetChannel(d.channel); err == nil {
						if m, ok := ch.MemberByID(d.member); ok {
							ui.Text("@"+m.Label()).Style(style.FontSize(12), style.TextColor(p.Brand))
						}
					}
				}
				question := bindUI(&d.question)
				submit := func() {
					text := d.question
					c, ok, problem := channels.ParseSideCommand(text)
					if !ok {
						c, _, problem = channels.ParseSideCommand("/btw " + text)
					}
					if problem != "" {
						d.result = problem
						a.notifyChannelsUI()
						return
					}
					r := sidequery.FromCommand("", d.channel, d.topic, c)
					a.runChannelSideQuery(d, r)
				}
				input := ui.TextAreaBase(question)
				input.Lines(2, 5).Placeholder(t("输入问题，或 @成员 问题", "Ask a question, or @member question")).Key("ch-side-input")
				input.AutoFocus()
				input.OnTextKey(func(k ui.TextKey) bool {
					if k.Key == ui.KeyEnter && k.Mods == 0 {
						submit()
						return true
					}
					return false
				})
				watchUI(func() string { return fmt.Sprintf("%t|%s", d.busy, d.result) }, func(_ string) {
					if d.busy {
						ui.Text(t("正在查询，原任务继续执行…", "Checking; the task continues…")).Style(style.TextColor(p.Brand))
					}
					if d.result != "" {
						ui.ScrollView().Style(style.MaxHeight(350), style.Width(style.Fill)).Children(func() { ui.Text(d.result).Style(style.FontSize(13), style.TextColor(p.Ink)).Selectable() })
					}
					ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center), style.Wrap(true)).Children(func() {
						ui.Button(t("关闭", "Close")).OnClick(func() { a.closeChannelSideQuery(); open.Set(false) })
						if d.busy {
							ui.Button(t("取消查询", "Cancel query")).OnClick(func() {
								if d.cancel != nil {
									d.cancel()
								}
								d.requestID = ""
								d.busy = false
								d.result = t("查询已取消", "Query cancelled")
								a.notifyChannelsUI()
							})
							return
						}
						if d.result != "" {
							ui.Button(t("复制", "Copy")).OnClick(func() { c.WriteClipboard(d.result) })
						}
						ui.Button(t("查看进度", "Progress")).OnClick(func() { r := d.last; r.Kind = "progress"; r.Question = ""; r.Page = 0; a.runChannelSideQuery(d, r) })
						if d.last.Kind == "progress" && d.last.Page > 0 {
							ui.Button(t("上一页", "Previous")).OnClick(func() { r := d.last; r.Page--; a.runChannelSideQuery(d, r) })
						}
						if d.last.Kind == "progress" && d.last.Page+1 < d.pages {
							ui.Button(t("下一页", "Next")).OnClick(func() { r := d.last; r.Page++; a.runChannelSideQuery(d, r) })
						}
						ui.Spacer()
						ui.PrimaryButton(t("提问", "Ask")).OnClick(submit)
					})
				})
			})
		})
		ui.Watch(open.Get, func(shown, _ bool) {
			if !shown && st.sideDialog == d {
				a.closeChannelSideQuery()
			}
		})
	})
}
