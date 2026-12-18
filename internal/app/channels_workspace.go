package app

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/channels"
)

func (a *App) loadTopicWork(id string) {
	w, err := a.channels.store.Workspace(id)
	if err != nil {
		a.err = err.Error()
		return
	}
	a.channels.dock.work = w
	files, err := a.channels.store.Artifacts(id, false)
	if err != nil {
		a.err = err.Error()
		return
	}
	a.channels.dock.artifacts = files
	a.notifyChannelsUI()
}

func workLabel(v string) string {
	labels := map[string]string{
		"成员不可用": "Member unavailable",
		"事实":    "Fact",
		"证据":    "Evidence",
		"待决":    "Decision",
		"已处理":   "Handled",
		"假设":    "Hypothesis",
		"排除":    "Ruled out",
		"已撤销":   "Superseded",
		"完成":    "Complete",
		"结论":    "Conclusion",
		"阻塞":    "Blocked",
		"暂停":    "Paused",
		"重复":    "Duplicate",
		"上限":    "Hop limit",
		"只读":    "Read-only",
		"策略":    "Stop policy",
	}
	if s, ok := labels[v]; ok {
		return t(v, s)
	}
	return v
}

func workKindColor(kind string, p Palette) style.Color {
	switch kind {
	case "结论", "完成":
		return p.Green
	case "事实", "证据":
		return p.Brand
	case "待决", "阻塞", "暂停", "上限":
		return p.Amber
	case "排除", "成员不可用":
		return p.Red
	default:
		return p.Muted
	}
}

func formatArtifactSize(n int) string {
	switch {
	case n >= 1024*1024:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	case n >= 1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	default:
		return fmt.Sprintf("%d B", n)
	}
}

// workCardSurface applies tactile elevation (lifted surface, hairline edge,
// soft shadow in light mode; rim highlight + deep shadow in dark mode).
func (a *App) workCardSurface(el ui.Element, radius float32) ui.Element {
	p := a.palette
	if p.Dark {
		return el.Style(style.Radius(radius), style.Background(p.DrawerSelected), style.BorderWidth(1), style.BorderColor(p.DrawerSelectedEdge), style.Shadow(style.BoxShadow{X: 0, Y: 1, Blur: 0, Spread: 0, Color: hexa(0xFFFFFF, 0.04), Inset: true}, style.BoxShadow{X: 0, Y: 2, Blur: 6, Spread: 0, Color: hexa(0x000000, 0.24)}))
	}
	return el.Style(style.Radius(radius), style.Background(p.Surface), style.BorderWidth(1), style.BorderColor(p.CardEdge), style.Shadow(style.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.CardShadow}, style.BoxShadow{X: 0, Y: 2, Blur: 6, Spread: 0, Color: hexa(0x181B22, 0.03)}))
}

// workGhostAction renders a quiet inline action that stays subtle at rest
// and reveals a soft hover pill so cards stay uncluttered.
func (a *App) workGhostAction(key, icon, label, tooltip string, accent bool, onClick func()) {
	p := a.palette
	btn := ui.ButtonBase().Key(key).Style(style.Height(22), style.Padding(0, 6), style.Radius(6), style.NoShrink(true)).Label(label)
	if tooltip != "" {
		btn.Tooltip(tooltip)
	}

	fg := p.Muted
	if accent {
		fg = p.Brand
		btn.Style(style.Background(hexaAlpha(p.Brand, 0.10)))
		btn.Style(style.Hover(style.Background(hexaAlpha(p.Brand, 0.18))))
	} else {
		btn.Style(style.Hover(style.Background(p.Hover)))
	}
	btn.Children(func() {
		ui.Row().Style(style.Align(style.Center), style.Gap(4)).Children(func() {
			if icon != "" {
				if svg := Chrome(icon); svg != nil {
					ui.Icon(svg).Style(style.Width(11), style.Height(11), style.TextColor(fg), style.NoShrink(true))
				}
			}
			ui.Text(label).Style(style.FontSize(metaFont), style.FontWeight(500), style.TextColor(fg), style.SingleLine(true))
		})
	})
	btn.OnClick(func() {
		onClick()
	})
}

func (a *App) workKindBadge(text string, tint style.Color) {
	ui.Row().Style(style.Height(19), style.Padding(0, 7), style.Radius(5), style.NoShrink(true), style.Align(style.Center), style.Gap(4), style.Background(hexaAlpha(tint, 0.11))).Children(func() {
		ui.Box().Style(style.Width(5), style.Height(5), style.Radius(3), style.NoShrink(true), style.Background(tint))
		ui.Text(text).Style(style.FontSize(badgeFont), style.FontWeight(600), style.TextColor(tint), style.SingleLine(true))
	})
}

