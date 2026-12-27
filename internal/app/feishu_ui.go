package app

import (
	"encoding/json"
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/channels"
)

func (a *App) feishuEnsureSignal() *ui.Signal[uint64] {
	f := a.feishuState()
	if f.sig == nil {
		f.sig = ui.NewSignal(f.rev)
	}
	return f.sig
}

func (a *App) feishuSwitchRow(label, detail string, on *bool) {
	a.settingsRow(label, detail, func() {
		a.settingsSwitch(on)
	})
}

func (a *App) feishuCompactSwitch(label string, on *bool) {
	p := a.palette
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.MinHeight(24)).Children(func() {
		ui.Text(label).Style(s.FontSize(actionFont), s.TextColor(p.Ink), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…")).Tooltip(label)
		a.settingsSwitch(on)
	})
}

func (a *App) feishuNotifyOptionToggles(opts *feishuOptions, compact bool) {
	items := []struct {
		label, detail string
		ptr           *bool
	}{
		{t("启用同步", "Enable sync"), t("开启后将本范围消息同步至飞书", "Sync messages with Feishu"), &opts.Enabled},
		{t("自动创建话题", "Auto-create threads"), t("新话题自动在飞书会话中建立对应话题", "Create a Feishu thread automatically for new topics"), &opts.Auto},
		{t("关键通知", "Notifications"), t("推送本轮结果、失败与关键状态更新", "Send round results, errors and key status updates"), &opts.Notify},
		{t("同步全部消息", "All messages"), t("关闭时仅推送本轮最终输出与关键系统状态", "When off, only final outputs and key updates are sent"), &opts.All},
		{t("收发图片和共享文件", "Images and files"), t("支持图片与共享文件双向同步（群内单传需免 @）", "Sync images and shared files both ways (inbound limit 10 MiB)"), &opts.Files},
	}
	for _, it := range items {
		if compact {
			a.feishuCompactSwitch(it.label, it.ptr)
		} else {
			a.feishuSwitchRow(it.label, it.detail, it.ptr)
		}
	}
}

func (a *App) feishuPermissionOptionToggles(opts *feishuOptions, compact bool) {
	items := []struct {
		label, detail string
		ptr           *bool
	}{
		{t("工具审批", "Approvals"), t("允许管理员在飞书卡片审批工具调用", "Let admins approve tool calls from Feishu cards"), &opts.Approve},
		{t("Agent 追问", "Questions"), t("允许管理员在飞书卡片回答追问", "Let admins answer agent questions from Feishu cards"), &opts.Ask},
		{t("允许追加任务", "Follow-ups"), t("允许已授权成员从飞书回复继续派发任务", "Allow authorized members to send follow-up tasks"), &opts.Reply},
		{t("停止、重试和转交", "Task controls"), t("在主卡片和话题命令中提供任务控制", "Show stop, retry and takeover controls"), &opts.Control},
		{t("允许群旁路问答", "Group side questions"), t("仅允许使用已同步到本群的话题记录调用已配置的 AI；回答对群成员可见", "Allow AI questions using only records delivered to this group; answers are visible to the group"), &opts.SideQuestions},
		{t("话题内免 @", "Free replies"), t("话题内无需 @ 机器人即可直接发言", "Reply inside threads without mentioning the bot"), &opts.Free},
	}
	for _, it := range items {
		if compact {
			a.feishuCompactSwitch(it.label, it.ptr)
		} else {
			a.feishuSwitchRow(it.label, it.detail, it.ptr)
		}
	}
}

