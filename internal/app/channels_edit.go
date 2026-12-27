package app

import (
	"context"
	"fmt"
	"github.com/codebay-labs/codebay-go/internal/acp"
	"strings"
	"unicode/utf8"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type channelEdit struct {
	request           channels.EditRequest
	images            []agentAttachment
	pending, imageRev int
	following         int
	confirm           bool
	saving            bool
	problem           string
}

func (a *App) channelEditButton(msg channels.Message) {
	if !msg.Editable() {
		return
	}
	label := fmt.Sprintf(t("编辑消息 #%d", "Edit message #%d"), msg.ID)
	a.channelFooterIconButton("edit-topic", label, t("编辑并重新运行", "Edit and rerun"), func() {
		text := msg.Text
		// Older clients stored explicit mentions separately from the message body.
		if ch, ok := a.activeChannel(); ok && len(msg.Mentions) > 0 {
			var prefix strings.Builder
			mentioned := make(map[string]bool)
			for _, hit := range channels.ExtractMentions(text, ch.Members, "") {
				mentioned[hit.ID] = true
			}
			for _, handle := range msg.Mentions {
				if m, found := ch.MemberByHandle(handle); found {
					if !mentioned[m.ID] {
						prefix.WriteString(draftMentionToken(ch, m))
					}
				}
			}
			text = prefix.String() + text
		}
		e := &channelEdit{request: channels.EditRequest{ChannelID: msg.ChannelID, TopicID: msg.TopicID, MessageID: msg.ID, Original: msg.Text, Text: text}}
		for i, img := range msg.Images {
			e.images = append(e.images, agentAttachment{Name: fmt.Sprintf(t("图片 %d", "Image %d"), i+1), Data: img.Data, MimeType: img.MimeType, IsImage: true})
		}
		a.channels.edit = e
	})
}

// Keep the editor independent of background timeline updates and the composer draft.
func (a *App) channelEditDialog() {
	st := a.channels
	watchUI(func() *channelEdit { return st.edit }, func(e *channelEdit) {
		if e == nil {
			return
		}
		p := a.palette
		open := ui.NewSignal(true)
		closeEditor := func() { st.edit = nil; open.Set(false) }
		ui.Watch(open.Get, func(show, _ bool) {
			if !show && st.edit == e {
				st.edit = nil
			}
		})
		panelDialog(open, func(ui.Element) {
			panelForm(490).Children(func() {
				ui.Textf(t("编辑消息 #%d", "Edit message #%d"), e.request.MessageID).Style(panelTitle(p.Ink))
				type editState struct {
					confirm, saving bool
				}
				watchUI(func() editState { return editState{e.confirm, e.saving} }, func(editState) {
					if e.saving {
						ui.Text(t("正在重新运行…", "Restarting…")).Style(s.FontSize(13), s.TextColor(p.Muted))
						return
					}
					if e.confirm {
						ui.Textf(t("将清除 %d 条后续消息", "%d subsequent messages will be removed"), e.following).Style(s.FontSize(13), s.FontWeight(s.Bold), s.TextColor(p.Ink))
						if len(e.images) > 0 {
							ui.Textf(t("附带 %d 张图片", "%d images attached"), len(e.images)).Style(s.FontSize(12), s.TextColor(p.Muted))
						}
						if strings.TrimSpace(e.request.Text) != "" {
							ui.Text(e.request.Text).Style(s.Width(s.Fill), s.MaxLines(5), s.FontSize(13), s.TextColor(p.Ink))
						}
						ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
							a.switchControl(&e.request.RevertWorkspace).Label(t("同时回滚工作区文件（如已记录快照）", "Also revert workspace files (if snapshot exists)"))
						})
						watchUI(func() bool { return e.request.RevertWorkspace }, func(revert bool) {
							if revert {
								ui.Textf(t("将停止本话题正在运行的任务，永久清除 #%d 之后的所有消息、工具记录和执行进度，并将该消息之后改动过的工作区恢复到首次改动前的快照（回滚前会自动保留安全撤销快照）。", "This stops running tasks in this topic, permanently removes all messages, tool records and progress after #%d, and reverts modified workspaces back to their pre-turn snapshot (a safety undo snapshot is captured first)."), e.request.MessageID).Style(s.Width(s.Fill), s.FontSize(12), s.TextColor(p.Amber))
								return
							}
							ui.Textf(t("将停止本话题正在运行的任务，永久清除 #%d 之后的所有消息、工具记录和执行进度，再按修改后的内容重新运行。代码和文件保持现状，已执行的操作不会撤销。", "This stops running tasks in this topic and permanently removes all messages, tool records and progress after #%d before rerunning. Code, files and prior actions will not be rolled back."), e.request.MessageID).Style(s.Width(s.Fill), s.FontSize(12), s.TextColor(p.Amber))
						})
						panelActions().Children(func() {
							ui.Button(t("返回编辑", "Back to edit")).OnClick(func() { e.confirm = false })
							dangerButton(t("确认重新运行", "Confirm rerun")).OnClick(func() {
								if !e.confirm || e.saving || st.edit != e {
									return
								}
								e.saving = true
								a.submitChannelEdit(e, func(err error) {
									e.saving = false
									if st.edit != e {
										if err != nil {
											a.err = err.Error()
										}
										return
									}
									if err != nil {
										e.problem = err.Error()
										e.confirm = false
										return
									}
									closeEditor()
								})
							})
						})
						return
					}
					a.channelEditInput(e)
					watchUI(func() string { return e.problem }, func(problem string) {
						if problem != "" {
							ui.Text(problem).Style(s.Width(s.Fill), s.FontSize(12), s.TextColor(p.Red))
						}
					})
					panelActions().Children(func() {
						ui.Button(t("取消", "Cancel")).OnClick(closeEditor)
						disabled := bindBoolUI(func() bool {
							return e.pending > 0 || (strings.TrimSpace(e.request.Text) == "" && len(e.images) == 0)
						})
						panelPrimaryButton(t("保存并重新运行", "Save and rerun")).Disabled(disabled).OnClick(func() {
							if e.pending > 0 {
								return
							}
							if strings.TrimSpace(e.request.Text) == "" && len(e.images) == 0 {
								e.problem = t("请输入消息或添加图片", "Enter a message or add an image")
								return
							}
							e.request.Images = make([]acp.Image, 0, len(e.images))
							for _, att := range e.images {
								e.request.Images = append(e.request.Images, acp.Image{Data: att.Data, MimeType: att.MimeType})
							}

							count, last, err := st.store.EditPreview(e.request.TopicID, e.request.MessageID)
							if err != nil {
								e.problem = err.Error()
								return
							}
							e.following = count
							e.request.ConfirmedThrough = last
							e.problem = ""
							e.confirm = true
						})
					})
				})
			})
		})
	})
}

