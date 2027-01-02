package app

import (
	"fmt"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/channels"
)

type archiveListKey struct {
	loading  bool
	err      string
	sig      string
	selected string
}

type archiveDetailKey struct {
	selectedID string
	detailID   string
	loading    bool
	err        string
	deleteID   string
	query      string
}

func archiveListSig(list []channels.TopicArchive) string {
	var b strings.Builder
	for _, arc := range list {
		b.WriteString(arc.ID)
		b.WriteByte('|')
	}
	return b.String()
}

func (a *App) channelArchiveModals() {
	st := a.channels
	if st == nil {
		return
	}
	type confirmKey struct {
		channelID string
		topicID   string
		title     string
		busy      bool
		failure   string
	}
	stableChannelRegion(a, func() confirmKey {
		return confirmKey{
			channelID: st.confirmClearChannelID,
			topicID:   st.confirmClearTopicID,
			title:     st.confirmClearTopicTitle,
			busy:      st.clearBusy,
			failure:   st.confirmClearError,
		}
	}, a.confirmArchiveClearModal)

	type viewerKey struct {
		open        bool
		channelID   string
		channelName string
	}
	channelRegion(a, func() viewerKey {
		return viewerKey{
			open:        st.archiveModalOpen,
			channelID:   st.archiveModalChannelID,
			channelName: st.archiveModalChannelName,
		}
	}, a.channelArchiveViewerModal)
}

func (a *App) confirmArchiveClearModal() {
	st := a.channels
	if st == nil || st.confirmClearTopicID == "" {
		return
	}
	p := a.palette
	channelID, topicID := st.confirmClearChannelID, st.confirmClearTopicID
	current := func() bool { return st.confirmClearChannelID == channelID && st.confirmClearTopicID == topicID }
	open := ui.NewSignal(true)
	closeConfirm := func() { open.Set(false) }
	panelDialog(open, func(panel ui.Element) {
		panelForm(440).Children(func() {
			if st.confirmClearDM {
				a.desktopDialogHeader(t("清空聊天记录", "Clear chat"), t("关闭", "Close"), closeConfirm)
				ui.Textf(t("私聊「%s」", "Direct message with %s"), st.confirmClearTopicTitle).Style(s.FontSize(13), s.TextColor(p.Ink))
				ui.Text(t("将清除这条私聊的消息并重置会话上下文，保留机器人档案。直接清空不会备份，无法撤销。选择备份后可在「历史备份」中回看。", "This clears messages and resets session context while keeping the bot profile. Clearing without a backup cannot be undone. Backups are available in Archived backups.")).Style(s.FontSize(12), s.TextColor(p.Muted))
			} else {
				a.desktopDialogHeader(t("备份并清空消息", "Backup & Clear Messages"), t("关闭", "Close"), closeConfirm)
				ui.Textf(t("当前话题：%s", "Topic: %s"), st.confirmClearTopicTitle).Style(s.FontSize(12), s.TextColor(p.Muted))
				ui.Text(t("清空前会自动归档备份当前消息，并重置本话题成员会话；之后可随时在「历史备份」中回看或复制。", "Current messages will be archived before clearing and member sessions will be reset. You can review or copy backups anytime in Archived Backups.")).Style(s.FontSize(12), s.TextColor(p.Muted))
			}
			if st.clearBusy {
				ui.Text(t("正在清空消息…", "Clearing messages…")).Style(s.TextColor(p.Muted))
				return
			}
			if st.confirmClearError != "" {
				ui.Text(st.confirmClearError).Style(s.TextColor(p.Red), s.FontSize(12))
			}
			input := panelTextInput(p, bindUI(&st.confirmClearBackupTitle)).Placeholder(t("备份名称（留空按时间自动命名）", "Backup title (auto-named if empty)"))
			input.Style(s.Width(s.Fill))
			panelActions().Children(func() {
				if st.confirmClearDM {
					dialogPrimaryButton(t("取消", "Cancel")).OnClick(closeConfirm)
					dialogSecondaryButton(p, t("备份并清空", "Backup & Clear")).OnClick(func() {
						if current() {
							a.submitChannelClear(true)
						}
					})
					dangerButton(t("不备份清空", "Clear without backup")).OnClick(func() {
						if current() {
							a.submitChannelClear(false)
						}
					})
					return
				}
				dialogSecondaryButton(p, t("取消", "Cancel")).OnClick(closeConfirm)
				dialogPrimaryButton(t("备份并清空", "Backup & Clear")).OnClick(func() {
					if current() {
						a.submitChannelClear(true)
					}
				})
			})
		})
	})
	ui.Watch(open.Get, func(shown, _ bool) {
		if !shown && current() {
			st.dismissClearConfirmation()
			a.notifyChannelsUI()
		}
	})
}

