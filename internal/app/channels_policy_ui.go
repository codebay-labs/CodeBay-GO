package app

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/policy"
)

// topicActionCard is the one decision the system prepared, placed directly above
// the draft field: it is a question about what to send next, so it belongs where
// the owner is already looking. It never sends anything by itself.
func (a *App) topicActionCard(ch channels.Channel, top channels.Topic) {
	act, ok := a.topicAction(top.ID)
	if !ok {
		return
	}
	p := a.palette
	tint, glyph, title := p.Amber, "lock", t("被频道策略拦下", "Refused by a channel rule")
	if act.Kind == "fix" {
		tint, glyph, title = p.Red, "alert", t("验收未通过", "Acceptance failed")
	}
	card := ui.Column().Key("ch-action:"+top.ID).Style(s.Width(s.Fill), s.Padding(9, 11), s.Radius(10), s.Gap(6), s.Background(hexaAlpha(tint, 0.10)), s.BorderWidth(1), s.BorderColor(hexaAlpha(tint, 0.45)))
	card.Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
			if svg := Chrome(glyph); svg != nil {
				ui.Icon(svg).Style(s.Width(13), s.Height(13), s.TextColor(tint), s.NoShrink(true))
			}
			ui.Text(title).Style(s.FontSize(11.5), s.FontWeight(s.Bold), s.TextColor(tint), s.Grow(1), s.SingleLine(true))
			ui.Button(t("忽略", "Dismiss")).Style(s.FontSize(10)).OnClick(func() {
				a.dismissTopicAction(top.ID)
			})
		})
		if act.Detail != "" {
			ui.Text(act.Detail).Style(s.FontSize(10.5), s.TextColor(p.Muted), s.MaxLines(2)).Tooltip(act.Detail)
		}
		switch {
		case act.ToMember != "":
			ui.Text(act.Why).Style(s.FontSize(10.5), s.TextColor(p.Ink), s.MaxLines(2))
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
				label := t("改派给 ", "Hand to ") + act.ToLabel
				if act.Kind == "fix" {
					label = t("让 ", "Ask ") + act.ToLabel + t(" 修到通过", " to fix it")
				}
				ui.PrimaryButton(label).Style(s.FontSize(11)).OnClick(func() {
					a.acceptTopicAction(ch.ID, top.ID)
				})
				// The computed pick is a proposal: any other member is one menu away.
				others := act.Choices
				if len(others) > 0 {
					ui.PopoverMenuButton(t("换人", "Someone else"), func(m *ui.Menu) {
						for _, name := range others {
							label := name
							m.Item(label).OnClick(func() {
								a.retargetTopicAction(top.ID, ch, label)
							})
						}
					})
				}
			})
		case act.Ask != "":
			// A genuine tie: ask one question with the choices as buttons rather
			// than picking silently.
			ui.Text(act.Ask).Style(s.FontSize(10.5), s.TextColor(p.Ink), s.MaxLines(2))
			ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(5)).Children(func() {
				for _, name := range act.Choices {
					label := name
					ui.Button(label).Style(s.FontSize(10.5)).OnClick(func() {
						a.retargetTopicAction(top.ID, ch, label)
						a.acceptTopicAction(ch.ID, top.ID)
					})
				}
			})
		}
	})
}

// retargetTopicAction points the prepared hand-off at another member the owner
// chose, keeping the reason honest about the override.
func (a *App) retargetTopicAction(topicID string, ch channels.Channel, label string) {
	m, ok := ch.MemberByHandle(label)
	if !ok {
		for _, cand := range ch.Members {
			if strings.EqualFold(cand.Label(), label) {
				m, ok = cand, true
				break
			}
		}
	}
	if !ok {
		return
	}
	st := a.channels
	st.actMu.Lock()
	act := st.actions[topicID]
	act.ToMember, act.ToLabel, act.Ask = m.ID, m.Label(), ""
	act.Why = t("你改派给了 ", "You chose ") + m.Label()
	st.actions[topicID] = act
	st.actMu.Unlock()
	a.refreshChannelsCache(st.activeID, st.activeTopicID)
}