func (a *App) submitChannelEdit(e *channelEdit, done func(error)) {
	st, p := a.channels, e.request
	if st.daemonBacked {
		client := a.agentRPC
		if client == nil {
			done(fmt.Errorf("%s", t("群聊服务未连接", "Group service disconnected")))
			return
		}
		go func() {
			err := client.callRPC(protocol.MethodChannelsEditAndRerun, p, nil)
			a.post(func() {
				if a.channels != st {
					return
				}
				if err == nil {
					delete(st.daemonRuntime.Topics, p.TopicID)
					a.refreshDaemonRuntime()
					a.refreshEditedTopic(p)
				}
				done(err)
			})
		}()
		return
	}
	_, err := st.hub.EditAndRerun(context.Background(), p)
	if err == nil {
		a.refreshEditedTopic(p)
	}
	done(err)
}

func (a *App) refreshEditedTopic(p channels.EditRequest) {
	st := a.channels
	st.actMu.Lock()
	delete(st.actions, p.TopicID)
	st.actMu.Unlock()
	if st.history.topic == p.TopicID {
		st.history = channelHistory{}
	}
	if q := st.quotes[p.TopicID]; q.id > p.MessageID {
		a.clearChannelQuote(p.TopicID)
	} else if q.id == p.MessageID {
		q.preview = channelQuotePreview(channels.Message{Text: p.Text})
		st.quotes[p.TopicID] = q
	}
	if st.sideDialog != nil && st.sideDialog.topic == p.TopicID {
		a.closeChannelSideQuery()
	}
	if st.dock.topicID == p.TopicID {
		st.dock.result = ""
		st.dock.query = ""
	}
	if st.activeTopicID == p.TopicID {
		st.highlightMsgID = 0
	}
	delete(st.messages, p.TopicID)
	a.refreshChannelsCache(p.ChannelID, p.TopicID)
	if st.activeTopicID == p.TopicID {
		a.jumpToChannelMessage(p.TopicID, p.MessageID)
	}
}