func (a *App) channelArchiveViewerModal() {
	st := a.channels
	if st == nil || !st.archiveModalOpen {
		return
	}
	p := a.palette
	open := ui.NewSignal(true)
	closeViewer := func() {
		st.archiveModalOpen = false
		st.archiveModalChannelID = ""
		st.archiveModalChannelName = ""
		st.archiveModalQuery = ""
		st.archiveModalLoading = false
		st.archiveModalErr = ""
		st.archiveModalList = nil
		st.archiveModalSelectedID = ""
		st.archiveModalDetail = nil
		st.archiveModalDetailLoad = false
		st.archiveConfirmDeleteID = ""
		open.Set(false)
		a.notifyChannelsUI()
	}
	panelDialog(open, func(panel ui.Element) {
		panel.Style(s.Padding(0), s.MaxWidth(s.Percent(100)), s.Overflow(s.Clip))
		ui.Column().Style(s.Width(dialogWidth(860, dialogFrame)), s.Height(dialogHeight(620, dialogFrame)), s.Gap(0), s.Background(p.Drawer)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Padding(12, 16), s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				ui.Text(t("历史备份", "Archived Backups")).Style(desktopDialogTitle(p), s.SingleLine(true))
				if name := strings.TrimSpace(st.archiveModalChannelName); name != "" {
					panelPill(p, "# "+name, p.Brand)
				}
				ui.Spacer()
				panelSearchRow(p, func() {
					ui.TextInputBase(bindUI(&st.archiveModalQuery)).
						Placeholder(t("搜索备份内容…", "Search archived messages…")).
						Key("ch-archive-search").
						Style(s.Grow(1), s.MinWidth(0), s.FontSize(12), s.TextColor(p.Ink), s.PlaceholderColor(p.Faint))
				}).Style(s.Width(250), s.NoShrink(true))
				closeBtn := panelIconButton(p, "x", t("关闭", "Close"), 24)
				closeBtn.OnClick(closeViewer)
			})
			ui.Box().Style(s.Width(s.Fill), s.Height(1), s.NoShrink(true), s.Background(p.Separator))

			ui.Row().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Align(s.Stretch)).Children(func() {
				ui.Column().Style(s.Width(248), s.NoShrink(true), s.MinHeight(0), s.Height(s.Fill)).Children(func() {
					watchUI(func() archiveListKey {
						return archiveListKey{
							loading:  st.archiveModalLoading,
							err:      st.archiveModalErr,
							sig:      archiveListSig(st.archiveModalList),
							selected: st.archiveModalSelectedID,
						}
					}, func(k archiveListKey) {
						ui.ScrollView().TrackScroll(a.scrollState("ch-archive-list")).Key("ch-archive-list-scroll").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(8, 8), s.Gap(4)).Children(func() {
							list := st.archiveModalList
							if k.loading && len(list) == 0 {
								ui.Column().Style(s.Width(s.Fill), s.Padding(24, 12), s.Align(s.Center)).Children(func() {
									ui.Text(t("正在加载历史备份…", "Loading archived backups…")).Style(s.FontSize(12), s.TextColor(p.Faint))
								})
								return
							}
							if len(list) == 0 {
								if msg := strings.TrimSpace(k.err); msg != "" {
									ui.Text(msg).Style(s.FontSize(12), s.TextColor(p.Red), s.Padding(12, 8))
									return
								}
								ui.Column().Style(s.Width(s.Fill), s.Padding(24, 12), s.Align(s.Center)).Children(func() {
									ui.Text(t("暂无历史备份，清空消息时会自动保存一份备份。", "No backups yet. Clearing messages automatically saves a backup.")).Style(s.FontSize(12), s.TextColor(p.Faint), s.TextAlign(s.Center))
								})
								return
							}
							if msg := strings.TrimSpace(k.err); msg != "" {
								ui.Text(msg).Style(s.FontSize(11.5), s.TextColor(p.Red), s.Padding(4, 4))
							}
							for _, arc := range list {
								a.channelArchiveListRow(arc, arc.ID == k.selected)
							}
						})
					})
				})
				ui.Box().Style(s.Width(1), s.Height(s.Fill), s.NoShrink(true), s.Background(p.Hairline))
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0), s.Height(s.Fill)).Children(func() {
					watchUI(func() archiveDetailKey {
						detailID := ""
						if st.archiveModalDetail != nil {
							detailID = st.archiveModalDetail.ID
						}
						return archiveDetailKey{
							selectedID: st.archiveModalSelectedID,
							detailID:   detailID,
							loading:    st.archiveModalDetailLoad,
							err:        st.archiveModalErr,
							deleteID:   st.archiveConfirmDeleteID,
							query:      strings.TrimSpace(st.archiveModalQuery),
						}
					}, func(k archiveDetailKey) {
						a.channelArchiveDetailPane(k)
					})
				})
			})
		})
	})
	ui.Watch(open.Get, func(shown, _ bool) {
		if shown {
			return
		}
		st.archiveModalOpen = false
		st.archiveModalChannelID = ""
		st.archiveModalChannelName = ""
		st.archiveModalQuery = ""
		st.archiveModalLoading = false
		st.archiveModalErr = ""
		st.archiveModalList = nil
		st.archiveModalSelectedID = ""
		st.archiveModalDetail = nil
		st.archiveModalDetailLoad = false
		st.archiveConfirmDeleteID = ""
	})
}

