package app

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Only visible row properties belong in the virtual list's identity.
type chatAppearance struct {
	font                float32
	open, avatars, time bool
}

func (a *App) chatAppearance() chatAppearance {
	v := a.settingsValues
	return chatAppearance{
		font:    float32(min(18, max(14, settingsInt(v, int(channelReadingFont), "ui", "chatFontSize")))),
		open:    settingsBool(v, false, "ui", "openReading"),
		avatars: settingsBool(v, true, "ui", "showChatAvatars"),
		time:    settingsBool(v, true, "ui", "showChatTime"),
	}
}

func (c chatAppearance) fill(p Palette, outgoing bool) s.Color {
	if c.open {
		return s.Transparent
	}
	if outgoing {
		bg, _ := p.outgoingBubble()
		return bg
	}
	if p.Dark {
		return hex(0x232323)
	}
	return hex(0xF0F0ED)
}

func (a *App) conversationHeight(detail bool) float32 {
	h := float32(36)
	if detail {
		h = 50
	}
	if settingsBool(a.settingsValues, false, "ui", "compactConversations") {
		h -= 6
	}
	return h
}

func (a *App) chatToolsExpanded(id int64) bool {
	if value, ok := a.channels.expandedTools[id]; ok {
		return value
	}
	return settingsBool(a.settingsValues, false, "ui", "expandChatTools")
}

func (a *App) modifierToSend() bool {
	return settingsBool(a.settingsValues, false, "ui", "modifierToSend")
}

// In modifier mode a normal send still queues behind a busy member.
// Interrupting the current turn remains an explicit button action.
func (a *App) chatSendKey(k ui.TextKey) (send, interrupt bool) {
	if k.Key != ui.KeyEnter {
		return false, false
	}
	modified := k.Mods == ui.Cmd || k.Mods == ui.Ctrl
	if a.modifierToSend() {
		return modified, false
	}
	return k.Mods == 0 || modified, k.Mods == ui.Cmd
}

func (a *App) chatSendHint(short bool) string {
	if a.modifierToSend() {
		if short {
			return t("⌘ / Ctrl + Enter 发送", "⌘ / Ctrl + Enter to send")
		}
		return t("⌘ / Ctrl + Enter 发送 · Enter 换行", "⌘ / Ctrl + Enter to send · Enter for a new line")
	}
	if short {
		return t("Enter 发送", "Enter to send")
	}
	return t("Enter 发送 · Shift+Enter 换行", "Enter to send · Shift+Enter for a new line")
}