func (a *App) channelEditInput(e *channelEdit) {
	p := a.palette
	dst := channelImageTarget{app: a, edit: e}
	card := ui.Column().Style(s.Width(s.Fill), s.Padding(12, 14, 10, 14), s.Gap(8), s.Radius(14), s.Background(p.Surface), s.BorderWidth(1), s.BorderColor(p.Edge))
	dragging := ui.NewSignal(false)
	card.OnFileDragOver(dragging.Set)
	card.Style(s.BorderColor(func() s.Color {
		if dragging.Get() {
			return p.Brand
		}
		return p.Edge
	}))
	card.OnFileDrop(dst.addFiles)
	card.Children(func() {
		watchUI(func() int { return e.imageRev }, func(int) {
			if len(e.images) == 0 {
				return
			}
			ui.ScrollView().TrackScroll(a.scrollState(fmt.Sprintf("ch-edit-images:%d", e.request.MessageID))).Style(s.Width(s.Fill), s.MaxHeight(136)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(6)).Children(func() {
					for i, att := range e.images {
						a.channelImageChip(fmt.Sprintf("ch-edit-img:%d:%d", e.request.MessageID, i), att.Name, att.Data, att.MimeType, func() {
							if i < len(e.images) {
								e.images = append(e.images[:i], e.images[i+1:]...)
								e.problem = ""
								e.imageRev++
							}
						})
					}
				})
			})
		})
		text := bindUI(&e.request.Text)
		ui.Watch(text.Get, func(next, prev string) {
			if next != prev && e.problem != "" {
				e.problem = ""
			}
		})
		input := ui.TextAreaBase(text)
		input.Lines(5, 10).Placeholder(t("输入消息，输入 @ 选择成员…", "Message, @ to mention…")).Key("ch-edit-input").Style(s.Width(s.Fill), s.FontSize(agentBodyFont), s.LineHeight(conversationLineHeight), s.PlaceholderColor(p.Faint)).AutoFocus()
		latest := func() (channels.Channel, channels.Topic) {
			if a.channels != nil {
				for _, ch := range a.channels.list {
					if ch.ID == e.request.ChannelID {
						return ch, channels.Topic{ID: e.request.TopicID}
					}
				}
			}
			ch, _, _ := a.activeTopic()
			return ch, channels.Topic{ID: e.request.TopicID}
		}
		input.TextRanges(func() []ui.TextRange {
			if a.channelUIRev != nil {
				a.channelUIRev.Get()
			}
			ch, _ := latest()
			return draftMentionRanges(ch, text.Get(), p)
		})
		input.OnPaste(func(string) bool { return dst.paste() })
		var selection int
		mentionKey := a.channelMentionCompletion("edit", input, &e.request.Text, latest, &selection, map[string]string{})
		input.OnTextKey(func(k ui.TextKey) bool {
			if mentionKey(k) {
				return true
			}
			ch, _ := latest()
			return k.Mods == 0 && k.Key == ui.KeyBackspace && deleteDraftMention(input, ch, e.request.Text)
		})
		checked := func(m channels.Member) bool {
			ch, _ := latest()
			for _, hit := range channels.ExtractMentions(e.request.Text, ch.Members, "") {
				if hit.ID == m.ID {
					return true
				}
			}
			return false
		}
		toggle := func(m channels.Member) {
			ch, _ := latest()
			body := e.request.Text
			if !checked(m) {
				insertDraftMention(input, ch, body, m)
				return
			}
			hits := channels.MentionRanges(body, ch.Members, "")
			for i := len(hits) - 1; i >= 0; i-- {
				hit := hits[i]
				if ch.Members[hit.MemberIndex].ID != m.ID {
					continue
				}
				if hit.End < len(body) && body[hit.End] == ' ' {
					hit.End++
				}
				input.ReplaceText(utf8.RuneCountInString(body[:hit.Start]), utf8.RuneCountInString(body[:hit.End]), "")
			}
		}
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
			a.channelInputButtons("edit", input, latest, dst.pick, checked, toggle)
			watchUI(func() int { return e.pending }, func(n int) {
				if n > 0 {
					ui.Text(t("正在处理图片…", "Processing images…")).Style(s.FontSize(12), s.TextColor(p.Muted))
				}
			})
		})
	})
}