func (a *App) settingsFeishuPage() {
	a.feishuEnsureLoaded()
	f := a.feishuState()
	sig := a.feishuEnsureSignal()
	p := a.settingsPalette()

	ui.Column().Style(s.Gap(18)).Children(func() {
		// Bot configuration card keeps inputs stably mounted outside sig.Get.
		a.settingsSection(t("应用机器人", "App bot"), "", func() {
			a.settingsRow(t("启用飞书", "Enable Feishu"), t("开启后通过飞书长连接接收消息与卡片回调", "Keep a persistent connection for messages and card actions"), func() {
				a.settingsSwitch(&f.draftEnabled)
			})
			a.settingsRow("App ID", t("企业自建应用的 App ID（以 cli_ 开头）", "Custom enterprise app ID (starts with cli_)"), func() {
				a.settingsInput(&f.draftApp, "cli_…", 260)
			})
			a.settingsRow("App Secret", t("已保存时留空即可，重新填写将更新系统钥匙串", "Leave blank if already saved; filling replaces the stored secret"), func() {
				a.settingsInput(&f.draftSecret, t("已保存时留空", "Leave blank if saved"), 260).Password(true)
			})
			a.settingsRow(t("操作", "Actions"), t("保存后立即生效，关闭设置窗口不影响机器人运行", "Applies immediately; closing Settings leaves the bot running"), func() {
				ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Wrap(true)).Children(func() {
					a.settingsSmallButton(t("保存连接", "Save"), "primary").OnClick(func() {
						a.feishuCall("save", map[string]any{
							"app":     strings.TrimSpace(f.draftApp),
							"secret":  strings.TrimSpace(f.draftSecret),
							"enabled": f.draftEnabled,
						}, t("飞书连接配置已保存", "Feishu connection saved"), func(json.RawMessage) {
							f.draftSecret = ""
						})
					})
					a.settingsSmallButton(t("测试连接", "Test"), "plain").OnClick(func() {
						a.feishuCall("test", map[string]any{
							"app":     strings.TrimSpace(f.draftApp),
							"secret":  strings.TrimSpace(f.draftSecret),
							"enabled": f.draftEnabled,
						}, t("机器人凭据有效", "Valid bot credentials"), nil)
					})
					a.settingsSmallButton(t("扫码创建机器人", "Create by QR"), "plain").OnClick(func() {
						a.feishuBeginQR()
					})
				})
			})
		})

		// Live QR / status / error / bound channels summary rebuilds on signal.
		ui.DynamicOn(sig.Get, func(uint64) {
			ui.Column().Style(s.Gap(16)).Children(func() {
				if f.lastError != "" {
					ui.Row().Style(s.Padding(10, 14), s.Radius(10), s.Gap(8), s.Align(s.Center), s.Background(hexaAlpha(p.Red, 0.10)), s.BorderWidth(1), s.BorderColor(hexaAlpha(p.Red, 0.28))).Children(func() {
						if svg := Chrome("alert"); svg != nil {
							ui.Icon(svg).Style(s.Width(14), s.Height(14), s.TextColor(p.Red), s.NoShrink(true))
						}
						ui.Text(f.lastError).Style(s.FontSize(12), s.TextColor(p.Red), s.Grow(1), s.MinWidth(0))
					})
				} else if f.view.ErrorText != "" {
					ui.Row().Style(s.Padding(10, 14), s.Radius(10), s.Gap(8), s.Align(s.Center), s.Background(hexaAlpha(p.Amber, 0.12)), s.BorderWidth(1), s.BorderColor(hexaAlpha(p.Amber, 0.28))).Children(func() {
						if svg := Chrome("alert"); svg != nil {
							ui.Icon(svg).Style(s.Width(14), s.Height(14), s.TextColor(p.Amber), s.NoShrink(true))
						}
						ui.Text(f.view.ErrorText).Style(s.FontSize(12), s.TextColor(p.Amber), s.Grow(1), s.MinWidth(0))
					})
				}
				if f.notice != "" {
					ui.Row().Style(s.Padding(10, 14), s.Radius(10), s.Gap(8), s.Align(s.Center), s.Background(hexaAlpha(p.Green, 0.10)), s.BorderWidth(1), s.BorderColor(hexaAlpha(p.Green, 0.28))).Children(func() {
						if svg := Chrome("check"); svg != nil {
							ui.Icon(svg).Style(s.Width(14), s.Height(14), s.TextColor(p.Green), s.NoShrink(true))
						}
						ui.Text(f.notice).Style(s.FontSize(12), s.TextColor(p.Green), s.Grow(1), s.MinWidth(0))
					})
				}

				if f.qrActive && f.qrImage != nil {
					a.settingsSection(t("扫码登录创建机器人", "Scan QR to create bot"), "", func() {
						ui.Column().Style(s.Padding(16), s.Gap(12), s.Align(s.Center)).Children(func() {
							// Keep a white quiet zone so dark mode does not break QR scanning.
							ui.Box().Style(s.Padding(12), s.Radius(10), s.Background(hex(0xFFFFFF)), s.BorderWidth(1), s.BorderColor(p.Hairline)).Children(func() {
								ui.Image(func() ui.ImageSource { return f.qrImage }).Fit(ui.Contain).Style(s.Width(180), s.Height(180))
							})
							ui.Text(f.qrHint).Style(s.FontSize(12), s.TextColor(p.Muted), s.TextAlign(s.Center))
							a.settingsSmallButton(t("取消扫码", "Cancel QR"), "plain").OnClick(func() {
								a.feishuCancelQR()
							})
						})
					})
				}

				a.settingsSection(t("私聊访问", "Direct messages"), t("私聊无需绑定项目。发送 /p 切换项目，/t 切换话题。", "No project binding required. Use /p for projects and /t for topics."), func() {
					owner := f.view.PersonalOwner
					q := f.view.AccessRequest
					if owner != "" {
						a.settingsRow(t("已确认本人身份", "Verified account"), owner, func() {
							if f.confirmUnbind == "personal" {
								a.settingsSmallButton(t("确认撤销", "Confirm revoke"), "danger").OnClick(func() {
									a.feishuCall("revoke", map[string]any{"owner": owner}, t("已撤销私聊访问", "Direct access revoked"), func(json.RawMessage) { f.confirmUnbind = "" })
								})
								a.settingsSmallButton(t("取消", "Cancel"), "plain").OnClick(func() { f.confirmUnbind = ""; a.notifyFeishuUI() })
							} else {
								a.settingsSmallButton(t("撤销访问", "Revoke access"), "plain").OnClick(func() { f.confirmUnbind = "personal"; a.notifyFeishuUI() })
							}
						})
					} else if q.Owner != "" {
						a.settingsRow(t("仅确认你本人的飞书账号，将允许访问全部项目", "Verify only your own account. This grants access to all projects."), q.Owner, func() {
							a.settingsSmallButton(t("确认本人身份", "Verify identity"), "primary").OnClick(func() {
								a.feishuCall("authorize", map[string]any{"owner": q.Owner, "chat": q.Chat}, t("已授权私聊，请发送 /p", "Direct access enabled. Send /p."), nil)
							})
						})
					} else {
						ui.Text(t("首次使用请私聊机器人，随后在这里刷新并确认本人身份。", "Message the bot, then refresh here and verify your identity.")).Style(s.FontSize(12), s.TextColor(p.Muted), s.Padding(12, 16))
					}
				})
				a.settingsSection(
					t("群聊绑定", "Group bindings"),
					t("一个群只能绑定一个项目。换项目前先在群内发送 @机器人 /unbind 或在这里解绑。", "One project per group. Use @bot /unbind or unlink here before switching projects."),
					func() {
						count := 0
						for _, ch := range f.view.Channels {
							b, ok := f.view.Bindings[ch.ID]
							if !ok {
								continue
							}
							count++
							mode := t("群聊", "Group")
							if b.Private {
								mode = t("私聊", "Direct")
							}
							tone := "green"
							status := t("已启用", "Enabled")
							if !b.Enabled {
								tone = ""
								status = t("已暂停", "Paused")
							}
							a.settingsRow(ch.Name+" · "+ch.Project, fmt.Sprintf("%s %s · %s %s", mode, b.Chat, t("管理员", "Owner"), b.Owner), func() {
								a.settingsPill(status, tone)
								if f.confirmUnbind == ch.ID {
									a.settingsSmallButton(t("确认解绑", "Confirm unlink"), "danger").OnClick(func() {
										a.feishuCall("unbind", map[string]any{"cid": ch.ID, "chat": b.Chat, "owner": b.Owner}, t("已解绑会话", "Chat unlinked"), func(json.RawMessage) { f.confirmUnbind = "" })
									})
									a.settingsSmallButton(t("取消", "Cancel"), "plain").OnClick(func() { f.confirmUnbind = ""; a.notifyFeishuUI() })
								} else {
									a.settingsSmallButton(t("解绑群聊", "Unlink group"), "plain").OnClick(func() { f.confirmUnbind = ch.ID; a.notifyFeishuUI() })
								}
							})
						}
						if count == 0 {
							ui.Text(t("在群里首次 @ 机器人，然后在私聊中核对编号并选择未绑定的项目。",
								"Mention the bot in a group, then match the code and choose a project in your direct chat.")).
								Style(s.FontSize(12), s.TextColor(p.Muted), s.Padding(12, 16))
						}
					},
				)

				// Collapsible platform guide.
				a.settingsSectionHead(t("飞书开放平台配置与权限", "Feishu developer configuration"), func() {
					lbl := t("展开说明", "Show guide")
					if f.guideOpen {
						lbl = t("收起说明", "Hide guide")
					}
					a.settingsSmallButton(lbl, "ghost").OnClick(func() {
						f.guideOpen = !f.guideOpen
						a.notifyFeishuUI()
					})
				})
				if f.guideOpen {
					a.settingsCard(func() {
						ui.Column().Style(s.Padding(14, 16), s.Gap(8)).Children(func() {
							ui.Text(t("创建企业自建应用并启用机器人。保存连接后，在「事件与回调」两处均选择长连接，分别订阅以下事件后发布应用。群聊使用需先拉机器人进群；扫码创建后也请核对权限。",
								"Enable the bot in a custom enterprise app. Configure both events and callbacks over persistent connections, subscribe below, publish, and add the bot to the group. Verify permissions after QR creation too.")).
								Style(s.FontSize(12), s.TextColor(p.Muted), s.MaxLines(4))
							ui.Row().Style(s.Padding(6, 10), s.Radius(7), s.Background(p.Chip)).Children(func() {
								ui.Text("im.message.receive_v1 · card.action.trigger").Style(s.Font(homeMonoFont), s.FontSize(11.5), s.TextColor(p.Ink)).Selectable()
							})
							ui.Text(t("基础权限：im:message:send_as_bot / im:message.p2p_msg:readonly / im:message.group_at_msg:readonly",
								"Basic scopes: im:message:send_as_bot / im:message.p2p_msg:readonly / im:message.group_at_msg:readonly")).
								Style(s.FontSize(11.5), s.TextColor(p.Muted)).Selectable()
							ui.Text(t("免 @ 需 im:message.group_msg；图片与文件需 im:message:readonly 和 im:resource。",
								"Free replies need im:message.group_msg; attachments need im:message:readonly and im:resource.")).
								Style(s.FontSize(11.5), s.TextColor(p.Muted)).Selectable()
							ui.Row().Children(func() {
								a.settingsSmallButton(t("打开飞书开放平台", "Open Feishu console"), "plain").OnClick(func() {
									a.openExternal("https://open.feishu.cn/app")
								})
							})
						})
					})
				}
			})
		})
	})
}