func (a *App) workRefTag(ref string) {
	p := a.palette
	ui.Row().Style(style.Height(18), style.Padding(0, 5), style.Radius(4), style.NoShrink(true), style.Align(style.Center), style.Background(p.Chip)).Children(func() {
		ui.Text(ref).Style(style.Font(homeMonoFont), style.FontSize(10), style.TextColor(p.Muted), style.SingleLine(true))
	})
}

func workspaceTurnCount(w channels.Workspace) int {
	turns := 0
	for _, r := range w.Turns {
		if r.Action == "" {
			turns++
		}
	}
	return turns
}

func workspacePendingNotes(w channels.Workspace) []channels.Note {
	var pending []channels.Note
	for i := len(w.Notes) - 1; i >= 0; i-- {
		n := w.Notes[i]
		if n.Kind == "待决" || n.Kind == "阻塞" {
			pending = append(pending, n)
		}
	}
	return pending
}

// channelWorkspaceTabs mirrors memberModalTabs so the workspace switcher uses
// the same icon + label + brand underline rhythm as the member editor.
func (a *App) channelWorkspaceTabs() {
	st := &a.channels.dock
	p := a.palette
	turns := workspaceTurnCount(st.work)
	pendingCount := len(workspacePendingNotes(st.work))
	ui.Row().Key("work-tabs").Style(style.Width(style.Fill), style.NoShrink(true), style.Gap(18), style.Padding(0, 14)).Children(func() {
		tabs := []struct {
			icon, label string
			count       int
			showCount   bool
			alertDot    bool
		}{
			{"sparkles", t("概览", "Overview"), 0, false, pendingCount > 0},
			{"folder", t("文件", "Files"), len(st.artifacts), len(st.artifacts) > 0, false},
			{"list", t("历史", "History"), turns, turns > 0, false},
		}
		for i, item := range tabs {
			idx := i
			label := item.label
			active := st.workTab == idx
			aria := label
			if item.showCount {
				aria = fmt.Sprintf("%s %d", label, item.count)
			}
			tab := ui.Column().Key(fmt.Sprintf("work-tab:%d", idx)).Label(aria).Style(style.MinWidth(0), style.Height(38))
			color := p.Muted
			if active {
				color = p.Ink
			}
			tab.Children(func() {
				ui.Row().Style(style.Height(36), style.Align(style.Center), style.Gap(5)).Children(func() {
					ui.Icon(Chrome(item.icon)).Style(style.Width(14), style.Height(14), style.TextColor(color), style.NoShrink(true))
					ui.Text(label).Style(style.FontSize(12), style.FontWeight(600), style.TextColor(color), style.SingleLine(true))
					if item.alertDot {
						ui.Box().Style(style.Width(6), style.Height(6), style.Radius(3), style.NoShrink(true), style.Background(p.Amber))
					}
					if item.showCount {
						ui.Text(fmt.Sprint(item.count)).Style(style.FontSize(11), style.TextColor(p.Muted), style.SingleLine(true))
					}
				})
				if active {
					ui.Box().Style(style.Width(style.Fill), style.Height(2), style.Radius(1), style.Background(p.Brand))
				}
			})
			tab.OnClick(func() {
				if !active {
					st.workTab = idx
				}
			})
		}
	})
}

func (a *App) channelWorkspace(top channels.Topic) {
	st := &a.channels.dock
	w := st.work
	pending := workspacePendingNotes(w)
	turns := workspaceTurnCount(w)

	switch st.workTab {
	case 1:
		a.channelWorkspaceFiles(top)
	case 2:
		a.channelWorkspaceHistory(top, turns)
	default:
		a.channelWorkspaceOverview(top, pending)
	}
}

func (a *App) workAuthorAvatar(memberID, author string) {
	p := a.palette
	if ch, ok := a.activeChannel(); ok {
		if m, found := ch.MemberByID(memberID); found {
			a.memberAgentAvatar(m.AgentKind, 20, m.Enabled)
			return
		}
	}
	initial := "?"
	if r := []rune(strings.TrimSpace(author)); len(r) > 0 {
		initial = strings.ToUpper(string(r[0]))
	}
	ui.Box().Style(style.Width(20), style.Height(20), style.Radius(6), style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center), style.Background(hexaAlpha(p.Brand, 0.12))).Children(func() {
		ui.Text(initial).Style(style.FontSize(10), style.FontWeight(700), style.TextColor(p.Brand))
	})
}

