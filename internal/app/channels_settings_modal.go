package app

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/channels"
)

func (st *channelsState) channelModalScroll(tab int) *ui.ScrollState {
	if st.chModalScroll == nil {
		st.chModalScroll = map[int]*ui.ScrollState{}
	}
	scroll := st.chModalScroll[tab]
	if scroll == nil {
		scroll = ui.NewScrollState()
		st.chModalScroll[tab] = scroll
	}
	return scroll
}

func (a *App) channelSettingsTarget(st *channelsState) (channels.Channel, bool) {
	id := st.chModalEditID
	if id == "" {
		return channels.Channel{}, false
	}
	for _, ch := range st.list {
		if ch.ID == id {
			return ch, true
		}
	}
	if st.store != nil {
		if ch, err := st.store.GetChannel(id); err == nil {
			return ch, true
		}
	}
	return channels.Channel{}, false
}

func (a *App) openEditChannelModalTab(ch channels.Channel, tab int) {
	a.ensureChannelsLoaded()
	st := a.channels
	st.chModalOpen = true
	st.chModalEditID = ch.ID
	st.chModalAvatar = ch.Avatar
	st.chModalAvatarReq++
	st.chModalAvatarOpen = false
	if tab < 0 || tab > 3 {
		tab = 0
	}
	st.chModalTab = tab
	st.chModalScroll = nil
	st.chModalProject = ch.ProjectKey
	st.chModalCollab = ch.Collaboration
	st.chModalCollab.Instructions = ch.EffectiveInstructions()
	st.chModalName = ch.Name
	st.chModalDesc = ""
	st.chModalLeadID = ch.LeadMemberID
	st.chModalMaxHops = fmt.Sprintf("%d", ch.EffectiveMaxAutoHops())
	st.chModalIsolation = ch.IsolationMode
	st.chModalErr = ""
	st.chRouteAddOpen = false
	st.chRouteEditing = 0
	st.chRouteAddName = ""
	st.chRouteDescription = ""
	st.chRouteKeywords = ""
	st.chRouteError = ""
	if tab == 3 {
		a.feishuEnsureLoaded()
	}
	a.notifyChannelsUI()
}