// topicVerifyRow is the topic's acceptance: what "done" means, which machine
// decides it, and the last verdict. Collapsed by default — a log is evidence you
// open, not scenery.
func (a *App) topicVerifyRow(ch channels.Channel, top channels.Topic) {
	p := a.palette
	st := a.channels
	if !top.HasVerify() && strings.TrimSpace(top.DoneMeans) == "" {
		row := ui.Row().Style(s.Width(s.Fill), s.Height(36), s.Radius(8), s.Padding(0, 9), s.Gap(6), s.Align(s.Center), s.Background(p.DrawerWell)).Label(t("设定验收", "Set acceptance"))
		row.Style(s.Hover(s.Background(p.Hover)))
		row.Children(func() {
			ui.Icon(Chrome("check")).Style(s.Width(14), s.Height(14), s.TextColor(p.Muted), s.NoShrink(true))
			ui.Text(t("验收标准", "Acceptance")).Style(s.FontSize(11.5), s.TextColor(p.Ink), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
			ui.Text(t("设定验收", "Set acceptance")).Style(s.FontSize(11.5), s.TextColor(p.Brand), s.NoShrink(true))
			ui.Icon(Chrome("chevron-right")).Style(s.Width(12), s.Height(12), s.TextColor(p.Muted), s.NoShrink(true))
		})
		row.OnClick(func() {
			a.openVerifyModal(ch, top)
		})
		return
	}
	_, tint, label := verifyBadge(top.Verify, p)
	ui.Column().Key("ch-verify:"+top.ID).Style(s.Width(s.Fill), s.Gap(5), s.Padding(7, 8), s.Radius(8), s.Background(p.DrawerWell), s.BorderWidth(1), s.BorderColor(p.DrawerWellEdge)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
			ui.Row().Style(s.Height(18), s.Padding(0, 6), s.Radius(5), s.Background(hexaAlpha(tint, 0.16)), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				ui.Text(label).Style(s.FontSize(9.5), s.FontWeight(600), s.TextColor(tint))
			})
			if top.HasVerify() {
				ui.Text(top.VerifyCommand).Style(s.Font(homeMonoFont), s.FontSize(10), s.TextColor(p.Ink), s.Grow(1), s.SingleLine(true), s.Ellipsis("…")).Tooltip(top.VerifyCommand)
			} else {
				ui.Text(t("仅记录标准，未设命令", "Criteria only, no command")).Style(s.FontSize(10), s.TextColor(p.Faint), s.Grow(1), s.SingleLine(true))
			}
			ui.Button(t("编辑", "Edit")).Style(s.FontSize(10)).OnClick(func() {
				a.openVerifyModal(ch, top)
			})
			if top.HasVerify() && top.Verify.State != channels.VerifyRunning {
				ui.PrimaryButton(t("验收", "Verify")).Style(s.FontSize(10)).
					Tooltip(t("在选定机器上执行验收命令", "Run the check on the chosen machine")).OnClick(func() {
					a.runTopicVerify(ch.ID, top.ID)
				})
			}
		})
		if top.DoneMeans != "" {
			ui.Text(t("做完的标准：", "Done means: ")+top.DoneMeans).Style(s.FontSize(10), s.TextColor(p.Muted), s.MaxLines(2))
		}
		if top.HasVerify() {
			member, why, ok := a.verifyExecutor(ch, top)
			host := policy.HostLabel(top.VerifyRemote)
			if ok {
				host = policy.HostLabel(member.Remote)
			}
			ui.Row().Style(s.Width(s.Fill), s.Gap(5), s.Align(s.Center)).Children(func() {
				ui.Text(t("执行于 ", "Runs on ")+host).Style(s.FontSize(9.5), s.TextColor(p.Faint), s.NoShrink(true))
				if why != "" {
					ui.Text("· "+why).Style(s.FontSize(9.5), s.TextColor(p.Faint), s.Grow(1), s.SingleLine(true), s.Ellipsis("…")).Tooltip(why)
				}
			})
		}
		if out := strings.TrimSpace(top.Verify.Output); out != "" {
			open := st.expandedVerify[top.ID]
			toggle := ui.Row().Key("ch-verify-log:"+top.ID).Style(s.Width(s.Fill), s.Gap(4), s.Align(s.Center)).
				Label(t("查看输出", "Show output")).Tooltip(t("查看验收输出", "Show the check's output"))
			toggle.Style(s.Hover(s.Background(p.SidebarHoverFill)))
			toggle.Children(func() {
				chev := "chevron-right"
				if open {
					chev = "chevron-down"
				}
				if svg := Chrome(chev); svg != nil {
					ui.Icon(svg).Style(s.Width(9), s.Height(9), s.TextColor(p.Faint), s.NoShrink(true))
				}
				ui.Text(t("验收输出", "Check output")).Style(s.FontSize(9.5), s.TextColor(p.Muted))
			})
			toggle.OnClick(func() {
				if st.expandedVerify == nil {
					st.expandedVerify = map[string]bool{}
				}
				st.expandedVerify[top.ID] = !open
				a.refreshChannelsCache(st.activeID, st.activeTopicID)
			})
			if open {
				ui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(180)).Children(func() {
					ui.Text(tailText(out, 4000)).Style(s.Font(homeMonoFont), s.FontSize(9.5), s.TextColor(p.Muted), s.Width(s.Fill))
				})
			}
		}
	})
}