// channelFeishuSettings implements 频道设置 → 飞书同步 inside the right dock.
func (a *App) channelFeishuSettings(ch channels.Channel) {
	a.feishuEnsureLoaded()
	f := a.feishuState()
	sig := a.feishuEnsureSignal()
	p := a.palette
	c := ui.Current()

	type statusKey struct {
		loaded, enabled     bool
		app                 string
		lastError, notice   string
		bound, private      bool
		chat, owner         string
		pairHere            bool
		pairCode, pairIssue string
		pairPrivate         bool
		pairChat, pairOwner string
		confirmUnbind       bool
	}
	ui.Column().Key("ch-feishu:"+ch.ID).Style(s.Width(s.Fill), s.Gap(8), s.Padding(8, 10), s.Radius(8), s.Background(p.DrawerWell)).Children(func() {
		ui.DynamicOn(func() statusKey {
			sig.Get()
			b, bound := a.feishuBinding(ch.ID)
			q := f.view.Pair
			return statusKey{
				loaded: f.loaded, enabled: f.view.Enabled, app: f.view.App,
				lastError: f.lastError, notice: f.notice,
				bound: bound, private: b.Private, chat: b.Chat, owner: b.Owner,
				pairHere: q.Channel == ch.ID, pairCode: q.Code, pairIssue: q.Issue,
				pairPrivate: q.Private, pairChat: q.Chat, pairOwner: q.Owner,
				confirmUnbind: f.confirmUnbind == ch.ID,
			}
		}, func(st statusKey) {
			ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
				if st.lastError != "" {
					ui.Text(st.lastError).Style(s.FontSize(metaFont), s.TextColor(p.Red))
				}
				if st.notice != "" {
					ui.Text(st.notice).Style(s.FontSize(metaFont), s.TextColor(p.Green))
				}
				if !st.loaded {
					ui.Text(t("正在读取飞书配置…", "Loading Feishu settings…")).Style(s.FontSize(actionFont), s.TextColor(p.Muted))
					return
				}
				if !st.enabled || st.app == "" {
					ui.Text(t("尚未启用飞书机器人，请先在「设置 → IM 设置 → 飞书」完成配置。", "Enable the Feishu bot in Settings → IM Settings → Feishu first.")).
						Style(s.FontSize(actionFont), s.TextColor(p.Muted))
					a.channelDockActionButton("ch-fs-open-settings:"+ch.ID, "gear", t("打开飞书设置", "Open Feishu settings"), p.Brand, true, func() {
						a.openFeishuSettings()
					})
					return
				}
				if st.pairHere {
					ui.Column().Style(s.Width(s.Fill), s.Gap(6), s.Padding(8, 9), panelCardStyle(p)).Children(func() {
						if st.pairCode != "" {
							cmd := "/bind " + st.pairCode
							ui.Text(t("在群里 @ 机器人后发送以下指令（5 分钟内有效）", "Mention the bot in a group and send this command within 5 minutes.")).
								Style(s.FontSize(metaFont), s.TextColor(p.Muted))
							ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
								ui.Text(cmd).Style(s.Font(homeMonoFont), s.FontSize(11.5), s.TextColor(p.Ink), s.Grow(1), s.MinWidth(0)).Selectable()
								a.settingsSmallButton(t("复制", "Copy"), "plain").OnClick(func() {
									c.WriteClipboard(cmd)
									f.notice = t("已复制绑定指令", "Pairing command copied")
									a.notifyFeishuUI()
								})
							})
							switch st.pairIssue {
							case "mention":
								ui.Text(t("群聊中请 @ 机器人后再发送。", "Mention the bot in a group chat.")).Style(s.FontSize(metaFont), s.TextColor(p.Amber))
							case "mismatch":
								ui.Text(t("绑定码不匹配，请发送上方最新指令。", "Code mismatch. Use the latest command above.")).Style(s.FontSize(metaFont), s.TextColor(p.Amber))
							}
							a.settingsSmallButton(t("取消配对", "Cancel"), "ghost").OnClick(func() {
								a.feishuCall("cancel_pair", map[string]any{"cid": ch.ID}, "", nil)
							})
						} else {
							kind := t("群聊", "Group")
							if st.pairPrivate {
								kind = t("私聊", "Direct chat")
							}
							ui.Text(fmt.Sprintf("%s %s · %s %s", kind, st.pairChat, t("管理员", "Owner"), st.pairOwner)).Style(s.FontSize(actionFont), s.TextColor(p.Ink))
							ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
								a.settingsSmallButton(t("确认绑定", "Confirm binding"), "primary").OnClick(func() {
									a.feishuCall("confirm", map[string]any{"cid": ch.ID, "chat": st.pairChat, "owner": st.pairOwner}, t("会话已绑定", "Chat linked"), func(json.RawMessage) {
										delete(f.channelDrafts, ch.ID)
									})
								})
								a.settingsSmallButton(t("取消", "Cancel"), "ghost").OnClick(func() {
									a.feishuCall("cancel_pair", map[string]any{"cid": ch.ID}, "", nil)
								})
							})
						}
					})
				}
				if !st.bound {
					ui.Text(t("私聊可直接使用 /p。群内首次 @ 机器人后，在私聊中选择项目，也可使用绑定码。", "Use /p in direct messages. Mention the bot in a group or use a pairing code.")).Style(s.FontSize(actionFont), s.TextColor(p.Muted))
					ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
						a.settingsSmallButton(t("生成绑定码", "Generate pairing code"), "primary").OnClick(func() {
							a.feishuCall("pair", map[string]any{"cid": ch.ID}, "", nil)
						})
						a.settingsSmallButton(t("机器人配置…", "Bot settings…"), "ghost").OnClick(func() {
							a.openFeishuSettings()
						})
					})
					return
				}
				chatKind := t("群聊", "Group")
				if st.private {
					chatKind = t("私聊", "Direct")
				}
				ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
					ui.Text(t("会话绑定", "Chat binding")).Style(s.FontSize(metaFont), s.FontWeight(600), s.TextColor(p.Ink))
					ui.Text(fmt.Sprintf("%s · %s", chatKind, st.chat)).Style(s.Font(homeMonoFont), s.FontSize(metaFont), s.TextColor(p.Muted), s.MaxLines(2)).Selectable()
					ui.Text(t("管理员 ", "Owner ")+st.owner).Style(s.Font(homeMonoFont), s.FontSize(metaFont), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…")).Selectable()
				})
				ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true)).Children(func() {
					a.settingsSmallButton(t("打开飞书会话", "Open chat"), "plain").OnClick(func() {
						a.openExternal(a.feishuBoundChatURL(st.chat))
					})
					a.settingsSmallButton(t("发送测试消息", "Send test"), "plain").OnClick(func() {
						a.feishuCall("send", map[string]any{"cid": ch.ID}, t("测试消息已发送", "Test message sent"), nil)
					})
					if st.confirmUnbind {
						a.settingsSmallButton(t("确认解绑", "Confirm unlink"), "danger").OnClick(func() {
							f.confirmUnbind = ""
							a.feishuCall("unbind", map[string]any{"cid": ch.ID, "chat": st.chat, "owner": st.owner}, t("已解绑会话", "Chat unlinked"), func(json.RawMessage) {
								delete(f.channelDrafts, ch.ID)
							})
						})
						a.settingsSmallButton(t("取消", "Cancel"), "ghost").OnClick(func() {
							f.confirmUnbind = ""
							a.notifyFeishuUI()
						})
					} else {
						a.settingsSmallButton(t("解绑会话", "Unlink"), "danger").OnClick(func() {
							f.confirmUnbind = ch.ID
							a.notifyFeishuUI()
						})
					}
				})
			})
		})

		type draftKey struct {
			bound bool
			draft *feishuChannelDraft
		}
		ui.DynamicOn(func() draftKey {
			sig.Get()
			if !f.loaded || !f.view.Enabled || f.view.App == "" {
				return draftKey{}
			}
			b, bound := a.feishuBinding(ch.ID)
			if !bound {
				return draftKey{}
			}
			return draftKey{bound: true, draft: a.feishuChannelDraftFor(ch.ID, b)}
		}, func(key draftKey) {
			if !key.bound || key.draft == nil {
				return
			}
			draft := key.draft
			ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
				a.channelDockDivider()
				ui.Text(t("通知策略", "Notification policy")).Style(s.FontSize(metaFont), s.FontWeight(600), s.TextColor(p.Ink))
				a.feishuNotifyOptionToggles(&draft.options, true)

				a.channelDockDivider()
				ui.Text(t("操作权限", "Permissions")).Style(s.FontSize(metaFont), s.FontWeight(600), s.TextColor(p.Ink))
				a.feishuPermissionOptionToggles(&draft.options, true)
				ui.Text(t("群旁路问答会将已同步的可见记录发送给 AI 设置中的模型，回答对群成员可见。", "Group side questions send visible synced records to the configured AI model; responses are visible to group members.")).Style(s.FontSize(metaFont), s.TextColor(p.Muted))
				ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
					ui.Text(t("其他管理员 (Open ID，空格分隔)", "Other admins (Open IDs, space-separated)")).Style(s.FontSize(metaFont), s.TextColor(p.Muted))
					a.settingsInput(&draft.admins, "ou_…", 0).Style(s.Width(s.Fill))
					ui.Text(t("协作者 (Open ID，空格分隔)", "Editors (Open IDs, space-separated)")).Style(s.FontSize(metaFont), s.TextColor(p.Muted))
					a.settingsInput(&draft.editors, "ou_…", 0).Style(s.Width(s.Fill))
				})
				ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true)).Children(func() {
					a.settingsSmallButton(t("保存群聊配置", "Save group"), "primary").OnClick(func() {
						a.feishuCall("channel", map[string]any{
							"cid":     ch.ID,
							"options": draft.options,
							"admins":  strings.TrimSpace(draft.admins),
							"editors": strings.TrimSpace(draft.editors),
						}, t("群聊飞书配置已保存", "Group Feishu settings saved"), nil)
					})
					a.settingsSmallButton(t("机器人配置…", "Bot settings…"), "ghost").OnClick(func() {
						a.openFeishuSettings()
					})
				})
				ui.Text(fmt.Sprintf(t("飞书指令：/p · /p %s · /t · /new 任务描述 · /status · /help", "Commands: /p · /p %s · /t · /new task · /status · /help"), ch.ID)).
					Style(s.Font(homeMonoFont), s.FontSize(metaFont), s.TextColor(p.Faint), s.MaxLines(2)).Selectable()
			})
		})
	})
}