func (a *App) channelArchiveListRow(arc channels.TopicArchive, selected bool) {
	st := a.channels
	p := a.palette
	title := strings.TrimSpace(arc.Title)
	if title == "" {
		title = t("未命名备份", "Untitled backup")
	}
	row := ui.ButtonBase().Key("ch-archive-item:"+arc.ID).Label(title).
		Style(
			s.Width(s.Fill),
			s.Direction(s.Vertical),
			s.Align(s.Start),
			s.Justify(s.Start),
			s.Padding(8, 9),
			s.Radius(panelRowRadius),
			s.Gap(4),
			panelRowState(p, selected),
		)
	row.Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
			ui.Text(title).Style(s.FontSize(12.5), s.FontWeight(600), s.TextColor(p.Ink), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
			panelPill(p, fmt.Sprintf(t("%d 条", "%d msgs"), arc.MessageCount), p.Brand)
		})
		ts := arc.LastAt
		if ts.IsZero() {
			ts = arc.CreatedAt
		}
		if ts.IsZero() {
			ts = arc.FirstAt
		}
		if !ts.IsZero() {
			ui.Text(ts.Format("01-02 15:04")).Style(s.FontSize(10.5), s.TextColor(p.Faint), s.SingleLine(true))
		}
		if preview := strings.TrimSpace(arc.Preview); preview != "" {
			ui.Text(preview).Style(s.FontSize(11.5), s.TextColor(p.Muted), s.MaxLines(2))
		}
	})
	row.OnClick(func() {
		if st.archiveModalSelectedID == arc.ID {
			return
		}
		st.archiveModalSelectedID = arc.ID
		st.archiveModalDetail = nil
		st.archiveConfirmDeleteID = ""
		st.archiveModalErr = ""
		a.loadChannelArchiveDetail(arc.ID)
		a.notifyChannelsUI()
	})
}