func verifyBadge(v channels.Verify, p Palette) (channels.VerifyState, s.Color, string) {
	switch v.State {
	case channels.VerifyPass:
		return v.State, p.Green, t("已通过", "Passed")
	case channels.VerifyFail:
		return v.State, p.Red, t("未通过", "Failed")
	case channels.VerifyRunning:
		return v.State, p.Brand, t("验收中", "Checking")
	case channels.VerifyError:
		return v.State, p.Amber, t("没跑起来", "Could not run")
	}
	return channels.VerifyNone, p.Faint, t("未验收", "Not checked")
}

func (a *App) channelPoliciesSection(ch channels.Channel) {
	p := a.palette
	ui.Column().Key("ch-policies:"+ch.ID).Style(s.Width(s.Fill), s.Padding(9, 10), s.Radius(8), s.Gap(8), s.Background(p.DrawerWell)).Children(func() {
		if len(ch.Policies) == 0 {
			ui.Text(t("可按主机限制操作，并指定接手的成员。", "Restrict actions by host and choose a member to take over.")).Style(s.FontSize(11), s.TextColor(p.Muted))
		}
		for _, rule := range ch.Policies {
			a.channelPolicyRow(ch, rule, true)
			a.channelDockDivider()
		}
		ui.Row().Style(s.Width(s.Fill)).Children(func() { a.channelDockAdd(t("添加规则", "Add rule"), func() { a.openPolicyModal(ch) }) })
	})
}

// The member view also includes implicit rules, which cannot be removed here.
func (a *App) channelPolicyRow(ch channels.Channel, rule policy.Rule, editable bool) {
	p := a.palette
	ui.Column().Key("ch-pol:"+rule.ID).Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
		if editable {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(4)).Children(func() {
				host := policy.HostLabel(rule.Remote)
				ui.Text(host).Style(s.FontSize(12), s.FontWeight(600), s.TextColor(p.Ink), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…")).Tooltip(host)
				a.headerButton("pencil", t("编辑规则", "Edit rule")+" · "+host, false, func() { a.openEditPolicyModal(ch, rule) })
				a.headerButton("trash", t("删除规则", "Remove rule")+" · "+host, false, func() { a.removeChannelPolicy(ch.ID, rule.ID) })
			})
		}
		var action string
		switch rule.Deny {
		case policy.CapBuild:
			action = t("禁止编译、构建和测试", "No compiling, building or testing")
		case policy.CapExec:
			action = t("禁止执行任何命令", "No command execution")
		case policy.CapInstall:
			action = t("禁止安装依赖或工具链", "No dependency or toolchain installs")
		default:
			action = t("禁止 ", "No ") + rule.Deny.Label()
		}
		ui.Text(action).Style(s.FontSize(11.5), s.TextColor(p.Ink), s.Width(s.Fill))
		if rule.Match != "" {
			ui.Text(t("仅当涉及：", "Only when: ")+rule.Match).Style(s.FontSize(11), s.TextColor(p.Muted), s.Width(s.Fill))
		}
		if rule.Reroute != "" {
			ui.Text(t("改派给 @", "Hand to @")+strings.TrimPrefix(rule.Reroute, "@")).Style(s.FontSize(11), s.TextColor(p.Brand), s.Width(s.Fill))
		}
		if rule.Why != "" {
			ui.Text(rule.Why).Style(s.FontSize(11), s.TextColor(p.Muted), s.Width(s.Fill), s.MaxLines(3)).Tooltip(rule.Why)
		}
	})
}