func (a *App) channelSettingsModal(open *ui.Signal[bool], panel ui.Element) {
	c := ui.Current()
	st := a.channels
	p := a.palette
	closeModal := func() {
		st.chModalOpen = false
		st.chModalAvatarOpen = false
		st.chRouteAddOpen = false
		open.Set(false)
	}
	sz := c.Size().Peek()
	w, h := sz.Width, sz.Height
	modalW := min(float32(600), max(float32(340), w-40))
	modalH := min(float32(580), max(float32(360), h-40))

	panel.Children(func() {
		ui.Column().Style(s.Width(modalW), s.Height(modalH), s.Gap(0), s.Background(p.Surface)).Children(func() {
			// Header.
			ui.Row().Style(s.Width(s.Fill), s.Padding(16, 20, 10, 20), s.Gap(12), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				a.groupAvatarPicker(st, true)
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
					ui.Text(t("编辑群聊设置", "Group settings")).Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(p.Ink))
					channelRegion(a, func() uint64 { return st.revision }, func() {
						if ch, ok := a.channelSettingsTarget(st); ok {
							ui.Text("# "+ch.Name).Style(s.FontSize(12), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"))
						}
					})
				})
				a.iconButton("x", t("关闭", "Close"), closeModal)
			})

			// Tab bar.
			watchUI(func() int { return st.chModalTab }, func(activeTab int) {
				compact := modalW < 490
				gap := float32(20)
				if compact {
					gap = 10
				}
				ui.Row().Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(gap), s.Padding(0, 20)).Children(func() {
					tabs := []struct{ icon, label string }{
						{"settings-2", t("基础与协作", "General")},
						{"workflow", t("任务分派", "Task routing")},
						{"panels", t("共享与行为", "Sharing & behavior")},
						{"bell", t("飞书与规则", "Feishu & rules")},
					}
					for i, item := range tabs {
						idx, label := i, item.label
						active := activeTab == idx
						color := p.Muted
						if active {
							color = p.Ink
						}
						tab := ui.Column().Key(fmt.Sprintf("ch-set-tab:%d", idx)).Label(label).Style(s.MinWidth(0), s.Height(38))
						tab.Children(func() {
							ui.Row().Style(s.Height(36), s.Align(s.Center), s.Gap(6)).Children(func() {
								if !compact {
									ui.Icon(Chrome(item.icon)).Style(s.Width(13.5), s.Height(13.5), s.TextColor(color), s.NoShrink(true))
								}
								ui.Text(label).Style(s.FontSize(12), s.FontWeight(600), s.TextColor(color), s.SingleLine(true), s.Ellipsis("…"))
							})
							if active {
								ui.Box().Style(s.Width(s.Fill), s.Height(2), s.Radius(1), s.Background(p.Brand))
							}
						})
						tab.OnClick(func() {
							if st.chModalTab != idx {
								st.chModalTab = idx
								st.chRouteAddOpen = false
								if idx == 3 {
									a.feishuEnsureLoaded()
								}
							}
						})
					}
				})
				ui.Box().Style(s.Width(s.Fill), s.Height(1), s.NoShrink(true), s.Background(p.Separator))

				// Scrollable tab content.
				ui.ScrollView().Key(fmt.Sprintf("ch-set-scroll:%d", activeTab)).TrackScroll(st.channelModalScroll(activeTab)).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Padding(16, 20), s.Gap(14)).Children(func() {
						switch activeTab {
						case 1:
							a.channelSettingsRoutingTab(st)
						case 2:
							a.channelSettingsSharingTab(st, modalW)
						case 3:
							a.channelSettingsIntegrationsTab(st)
						default:
							a.channelSettingsGeneralTab(st, modalW)
						}
					})
				})

				// Pinned footer.
				ui.Box().Style(s.Width(s.Fill), s.Height(1), s.NoShrink(true), s.Background(p.Separator))
				ui.Row().Style(s.Width(s.Fill), s.Padding(12, 20), s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					hint := t("分派、开关与规则修改即时生效", "Routing, toggles and rules apply immediately")
					if activeTab == 0 {
						hint = t("协作模式与选项即时生效；名称与约定点击保存", "Mode and options save immediately; click Save for name and instructions")
					}
					ui.Text(hint).Style(s.FontSize(11), s.TextColor(p.Muted), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…")).Tooltip(hint)
					if activeTab == 0 {
						ui.Button(t("取消", "Cancel")).OnClick(closeModal)
						ui.PrimaryButton(t("保存", "Save")).OnClick(func() {
							if a.commitChannelModal() {
								closeModal()
							}
						})
					} else {
						ui.PrimaryButton(t("完成", "Done")).OnClick(closeModal)
					}
				})
			})
		})
	})
}