func (a *App) channelArchiveDetailPane(k archiveDetailKey) {
	st := a.channels
	p := a.palette
	if k.selectedID == "" {
		ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Padding(24), s.Gap(8)).Children(func() {
			ui.Text(t("选择左侧的一条备份查看完整记录。", "Select a backup on the left to view its transcript.")).Style(s.FontSize(12.5), s.TextColor(p.Faint), s.TextAlign(s.Center))
		})
		return
	}
	arc := st.archiveModalDetail
	if arc == nil {
		msg := t("正在加载备份内容…", "Loading backup…")
		if errText := strings.TrimSpace(k.err); errText != "" {
			msg = errText
		}
		ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Padding(24)).Children(func() {
			ui.Text(msg).Style(s.FontSize(12), s.TextColor(p.Faint), s.TextAlign(s.Center))
		})
		return
	}
	ui.Column().Style(s.Width(s.Fill), s.MinHeight(0), s.Grow(1)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(12, 14, 10, 14), s.Gap(8), s.NoShrink(true)).Children(func() {
			title := strings.TrimSpace(arc.Title)
			if title == "" {
				title = strings.TrimSpace(arc.TopicTitle)
			}
			if title == "" {
				title = t("未命名备份", "Untitled backup")
			}
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Text(title).Style(s.FontSize(13), s.FontWeight(600), s.TextColor(p.Ink), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…")).Tooltip(title)
				panelPill(p, fmt.Sprintf(t("%d 条", "%d msgs"), arc.MessageCount), p.Brand)
			})
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				if meta := archiveRangeLabel(*arc); meta != "" {
					ui.Text(meta).Style(s.FontSize(11), s.TextColor(p.Muted), s.SingleLine(true))
				}
				ui.Spacer()
				copyBtn := ui.Button(t("复制 Markdown", "Copy Markdown")).Style(s.Height(24), s.Padding(0, 8), s.FontSize(11.5))
				copyBtn.OnClick(func() {
					ui.Current().WriteClipboard(formatTopicArchiveMarkdown(*arc))
					a.notifyToast(ui.Toast{ID: "ch-archive-copy", Title: t("已复制 Markdown", "Markdown copied"), Type: "success", Timeout: 3 * time.Second})
				})
				if k.deleteID == arc.ID {
					cancelBtn := ui.Button(t("取消", "Cancel")).Style(s.Height(24), s.Padding(0, 8), s.FontSize(11.5))
					cancelBtn.OnClick(func() {
						st.archiveConfirmDeleteID = ""
						a.notifyChannelsUI()
					})
					confirmBtn := ui.Button(t("确认删除", "Confirm delete")).Style(s.Height(24), s.Padding(0, 8), s.FontSize(11.5), panelDangerStyle(p))
					confirmBtn.OnClick(func() {
						a.deleteChannelArchive(arc.ID)
					})
				} else {
					delBtn := ui.Button(t("删除", "Delete")).Style(s.Height(24), s.Padding(0, 8), s.FontSize(11.5), panelDangerStyle(p))
					delBtn.OnClick(func() {
						st.archiveConfirmDeleteID = arc.ID
						a.notifyChannelsUI()
					})
				}
			})
		})
		ui.Box().Style(s.Width(s.Fill), s.Height(1), s.NoShrink(true), s.Background(p.Separator))
		msgs := filterArchiveMessages(arc.Messages, k.query)
		ui.ScrollView().TrackScroll(a.scrollState("ch-archive-detail")).Key("ch-archive-detail-scroll").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(12, 14), s.Gap(12)).Children(func() {
			if len(arc.Messages) == 0 {
				ui.Text(t("该备份没有消息记录。", "This backup has no messages.")).Style(s.FontSize(12), s.TextColor(p.Faint))
				return
			}
			if len(msgs) == 0 {
				ui.Text(t("没有匹配的消息", "No matching messages")).Style(s.FontSize(12), s.TextColor(p.Faint))
				return
			}
			for _, msg := range msgs {
				ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
						ui.Text(archiveSenderLabel(msg)).Style(s.FontSize(12), s.FontWeight(600), s.TextColor(p.Ink), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
						if !msg.CreatedAt.IsZero() {
							ui.Text(msg.CreatedAt.Format("01-02 15:04:05")).Style(s.FontSize(10.5), s.TextColor(p.Faint), s.SingleLine(true), s.NoShrink(true))
						}
						if len(msg.Tools) > 0 {
							panelPill(p, fmt.Sprintf(t("%d 个工具", "%d tools"), len(msg.Tools)), p.Muted)
						}
					})
					body := strings.TrimSpace(msg.Text)
					if body == "" {
						if len(msg.Images) > 0 {
							body = t("（图片）", "(image)")
						} else {
							body = t("（无文本内容）", "(no text)")
						}
					}
					txt := ui.Text(body).Style(s.FontSize(12.5), s.LineHeight(1.55), s.TextColor(p.Ink), s.Width(s.Fill))
					txt.Selectable()
					if msg.Status == channels.MessageCancelled || msg.Status == channels.MessageError {
						if errText := strings.TrimSpace(msg.Error); errText != "" {
							ui.Text(errText).Style(s.FontSize(11), s.TextColor(p.Red))
						}
					}
				})
			}
		})
	})
}