func (a *App) openPolicyModal(ch channels.Channel) {
	a.ensureChannelsLoaded()
	st := a.channels
	st.polModalOpen = true
	st.polModalChannelID = ch.ID
	st.polModalEditID = ""
	st.polModalRemote = ""
	st.polModalDeny = policy.CapBuild
	st.polModalMatch = ""
	st.polModalWhy = ""
	st.polModalReroute = ""
	st.polModalErr = ""
	// Suggest the machine the owner is looking at: a rule is usually about the
	// box that just misbehaved.
	if host := a.activeRemoteHost(); host != "" {
		st.polModalRemote = host
	}
}

func (a *App) openEditPolicyModal(ch channels.Channel, rule policy.Rule) {
	a.ensureChannelsLoaded()
	st := a.channels
	st.polModalOpen = true
	st.polModalChannelID = ch.ID
	st.polModalEditID = rule.ID
	st.polModalRemote = rule.Remote
	st.polModalDeny = rule.Deny
	st.polModalMatch = rule.Match
	st.polModalWhy = rule.Why
	st.polModalReroute = strings.TrimPrefix(rule.Reroute, "@")
	st.polModalErr = ""
}

func (a *App) removeChannelPolicy(chID, id string) {
	st := a.channels
	if st == nil || st.store == nil {
		return
	}
	if err := st.store.RemovePolicy(chID, id); err != nil {
		a.err = err.Error()
		return
	}
	// Live sessions hold the rules they started with. Swap them in place: a
	// rule edit must not cost a member its conversation.
	if ch, err := st.store.GetChannel(chID); err == nil {
		for _, m := range ch.Members {
			a.pushMemberPolicies(ch, m)
		}
	}
	a.refreshChannelsCache(chID, st.activeTopicID)
}

func (a *App) commitPolicyModal() bool {
	st := a.channels
	if st == nil || st.store == nil {
		return false
	}
	if strings.TrimSpace(st.polModalWhy) == "" {
		st.polModalErr = t("必须写原因：只说「不行」会让成员反复重试或自己装环境绕过。", "A reason is required: a bare denial makes the member retry or install its way around it.")
		return false
	}
	rule := policy.Rule{
		ID:        st.polModalEditID,
		ChannelID: st.polModalChannelID,
		Remote:    strings.TrimSpace(st.polModalRemote),
		Deny:      st.polModalDeny,
		Match:     strings.TrimSpace(st.polModalMatch),
		Why:       strings.TrimSpace(st.polModalWhy),
		Reroute:   strings.TrimSpace(st.polModalReroute),
	}
	var err error
	if st.polModalEditID != "" {
		_, err = st.store.UpdatePolicy(rule)
	} else {
		_, err = st.store.AddPolicy(rule)
	}
	if err != nil {
		st.polModalErr = err.Error()
		return false
	}
	if ch, err := st.store.GetChannel(st.polModalChannelID); err == nil {
		for _, m := range ch.Members {
			a.pushMemberPolicies(ch, m)
		}
	}
	a.refreshChannelsCache(st.polModalChannelID, st.activeTopicID)
	return true
}

func (a *App) openVerifyModal(ch channels.Channel, top channels.Topic) {
	a.ensureChannelsLoaded()
	st := a.channels
	st.verModalOpen = true
	st.verModalTopicID = top.ID
	st.verModalDone = top.DoneMeans
	st.verModalCommand = top.VerifyCommand
	st.verModalRemote = top.VerifyRemote
	st.verModalDir = top.VerifyWorkDir
	st.verModalErr = ""
	if st.verModalDir == "" {
		st.verModalDir = a.topicWorkDir(ch, top)
	}
}