func (a *App) channelSettingsGeneralTab(st *channelsState, modalW float32) {
	p := a.palette
	// Stable inputs outside st.revision region so live control clicks never drop focus.
	cols := 2
	if modalW < 460 {
		cols = 1
	}
	ui.Box().Style(s.Width(s.Fill), s.Columns(styleRepeatOrSingle(cols)), s.Gap(12)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(4)).Children(func() {
			ui.Text(t("所属项目分组", "Project group")).Style(s.FontSize(11.5), s.TextColor(p.Muted))
			ui.TextInput(bindUI(&st.chModalProject)).Placeholder(t("例如：CodeBay-GO", "e.g. CodeBay-GO")).Style(s.Width(s.Fill))
		})
		ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(4)).Children(func() {
			ui.Text(t("群聊名称", "Group name")).Style(s.FontSize(11.5), s.TextColor(p.Muted))
			ui.TextInput(bindUI(&st.chModalName)).Placeholder(t("例如：客伴开发、主开发群", "e.g. main-dev")).Style(s.Width(s.Fill))
		})
	})
	if len(a.projectList) > 0 {
		ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(4)).Children(func() {
			seen := map[string]bool{}
			for _, pr := range a.projectList {
				if seen[pr.Name] {
					continue
				}
				seen[pr.Name] = true
				name := pr.Name
				chip := ui.ButtonBase().Key("ch-set-proj:"+name).Style(s.Height(20), s.Padding(0, 7), s.Radius(5), s.Background(p.Chip)).Label(name)
				chip.Style(s.Hover(s.Background(p.ChipHover)))
				chip.Children(func() {
					ui.Text(name).Style(s.FontSize(10), s.TextColor(p.Muted))
				})
				chip.OnClick(func() {
					st.chModalProject = name
				})
			}
		})
	}

	// Live collaboration controls.
	channelRegion(a, func() uint64 { return st.revision }, func() {
		ch, ok := a.channelSettingsTarget(st)
		if !ok {
			return
		}
		pref := &ch.Collaboration
		hops := ch.EffectiveMaxAutoHops()

		ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			ui.Text(t("协作模式", "Collaboration mode")).Style(s.FontSize(11.5), s.TextColor(p.Muted))
			ui.Row().Style(s.Width(s.Fill), s.Padding(3), s.Radius(8), s.Gap(4), s.Background(p.DrawerWell), s.BorderWidth(1), s.BorderColor(p.Hairline)).Children(func() {
				for _, mode := range []string{"normal", "once", "direct"} {
					m := mode
					active := ch.RelayMode("") == m
					btn := ui.ButtonBase().Key("ch-set-mode:"+m).Style(s.Height(28), s.Grow(1), s.MinWidth(0), s.Basis(0), s.Radius(6), s.Align(s.Center), s.Justify(s.Center)).Label(channelModeLabel(m))
					if active {
						btn.Style(s.Background(p.Surface), s.BorderWidth(1), s.BorderColor(p.Brand))
					} else {
						btn.Style(s.Hover(s.Background(p.Hover)))
					}
					ink := p.Muted
					if active {
						ink = p.Ink
					}
					btn.Children(func() {
						ui.Text(channelModeLabel(m)).Style(s.FontSize(12), s.FontWeight(s.Weight(func() int {
							if active {
								return 600
							}
							return 400
						}())), s.TextColor(ink), s.SingleLine(true))
					})
					btn.OnClick(func() {
						pref.Mode = m
						a.saveChannelQuickUpdate(ch)
					})
				}
			})
		})

		isolationLabel := func(mode channels.IsolationMode) string {
			switch channels.NormalizeIsolationMode(mode) {
			case channels.IsolationWorktree:
				return t("强制 Worktree 隔离", "Always worktree")
			case channels.IsolationLease:
				return t("目录写锁排队", "Directory lock")
			case channels.IsolationShared:
				return t("共享目录（不隔离）", "Shared (no lock)")
			default:
				return t("自动（冲突建 Worktree）", "Auto (worktree on conflict)")
			}
		}

		ui.Box().Style(s.Width(s.Fill), s.Columns(styleRepeatOrSingle(cols)), s.Gap(12)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(4)).Children(func() {
				ui.Text(t("自动接力上限", "Auto-relay limit")).Style(s.FontSize(11.5), s.TextColor(p.Muted))
				ui.Row().Style(s.Height(30), s.Width(s.Fill), s.Padding(0, 6), s.Radius(7), s.Background(p.DrawerWell), s.BorderWidth(1), s.BorderColor(p.Hairline), s.Align(s.Center)).Children(func() {
					stepBtn := func(key, glyph, label string, disabled bool, run func()) {
						btn := ui.ButtonBase().Key(key).Style(s.Width(22), s.Height(22), s.Radius(5), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(p.Surface), s.BorderWidth(1), s.BorderColor(p.Hairline)).Label(label).Tooltip(label)
						if disabled {
							btn.Style(ui.LiveOpacity(0.4))
						} else {
							btn.Style(s.Hover(s.Background(p.Hover)))
						}
						btn.Children(func() {
							ui.Text(glyph).Style(s.FontSize(13), s.FontWeight(600), s.TextColor(p.Ink))
						})
						if !disabled {
							btn.OnClick(run)
						}
					}
					stepBtn("ch-set-hops-dec", "−", t("减少一轮", "Decrease limit"), hops <= 1, func() {
						ch.MaxAutoHops = hops - 1
						a.saveChannelQuickUpdate(ch)
					})
					ui.Textf(t("%d 轮", "%d"), hops).Style(s.Grow(1), s.TextAlign(s.Center), s.FontSize(12), s.FontWeight(500), s.TextColor(p.Ink), s.SingleLine(true))
					stepBtn("ch-set-hops-inc", "+", t("增加一轮", "Increase limit"), hops >= channels.MaxAutoHopsLimit, func() {
						ch.MaxAutoHops = hops + 1
						a.saveChannelQuickUpdate(ch)
					})
				})
			})
			ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(4)).Children(func() {
				isoTitle := t("并发写入隔离", "Write isolation")
				ui.Text(isoTitle).Style(s.FontSize(11.5), s.TextColor(p.Muted))
				memberOptionButtonWithLabel(p, isoTitle, isolationLabel(ch.IsolationMode), func(menu *ui.Menu) {
					for _, mode := range []channels.IsolationMode{channels.IsolationAuto, channels.IsolationWorktree, channels.IsolationLease, channels.IsolationShared} {
						m := mode
						menu.Item(isolationLabel(m)).Checked(channels.NormalizeIsolationMode(ch.IsolationMode) == m).OnClick(func() {
							ch.IsolationMode = m
							a.saveChannelQuickUpdate(ch)
						})
					}
				})
			})
		})

		if pref.Mode != "direct" {
			ui.Box().Style(s.Width(s.Fill), s.Columns(styleRepeatOrSingle(cols)), s.Gap(12)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(4)).Children(func() {
					quotaTitle := t("额度耗尽", "Quota exhausted")
					quotaLabel := t("自动接管", "Automatic takeover")
					if pref.DisableQuotaFailover {
						quotaLabel = t("不接管", "Disabled")
					}
					ui.Text(quotaTitle).Style(s.FontSize(11.5), s.TextColor(p.Muted))
					memberOptionButtonWithLabel(p, quotaTitle, quotaLabel, func(menu *ui.Menu) {
						menu.Item(t("自动接管", "Automatic takeover")).Checked(!pref.DisableQuotaFailover).OnClick(func() {
							pref.DisableQuotaFailover = false
							a.saveChannelQuickUpdate(ch)
						})
						menu.Item(t("不接管", "Disabled")).Checked(pref.DisableQuotaFailover).OnClick(func() {
							pref.DisableQuotaFailover = true
							a.saveChannelQuickUpdate(ch)
						})
					})
				})
				if !pref.DisableQuotaFailover {
					ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(4)).Children(func() {
						backupTitle := t("优先备用成员", "Preferred backup")
						label := t("自动选择", "Automatic")
						if m, ok := ch.MemberByID(pref.QuotaFallbackMemberID); ok && m.Enabled {
							label = m.Label()
						}
						ui.Text(backupTitle).Style(s.FontSize(11.5), s.TextColor(p.Muted))
						memberOptionButtonWithLabel(p, backupTitle, label, func(menu *ui.Menu) {
							menu.Item(t("自动选择", "Automatic")).Checked(pref.QuotaFallbackMemberID == "").OnClick(func() {
								pref.QuotaFallbackMemberID = ""
								a.saveChannelQuickUpdate(ch)
							})
							for _, candidate := range ch.Members {
								if !candidate.Enabled {
									continue
								}
								cand := candidate
								menu.Item(cand.Label()).Checked(cand.ID == pref.QuotaFallbackMemberID).OnClick(func() {
									pref.QuotaFallbackMemberID = cand.ID
									a.saveChannelQuickUpdate(ch)
								})
							}
						})
					})
				}
			})
		}
	})

	// Stable channel instructions textarea outside st.revision region.
	ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
		ui.Text(t("群聊说明与协作约定（可选）", "Group description & instructions (optional)")).Style(s.FontSize(11.5), s.TextColor(p.Muted))
		ui.TextArea(bindUI(&st.chModalCollab.Instructions)).Placeholder(t("例如：远端负责写代码，本机编译验证；先核实日志，汇报区分事实与推测。", "e.g. Remote edits code, local builds; check logs first and separate facts from hypotheses.")).Style(s.Height(84), s.Width(s.Fill), s.FontSize(12))
		ui.Text(t("所有成员共用。修改后点击下方「保存」生效。", "Shared by all members. Click Save below to apply.")).Style(s.FontSize(10.5), s.TextColor(p.Muted), s.Width(s.Fill))
	})

	watchUI(func() string { return st.chModalErr }, func(errText string) {
		if errText != "" {
			ui.Text(errText).Style(s.FontSize(11.5), s.TextColor(p.Red))
		}
	})
}

