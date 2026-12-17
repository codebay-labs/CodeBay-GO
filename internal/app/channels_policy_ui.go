package app

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/policy"
)

// topicActionCard is the one decision the system prepared, placed directly above
// the draft field: it is a question about what to send next, so it belongs where
// the owner is already looking. It never sends anything by itself.
func (a *App) topicActionCard(c *ui.Context, ch channels.Channel, top channels.Topic) {
	act, ok := a.topicAction(top.ID)
	if !ok {
		return
	}
	p := a.palette
	tint, glyph, title := p.Amber, "lock", t("被频道策略拦下", "Refused by a channel rule")
	if act.Kind == "fix" {
		tint, glyph, title = p.Red, "alert", t("验收未通过", "Acceptance failed")
	}
	card := ui.Column(c.Key("ch-action:"+top.ID)).FillWidth().Padding(9, 11).Radius(10).Gap(6).
		Background(hexaAlpha(tint, 0.10)).Border(1, hexaAlpha(tint, 0.45))
	card.Children(func() {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			if svg := Chrome(glyph); svg != nil {
				ui.Icon(c, svg).Size(13, 13).TextColor(tint).Shrink(0)
			}
			ui.Text(c, title).FontSize(11.5).Bold().TextColor(tint).Grow(1).SingleLine()
			if ui.Button(c, t("忽略", "Dismiss")).FontSize(10).Clicked() {
				a.dismissTopicAction(top.ID)
			}
		})
		if act.Detail != "" {
			ui.Text(c, act.Detail).FontSize(10.5).TextColor(p.Muted).MaxLines(2).Tooltip(act.Detail)
		}
		switch {
		case act.ToMember != "":
			ui.Text(c, act.Why).FontSize(10.5).TextColor(p.Ink).MaxLines(2)
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				label := t("改派给 ", "Hand to ") + act.ToLabel
				if act.Kind == "fix" {
					label = t("让 ", "Ask ") + act.ToLabel + t(" 修到通过", " to fix it")
				}
				if ui.PrimaryButton(c, label).FontSize(11).Clicked() {
					a.acceptTopicAction(ch.ID, top.ID)
				}
				// The computed pick is a proposal: any other member is one menu away.
				others := act.Choices
				if len(others) > 0 {
					ui.PopoverMenuButton(c, t("换人", "Someone else"), func(m *ui.Menu) {
						for _, name := range others {
							label := name
							if m.Item(label).Chosen() {
								a.retargetTopicAction(top.ID, ch, label)
							}
						}
					})
				}
			})
		case act.Ask != "":
			// A genuine tie: ask one question with the choices as buttons rather
			// than picking silently.
			ui.Text(c, act.Ask).FontSize(10.5).TextColor(p.Ink).MaxLines(2)
			ui.Row(c).FillWidth().Wrap().Gap(5).Children(func() {
				for _, name := range act.Choices {
					label := name
					if ui.Button(c, label).FontSize(10.5).Clicked() {
						a.retargetTopicAction(top.ID, ch, label)
						a.acceptTopicAction(ch.ID, top.ID)
					}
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
}

// topicVerifyRow is the topic's acceptance: what "done" means, which machine
// decides it, and the last verdict. Collapsed by default — a log is evidence you
// open, not scenery.
func (a *App) topicVerifyRow(c *ui.Context, ch channels.Channel, top channels.Topic) {
	p := a.palette
	st := a.channels
	if !top.HasVerify() && strings.TrimSpace(top.DoneMeans) == "" {
		row := ui.Row(c).FillWidth().Height(36).Radius(8).Padding(0, 9).Gap(6).AlignItems(ui.Center).Background(p.DrawerWell).Label(t("设定验收", "Set acceptance"))
		if row.Hovered() {
			row.Background(p.Hover)
		}
		row.Children(func() {
			ui.Icon(c, Chrome("check")).Size(14, 14).TextColor(p.Muted).Shrink(0)
			ui.Text(c, t("验收标准", "Acceptance")).FontSize(11.5).TextColor(p.Ink).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			ui.Text(c, t("设定验收", "Set acceptance")).FontSize(11.5).TextColor(p.Brand).Shrink(0)
			ui.Icon(c, Chrome("chevron-right")).Size(12, 12).TextColor(p.Muted).Shrink(0)
		})
		if row.Clicked() {
			a.openVerifyModal(ch, top)
		}
		return
	}
	_, tint, label := verifyBadge(top.Verify, p)
	ui.Column(c.Key("ch-verify:"+top.ID)).FillWidth().Gap(5).Padding(7, 8).Radius(8).
		Background(p.DrawerWell).Border(1, p.DrawerWellEdge).Children(func() {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Height(18).Padding(0, 6).Radius(5).Background(hexaAlpha(tint, 0.16)).
				AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Text(c, label).FontSize(9.5).FontWeight(600).TextColor(tint)
			})
			if top.HasVerify() {
				ui.Text(c, top.VerifyCommand).Font(homeMonoFont).FontSize(10).TextColor(p.Ink).
					Grow(1).SingleLine().Ellipsis("…").Tooltip(top.VerifyCommand)
			} else {
				ui.Text(c, t("仅记录标准，未设命令", "Criteria only, no command")).FontSize(10).
					TextColor(p.Faint).Grow(1).SingleLine()
			}
			if ui.Button(c, t("编辑", "Edit")).FontSize(10).Clicked() {
				a.openVerifyModal(ch, top)
			}
			if top.HasVerify() && top.Verify.State != channels.VerifyRunning {
				if ui.PrimaryButton(c, t("验收", "Verify")).FontSize(10).
					Tooltip(t("在选定机器上执行验收命令", "Run the check on the chosen machine")).Clicked() {
					a.runTopicVerify(ch.ID, top.ID)
				}
			}
		})
		if top.DoneMeans != "" {
			ui.Text(c, t("做完的标准：", "Done means: ")+top.DoneMeans).FontSize(10).TextColor(p.Muted).MaxLines(2)
		}
		if top.HasVerify() {
			member, why, ok := a.verifyExecutor(ch, top)
			host := policy.HostLabel(top.VerifyRemote)
			if ok {
				host = policy.HostLabel(member.Remote)
			}
			ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
				ui.Text(c, t("执行于 ", "Runs on ")+host).FontSize(9.5).TextColor(p.Faint).Shrink(0)
				if why != "" {
					ui.Text(c, "· "+why).FontSize(9.5).TextColor(p.Faint).Grow(1).SingleLine().
						Ellipsis("…").Tooltip(why)
				}
			})
		}
		if out := strings.TrimSpace(top.Verify.Output); out != "" {
			open := st.expandedVerify[top.ID]
			toggle := ui.Row(c.Key("ch-verify-log:" + top.ID)).FillWidth().Gap(4).AlignItems(ui.Center).
				Label(t("查看输出", "Show output")).Tooltip(t("查看验收输出", "Show the check's output"))
			if toggle.Hovered() {
				toggle.Background(p.SidebarHoverFill)
			}
			toggle.Children(func() {
				chev := "chevron-right"
				if open {
					chev = "chevron-down"
				}
				if svg := Chrome(chev); svg != nil {
					ui.Icon(c, svg).Size(9, 9).TextColor(p.Faint).Shrink(0)
				}
				ui.Text(c, t("验收输出", "Check output")).FontSize(9.5).TextColor(p.Muted)
			})
			if toggle.Clicked() {
				if st.expandedVerify == nil {
					st.expandedVerify = map[string]bool{}
				}
				st.expandedVerify[top.ID] = !open
			}
			if open {
				ui.Scroll(c).FillWidth().MaxHeight(180).Children(func() {
					ui.Text(c, tailText(out, 4000)).Font(homeMonoFont).FontSize(9.5).
						TextColor(p.Muted).FillWidth()
				})
			}
		}
	})
}