func (a *App) commitVerifyModal() bool {
	st := a.channels
	if st == nil || st.store == nil {
		return false
	}
	top, err := st.store.GetTopic(st.verModalTopicID)
	if err != nil {
		st.verModalErr = err.Error()
		return false
	}
	top.DoneMeans = strings.TrimSpace(st.verModalDone)
	top.VerifyCommand = strings.TrimSpace(st.verModalCommand)
	top.VerifyRemote = strings.TrimSpace(st.verModalRemote)
	top.VerifyWorkDir = strings.TrimSpace(st.verModalDir)
	if top.VerifyCommand != "" && top.VerifyWorkDir == "" {
		st.verModalErr = t("请填执行目录：验收必须在代码所在的机器和目录里跑。", "A working directory is required: the check runs where the code is.")
		return false
	}
	if _, err := st.store.UpdateTopic(top); err != nil {
		st.verModalErr = err.Error()
		return false
	}
	a.refreshChannelsCache(top.ChannelID, top.ID)
	return true
}

// channelPolicyModals recomputes the editors when their discrete state changes.
func (a *App) channelPolicyModals() {
	st := a.channels
	if st == nil {
		return
	}
	type policyModalKey struct {
		open, verifyOpen                        bool
		editID, remote, reroute, err, verifyErr string
		deny                                    policy.Capability
	}
	a.channelRegion(func() policyModalKey {
		return policyModalKey{st.polModalOpen, st.verModalOpen, st.polModalEditID, st.polModalRemote, st.polModalReroute, st.polModalErr, st.verModalErr, st.polModalDeny}
	}, a.channelPolicyModalsView)
}