func (a *App) channelSettingsRoutingTab(st *channelsState) {
	p := a.palette
	type routeKey struct {
		rev     uint64
		addOpen bool
		editing int
		err     string
	}
	channelRegion(a, func() routeKey {
		return routeKey{st.revision, st.chRouteAddOpen, st.chRouteEditing, st.chRouteError}
	}, func() {
		ch, ok := a.channelSettingsTarget(st)
		if !ok {
			return
		}
		pref := &ch.Collaboration
		if pref.Mode == "direct" {
			ui.Column().Style(s.Width(s.Fill), s.Padding(14), s.Radius(10), s.Gap(10), s.Background(p.DrawerWell), s.BorderWidth(1), s.BorderColor(p.Hairline)).Children(func() {
				ui.Text(t("当前为「仅直接响应」模式，任务分派已跳过。", "Task routing is skipped in Direct-only mode.")).Style(s.FontSize(12.5), s.FontWeight(600), s.TextColor(p.Ink))
				ui.Text(t("切换到「自动分工」后，未 @ 成员的消息会按关键词和默认负责人自动分派。", "Switch to Auto mode to route unmentioned messages by keywords and default owners.")).Style(s.FontSize(11.5), s.TextColor(p.Muted))
				ui.Row().Children(func() {
					ui.PrimaryButton(t("切换为自动分工", "Switch to Auto")).OnClick(func() {
						pref.Mode = "normal"
						a.saveChannelQuickUpdate(ch)
					})
				})
			})
			return
		}

		resolved := a.fillSkillNotes(ch)
		routes := pref.EffectiveRoutes()
		saveRoutes := func(next []channels.TaskRoute) {
			pref.Routes = next
			pref.RoutesCustomized = true
			pref.Developer, pref.Builder, pref.Investigator = "", "", ""
			for _, r := range next {
				switch channels.RoleKind(r.Key) {
				case channels.RoleDev:
					pref.Developer = r.MemberID
				case channels.RoleBuild:
					pref.Builder = r.MemberID
				case channels.RoleDebug:
					pref.Investigator = r.MemberID
				}
			}
			a.saveChannelQuickUpdate(ch)
		}

		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Text(t("任务分派", "Task routing")).Style(s.FontSize(13), s.FontWeight(600), s.TextColor(p.Ink))
				ui.Text(t("路由顺序：① @成员 → ② 关键词 → ③ 默认主理人 → ④ 自动仲裁", "Order: ① @mention → ② keywords → ③ lead → ④ arbitrate")).Style(s.FontSize(11), s.TextColor(p.Muted), s.MaxLines(2))
			})
			addBtn := ui.ButtonBase().Key("ch-route-add").Style(s.Height(26), s.Padding(0, 10), s.Radius(6), s.Background(p.DrawerWell), s.BorderWidth(1), s.BorderColor(p.Hairline), s.NoShrink(true)).Label(t("添加任务类型", "Add task type"))
			addBtn.Style(s.Hover(s.Background(p.Hover)))
			addBtn.Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
					ui.Icon(Chrome("plus")).Style(s.Width(12), s.Height(12), s.TextColor(p.Brand))
					ui.Text(t("添加类型", "Add type")).Style(s.FontSize(11.5), s.FontWeight(500), s.TextColor(p.Brand))
				})
			})
			addBtn.OnClick(func() {
				st.chRouteAddOpen = !st.chRouteAddOpen
				st.chRouteAddName, st.chRouteKeywords, st.chRouteDescription, st.chRouteError = "", "", "", ""
				st.chRouteEditing = 0
			})
		})

		if st.chRouteAddOpen {
			commitRoute := func() {
				name := strings.Join(strings.Fields(st.chRouteAddName), " ")
				if name == "" || strings.ContainsAny(name, "[]") {
					st.chRouteError = t("请输入不含方括号的任务名称", "Enter a name without brackets")
					return
				}
				next := append([]channels.TaskRoute(nil), routes...)
				index := st.chRouteEditing - 1
				if index < 0 {
					index = len(next)
					next = append(next, channels.TaskRoute{})
				}
				if index >= len(next) {
					st.chRouteAddOpen = false
					return
				}
				next[index].Name = name
				next[index].Description = strings.TrimSpace(st.chRouteDescription)
				next[index].Keywords = channels.CleanSkills(strings.FieldsFunc(st.chRouteKeywords, func(r rune) bool { return strings.ContainsRune(",，、;；", r) }))
				if err := (channels.Collaboration{Routes: next}).ValidateRoutes(); err != nil {
					st.chRouteError = t("名称或标识已存在，请更换名称", "Name or key already used")
					return
				}
				saveRoutes(next)
				st.chRouteAddOpen = false
			}
			ui.Column().Key("ch-route-form").Style(s.Width(s.Fill), s.Gap(7), s.Padding(11), s.Background(p.DrawerWell), s.BorderWidth(1), s.BorderColor(p.Hairline), s.Radius(9)).Children(func() {
				ui.TextInput(bindUI(&st.chRouteAddName)).Placeholder(t("任务名称，如数据分析", "Task name, e.g. Data analysis")).Style(s.Width(s.Fill)).Label(t("任务名称", "Task name"))
				ui.TextInput(bindUI(&st.chRouteDescription)).Placeholder(t("描述工作范围（可选）", "Optional description")).Style(s.Width(s.Fill)).Label(t("任务描述", "Task description"))
				ui.TextInput(bindUI(&st.chRouteKeywords)).Placeholder(t("关键词，用逗号分隔", "Comma-separated keywords")).Style(s.Width(s.Fill)).Label(t("匹配关键词", "Keywords"))
				ui.Text(t("未点名时按命中关键词数分派，并列或无匹配时交给主理人。", "Without mentions, most keyword matches wins. Ties and misses go to the lead.")).Style(s.FontSize(10.5), s.Width(s.Fill), s.TextColor(p.Muted))
				if st.chRouteError != "" {
					ui.Text(st.chRouteError).Style(s.FontSize(11), s.TextColor(p.Red), s.Width(s.Fill))
				}
				ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Justify(s.End)).Children(func() {
					ui.Button(t("取消", "Cancel")).Style(s.Height(26)).OnClick(func() {
						st.chRouteAddOpen = false
					})
					ui.PrimaryButton(t("保存类型", "Save type")).Style(s.Height(26)).OnClick(func() {
						commitRoute()
					})
				})
			})
		}

		if len(routes) == 0 {
			ui.Row().Style(s.Width(s.Fill), s.Padding(12), s.Radius(9), s.Background(p.DrawerWell), s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Text(t("未设置固定分工，按职责自动分派", "No fixed routes; auto-routed by role")).Style(s.FontSize(11.5), s.TextColor(p.Muted), s.Grow(1))
				ui.Button(t("恢复默认", "Reset")).Style(s.Height(24), s.FontSize(11)).OnClick(func() {
					pref.Routes = nil
					pref.RoutesCustomized = false
					a.saveChannelQuickUpdate(ch)
				})
			})
			return
		}

		ui.Column().Style(s.Width(s.Fill), s.Gap(7)).Children(func() {
			for idx, route := range routes {
				i, r := idx, route
				role := channels.RoleKind(r.Key)
				builtin := role == channels.RoleDev || role == channels.RoleBuild || role == channels.RoleDebug
				auto := t("自动匹配", "Automatic")
				value := auto
				if m, ok := resolved.RouteTask(r); ok {
					value = "@" + m.Label()
					if m.ID != r.MemberID {
						value = t("自动 · ", "Auto · ") + value
					}
				}
				if r.MemberID != "" {
					m, ok := ch.MemberByID(r.MemberID)
					if !ok || !m.Enabled || (builtin && !ch.SupportsDuty(m, role)) {
						value = t("不可用，自动匹配", "Unavailable · auto")
					}
				}
				ui.Row().Key(fmt.Sprintf("ch-route-row:%d:%s", i, r.Name)).Style(s.Width(s.Fill), s.Padding(9, 11), s.Radius(9), s.Background(p.DrawerWell), s.BorderWidth(1), s.BorderColor(p.Hairline), s.Align(s.Center), s.Gap(8)).Children(func() {
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
						ui.Text(r.Name).Style(s.FontSize(12.5), s.FontWeight(600), s.TextColor(p.Ink), s.SingleLine(true), s.Ellipsis("…")).Tooltip(r.Name)
						if len(r.Keywords) > 0 {
							ui.Row().Style(s.Wrap(true), s.Gap(4), s.Align(s.Center)).Tooltip(strings.Join(r.Keywords, ", ")).Children(func() {
								shown := min(len(r.Keywords), 3)
								for _, kw := range r.Keywords[:shown] {
									ui.Text(kw).Style(s.FontSize(10), s.TextColor(p.Muted), s.Padding(1, 6), s.Radius(4), s.Background(p.Surface), s.BorderWidth(1), s.BorderColor(p.Hairline), s.SingleLine(true))
								}
								if len(r.Keywords) > shown {
									ui.Textf("+%d", len(r.Keywords)-shown).Style(s.FontSize(10), s.TextColor(p.Faint), s.Padding(1, 5), s.Radius(4), s.Background(p.Surface))
								}
							})
						} else if strings.TrimSpace(r.Description) != "" {
							ui.Text(r.Description).Style(s.FontSize(11), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…")).Tooltip(r.Description)
						}
					})
					picker := ui.Row().Label(r.Name).Tooltip(value).Style(s.Height(26), s.Padding(0, 8), s.Gap(4), s.Radius(6), s.Background(p.Surface), s.BorderWidth(1), s.BorderColor(p.Hairline), s.Align(s.Center), s.NoShrink(true), s.MaxWidth(160))
					picker.Style(s.Hover(s.Background(p.Hover)))
					picker.Children(func() {
						ui.Text(value).Style(s.FontSize(11.5), s.TextColor(p.Ink), s.SingleLine(true), s.Ellipsis("…"))
						ui.Icon(Chrome("chevron-down")).Style(s.Width(12), s.Height(12), s.TextColor(p.Muted), s.NoShrink(true))
					})
					picker.PopoverMenuButton(func(menu *ui.Menu) {
						menu.Item(auto).Checked(r.MemberID == "").OnClick(func() {
							next := append([]channels.TaskRoute(nil), routes...)
							next[i].MemberID = ""
							saveRoutes(next)
						})
						for _, m := range ch.Members {
							if !m.Enabled || (builtin && !ch.SupportsDuty(m, role)) {
								continue
							}
							mem := m
							menu.Item("@" + mem.Label()).Checked(r.MemberID == mem.ID).OnClick(func() {
								next := append([]channels.TaskRoute(nil), routes...)
								next[i].MemberID = mem.ID
								saveRoutes(next)
							})
						}
					})
					edit := ui.ButtonBase().Key(fmt.Sprintf("ch-route-edit:%d", i)).Style(s.Width(24), s.Height(24), s.Align(s.Center), s.Justify(s.Center), s.Radius(5), s.NoShrink(true)).Label(t("编辑任务类型 ", "Edit task type ") + r.Name).Tooltip(t("编辑名称、描述和关键词", "Edit name, description and keywords"))
					edit.Style(s.Hover(s.Background(p.Hover)))
					edit.Children(func() {
						ui.Icon(Chrome("pencil")).Style(s.Width(12), s.Height(12), s.TextColor(p.Muted))
					})
					edit.OnClick(func() {
						st.chRouteEditing = i + 1
						st.chRouteAddOpen = true
						st.chRouteAddName = r.Name
						st.chRouteKeywords = strings.Join(r.Keywords, ", ")
						st.chRouteDescription = r.Description
						st.chRouteError = ""
					})
					rmBtn := ui.ButtonBase().Key(fmt.Sprintf("ch-route-rm:%d", i)).Style(s.Width(24), s.Height(24), s.Radius(5), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
						Label(t("移除任务类型 ", "Remove task type ") + r.Name).Tooltip(t("移除", "Remove"))
					rmBtn.Style(s.Hover(s.Background(p.Hover)))
					rmBtn.Children(func() {
						ui.Icon(Chrome("x")).Style(s.Width(11), s.Height(11), s.TextColor(p.Faint))
					})
					rmBtn.OnClick(func() {
						st.chRouteAddOpen = false
						next := append([]channels.TaskRoute(nil), routes[:i]...)
						next = append(next, routes[i+1:]...)
						saveRoutes(next)
					})
				})
			}
		})
	})
}