func verifyBadge(v channels.Verify, p Palette) (channels.VerifyState, ui.Color, string) {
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

func (a *App) channelPoliciesSection(c *ui.Context, ch channels.Channel) {
	p := a.palette
	ui.Column(c.Key("ch-policies:"+ch.ID)).FillWidth().Padding(9, 10).Radius(8).Gap(8).Background(p.DrawerWell).Children(func() {
		if len(ch.Policies) == 0 {
			ui.Text(c, t("可按主机限制操作，并指定接手的成员。", "Restrict actions by host and choose a member to take over.")).FontSize(11).TextColor(p.Muted)
		}
		for _, rule := range ch.Policies {
			a.channelPolicyRow(c, ch, rule, true)
			a.channelDockDivider(c)
		}
		ui.Row(c).FillWidth().Children(func() { a.channelDockAdd(c, t("添加规则", "Add rule"), func() { a.openPolicyModal(ch) }) })
	})
}

// The member view also includes implicit rules, which cannot be removed here.
func (a *App) channelPolicyRow(c *ui.Context, ch channels.Channel, rule policy.Rule, editable bool) {
	p := a.palette
	ui.Column(c.Key("ch-pol:" + rule.ID)).FillWidth().Gap(4).Children(func() {
		if editable {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(4).Children(func() {
				host := policy.HostLabel(rule.Remote)
				ui.Text(c, host).FontSize(12).FontWeight(600).TextColor(p.Ink).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").Tooltip(host)
				a.headerButton(c, "pencil", t("编辑规则", "Edit rule")+" · "+host, false, func() { a.openEditPolicyModal(ch, rule) })
				a.headerButton(c, "trash", t("删除规则", "Remove rule")+" · "+host, false, func() { a.removeChannelPolicy(ch.ID, rule.ID) })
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
		ui.Text(c, action).FontSize(11.5).TextColor(p.Ink).FillWidth()
		if rule.Match != "" {
			ui.Text(c, t("仅当涉及：", "Only when: ")+rule.Match).FontSize(11).TextColor(p.Muted).FillWidth()
		}
		if rule.Reroute != "" {
			ui.Text(c, t("改派给 @", "Hand to @")+strings.TrimPrefix(rule.Reroute, "@")).FontSize(11).TextColor(p.Brand).FillWidth()
		}
		if rule.Why != "" {
			ui.Text(c, rule.Why).FontSize(11).TextColor(p.Muted).FillWidth().MaxLines(3).Tooltip(rule.Why)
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

// channelPolicyModals draws the prohibition and acceptance editors.
func (a *App) channelPolicyModals(c *ui.Context) {
	st := a.channels
	if st == nil {
		return
	}
	p := a.palette

	if st.polModalOpen {
		open := true
		editing := st.polModalEditID != ""
		ui.Modal(c, &open, func() {
			ui.Column(c).Width(480).Gap(9).Children(func() {
				title := t("添加绝对禁止", "Add a hard prohibition")
				if editing {
					title = t("编辑执行规则", "Edit execution rule")
				}
				ui.Text(c, title).FontSize(15).Bold().TextColor(p.Ink)
				ui.Text(c, t("这条规则由执行命令的那台机器上的后台服务强制生效，自动审批与成员人设都越不过它。",
					"Enforced by the daemon on the machine that would run it; auto-approve and persona cannot cross it.")).
					FontSize(10.5).TextColor(p.Faint).MaxLines(2)

				ui.Column(c).FillWidth().Gap(4).Children(func() {
					ui.Text(c, t("哪台机器", "Which machine")).FontSize(11).TextColor(p.Muted)
					ui.Row(c).FillWidth().Wrap().Gap(5).Children(func() {
						for _, host := range a.policyHostChoices() {
							h := host
							label := policy.HostLabel(h)
							chip := ui.ButtonBase(c.Key("pol-host:"+h)).Height(23).Padding(0, 8).Radius(6).Label(label)
							if st.polModalRemote == h {
								chip.Background(hexaAlpha(p.Brand, 0.16)).Border(1, p.Brand)
							} else {
								chip.Background(p.Chip)
								if chip.Hovered() {
									chip.Background(p.ChipHover)
								}
							}
							chip.Children(func() {
								col := p.Ink
								if st.polModalRemote == h {
									col = p.Brand
								}
								ui.Text(c, label).FontSize(10.5).TextColor(col)
							})
							if chip.Clicked() {
								st.polModalRemote = h
							}
						}
					})
				})

				ui.Column(c).FillWidth().Gap(4).Children(func() {
					ui.Text(c, t("禁止什么", "What is forbidden")).FontSize(11).TextColor(p.Muted)
					ui.Row(c).FillWidth().Wrap().Gap(5).Children(func() {
						for _, cap := range policy.Capabilities {
							cp := cap
							chip := ui.ButtonBase(c.Key("pol-cap:"+string(cp))).Height(23).Padding(0, 8).Radius(6).Label(cp.Label())
							if st.polModalDeny == cp {
								chip.Background(hexaAlpha(p.Amber, 0.16)).Border(1, p.Amber)
							} else {
								chip.Background(p.Chip)
								if chip.Hovered() {
									chip.Background(p.ChipHover)
								}
							}
							chip.Children(func() {
								col := p.Ink
								if st.polModalDeny == cp {
									col = p.Amber
								}
								ui.Text(c, cp.Label()).FontSize(10.5).TextColor(col)
							})
							if chip.Clicked() {
								st.polModalDeny = cp
							}
						}
					})
				})

				ui.Column(c).FillWidth().Gap(3).Children(func() {
					ui.Text(c, t("仅当命令包含（可空，用于只禁某个目标，如生产库地址）", "Only when the command contains (optional; e.g. one production host)")).
						FontSize(11).TextColor(p.Muted)
					ui.TextInput(c, &st.polModalMatch).Placeholder("galaxy-tx.example.com").FillWidth()
				})

				ui.Column(c).FillWidth().Gap(3).Children(func() {
					ui.Text(c, t("为什么（必填，会连同禁令一起告知成员）", "Why (required; the member is told this with the denial)")).
						FontSize(11).TextColor(p.Muted)
					ui.TextInput(c, &st.polModalWhy).AutoFocus().
						Placeholder(t("例如：共享 VM，磁盘上限曾写满导致升级损坏", "e.g. shared VM; its disk cap once filled and broke an upgrade")).FillWidth()
				})

				ui.Column(c).FillWidth().Gap(3).Children(func() {
					ui.Text(c, t("改派给谁（留空则由系统按可解释的优先序推荐）", "Hand to (empty lets the system propose by its readable order)")).
						FontSize(11).TextColor(p.Muted)
					a.policyReroutePicker(c, st)
				})

				if st.polModalErr != "" {
					ui.Text(c, st.polModalErr).FontSize(11).TextColor(p.Red).MaxLines(2)
				}
				ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
					if ui.Button(c, t("取消", "Cancel")).Clicked() {
						st.polModalOpen = false
						open = false
					}
					submitLabel := t("添加禁令", "Add rule")
					if editing {
						submitLabel = t("保存修改", "Save changes")
					}
					if ui.PrimaryButton(c, submitLabel).Clicked() {
						if a.commitPolicyModal() {
							st.polModalOpen = false
							open = false
						}
					}
				})
			})
		})
		if !open {
			st.polModalOpen = false
		}
	}

	if st.verModalOpen {
		open := true
		ui.Modal(c, &open, func() {
			ui.Column(c).Width(500).Gap(9).Children(func() {
				ui.Text(c, t("话题验收", "Topic acceptance")).FontSize(15).Bold().TextColor(p.Ink)
				ui.Text(c, t("做完的标准由你写，是否做到由机器判定——成员干完活后自动在指定机器上跑一次，结果作为证据贴回话题。",
					"You write what done means; a machine decides whether it is. The check runs after a member finishes and its output lands in the topic as evidence.")).
					FontSize(10.5).TextColor(p.Faint).MaxLines(3)

				ui.Column(c).FillWidth().Gap(3).Children(func() {
					ui.Text(c, t("做完的标准", "Done means")).FontSize(11).TextColor(p.Muted)
					ui.TextInput(c, &st.verModalDone).AutoFocus().
						Placeholder(t("例如：全量单测通过，且导出 CSV 的列顺序与旧版一致", "e.g. the full test suite passes and the CSV column order matches")).FillWidth()
				})
				ui.Column(c).FillWidth().Gap(3).Children(func() {
					ui.Text(c, t("验收命令（留空则只记录标准）", "Check command (empty records the criteria only)")).FontSize(11).TextColor(p.Muted)
					ui.TextInput(c, &st.verModalCommand).Placeholder("go test ./...").FillWidth()
				})
				ui.Row(c).FillWidth().Gap(8).Children(func() {
					ui.Column(c).Width(160).Gap(3).Children(func() {
						ui.Text(c, t("执行机器", "Machine")).FontSize(11).TextColor(p.Muted)
						ui.TextInput(c, &st.verModalRemote).Placeholder(t("留空=本机", "empty = local")).FillWidth()
					})
					ui.Column(c).Grow(1).Gap(3).Children(func() {
						ui.Text(c, t("执行目录", "Directory")).FontSize(11).TextColor(p.Muted)
						ui.TextInput(c, &st.verModalDir).Placeholder("/Users/... or /home/...").FillWidth()
					})
				})
				if st.verModalErr != "" {
					ui.Text(c, st.verModalErr).FontSize(11).TextColor(p.Red).MaxLines(2)
				}
				ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
					if ui.Button(c, t("取消", "Cancel")).Clicked() {
						st.verModalOpen = false
						open = false
					}
					if ui.PrimaryButton(c, t("保存", "Save")).Clicked() {
						if a.commitVerifyModal() {
							st.verModalOpen = false
							open = false
						}
					}
				})
			})
		})
		if !open {
			st.verModalOpen = false
		}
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

func (a *App) policyReroutePicker(c *ui.Context, st *channelsState) {
	p := a.palette
	ch, ok := a.activeChannel()
	label := t("由系统推荐", "Let the system propose")
	if st.polModalReroute != "" {
		label = "@" + st.polModalReroute
	}
	if !ok || len(ch.Members) == 0 {
		ui.Text(c, label).FontSize(10.5).TextColor(p.Faint)
		return
	}
	ui.PopoverMenuButton(c, label, func(m *ui.Menu) {
		if m.Item(t("由系统推荐", "Let the system propose")).Checked(st.polModalReroute == "").Chosen() {
			st.polModalReroute = ""
		}
		for _, mem := range ch.Members {
			handle := mem.Handle
			name := fmt.Sprintf("%s · %s", mem.Label(), policy.HostLabel(mem.Remote))
			if m.Item(name).Checked(st.polModalReroute == handle).Chosen() {
				st.polModalReroute = handle
			}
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
func (a *App) channelEvidenceCard(c *ui.Context, msg channels.Message) {
	p := a.palette
	ui.Row(c.Key(fmt.Sprintf("ch-msg:%d", msg.ID))).FillWidth().Justify(ui.Start).Children(func() {
		ui.Column(c).FillWidth().MaxWidth(720).Padding(9, 11).Radius(10).Gap(5).
			Background(p.Surface).Border(1, p.Hairline).Children(func() {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, t("系统记录", "System")).FontSize(10).FontWeight(600).TextColor(p.Faint).Grow(1)
				ui.Text(c, msg.CreatedAt.Format("15:04")).FontSize(10).TextColor(p.Faint)
			})
			// Fenced blocks are logs; everything else is prose the owner reads.
			for i, part := range strings.Split(msg.Text, "```") {
				part = strings.TrimSpace(part)
				if part == "" {
					continue
				}
				if i%2 == 1 {
					ui.Column(c).FillWidth().Padding(7, 8).Radius(6).
						Background(p.DrawerWell).Border(1, p.DrawerWellEdge).Children(func() {
						ui.Text(c, part).Font(homeMonoFont).FontSize(10).TextColor(p.Muted).FillWidth()
					})
					continue
				}
				ui.Text(c, part).FontSize(11.5).TextColor(p.Ink).FillWidth()
			}
			if msg.Status == channels.MessageError {
				ui.Row(c).FillWidth().Justify(ui.End).Children(func() {
					a.channelDeleteMessageAction(c, msg)
				})
			}
		})
	})
}

// memberSkillsBlock grades what the member claims against what its machine can
// actually invoke. A claimed skill the machine does not have is the dangerous
// case: the roster tells everyone to hand it work it cannot do.
func (a *App) memberSkillsBlock(c *ui.Context, ch channels.Channel, m channels.Member) {
	p := a.palette
	claimed, unclaimed, source := a.memberSkillStatuses(m)
	if len(claimed) == 0 && len(unclaimed) == 0 {
		return
	}
	ui.Column(c.Key("ch-skills:" + m.ID)).FillWidth().Gap(4).Children(func() {
		ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
			title := t("技能核实", "Skills check")
			// Say where the answer came from: an agent's own list is authoritative,
			// a folder scan is a stand-in until it speaks.
			switch source {
			case sourceAgent:
				title += t(" · Agent 自述", " · from the agent")
			case sourceFolder:
				title += t(" · 目录兜底", " · folder fallback")
			}
			ui.Text(c, title).FontSize(9.5).TextColor(p.Faint).Grow(1)
			if ui.Button(c, t("重新扫描", "Re-scan")).FontSize(9).
				Tooltip(t("重新读取这台机器上该 Agent 的技能目录", "Read this machine's skill folders again")).Clicked() {
				a.rescanMemberSkills(ch, m)
			}
		})
		if len(claimed) > 0 {
			ui.Row(c).FillWidth().Wrap().Gap(4).Children(func() {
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
					ui.Row(c).Height(18).Padding(0, 6).Radius(5).Background(hexaAlpha(tint, 0.14)).
						AlignItems(ui.Center).Label(tip).Tooltip(tip).Children(func() {
						ui.Text(c, label).FontSize(9.5).FontWeight(500).TextColor(tint)
					})
				}
			})
		}
		// Found but unclaimed: the channel cannot know to route here until the
		// owner adds it, so offer the ones worth adding.
		if len(unclaimed) > 0 {
			ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
				ui.Text(c, t("机器上还有", "Also on this machine")).FontSize(9.5).TextColor(p.Faint).Shrink(0)
				ui.PopoverMenuButton(c, fmt.Sprintf(t("%d 项未声明", "%d unclaimed"), len(unclaimed)), func(mn *ui.Menu) {
					for _, sk := range unclaimed {
						name := sk.Name
						label := name
						if sk.Scope == "project" {
							label += t("（项目）", " (project)")
						}
						if mn.Item(label).Chosen() {
							a.adoptSkill(ch.ID, m, name)
						}
					}
				})
			})
		}
	})
}