// channelPolicyModalsView draws the prohibition and acceptance editors.
func (a *App) channelPolicyModalsView() {
	st := a.channels
	if st == nil {
		return
	}
	p := a.palette

	if st.polModalOpen {
		open := ui.NewSignal(true)
		editing := st.polModalEditID != ""
		ui.Dialog(open, func(panel ui.Element) {
			ui.Column().Style(s.Width(480), s.Gap(9)).Children(func() {
				title := t("添加绝对禁止", "Add a hard prohibition")
				if editing {
					title = t("编辑执行规则", "Edit execution rule")
				}
				ui.Text(title).Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(p.Ink))
				ui.Text(t("这条规则由执行命令的那台机器上的后台服务强制生效，自动审批与成员人设都越不过它。",
					"Enforced by the daemon on the machine that would run it; auto-approve and persona cannot cross it.")).
					Style(s.FontSize(10.5), s.TextColor(p.Faint), s.MaxLines(2))

				ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
					ui.Text(t("哪台机器", "Which machine")).Style(s.FontSize(11), s.TextColor(p.Muted))
					ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(5)).Children(func() {
						for _, host := range a.policyHostChoices() {
							h := host
							label := policy.HostLabel(h)
							chip := ui.ButtonBase().Key("pol-host:"+h).Style(s.Height(23), s.Padding(0, 8), s.Radius(6)).Label(label)
							if st.polModalRemote == h {
								chip.Style(s.Background(hexaAlpha(p.Brand, 0.16)), s.BorderWidth(1), s.BorderColor(p.Brand))
							} else {
								chip.Style(s.Background(p.Chip))
								chip.Style(s.Hover(s.Background(p.ChipHover)))
							}
							chip.Children(func() {
								col := p.Ink
								if st.polModalRemote == h {
									col = p.Brand
								}
								ui.Text(label).Style(s.FontSize(10.5), s.TextColor(col))
							})
							chip.OnClick(func() {
								st.polModalRemote = h
							})
						}
					})
				})

				ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
					ui.Text(t("禁止什么", "What is forbidden")).Style(s.FontSize(11), s.TextColor(p.Muted))
					ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(5)).Children(func() {
						for _, cap := range policy.Capabilities {
							cp := cap
							chip := ui.ButtonBase().Key("pol-cap:"+string(cp)).Style(s.Height(23), s.Padding(0, 8), s.Radius(6)).Label(cp.Label())
							if st.polModalDeny == cp {
								chip.Style(s.Background(hexaAlpha(p.Amber, 0.16)), s.BorderWidth(1), s.BorderColor(p.Amber))
							} else {
								chip.Style(s.Background(p.Chip))
								chip.Style(s.Hover(s.Background(p.ChipHover)))
							}
							chip.Children(func() {
								col := p.Ink
								if st.polModalDeny == cp {
									col = p.Amber
								}
								ui.Text(cp.Label()).Style(s.FontSize(10.5), s.TextColor(col))
							})
							chip.OnClick(func() {
								st.polModalDeny = cp
							})
						}
					})
				})

				ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
					ui.Text(t("仅当命令包含（可空，用于只禁某个目标，如生产库地址）", "Only when the command contains (optional; e.g. one production host)")).
						Style(s.FontSize(11), s.TextColor(p.Muted))
					ui.TextInput(bindUI(&st.polModalMatch)).Placeholder("galaxy-tx.example.com").Style(s.Width(s.Fill))
				})

				ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
					ui.Text(t("为什么（必填，会连同禁令一起告知成员）", "Why (required; the member is told this with the denial)")).
						Style(s.FontSize(11), s.TextColor(p.Muted))
					ui.TextInput(bindUI(&st.polModalWhy)).
						Placeholder(t("例如：共享 VM，磁盘上限曾写满导致升级损坏", "e.g. shared VM; its disk cap once filled and broke an upgrade")).AutoFocus().
						Style(s.Width(s.Fill))
				})

				ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
					ui.Text(t("改派给谁（留空则由系统按可解释的优先序推荐）", "Hand to (empty lets the system propose by its readable order)")).
						Style(s.FontSize(11), s.TextColor(p.Muted))
					a.policyReroutePicker(st)
				})

				if st.polModalErr != "" {
					ui.Text(st.polModalErr).Style(s.FontSize(11), s.TextColor(p.Red), s.MaxLines(2))
				}
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Justify(s.End)).Children(func() {
					ui.Button(t("取消", "Cancel")).OnClick(func() {
						st.polModalOpen = false
						open.Set(false)
					})
					submitLabel := t("添加禁令", "Add rule")
					if editing {
						submitLabel = t("保存修改", "Save changes")
					}
					ui.PrimaryButton(submitLabel).OnClick(func() {
						if a.commitPolicyModal() {
							st.polModalOpen = false
							open.Set(false)
						}
					})
				})
			})
		})
		ui.Watch(open.Get, func(shown, _ bool) {
			if shown {
				return
			}
			st.polModalOpen = false
		})
	}

	if st.verModalOpen {
		open := ui.NewSignal(true)
		ui.Dialog(open, func(panel ui.Element) {
			ui.Column().Style(s.Width(500), s.Gap(9)).Children(func() {
				ui.Text(t("话题验收", "Topic acceptance")).Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(p.Ink))
				ui.Text(t("做完的标准由你写，是否做到由机器判定——成员干完活后自动在指定机器上跑一次，结果作为证据贴回话题。",
					"You write what done means; a machine decides whether it is. The check runs after a member finishes and its output lands in the topic as evidence.")).
					Style(s.FontSize(10.5), s.TextColor(p.Faint), s.MaxLines(3))

				ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
					ui.Text(t("做完的标准", "Done means")).Style(s.FontSize(11), s.TextColor(p.Muted))
					ui.TextInput(bindUI(&st.verModalDone)).
						Placeholder(t("例如：全量单测通过，且导出 CSV 的列顺序与旧版一致", "e.g. the full test suite passes and the CSV column order matches")).AutoFocus().
						Style(s.Width(s.Fill))
				})
				ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
					ui.Text(t("验收命令（留空则只记录标准）", "Check command (empty records the criteria only)")).Style(s.FontSize(11), s.TextColor(p.Muted))
					ui.TextInput(bindUI(&st.verModalCommand)).Placeholder("go test ./...").Style(s.Width(s.Fill))
				})
				ui.Row().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
					ui.Column().Style(s.Width(160), s.Gap(3)).Children(func() {
						ui.Text(t("执行机器", "Machine")).Style(s.FontSize(11), s.TextColor(p.Muted))
						ui.TextInput(bindUI(&st.verModalRemote)).Placeholder(t("留空=本机", "empty = local")).Style(s.Width(s.Fill))
					})
					ui.Column().Style(s.Grow(1), s.Gap(3)).Children(func() {
						ui.Text(t("执行目录", "Directory")).Style(s.FontSize(11), s.TextColor(p.Muted))
						ui.TextInput(bindUI(&st.verModalDir)).Placeholder("/Users/... or /home/...").Style(s.Width(s.Fill))
					})
				})
				if st.verModalErr != "" {
					ui.Text(st.verModalErr).Style(s.FontSize(11), s.TextColor(p.Red), s.MaxLines(2))
				}
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Justify(s.End)).Children(func() {
					ui.Button(t("取消", "Cancel")).OnClick(func() {
						st.verModalOpen = false
						open.Set(false)
					})
					ui.PrimaryButton(t("保存", "Save")).OnClick(func() {
						if a.commitVerifyModal() {
							st.verModalOpen = false
							open.Set(false)
						}
					})
				})
			})
		})
		ui.Watch(open.Get, func(shown, _ bool) {
			if shown {
				return
			}
			st.verModalOpen = false
		})
	}
}