// feishuTopicModal implements 话题右键菜单 → 飞书同步 as a native Dialog.
func (a *App) feishuTopicModal() {
	f := a.feishuState()
	sig := a.feishuEnsureSignal()
	p := a.palette
	type modalKey struct {
		open     bool
		cid, tid string
	}
	// Keep the dialog itself mounted while feishuState refreshes; only the
	// visible target (open/channel/topic) rebuilds it.
	watchUI(func() modalKey {
		return modalKey{open: f.topicModalOpen, cid: f.topicModalChannel, tid: f.topicModalTopic}
	}, func(key modalKey) {
		if !key.open {
			return
		}
		open := ui.NewSignal(true)
		ui.Watch(open.Get, func(next, _ bool) {
			if !next && f.topicModalOpen {
				a.closeFeishuTopicModal()
			}
		})
		panelDialog(open, func(panel ui.Element) {
			cid, tid := key.cid, key.tid
			panelForm(480).Children(func() {
				type statusKey struct {
					chTitle, topTitle            string
					bound                        bool
					chat                         string
					hasLink, paused, detached    bool
					hasOverride                  bool
					confirmRebind, confirmDetach string
					lastError, notice            string
				}
				ui.DynamicOn(func() statusKey {
					sig.Get()
					chInfo, topInfo, found := a.feishuTopicInfo(cid, tid)
					b, bound := a.feishuBinding(cid)
					chTitle, topTitle := cid, tid
					if found {
						chTitle, topTitle = chInfo.Name, topInfo.Title
					} else if a.channels != nil {
						for _, ch := range a.channels.list {
							if ch.ID == cid {
								chTitle = ch.Name
								if top, ok := ch.TopicByID(tid); ok {
									topTitle = top.Title
								}
							}
						}
					}
					st := statusKey{
						chTitle: chTitle, topTitle: topTitle,
						bound: bound, chat: b.Chat,
						confirmRebind: f.confirmRebind, confirmDetach: f.confirmDetach,
						lastError: f.lastError, notice: f.notice,
					}
					if l := topInfo.Link; l != nil {
						st.hasLink = l.Root != ""
						st.paused, st.detached = l.Paused, l.Detached
						st.hasOverride = l.Override != nil
					}
					return st
				}, func(st statusKey) {
					ui.Column().Style(s.Width(s.Fill), s.Gap(panelFormGap)).Children(func() {
						statusLabel, statusTone := t("未同步", "Not synced"), ""
						switch {
						case !st.bound:
							statusLabel, statusTone = t("群聊未绑定", "Group unlinked"), "amber"
						case st.hasLink && st.paused:
							statusLabel, statusTone = t("已暂停", "Paused"), "amber"
						case st.hasLink && !st.detached:
							statusLabel, statusTone = t("已同步", "Synced"), "green"
						}
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
							ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
								ui.Text(t("飞书同步", "Feishu sync")).Style(panelTitle(p.Ink))
								ui.Text("["+st.chTitle+"] "+st.topTitle).Style(s.FontSize(12), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"))
							})
							a.settingsPill(statusLabel, statusTone)
						})
						if st.lastError != "" {
							ui.Text(st.lastError).Style(s.FontSize(11.5), s.TextColor(p.Red))
						}
						if st.notice != "" {
							ui.Text(st.notice).Style(s.FontSize(11.5), s.TextColor(p.Green))
						}
						if !st.bound {
							ui.Text(t("当前群聊尚未绑定飞书会话，请先前往右侧「群聊设置 → 飞书同步」完成绑定。",
								"This channel is not linked to a Feishu chat yet. Link it in Channel settings → Feishu sync first.")).
								Style(s.FontSize(12), s.TextColor(p.Muted), s.MaxLines(3))
							panelActions().Children(func() {
								a.settingsSmallButton(t("前往群聊设置", "Open group settings"), "primary").OnClick(func() {
									a.closeFeishuTopicModal()
									a.selectTopic(cid, tid)
									if ch, ok := a.activeChannel(); ok && ch.ID == cid {
										a.openEditChannelModalTab(ch, 3)
									} else if a.channels != nil && a.channels.store != nil {
										if loaded, err := a.channels.store.GetChannel(cid); err == nil {
											a.openEditChannelModalTab(loaded, 3)
										}
									}
								})
								a.settingsSmallButton(t("关闭", "Close"), "plain").OnClick(a.closeFeishuTopicModal)
							})
							return
						}
						ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Wrap(true), s.Align(s.Center)).Children(func() {
							if st.hasLink && !st.detached {
								a.settingsSmallButton(t("打开飞书会话", "Open chat"), "plain").OnClick(func() {
									a.openExternal(a.feishuBoundChatURL(st.chat))
								})
								if st.paused {
									a.settingsSmallButton(t("恢复同步", "Resume"), "primary").OnClick(func() {
										a.feishuCall("resume", map[string]any{"cid": cid, "tid": tid}, t("已恢复同步", "Sync resumed"), nil)
									})
								} else {
									a.settingsSmallButton(t("暂停同步", "Pause"), "plain").OnClick(func() {
										a.feishuCall("pause", map[string]any{"cid": cid, "tid": tid}, t("已暂停同步", "Sync paused"), nil)
									})
								}
								if st.confirmRebind == tid {
									a.settingsSmallButton(t("确认重建", "Confirm recreate"), "primary").OnClick(func() {
										f.confirmRebind = ""
										a.feishuCall("rebind", map[string]any{"cid": cid, "tid": tid}, t("已重新创建飞书话题", "Thread recreated"), nil)
									})
									a.settingsSmallButton(t("取消", "Cancel"), "ghost").OnClick(func() {
										f.confirmRebind = ""
										a.notifyFeishuUI()
									})
								} else {
									a.settingsSmallButton(t("重新创建话题", "Recreate thread"), "plain").OnClick(func() {
										f.confirmRebind = tid
										f.confirmDetach = ""
										a.notifyFeishuUI()
									})
								}
								if st.confirmDetach == tid {
									a.settingsSmallButton(t("确认解绑", "Confirm detach"), "danger").OnClick(func() {
										f.confirmDetach = ""
										a.feishuCall("detach", map[string]any{"cid": cid, "tid": tid}, t("已解除话题绑定", "Topic detached"), nil)
									})
									a.settingsSmallButton(t("取消", "Cancel"), "ghost").OnClick(func() {
										f.confirmDetach = ""
										a.notifyFeishuUI()
									})
								} else {
									a.settingsSmallButton(t("解除绑定", "Detach"), "danger").OnClick(func() {
										f.confirmDetach = tid
										f.confirmRebind = ""
										a.notifyFeishuUI()
									})
								}
							} else {
								a.settingsSmallButton(t("立即同步", "Sync now"), "primary").OnClick(func() {
									a.feishuCall("resume", map[string]any{"cid": cid, "tid": tid}, t("已开始同步", "Sync started"), nil)
								})
							}
						})
						ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(p.Hairline))
					})
				})

				type configKey struct {
					bound       bool
					draft       *feishuTopicDraft
					override    bool
					hasOverride bool
				}
				ui.DynamicOn(func() configKey {
					sig.Get()
					b, bound := a.feishuBinding(cid)
					if !bound {
						return configKey{}
					}
					_, topInfo, _ := a.feishuTopicInfo(cid, tid)
					l := topInfo.Link
					hasOverride := l != nil && l.Override != nil
					draft := a.feishuTopicDraftFor(tid, b, l)
					return configKey{bound: true, draft: draft, override: draft.override, hasOverride: hasOverride}
				}, func(key configKey) {
					if !key.bound || key.draft == nil {
						return
					}
					draft := key.draft
					ui.Column().Style(s.Width(s.Fill), s.Gap(panelFormGap)).Children(func() {
						modeVal := "inherit"
						if key.override {
							modeVal = "override"
						}
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
							ui.Text(t("配置模式", "Config mode")).Style(s.FontSize(12), s.TextColor(p.Muted), s.Grow(1))
							a.settingsSegmented([]settingsChoice{
								{t("继承群聊配置", "Inherit group"), "inherit"},
								{t("话题独立配置", "Topic override"), "override"},
							}, modeVal, func(next string) {
								draft.override = next == "override"
								a.notifyFeishuUI()
							})
						})
						if key.override {
							ui.ScrollView().TrackScroll(a.scrollState("feishu-topic-config:"+cid+":"+tid)).Style(s.Width(s.Fill), s.MaxHeight(260)).Children(func() {
								ui.Column().Style(s.Width(s.Fill), s.Gap(4), s.Padding(8, 10), s.Radius(8), s.Background(p.DrawerWell)).Children(func() {
									ui.Text(t("通知策略", "Notification policy")).Style(s.FontSize(metaFont), s.FontWeight(600), s.TextColor(p.Ink))
									a.feishuNotifyOptionToggles(&draft.options, true)
									ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(p.Hairline))
									ui.Text(t("操作权限", "Permissions")).Style(s.FontSize(metaFont), s.FontWeight(600), s.TextColor(p.Ink))
									a.feishuPermissionOptionToggles(&draft.options, true)
								})
							})
						} else {
							ui.Text(t("当前继承群聊飞书同步配置，修改群聊设置将同步生效。",
								"Currently inheriting channel Feishu settings.")).Style(s.FontSize(11.5), s.TextColor(p.Muted))
						}
						ui.Text(t("话题内可用指令：/stop、/retry、/take @成员（重试会重新发送最近一条用户任务）。",
							"Thread commands: /stop, /retry, /take @member.")).
							Style(s.FontSize(metaFont), s.TextColor(p.Faint))
						panelActions().Children(func() {
							if key.override {
								a.settingsSmallButton(t("恢复继承", "Inherit"), "plain").OnClick(func() {
									a.feishuCall("inherit", map[string]any{"cid": cid, "tid": tid}, t("已恢复继承群聊配置", "Reset to group settings"), func(json.RawMessage) {
										delete(f.topicDrafts, tid)
									})
								})
								a.settingsSmallButton(t("保存独立配置", "Save topic"), "primary").OnClick(func() {
									a.feishuCall("topic", map[string]any{"cid": cid, "tid": tid, "options": draft.options}, t("已保存话题独立配置", "Topic override saved"), func(json.RawMessage) {
										delete(f.topicDrafts, tid)
									})
								})
							} else if key.hasOverride {
								a.settingsSmallButton(t("恢复继承", "Inherit"), "primary").OnClick(func() {
									a.feishuCall("inherit", map[string]any{"cid": cid, "tid": tid}, t("已恢复继承群聊配置", "Reset to group settings"), func(json.RawMessage) {
										delete(f.topicDrafts, tid)
									})
								})
							}
							a.settingsSmallButton(t("关闭", "Close"), "plain").OnClick(a.closeFeishuTopicModal)
						})
					})
				})
			})
		})
	})
}