func (a *App) channelSettingsSharingTab(st *channelsState, modalW float32) {
	p := a.palette
	channelRegion(a, func() uint64 { return st.revision }, func() {
		ch, ok := a.channelSettingsTarget(st)
		if !ok {
			return
		}
		pref := &ch.Collaboration
		toggleRow := func(key, label string, disabled *bool) {
			enabled := !*disabled
			ui.Row().Key("ch-set-sw:"+key).Style(s.Height(28), s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Text(label).Style(s.FontSize(12), s.TextColor(p.Ink), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
				a.switchControl(&enabled).Label(t("切换", "Toggle ") + label).OnChange(func() {
					*disabled = !enabled
					a.saveChannelQuickUpdate(ch)
				})
			})
		}
		cols := 2
		if modalW < 480 {
			cols = 1
		}
		ui.Box().Style(s.Width(s.Fill), s.Columns(styleRepeatOrSingle(cols)), s.Gap(12)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(12, 14), s.Radius(10), s.Gap(8), s.Background(p.DrawerWell), s.BorderWidth(1), s.BorderColor(p.Hairline)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
					ui.Text(t("数据共享", "Data sharing")).Style(s.FontSize(12.5), s.FontWeight(600), s.TextColor(p.Ink), s.NoShrink(true))
					ui.Text(t("关闭后下轮重建会话", "New session on restriction")).Style(s.FontSize(10), s.TextColor(p.Muted), s.Grow(1), s.MinWidth(0), s.TextAlign(s.End), s.SingleLine(true), s.Ellipsis("…")).
						Tooltip(t("本地记录保留，已发送内容无法撤回。关闭后会在下一轮重新建立成员会话。", "Stored records remain. Delivered content cannot be recalled. Restrictions start a fresh session next turn."))
				})
				ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(p.Hairline))
				toggleRow("chat", t("共享聊天记录", "Shared chat history"), &pref.DisableSharedChat)
				toggleRow("workspace", t("共享工作区", "Shared workspace"), &pref.DisableSharedWorkspace)
				toggleRow("files", t("共享文件", "Shared files"), &pref.DisableSharedFiles)
			})
			ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(12, 14), s.Radius(10), s.Gap(8), s.Background(p.DrawerWell), s.BorderWidth(1), s.BorderColor(p.Hairline)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
					ui.Text(t("协作行为", "Behavior")).Style(s.FontSize(12.5), s.FontWeight(600), s.TextColor(p.Ink), s.NoShrink(true))
					ui.Text(t("实时生效", "Immediate")).Style(s.FontSize(10), s.TextColor(p.Muted), s.Grow(1), s.TextAlign(s.End))
				})
				ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(p.Hairline))
				toggleRow("dup", t("重复工作检测", "Duplicate detection"), &pref.DisableDuplicateDetect)
				toggleRow("inc", t("增量汇报", "Incremental reporting"), &pref.DisableIncrementalReport)
				toggleRow("pause", t("等待决策暂停", "Pause on decisions"), &pref.DisableDecisionPause)
			})
		})
	})
}