// policyHostChoices lists the machines a rule can name: local plus every host the
// roster or the project list already knows.
func (a *App) policyHostChoices() []string {
	hosts := []string{""}
	seen := map[string]bool{"": true}
	add := func(h string) {
		h = strings.TrimSpace(h)
		if h != "" && !seen[h] {
			seen[h] = true
			hosts = append(hosts, h)
		}
	}
	if st := a.channels; st != nil {
		if ch, ok := a.activeChannel(); ok {
			for _, m := range ch.Members {
				add(m.Remote)
			}
		}
	}
	for _, pr := range a.projectList {
		add(pr.Remote)
	}
	return hosts
}

func (a *App) policyReroutePicker(st *channelsState) {
	p := a.palette
	ch, ok := a.activeChannel()
	label := t("由系统推荐", "Let the system propose")
	if st.polModalReroute != "" {
		label = "@" + st.polModalReroute
	}
	if !ok || len(ch.Members) == 0 {
		ui.Text(label).Style(s.FontSize(10.5), s.TextColor(p.Faint))
		return
	}
	ui.PopoverMenuButton(label, func(m *ui.Menu) {
		m.Item(t("由系统推荐", "Let the system propose")).Checked(st.polModalReroute == "").OnClick(func() {
			st.polModalReroute = ""
		})
		for _, mem := range ch.Members {
			handle := mem.Handle
			name := fmt.Sprintf("%s · %s", mem.Label(), policy.HostLabel(mem.Remote))
			m.Item(name).Checked(st.polModalReroute == handle).OnClick(func() {
				st.polModalReroute = handle
			})
		}
	})
}

// systemNoteIsEvidence separates a notice from a record. A refusal's reason and a
// check's output are things the owner reads to decide, so length and structure —
// not a marker the writer must remember — decide how they are drawn.
func systemNoteIsEvidence(text string) bool {
	return strings.Contains(text, "\n") || len([]rune(strings.TrimSpace(text))) > 80
}