func (a *App) settingsChatPage(writeErr *string) {
	a.settingsPageHeader(t("聊天与协作", "Chat & Collaboration"), t("调整私聊和群聊的阅读与发送方式。", "Customize reading and sending in direct and group chats."), nil)
	a.settingsChatPreview()
	choice := func(label, key, standard, alt string) {
		a.settingsRow(label, "", func() {
			current := "standard"
			if settingsBool(a.settingsValues, false, "ui", key) {
				current = "alt"
			}
			a.settingsSegmented([]settingsChoice{{standard, "standard"}, {alt, "alt"}}, current, func(v string) {
				a.settingsWrite(settingsPatch([]string{"ui", key}, v == "alt"), writeErr)
			})
		})
	}
	a.settingsSection(t("消息展示", "Messages"), "", func() {
		choice(t("消息呈现", "Message style"), "openReading", t("柔和气泡", "Soft bubbles"), t("开放阅读", "Open reading"))
		a.settingsIntStepper(t("消息字号", "Message text size"), "", []string{"ui", "chatFontSize"}, int(channelReadingFont), 14, 18, 1, " px", writeErr)
		a.settingsToggle(t("显示头像", "Show avatars"), "", []string{"ui", "showChatAvatars"}, true, writeErr)
		a.settingsToggle(t("显示时间", "Show timestamps"), "", []string{"ui", "showChatTime"}, true, writeErr)
		a.settingsToggle(t("默认展开执行记录", "Expand execution logs by default"), t("关闭时只显示最新进度和最终结果；仍可手动查看执行详情。", "When off, show the latest progress and final result; individual logs can still be opened."), []string{"ui", "expandChatTools"}, false, writeErr)
	})
	a.settingsSection(t("会话列表", "Conversations"), "", func() {
		choice(t("列表密度", "List density"), "compactConversations", t("标准", "Standard"), t("紧凑", "Compact"))
		a.settingsToggle(t("会话列表显示摘要", "Conversation previews"), t("显示最近消息和时间。", "Show the latest message and time."), []string{"ui", "conversationPreviews"}, false, writeErr)
	})
	a.settingsSection(t("发送与协作", "Sending & collaboration"), "", func() {
		a.settingsToggle(t("使用 ⌘ / Ctrl + Enter 发送", "Send with ⌘ / Ctrl + Enter"), t("开启后，Enter 只换行。", "When enabled, Enter inserts a new line."), []string{"ui", "modifierToSend"}, false, writeErr)
		a.settingsToggle(t("始终显示快捷提及", "Always show quick mentions"), t("关闭后仍可输入 @ 选择成员。", "Type @ to choose members at any time."), []string{"ui", "quickMentions"}, false, writeErr)
		a.settingsToggle(t("展示协作摘要", "Show collaboration summaries"), t("在消息下显示并行任务的参与成员和进度。", "Show participants and status below messages with parallel tasks."), []string{"ui", "showCollaborationSummary"}, false, writeErr)
		a.settingsRow(t("手机消息权限", "Phone messaging permissions"), t("按设备分别授权。", "Manage access for each paired device."), func() {
			a.settingsButtonImpl("smartphone", t("管理权限", "Manage access"), "plain", true).OnClick(func() { a.openSettingsPage("pairing") })
		})
	})
}

func (a *App) settingsChatPreview() {
	p := a.settingsPalette()
	c := a.chatAppearance()
	a.settingsSection(t("实时预览", "Live preview"), "", func() {
		ui.Column().Key("chat-preview").Style(s.Width(s.Fill), s.Padding(14, 16), s.Gap(8)).Children(func() {
			for _, outgoing := range []bool{false, true} {
				name, body := t("助手", "Assistant"), t("已整理好本次讨论的要点。", "The discussion notes are ready.")
				if outgoing {
					name, body = t("我", "Me"), t("谢谢，发给我看看。", "Thanks, please send them over.")
				}
				avatar := func() {
					if c.avatars {
						ui.Box().Key(fmt.Sprintf("chat-preview-avatar:%t", outgoing)).Style(s.Width(28), s.Height(28), s.Radius(14), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
							key := "portrait:1"
							if outgoing {
								key = a.myChannelAvatar()
							}
							if !a.drawDirectionalPortrait(key, 28, outgoing) {
								a.drawDirectionalPortrait(defaultChannelAvatar, 28, outgoing)
							}
						})
					}
				}
				ui.Row().Style(s.Width(s.Fill), s.Gap(9), s.Align(s.Start)).Children(func() {
					if outgoing {
						ui.Spacer()
					} else {
						avatar()
					}
					col := ui.Column().Style(s.Gap(4), s.MinWidth(0), s.Align(s.Start))
					if outgoing {
						col.Style(s.Align(s.End))
					}
					col.Children(func() {
						ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
							ui.Text(name).Style(channelMessageTextStyle(channelSenderFont, channelSenderWeight, p.Ink))
							if c.time {
								ui.Text("10:24").Style(s.FontSize(11), s.TextColor(p.Muted))
							}
						})
						ui.Box().Style(s.Padding(8, 13), s.Radius(16), s.Background(c.fill(p, outgoing))).Children(func() {
							ui.Text(body).Style(channelMessageTextStyle(c.font, channelReadingWeight, p.Ink))
						})
					})
					if outgoing {
						avatar()
					}
				})
			}
			ui.Text(a.chatSendHint(false)).Style(s.FontSize(11), s.TextColor(p.Muted))
		})
	})
}