func archiveSenderLabel(msg channels.Message) string {
	if name := strings.TrimSpace(msg.SenderName); name != "" {
		return name
	}
	if handle := strings.TrimSpace(msg.SenderHandle); handle != "" {
		return "@" + strings.TrimPrefix(handle, "@")
	}
	switch msg.SenderType {
	case channels.SenderUser:
		return t("用户", "User")
	case channels.SenderMember:
		return t("成员", "Member")
	case channels.SenderSystem:
		return t("系统", "System")
	case channels.SenderExternal:
		return t("外部", "External")
	default:
		return t("消息", "Message")
	}
}

func archiveRangeLabel(arc channels.TopicArchive) string {
	first, last := arc.FirstAt, arc.LastAt
	if first.IsZero() {
		first = last
	}
	if last.IsZero() {
		last = first
	}
	if first.IsZero() {
		return ""
	}
	if first.Format("2006-01-02") == last.Format("2006-01-02") {
		return first.Format("01-02 15:04") + " ~ " + last.Format("15:04")
	}
	return first.Format("01-02 15:04") + " ~ " + last.Format("01-02 15:04")
}

func filterArchiveMessages(msgs []channels.Message, query string) []channels.Message {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return msgs
	}
	out := make([]channels.Message, 0, len(msgs))
	for _, msg := range msgs {
		if strings.Contains(strings.ToLower(msg.SenderName), q) ||
			strings.Contains(strings.ToLower(msg.SenderHandle), q) ||
			strings.Contains(strings.ToLower(msg.Text), q) {
			out = append(out, msg)
		}
	}
	return out
}

func formatTopicArchiveMarkdown(arc channels.TopicArchive) string {
	var b strings.Builder
	title := strings.TrimSpace(arc.Title)
	if title == "" {
		title = strings.TrimSpace(arc.TopicTitle)
	}
	if title == "" {
		title = t("历史备份", "Archived Backup")
	}
	b.WriteString("# " + title + "\n\n")
	var meta []string
	if topic := strings.TrimSpace(arc.TopicTitle); topic != "" {
		meta = append(meta, t("话题：", "Topic: ")+topic)
	}
	meta = append(meta, fmt.Sprintf(t("消息数：%d", "Messages: %d"), arc.MessageCount))
	if r := archiveRangeLabel(arc); r != "" {
		meta = append(meta, r)
	}
	b.WriteString("> " + strings.Join(meta, " · ") + "\n\n")
	for _, msg := range arc.Messages {
		sender := archiveSenderLabel(msg)
		b.WriteString("### " + sender + " (" + msg.CreatedAt.Format("2006-01-02 15:04:05") + ")\n\n")
		body := strings.TrimSpace(msg.Text)
		if body == "" {
			if len(msg.Images) > 0 {
				body = t("（图片）", "(image)")
			} else {
				body = "—"
			}
		}
		b.WriteString(body + "\n\n")
	}
	return strings.TrimRight(b.String(), "\n") + "\n"
}