// channelEvidenceCard draws a system record at reading width: the verdict line,
// its reason, and any log in a monospace well. A log is the point of the record,
// so it is never squeezed into a bubble.
func (a *App) channelEvidenceCard(msg channels.Message) {
	p := a.palette
	ui.Row().Key(fmt.Sprintf("ch-msg:%d", msg.ID)).Style(s.Width(s.Fill), s.Justify(s.Start)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.MaxWidth(720), s.Padding(9, 11), s.Radius(10), s.Gap(5), s.Background(p.Surface), s.BorderWidth(1), s.BorderColor(p.Hairline)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Text(t("系统记录", "System")).Style(s.FontSize(10), s.FontWeight(600), s.TextColor(p.Faint), s.Grow(1))
				ui.Text(msg.CreatedAt.Format("15:04")).Style(s.FontSize(10), s.TextColor(p.Faint))
			})
			// Fenced blocks are logs; everything else is prose the owner reads.
			for i, part := range strings.Split(msg.Text, "```") {
				part = strings.TrimSpace(part)
				if part == "" {
					continue
				}
				if i%2 == 1 {
					ui.Column().Style(s.Width(s.Fill), s.Padding(7, 8), s.Radius(6), s.Background(p.DrawerWell), s.BorderWidth(1), s.BorderColor(p.DrawerWellEdge)).Children(func() {
						ui.Text(part).Style(s.Font(homeMonoFont), s.FontSize(10), s.TextColor(p.Muted), s.Width(s.Fill))
					})
					continue
				}
				ui.Text(part).Style(s.FontSize(11.5), s.TextColor(p.Ink), s.Width(s.Fill))
			}
			if msg.Status == channels.MessageError {
				ui.Row().Style(s.Width(s.Fill), s.Justify(s.End)).Children(func() {
					a.channelDeleteMessageAction(msg)
				})
			}
		})
	})
}

// memberSkillsBlock grades what the member claims against what its machine can
// actually invoke. A claimed skill the machine does not have is the dangerous
// case: the roster tells everyone to hand it work it cannot do.
func (a *App) memberSkillsBlock(ch channels.Channel, m channels.Member) {
	p := a.palette
	claimed, unclaimed, source := a.memberSkillStatuses(m)
	if len(claimed) == 0 && len(unclaimed) == 0 {
		return
	}
	ui.Column().Key("ch-skills:"+m.ID).Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(5), s.Align(s.Center)).Children(func() {
			title := t("技能核实", "Skills check")
			// Say where the answer came from: an agent's own list is authoritative,
			// a folder scan is a stand-in until it speaks.
			switch source {
			case sourceAgent:
				title += t(" · Agent 自述", " · from the agent")
			case sourceFolder:
				title += t(" · 目录兜底", " · folder fallback")
			}
			ui.Text(title).Style(s.FontSize(9.5), s.TextColor(p.Faint), s.Grow(1))
			ui.Button(t("重新扫描", "Re-scan")).Style(s.FontSize(9)).
				Tooltip(t("重新读取这台机器上该 Agent 的技能目录", "Read this machine's skill folders again")).OnClick(func() {
				a.rescanMemberSkills(ch, m)
			})
		})
		if len(claimed) > 0 {
			ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(4)).Children(func() {
				for _, st := range claimed {
					label, tint, tip := st.Name, p.Faint, t("尚未核实", "Not checked yet")
					switch {
					case !st.Known:
						label = st.Name + " …"
					case st.Present:
						label, tint = st.Name+" ✓", p.Green
						tip = st.Description
						if tip == "" {
							tip = t("这台机器上有此技能", "Available on this machine")
						}
					default:
						label, tint, tip = st.Name+" ✗", p.Red, t("这台机器上没有此技能，别把这类活派给它", "Not on this machine; do not hand it this work")
					}
					ui.Row().Style(s.Height(18), s.Padding(0, 6), s.Radius(5), s.Background(hexaAlpha(tint, 0.14)), s.Align(s.Center)).Label(tip).Tooltip(tip).Children(func() {
						ui.Text(label).Style(s.FontSize(9.5), s.FontWeight(500), s.TextColor(tint))
					})
				}
			})
		}
		// Found but unclaimed: the channel cannot know to route here until the
		// owner adds it, so offer the ones worth adding.
		if len(unclaimed) > 0 {
			ui.Row().Style(s.Width(s.Fill), s.Gap(5), s.Align(s.Center)).Children(func() {
				ui.Text(t("机器上还有", "Also on this machine")).Style(s.FontSize(9.5), s.TextColor(p.Faint), s.NoShrink(true))
				ui.PopoverMenuButton(fmt.Sprintf(t("%d 项未声明", "%d unclaimed"), len(unclaimed)), func(mn *ui.Menu) {
					for _, sk := range unclaimed {
						name := sk.Name
						label := name
						if sk.Scope == "project" {
							label += t("（项目）", " (project)")
						}
						mn.Item(label).OnClick(func() {
							a.adoptSkill(ch.ID, m, name)
						})
					}
				})
			})
		}
	})
}