func (a *App) channelWorkspaceOverview(top channels.Topic, pending []channels.Note) {
	c := ui.Current()
	st := &a.channels.dock
	w := st.work
	p := a.palette

	// 1. Attention tray: unresolved decisions / blockers surfaced at the very top.
	if len(pending) > 0 {
		ui.Column().Key("work-pending").Style(style.Width(style.Fill), style.Gap(7)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
				ui.Box().Style(style.Width(6), style.Height(6), style.Radius(3), style.NoShrink(true), style.Background(p.Amber))
				ui.Text(t("待你处理", "Needs attention")).Style(style.FontSize(sectionTitleFont), style.FontWeight(600), style.TextColor(p.Ink))
				ui.Row().Style(style.Height(18), style.Padding(0, 6), style.Radius(9), style.Align(style.Center), style.Background(hexaAlpha(p.Amber, 0.14))).Children(func() {
					ui.Text(fmt.Sprint(len(pending))).Style(style.FontSize(badgeFont), style.FontWeight(600), style.TextColor(p.Amber))
				})
			})
			ui.Column().Style(style.Width(style.Fill), style.Padding(6), style.Radius(12), style.Gap(6), style.Background(hexaAlpha(p.Amber, 0.08)), style.BorderWidth(1), style.BorderColor(hexaAlpha(p.Amber, 0.22))).Children(func() {
				for i, n := range pending {
					note := n
					a.workCardSurface(ui.Row().Key(fmt.Sprintf("pending-item:%d:%d", note.Source, i)).Style(style.Width(style.Fill), style.Padding(10, 11), style.Gap(9)), 9).Children(func() {
						ui.Box().Style(style.Width(3), style.Height(style.Fill), style.Radius(2), style.NoShrink(true), style.Background(p.Amber))
						ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(6)).Children(func() {
							ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
								a.workKindBadge(workLabel(note.Kind), p.Amber)
								a.workRefTag(fmt.Sprintf("#%d", note.Source))
								ui.Box().Style(style.Grow(1))
								a.workGhostAction(fmt.Sprintf("p-cite:%d:%d", note.Source, i), "", t("引用", "Cite"), "", false, func() {
									draft := a.channels.draftPtr(top.ID)
									*draft += fmt.Sprintf(" #%d ", note.Source)
									a.channels.refocus = true
								})
								a.workGhostAction(fmt.Sprintf("p-close:%d:%d", note.Source, i), "check", t("已处理", "Done"),
									t("仅标记已处理，不会授权或启动任务", "Marks handled without authorizing work"), true, func() {
										if err := a.channels.store.CloseNote(top.ID, note); err != nil {
											a.err = err.Error()
										} else {
											a.loadTopicWork(top.ID)
										}
									})
							})
							ui.Text(note.Text).Style(style.Width(style.Fill), style.FontSize(actionFont), style.TextColor(p.Ink), style.MaxLines(4)).Tooltip(note.Text)
						})
					})
				}
			})
		})
	}

	// 2. Current round digest: clean section header + recessed tray + elevated member cards.
	digestRows := w.Digest()
	var digestLines []string
	for _, r := range digestRows {
		digestLines = append(digestLines, fmt.Sprintf("%s · #%d  %s", r.Author, r.ID, r.Summary))
	}
	ui.Column().Key("work-digest").Style(style.Width(style.Fill), style.Gap(7)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
			ui.Text(t("本轮结论", "Current digest")).Style(style.FontSize(sectionTitleFont), style.FontWeight(600), style.TextColor(p.Ink), style.Grow(1))
			if w.Running > 0 {
				a.workKindBadge(fmt.Sprintf(t("%d 执行中", "%d running"), w.Running), p.Brand)
			}
			if len(digestLines) > 0 {
				a.workGhostAction("copy-digest", "copy", t("复制汇总", "Copy"), "", false, func() {
					c.WriteClipboard(strings.Join(digestLines, "\n\n"))
				})
			}
		})
		ui.Column().Style(style.Width(style.Fill), style.Padding(6), style.Radius(12), style.Gap(6), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.CardEdge)).Children(func() {
			if len(digestRows) == 0 {
				ui.Text(t("暂无已完成的回复", "No completed replies yet")).Style(style.FontSize(metaFont), style.TextColor(p.Muted), style.Padding(6, 6))
			} else {
				for i, r := range digestRows {
					a.workCardSurface(ui.Column().Key(fmt.Sprintf("digest:%d:%d", r.ID, i)).Style(style.Width(style.Fill), style.Padding(10, 11), style.Gap(6)), 9).Children(func() {
						ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(7)).Children(func() {
							a.workAuthorAvatar(r.Member, r.Author)
							ui.Text(r.Author).Style(style.FontSize(listItemFont), style.FontWeight(600), style.TextColor(p.Ink), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
							a.workRefTag(fmt.Sprintf("#%d", r.ID))
						})
						ui.Text(r.Summary).Style(style.Width(style.Fill), style.FontSize(actionFont), style.TextColor(p.Ink), style.MaxLines(4)).Tooltip(r.Summary)
					})
				}
			}
		})
	})

	// 3. Shared notes: segmented filter strip + elevated cards with clean left accent bar.
	ui.Column().Key("work-notes").Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
			ui.Text(t("共享记录", "Shared notes")).Style(style.FontSize(sectionTitleFont), style.FontWeight(600), style.TextColor(p.Ink))
			ui.Row().Style(style.Height(18), style.Padding(0, 6), style.Radius(9), style.Align(style.Center), style.Background(p.Chip)).Children(func() {
				ui.Text(fmt.Sprint(len(w.Notes))).Style(style.FontSize(badgeFont), style.FontWeight(600), style.TextColor(p.Muted))
			})
			ui.Box().Style(style.Grow(1))
		})
		if len(w.Notes) == 0 {
			ui.Column().Style(style.Width(style.Fill), style.Padding(12), style.Radius(11), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.CardEdge)).Children(func() {
				ui.Text(t("成员沉淀的结论、事实、证据和待决事项会按类别展示在这里。", "Conclusions, facts, evidence and decisions from members appear here.")).
					Style(style.Width(style.Fill), style.FontSize(metaFont), style.TextColor(p.Muted))
			})
		} else {
			// Segmented filter control matching native macOS craft.
			ui.Row().Key("work-note-filters").Style(style.Width(style.Fill), style.Padding(3), style.Radius(9), style.Gap(2), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.CardEdge)).Children(func() {
				filters := []struct {
					id    string
					label string
				}{
					{"", t("全部", "All")},
					{"conclusion", t("结论", "Done")},
					{"fact", t("事实与证据", "Facts")},
					{"pending", t("待决", "Pending")},
				}
				for _, f := range filters {
					active := st.workNoteFilter == f.id
					seg := ui.ButtonBase().Key("nf:"+f.id).Style(style.Height(24), style.Grow(1), style.MinWidth(0), style.Padding(0, 6), style.Radius(6), style.Align(style.Center), style.Justify(style.Center)).Label(f.label)
					if active {
						if p.Dark {
							seg.Style(style.Background(p.DrawerSelected), style.BorderWidth(1), style.BorderColor(p.DrawerSelectedEdge))
						} else {
							seg.Style(style.Background(p.Surface), style.Shadow(style.BoxShadow{X: 0, Y: 1, Blur: 2, Spread: 0, Color: p.CardShadow}))
						}
					} else {
						seg.Style(style.Hover(style.Background(p.Hover)))
					}
					seg.Children(func() {
						fg := p.Muted
						weight := 500
						if active {
							fg = p.Ink
							weight = 600
						}
						ui.Row().Style(style.Align(style.Center), style.Gap(4)).Children(func() {
							ui.Text(f.label).Style(style.FontSize(metaFont), style.FontWeight(style.Weight(weight)), style.TextColor(fg), style.SingleLine(true), style.Ellipsis("…"))
							if f.id == "pending" && len(pending) > 0 {
								ui.Box().Style(style.Width(5), style.Height(5), style.Radius(3), style.NoShrink(true), style.Background(p.Amber))
							}
						})
					})
					seg.OnClick(func() {
						st.workNoteFilter = f.id
						st.workNotesAll = false
					})
				}
			})

			var filtered []channels.Note
			for i := len(w.Notes) - 1; i >= 0; i-- {
				n := w.Notes[i]
				switch st.workNoteFilter {
				case "conclusion":
					if n.Kind != "结论" && n.Kind != "完成" {
						continue
					}
				case "fact":
					if n.Kind != "事实" && n.Kind != "证据" {
						continue
					}
				case "pending":
					if n.Kind != "待决" && n.Kind != "阻塞" {
						continue
					}
				}
				filtered = append(filtered, n)
			}

			if len(filtered) == 0 {
				ui.Column().Style(style.Width(style.Fill), style.Padding(12), style.Radius(10), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.CardEdge), style.Align(style.Center)).Children(func() {
					ui.Text(t("当前筛选下暂无记录", "No notes match this filter")).Style(style.FontSize(metaFont), style.TextColor(p.Muted))
				})
			} else {
				const initialNoteLimit = 6
				limit := len(filtered)
				if !st.workNotesAll && limit > initialNoteLimit {
					limit = initialNoteLimit
				}
				ui.Column().Style(style.Width(style.Fill), style.Padding(6), style.Radius(12), style.Gap(6), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.CardEdge)).Children(func() {
					for i := 0; i < limit; i++ {
						n := filtered[i]
						tint := workKindColor(n.Kind, p)
						dimmed := n.Kind == "已撤销" || n.Kind == "已处理"
						a.workCardSurface(ui.Row().Key(fmt.Sprintf("work-note:%d:%d", n.Source, i)).Style(style.Width(style.Fill), style.Padding(10, 11), style.Gap(9)), 9).Children(func() {
							ui.Box().Style(style.Width(3), style.Height(style.Fill), style.Radius(2), style.NoShrink(true), style.Background(hexaAlpha(tint, 0.78)))
							ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(6)).Children(func() {
								ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
									a.workKindBadge(workLabel(n.Kind), tint)
									a.workRefTag(fmt.Sprintf("#%d", n.Source))
									ui.Box().Style(style.Grow(1))
									a.workGhostAction(fmt.Sprintf("n-cite:%d:%d", n.Source, i), "", t("引用", "Cite"), "", false, func() {
										draft := a.channels.draftPtr(top.ID)
										*draft += fmt.Sprintf(" #%d ", n.Source)
										a.channels.refocus = true
									})
									if n.Kind == "待决" || n.Kind == "阻塞" {
										a.workGhostAction(fmt.Sprintf("n-close:%d:%d", n.Source, i), "check", t("标为已处理", "Handled"),
											t("不会授权或启动任务", "Does not authorize or start work"), true, func() {
												if err := a.channels.store.CloseNote(top.ID, n); err != nil {
													a.err = err.Error()
												} else {
													a.loadTopicWork(top.ID)
												}
											})
									}
								})
								textColor := p.Ink
								if dimmed {
									textColor = p.Muted
								}
								ui.Text(n.Text).Style(style.Width(style.Fill), style.FontSize(actionFont), style.TextColor(textColor), style.MaxLines(4)).Tooltip(n.Text)
							})
						})
					}
				})
				if len(filtered) > initialNoteLimit {
					moreLabel := fmt.Sprintf(t("展开剩余 %d 条记录", "Show %d more notes"), len(filtered)-initialNoteLimit)
					if st.workNotesAll {
						moreLabel = t("收起记录", "Show fewer notes")
					}
					moreBtn := ui.ButtonBase().Key("work-notes-more").Style(style.Width(style.Fill), style.Height(30), style.Radius(9), style.Align(style.Center), style.Justify(style.Center), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.CardEdge)).Label(moreLabel)
					moreBtn.Style(style.Hover(style.Background(p.Hover)))
					moreBtn.Children(func() {
						ui.Text(moreLabel).Style(style.FontSize(metaFont), style.FontWeight(500), style.TextColor(p.Muted))
					})
					moreBtn.OnClick(func() {
						st.workNotesAll = !st.workNotesAll
					})
				}
			}
		}
	})

	// 4. Collapsible topic goal & collaboration summary at the bottom.
	ui.Column().Key("work-goal-card").Style(style.Width(style.Fill), style.Padding(10, 11), style.Radius(11), style.Gap(6), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.CardEdge)).Children(func() {
		modeText := ""
		if ch, ok := a.activeChannel(); ok {
			modeText = channelModeLabel(ch.RelayMode(w.Mode))
		}
		hdr := ui.Row().Key("work-goal-toggle").Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).
			Label(t("话题目标与协作", "Topic goal and mode"))
		hdr.Children(func() {
			ui.Text(t("话题目标", "Topic goal")).Style(style.FontSize(listItemFont), style.FontWeight(600), style.TextColor(p.Ink), style.Grow(1))
			if modeText != "" {
				ui.Row().Style(style.Height(18), style.Padding(0, 6), style.Radius(5), style.Align(style.Center), style.Background(p.Chip)).Children(func() {
					ui.Text(modeText).Style(style.FontSize(badgeFont), style.TextColor(p.Muted))
				})
			}
			chev := "chevron-right"
			if st.workGoalOpen {
				chev = "chevron-down"
			}
			ui.Icon(Chrome(chev)).Style(style.Width(12), style.Height(12), style.TextColor(p.Muted), style.NoShrink(true))
		})
		hdr.OnClick(func() {
			st.workGoalOpen = !st.workGoalOpen
		})
		if !st.workGoalOpen {
			if w.GoalID > 0 {
				ui.Textf("#%d  %s", w.GoalID, w.Goal).Style(style.Width(style.Fill), style.FontSize(metaFont), style.TextColor(p.Muted), style.MaxLines(2)).Tooltip(w.Goal)
			}
		} else {
			if w.GoalID > 0 {
				a.workCardSurface(ui.Column().Style(style.Width(style.Fill), style.Padding(9, 10), style.Gap(4)), 8).Children(func() {
					ui.Textf("#%d  %s", w.GoalID, w.Goal).Style(style.Width(style.Fill), style.FontSize(actionFont), style.TextColor(p.Ink), style.MaxLines(6)).Tooltip(w.Goal)
					if w.LatestID != w.GoalID {
						ui.Textf(t("最新指示 #%d  %s", "Latest #%d  %s"), w.LatestID, w.Latest).
							Style(style.Width(style.Fill), style.FontSize(metaFont), style.TextColor(p.Muted), style.MaxLines(4)).Tooltip(w.Latest)
					}
				})
			}
			if w.Mode != "normal" {
				ui.Text(t("此话题保留了此前单独设置的接力限制。", "This topic has a previous relay restriction.")).
					Style(style.Width(style.Fill), style.FontSize(metaFont), style.TextColor(p.Amber))
				ui.Button(t("恢复频道设置", "Use channel settings")).Style(style.Height(26), style.FontSize(metaFont)).OnClick(func() {
					if err := a.channels.store.SetStopMode(top.ID, "normal"); err != nil {
						a.err = err.Error()
					} else {
						a.loadTopicWork(top.ID)
					}
				})
			}
		}
	})
}