func (a *App) channelSettingsIntegrationsTab(st *channelsState) {
	p := a.palette
	ch, ok := a.channelSettingsTarget(st)
	if !ok {
		return
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(7)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
			ui.Icon(Chrome("bell")).Style(s.Width(14), s.Height(14), s.TextColor(p.Muted), s.NoShrink(true))
			ui.Text(t("飞书同步", "Feishu sync")).Style(s.FontSize(13), s.FontWeight(600), s.TextColor(p.Ink), s.Grow(1))
			ui.Text(a.feishuChannelSummary(ch.ID)).Style(s.FontSize(11), s.TextColor(p.Muted))
		})
		a.channelFeishuSettings(ch)
	})
	channelRegion(a, func() uint64 { return st.revision }, func() {
		cur, ok := a.channelSettingsTarget(st)
		if !ok {
			return
		}
		ui.Column().Style(s.Width(s.Fill), s.Gap(7)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
				ui.Icon(Chrome("shield-check")).Style(s.Width(14), s.Height(14), s.TextColor(p.Muted), s.NoShrink(true))
				ui.Text(t("执行规则", "Execution rules")).Style(s.FontSize(13), s.FontWeight(600), s.TextColor(p.Ink), s.Grow(1))
				ui.Textf(t("%d 条", "%d rules"), len(cur.Policies)).Style(s.FontSize(11), s.TextColor(p.Muted))
			})
			a.channelPoliciesSection(cur)
		})
	})
}

func styleRepeatOrSingle(cols int) s.TrackList {
	return s.Repeat(cols, s.Fr(1))
}