func (a *App) channelWorkspaceFiles(top channels.Topic) {
	c := ui.Current()
	st := &a.channels.dock
	p := a.palette
	ch, ok := a.activeChannel()
	enabled := ok && ch.Collaboration.SharedFilesEnabled()
	ui.Column().Key("work-files").Style(style.Width(style.Fill), style.Gap(9)).Children(func() {
		if !enabled {
			ui.Text(t("频道已关闭文件共享。已存文件仍可由你另存为。", "Sharing is off. You can still save existing files.")).Style(style.Width(style.Fill), style.FontSize(metaFont), style.TextColor(p.Muted))
		}
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
			ui.Text(t("共享文件与补丁", "Shared files and patches")).Style(style.FontSize(sectionTitleFont), style.FontWeight(600), style.TextColor(p.Ink), style.Grow(1))
			if enabled && top.Status != channels.TopicResolved {
				ui.PrimaryButton(t("共享文件…", "Share file…")).Style(style.Height(26), style.FontSize(metaFont)).OnClick(func() {
					a.pickTopicArtifact(top.ID)
				})
			}
		})
		if len(st.artifacts) == 0 && !enabled {
			return
		}
		if len(st.artifacts) == 0 {
			ui.Column().Style(style.Width(style.Fill), style.Padding(16, 14), style.Radius(12), style.Gap(5), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.CardEdge)).Children(func() {
				ui.Text(t("还没有共享文件", "No shared files yet")).Style(style.FontSize(listItemFont), style.FontWeight(600), style.TextColor(p.Ink))
				ui.Text(t("仅本话题成员可通过 MCP 读取。每个文件最多 16 MiB，同名更新保留历史版本。", "Available via MCP to this topic. Up to 16 MiB per file. Reusing a name preserves previous versions.")).
					Style(style.Width(style.Fill), style.FontSize(metaFont), style.TextColor(p.Muted))
			})
			return
		}
		ui.Column().Style(style.Width(style.Fill), style.Padding(6), style.Radius(12), style.Gap(6), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.CardEdge)).Children(func() {
			for _, f := range st.artifacts {
				file := f
				ref := fmt.Sprintf("E%d v%d", file.ID, file.Version)
				pillText := t("文件", "File")
				pillTint := p.Brand
				if file.Kind == "patch" {
					pillText = t("补丁", "Patch")
					pillTint = p.Amber
				}
				a.workCardSurface(ui.Column().Key(fmt.Sprintf("artifact:%d", file.Message)).Style(style.Width(style.Fill), style.Padding(10, 11), style.Gap(6)), 9).Children(func() {
					ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
						a.workKindBadge(pillText, pillTint)
						ui.Text(file.Name).Style(style.FontSize(listItemFont), style.FontWeight(600), style.TextColor(p.Ink), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…")).Tooltip(file.Name)
					})
					ui.Textf("%s · %s · %s", ref, file.Author, formatArtifactSize(file.Size)).
						Style(style.FontSize(metaFont), style.TextColor(p.Muted))
					ui.Row().Style(style.Width(style.Fill), style.Wrap(true), style.Gap(4)).Children(func() {
						if enabled {
							a.workGhostAction(fmt.Sprintf("art-cite:%d", file.Message), "", t("引用", "Cite"), "", true, func() {
								draft := a.channels.draftPtr(top.ID)
								*draft += fmt.Sprintf(" #%d (%s) ", file.Message, ref)
								a.channels.refocus = true
							})
						}
						a.workGhostAction(fmt.Sprintf("art-save:%d", file.Message), "", t("另存为", "Save as"), "", false, func() {
							a.saveTopicArtifact(top.ID, file)
						})
						a.workGhostAction(fmt.Sprintf("art-sha:%d", file.Message), "copy", "SHA-256", file.Digest, false, func() {
							c.WriteClipboard(file.Digest)
						})
					})
				})
			}
		})
		if !enabled {
			return
		}
		ui.Text(t("仅本话题成员可通过 MCP 读取，单文件上限 16 MiB。", "Accessible via MCP within this topic, up to 16 MiB per file.")).
			Style(style.Width(style.Fill), style.FontSize(metaFont), style.TextColor(p.Muted))
	})
}

func (a *App) channelWorkspaceHistory(top channels.Topic, turns int) {
	c := ui.Current()
	st := &a.channels.dock
	w := st.work
	p := a.palette

	// 1. Usage summary tray with elevated metric cards.
	ui.Column().Key("work-usage").Style(style.Width(style.Fill), style.Gap(7)).Children(func() {
		ui.Text(t("调用与用量", "Calls and usage")).Style(style.FontSize(sectionTitleFont), style.FontWeight(600), style.TextColor(p.Ink))
		ui.Column().Style(style.Width(style.Fill), style.Padding(8), style.Radius(12), style.Gap(8), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.CardEdge)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
				metric := func(val, label string) {
					a.workCardSurface(ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Padding(8, 6), style.Align(style.Center), style.Gap(2)), 8).Children(func() {
						ui.Text(val).Style(style.FontSize(14), style.FontWeight(700), style.TextColor(p.Ink), style.SingleLine(true))
						ui.Text(label).Style(style.FontSize(badgeFont), style.TextColor(p.Muted), style.SingleLine(true))
					})
				}
				metric(fmt.Sprint(turns), t("成员调用", "Turns"))
				metric(fmt.Sprint(w.Tools), t("工具调用", "Tools"))
				metric(fmt.Sprintf("%.1fs", float64(w.Millis)/1000), t("累计耗时", "Duration"))
			})
			if w.Reported > 0 {
				ui.Textf(t("上下文增长 %d Token（%d 次上报）", "Context growth %d tokens (%d reports)"), w.Tokens, w.Reported).
					Style(style.FontSize(metaFont), style.TextColor(p.Muted), style.Padding(0, 2))
			}
			var costs []string
			for currency, amount := range w.Costs {
				costs = append(costs, fmt.Sprintf("%.5f %s", amount, currency))
			}
			sort.Strings(costs)
			if len(costs) > 0 {
				ui.Text(t("已上报费用 · ", "Reported cost · ")+strings.Join(costs, " · ")).Style(style.FontSize(metaFont), style.TextColor(p.Ink), style.Padding(0, 2))
			}
		})
	})

	// 2. Topic history search card.
	ui.Column().Key("work-search").Style(style.Width(style.Fill), style.Gap(7)).Children(func() {
		ui.Text(t("查阅话题历史", "Search topic history")).Style(style.FontSize(sectionTitleFont), style.FontWeight(600), style.TextColor(p.Ink))
		ui.Column().Style(style.Width(style.Fill), style.Padding(8), style.Radius(12), style.Gap(7), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.CardEdge)).Children(func() {
			runSearch := func() {
				q := strings.TrimSpace(st.query)
				if q == "" {
					return
				}
				v, err := a.channels.store.Search(top.ID, q)
				if err != nil {
					a.err = err.Error()
				} else {
					if v == "" {
						v = t("没有匹配记录", "No matches")
					}
					st.result = v
				}
			}
			ui.Row().Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
				inp := ui.TextInput(bindUI(&st.query))
				inp.Placeholder(t("关键词或 #编号", "Keyword or #ID")).Style(style.Grow(1), style.MinWidth(0))
				inp.OnTextKey(func(k ui.TextKey) bool {
					if k.Key == ui.KeyEnter && k.Mods == 0 {
						runSearch()
						return true
					}
					return false
				})
				ui.Button(t("查找", "Search")).Style(style.Height(toolButtonSize)).OnClick(func() {
					runSearch()
				})
			})
			if st.result != "" {
				a.workCardSurface(ui.Column().Style(style.Width(style.Fill), style.Padding(9, 10), style.Gap(6)), 8).Children(func() {
					ui.Text(st.result).Style(style.Width(style.Fill), style.FontSize(actionFont), style.TextColor(p.Ink))
					a.workGhostAction("copy-search", "copy", t("复制结果", "Copy results"), "", false, func() {
						c.WriteClipboard(st.result)
					})
				})
			}
		})
	})

	// 3. Task history timeline cards.
	ui.Column().Key("work-turns").Style(style.Width(style.Fill), style.Gap(7)).Children(func() {
		ui.Text(t("任务记录", "Task history")).Style(style.FontSize(sectionTitleFont), style.FontWeight(600), style.TextColor(p.Ink))
		if len(w.Turns) == 0 {
			ui.Column().Style(style.Width(style.Fill), style.Padding(12), style.Radius(11), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.CardEdge)).Children(func() {
				ui.Text(t("暂无任务记录", "No task history yet")).Style(style.FontSize(metaFont), style.TextColor(p.Muted))
			})
			return
		}
		ui.Column().Style(style.Width(style.Fill), style.Padding(6), style.Radius(12), style.Gap(6), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.CardEdge)).Children(func() {
			for i := len(w.Turns) - 1; i >= 0; i-- {
				r := w.Turns[i]
				if r.Action != "" {
					if len(r.Requests) > 0 || r.Action == "task_update" || r.Action == "task_complete" || r.Action == "verify_report" {
						a.workCardSurface(ui.Column().Key(fmt.Sprintf("turn-act:%d:%d", r.ID, i)).Style(style.Width(style.Fill), style.Padding(9, 10), style.Gap(4)), 8).Children(func() {
							ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
								ui.Text(r.Author).Style(style.FontSize(listItemFont), style.FontWeight(600), style.TextColor(p.Ink))
								a.workRefTag(fmt.Sprintf("#%d", r.ID))
								ui.Box().Style(style.Grow(1))
							})
							ui.Text(r.Summary).Style(style.Width(style.Fill), style.FontSize(metaFont), style.TextColor(p.Muted), style.MaxLines(3)).Tooltip(r.Summary)
						})
					}
					continue
				}
				status := map[channels.MessageStatus]string{
					channels.MessageDone:      t("已回复", "Answered"),
					channels.MessageStreaming: t("执行中", "Running"),
					channels.MessageError:     t("失败", "Failed"),
					channels.MessageCancelled: t("取消", "Cancelled"),
				}[r.Status]
				statusTint := p.Muted
				switch r.Status {
				case channels.MessageDone:
					statusTint = p.Green
				case channels.MessageStreaming:
					statusTint = p.Brand
				case channels.MessageError:
					statusTint = p.Red
				}
				if r.Stop != "" {
					status = workLabel(r.Stop)
					statusTint = workKindColor(r.Stop, p)
				}
				if r.Skipped != "" {
					status += " · " + t("跳过", "Skipped ") + workLabel(r.Skipped)
				}
				a.workCardSurface(ui.Column().Key(fmt.Sprintf("turn:%d:%d", r.ID, i)).Style(style.Width(style.Fill), style.Padding(9, 10), style.Gap(5)), 8).Children(func() {
					ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
						a.workAuthorAvatar(r.Member, r.Author)
						ui.Text(r.Author).Style(style.FontSize(listItemFont), style.FontWeight(600), style.TextColor(p.Ink), style.SingleLine(true), style.Ellipsis("…"))
						a.workRefTag(fmt.Sprintf("#%d", r.ID))
						ui.Box().Style(style.Grow(1))
						a.workKindBadge(status, statusTint)
					})
					if r.Task != "" {
						ui.Textf("↩ #%d  %s", r.Trigger, r.Task).Style(style.Width(style.Fill), style.FontSize(metaFont), style.TextColor(p.Muted), style.MaxLines(2)).Tooltip(r.Task)
					}
					if r.Millis > 0 {
						ui.Textf(t("%.1f 秒 · 工具 %d", "%.1fs · %d tools"), float64(r.Millis)/1000, r.Tools).
							Style(style.FontSize(badgeFont), style.TextColor(p.Faint))
					}
				})
			}
		})
	})
}

func (a *App) pickTopicArtifact(topic string) {
	hub := a.channels.hub
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: a.win, Title: t("共享给本话题的成员", "Share with members of this topic"), ButtonLabel: t("共享", "Share")})
		if err == nil && len(paths) > 0 {
			var f *os.File
			f, err = os.Open(paths[0])
			if err == nil {
				defer f.Close()
				var data []byte
				data, err = io.ReadAll(io.LimitReader(f, channelmcp.MaxFile+1))
				if err == nil && len(data) > channelmcp.MaxFile {
					err = fmt.Errorf("%s", t("文件超过 16 MiB", "File exceeds 16 MiB"))
				}
				if err == nil {
					err = hub.PublishFile(topic, filepath.Base(paths[0]), data)
				}
			}
		}
		if err != nil {
			a.post(func() { a.err = err.Error() })
		}
	}()
}

func (a *App) saveTopicArtifact(topic string, f channels.Artifact) {
	store := a.channels.store
	go func() {
		dest, err := mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: a.win, Title: t("另存为", "Save as"), DefaultPath: filepath.Base(f.Name), ButtonLabel: t("保存", "Save")})
		if err == nil && dest != "" {
			var data []byte
			_, data, err = store.Artifact(topic, f.ID, f.Version)
			if err == nil {
				err = os.WriteFile(dest, data, 0600)
			}
		}
		if err != nil {
			a.post(func() { a.err = err.Error() })
		}
	}()
}
