package app

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/egoist/mygo"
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

func workKindColor(kind string, p Palette) ui.Color {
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
		return el.Radius(radius).Background(p.DrawerSelected).Border(1, p.DrawerSelectedEdge).
			InsetShadow(0, 1, 0, 0, hexa(0xFFFFFF, 0.04)).
			Shadow(0, 2, 6, 0, hexa(0x000000, 0.24))
	}
	return el.Radius(radius).Background(p.Surface).Border(1, p.CardEdge).
		Shadow(0, 1, 3, 0, p.CardShadow).
		Shadow(0, 2, 6, 0, hexa(0x181B22, 0.03))
}

// workGhostAction renders a quiet inline action that stays subtle at rest
// and reveals a soft hover pill so cards stay uncluttered.
func (a *App) workGhostAction(c *ui.Context, key, icon, label, tooltip string, accent bool, onClick func()) {
	p := a.palette
	btn := ui.ButtonBase(c.Key(key)).Height(22).Padding(0, 6).Radius(6).Shrink(0).Label(label)
	if tooltip != "" {
		btn.Tooltip(tooltip)
	}
	hovered := btn.Hovered()
	fg := p.Muted
	if accent {
		fg = p.Brand
		btn.Background(hexaAlpha(p.Brand, 0.10))
		if hovered {
			btn.Background(hexaAlpha(p.Brand, 0.18))
		}
	} else if hovered {
		fg = p.Ink
		btn.Background(p.Hover)
	}
	btn.Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(4).Children(func() {
			if icon != "" {
				if svg := Chrome(icon); svg != nil {
					ui.Icon(c, svg).Size(11, 11).TextColor(fg).Shrink(0)
				}
			}
			ui.Text(c, label).FontSize(metaFont).FontWeight(500).TextColor(fg).SingleLine()
		})
	})
	if btn.Clicked() {
		onClick()
	}
}

func (a *App) workKindBadge(c *ui.Context, text string, tint ui.Color) {
	ui.Row(c).Height(19).Padding(0, 7).Radius(5).Shrink(0).AlignItems(ui.Center).Gap(4).
		Background(hexaAlpha(tint, 0.11)).Children(func() {
		ui.Box(c).Size(5, 5).Radius(3).Shrink(0).Background(tint)
		ui.Text(c, text).FontSize(badgeFont).FontWeight(600).TextColor(tint).SingleLine()
	})
}

func (a *App) workRefTag(c *ui.Context, ref string) {
	p := a.palette
	ui.Row(c).Height(18).Padding(0, 5).Radius(4).Shrink(0).AlignItems(ui.Center).
		Background(p.Chip).Children(func() {
		ui.Text(c, ref).Font(homeMonoFont).FontSize(10).TextColor(p.Muted).SingleLine()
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
func (a *App) channelWorkspaceTabs(c *ui.Context) {
	st := &a.channels.dock
	p := a.palette
	turns := workspaceTurnCount(st.work)
	pendingCount := len(workspacePendingNotes(st.work))
	ui.Row(c.Key("work-tabs")).FillWidth().Shrink(0).Gap(18).Padding(0, 14).Children(func() {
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
			tab := ui.Column(c.Key(fmt.Sprintf("work-tab:%d", idx))).Label(aria).MinWidth(0).Height(38)
			color := p.Muted
			if active || tab.Hovered() {
				color = p.Ink
			}
			tab.Children(func() {
				ui.Row(c).Height(36).AlignItems(ui.Center).Gap(5).Children(func() {
					ui.Icon(c, Chrome(item.icon)).Size(14, 14).TextColor(color).Shrink(0)
					ui.Text(c, label).FontSize(12).FontWeight(600).TextColor(color).SingleLine()
					if item.alertDot {
						ui.Box(c).Size(6, 6).Radius(3).Shrink(0).Background(p.Amber)
					}
					if item.showCount {
						ui.Text(c, fmt.Sprint(item.count)).FontSize(11).TextColor(p.Muted).SingleLine()
					}
				})
				if active {
					ui.Box(c).FillWidth().Height(2).Radius(1).Background(p.Brand)
				}
			})
			if tab.Clicked() && !active {
				st.workTab = idx
			}
		}
	})
}

func (a *App) channelWorkspace(c *ui.Context, top channels.Topic) {
	st := &a.channels.dock
	w := st.work
	pending := workspacePendingNotes(w)
	turns := workspaceTurnCount(w)

	switch st.workTab {
	case 1:
		a.channelWorkspaceFiles(c, top)
	case 2:
		a.channelWorkspaceHistory(c, top, turns)
	default:
		a.channelWorkspaceOverview(c, top, pending)
	}
}

func (a *App) workAuthorAvatar(c *ui.Context, memberID, author string) {
	p := a.palette
	if ch, ok := a.activeChannel(); ok {
		if m, found := ch.MemberByID(memberID); found {
			a.memberAgentAvatar(c, m.AgentKind, 20, m.Enabled)
			return
		}
	}
	initial := "?"
	if r := []rune(strings.TrimSpace(author)); len(r) > 0 {
		initial = strings.ToUpper(string(r[0]))
	}
	ui.Box(c).Size(20, 20).Radius(6).Shrink(0).Center().
		Background(hexaAlpha(p.Brand, 0.12)).Children(func() {
		ui.Text(c, initial).FontSize(10).FontWeight(700).TextColor(p.Brand)
	})
}

func (a *App) channelWorkspaceOverview(c *ui.Context, top channels.Topic, pending []channels.Note) {
	st := &a.channels.dock
	w := st.work
	p := a.palette

	// 1. Attention tray: unresolved decisions / blockers surfaced at the very top.
	if len(pending) > 0 {
		ui.Column(c.Key("work-pending")).FillWidth().Gap(7).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Box(c).Size(6, 6).Radius(3).Shrink(0).Background(p.Amber)
				ui.Text(c, t("待你处理", "Needs attention")).FontSize(sectionTitleFont).FontWeight(600).TextColor(p.Ink)
				ui.Row(c).Height(18).Padding(0, 6).Radius(9).AlignItems(ui.Center).Background(hexaAlpha(p.Amber, 0.14)).Children(func() {
					ui.Text(c, fmt.Sprint(len(pending))).FontSize(badgeFont).FontWeight(600).TextColor(p.Amber)
				})
			})
			ui.Column(c).FillWidth().Padding(6).Radius(12).Gap(6).
				Background(hexaAlpha(p.Amber, 0.08)).Border(1, hexaAlpha(p.Amber, 0.22)).Children(func() {
				for i, n := range pending {
					note := n
					a.workCardSurface(ui.Row(c.Key(fmt.Sprintf("pending-item:%d:%d", note.Source, i))).FillWidth().Padding(10, 11).Gap(9), 9).Children(func() {
						ui.Box(c).Width(3).FillHeight().Radius(2).Shrink(0).Background(p.Amber)
						ui.Column(c).Grow(1).MinWidth(0).Gap(6).Children(func() {
							ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
								a.workKindBadge(c, workLabel(note.Kind), p.Amber)
								a.workRefTag(c, fmt.Sprintf("#%d", note.Source))
								ui.Box(c).Grow(1)
								a.workGhostAction(c, fmt.Sprintf("p-cite:%d:%d", note.Source, i), "", t("引用", "Cite"), "", false, func() {
									draft := a.channels.draftPtr(top.ID)
									*draft += fmt.Sprintf(" #%d ", note.Source)
									a.channels.refocus = true
								})
								a.workGhostAction(c, fmt.Sprintf("p-close:%d:%d", note.Source, i), "check", t("已处理", "Done"),
									t("仅标记已处理，不会授权或启动任务", "Marks handled without authorizing work"), true, func() {
										if err := a.channels.store.CloseNote(top.ID, note); err != nil {
											a.err = err.Error()
										} else {
											a.loadTopicWork(top.ID)
										}
									})
							})
							ui.Text(c, note.Text).FillWidth().FontSize(actionFont).TextColor(p.Ink).MaxLines(4).Tooltip(note.Text)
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
	ui.Column(c.Key("work-digest")).FillWidth().Gap(7).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Text(c, t("本轮结论", "Current digest")).FontSize(sectionTitleFont).FontWeight(600).TextColor(p.Ink).Grow(1)
			if w.Running > 0 {
				a.workKindBadge(c, fmt.Sprintf(t("%d 执行中", "%d running"), w.Running), p.Brand)
			}
			if len(digestLines) > 0 {
				a.workGhostAction(c, "copy-digest", "copy", t("复制汇总", "Copy"), "", false, func() {
					c.WriteClipboard(strings.Join(digestLines, "\n\n"))
				})
			}
		})
		ui.Column(c).FillWidth().Padding(6).Radius(12).Gap(6).
			Background(p.Raised).Border(1, p.CardEdge).Children(func() {
			if len(digestRows) == 0 {
				ui.Text(c, t("暂无已完成的回复", "No completed replies yet")).FontSize(metaFont).TextColor(p.Muted).Padding(6, 6)
			} else {
				for i, r := range digestRows {
					a.workCardSurface(ui.Column(c.Key(fmt.Sprintf("digest:%d:%d", r.ID, i))).FillWidth().Padding(10, 11).Gap(6), 9).Children(func() {
						ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(7).Children(func() {
							a.workAuthorAvatar(c, r.Member, r.Author)
							ui.Text(c, r.Author).FontSize(listItemFont).FontWeight(600).TextColor(p.Ink).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
							a.workRefTag(c, fmt.Sprintf("#%d", r.ID))
						})
						ui.Text(c, r.Summary).FillWidth().FontSize(actionFont).TextColor(p.Ink).MaxLines(4).Tooltip(r.Summary)
					})
				}
			}
		})
	})

	// 3. Shared notes: segmented filter strip + elevated cards with clean left accent bar.
	ui.Column(c.Key("work-notes")).FillWidth().Gap(8).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Text(c, t("共享记录", "Shared notes")).FontSize(sectionTitleFont).FontWeight(600).TextColor(p.Ink)
			ui.Row(c).Height(18).Padding(0, 6).Radius(9).AlignItems(ui.Center).Background(p.Chip).Children(func() {
				ui.Text(c, fmt.Sprint(len(w.Notes))).FontSize(badgeFont).FontWeight(600).TextColor(p.Muted)
			})
			ui.Box(c).Grow(1)
		})
		if len(w.Notes) == 0 {
			ui.Column(c).FillWidth().Padding(12).Radius(11).Background(p.Raised).Border(1, p.CardEdge).Children(func() {
				ui.Text(c, t("成员沉淀的结论、事实、证据和待决事项会按类别展示在这里。", "Conclusions, facts, evidence and decisions from members appear here.")).
					FillWidth().FontSize(metaFont).TextColor(p.Muted)
			})
		} else {
			// Segmented filter control matching native macOS craft.
			ui.Row(c.Key("work-note-filters")).FillWidth().Padding(3).Radius(9).Gap(2).
				Background(p.Raised).Border(1, p.CardEdge).Children(func() {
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
					seg := ui.ButtonBase(c.Key("nf:"+f.id)).Height(24).Grow(1).MinWidth(0).Padding(0, 6).Radius(6).Center().Label(f.label)
					if active {
						if p.Dark {
							seg.Background(p.DrawerSelected).Border(1, p.DrawerSelectedEdge)
						} else {
							seg.Background(p.Surface).Shadow(0, 1, 2, 0, p.CardShadow)
						}
					} else if seg.Hovered() {
						seg.Background(p.Hover)
					}
					seg.Children(func() {
						fg := p.Muted
						weight := 500
						if active {
							fg = p.Ink
							weight = 600
						}
						ui.Row(c).AlignItems(ui.Center).Gap(4).Children(func() {
							ui.Text(c, f.label).FontSize(metaFont).FontWeight(weight).TextColor(fg).SingleLine().Ellipsis("…")
							if f.id == "pending" && len(pending) > 0 {
								ui.Box(c).Size(5, 5).Radius(3).Shrink(0).Background(p.Amber)
							}
						})
					})
					if seg.Clicked() {
						st.workNoteFilter = f.id
						st.workNotesAll = false
					}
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
				ui.Column(c).FillWidth().Padding(12).Radius(10).Background(p.Raised).Border(1, p.CardEdge).AlignItems(ui.Center).Children(func() {
					ui.Text(c, t("当前筛选下暂无记录", "No notes match this filter")).FontSize(metaFont).TextColor(p.Muted)
				})
			} else {
				const initialNoteLimit = 6
				limit := len(filtered)
				if !st.workNotesAll && limit > initialNoteLimit {
					limit = initialNoteLimit
				}
				ui.Column(c).FillWidth().Padding(6).Radius(12).Gap(6).
					Background(p.Raised).Border(1, p.CardEdge).Children(func() {
					for i := 0; i < limit; i++ {
						n := filtered[i]
						tint := workKindColor(n.Kind, p)
						dimmed := n.Kind == "已撤销" || n.Kind == "已处理"
						a.workCardSurface(ui.Row(c.Key(fmt.Sprintf("work-note:%d:%d", n.Source, i))).FillWidth().Padding(10, 11).Gap(9), 9).Children(func() {
							ui.Box(c).Width(3).FillHeight().Radius(2).Shrink(0).Background(hexaAlpha(tint, 0.78))
							ui.Column(c).Grow(1).MinWidth(0).Gap(6).Children(func() {
								ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
									a.workKindBadge(c, workLabel(n.Kind), tint)
									a.workRefTag(c, fmt.Sprintf("#%d", n.Source))
									ui.Box(c).Grow(1)
									a.workGhostAction(c, fmt.Sprintf("n-cite:%d:%d", n.Source, i), "", t("引用", "Cite"), "", false, func() {
										draft := a.channels.draftPtr(top.ID)
										*draft += fmt.Sprintf(" #%d ", n.Source)
										a.channels.refocus = true
									})
									if n.Kind == "待决" || n.Kind == "阻塞" {
										a.workGhostAction(c, fmt.Sprintf("n-close:%d:%d", n.Source, i), "check", t("标为已处理", "Handled"),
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
								ui.Text(c, n.Text).FillWidth().FontSize(actionFont).TextColor(textColor).MaxLines(4).Tooltip(n.Text)
							})
						})
					}
				})
				if len(filtered) > initialNoteLimit {
					moreLabel := fmt.Sprintf(t("展开剩余 %d 条记录", "Show %d more notes"), len(filtered)-initialNoteLimit)
					if st.workNotesAll {
						moreLabel = t("收起记录", "Show fewer notes")
					}
					moreBtn := ui.ButtonBase(c.Key("work-notes-more")).FillWidth().Height(30).Radius(9).Center().
						Background(p.Raised).Border(1, p.CardEdge).Label(moreLabel)
					if moreBtn.Hovered() {
						moreBtn.Background(p.Hover)
					}
					moreBtn.Children(func() {
						ui.Text(c, moreLabel).FontSize(metaFont).FontWeight(500).TextColor(p.Muted)
					})
					if moreBtn.Clicked() {
						st.workNotesAll = !st.workNotesAll
					}
				}
			}
		}
	})

	// 4. Collapsible topic goal & collaboration summary at the bottom.
	ui.Column(c.Key("work-goal-card")).FillWidth().Padding(10, 11).Radius(11).Gap(6).
		Background(p.Raised).Border(1, p.CardEdge).Children(func() {
		modeText := ""
		if ch, ok := a.activeChannel(); ok {
			modeText = channelModeLabel(ch.RelayMode(w.Mode))
		}
		hdr := ui.Row(c.Key("work-goal-toggle")).FillWidth().AlignItems(ui.Center).Gap(6).
			Label(t("话题目标与协作", "Topic goal and mode"))
		hdr.Children(func() {
			ui.Text(c, t("话题目标", "Topic goal")).FontSize(listItemFont).FontWeight(600).TextColor(p.Ink).Grow(1)
			if modeText != "" {
				ui.Row(c).Height(18).Padding(0, 6).Radius(5).AlignItems(ui.Center).Background(p.Chip).Children(func() {
					ui.Text(c, modeText).FontSize(badgeFont).TextColor(p.Muted)
				})
			}
			chev := "chevron-right"
			if st.workGoalOpen {
				chev = "chevron-down"
			}
			ui.Icon(c, Chrome(chev)).Size(12, 12).TextColor(p.Muted).Shrink(0)
		})
		if hdr.Clicked() {
			st.workGoalOpen = !st.workGoalOpen
		}
		if !st.workGoalOpen {
			if w.GoalID > 0 {
				ui.Text(c, fmt.Sprintf("#%d  %s", w.GoalID, w.Goal)).FillWidth().FontSize(metaFont).TextColor(p.Muted).MaxLines(2).Tooltip(w.Goal)
			}
		} else {
			if w.GoalID > 0 {
				a.workCardSurface(ui.Column(c).FillWidth().Padding(9, 10).Gap(4), 8).Children(func() {
					ui.Text(c, fmt.Sprintf("#%d  %s", w.GoalID, w.Goal)).FillWidth().FontSize(actionFont).TextColor(p.Ink).MaxLines(6).Tooltip(w.Goal)
					if w.LatestID != w.GoalID {
						ui.Text(c, fmt.Sprintf(t("最新指示 #%d  %s", "Latest #%d  %s"), w.LatestID, w.Latest)).
							FillWidth().FontSize(metaFont).TextColor(p.Muted).MaxLines(4).Tooltip(w.Latest)
					}
				})
			}
			if w.Mode != "normal" {
				ui.Text(c, t("此话题保留了此前单独设置的接力限制。", "This topic has a previous relay restriction.")).
					FillWidth().FontSize(metaFont).TextColor(p.Amber)
				if ui.Button(c, t("恢复频道设置", "Use channel settings")).Height(26).FontSize(metaFont).Clicked() {
					if err := a.channels.store.SetStopMode(top.ID, "normal"); err != nil {
						a.err = err.Error()
					} else {
						a.loadTopicWork(top.ID)
					}
				}
			}
		}
	})
}

func (a *App) channelWorkspaceFiles(c *ui.Context, top channels.Topic) {
	st := &a.channels.dock
	p := a.palette
	ch, ok := a.activeChannel()
	enabled := ok && ch.Collaboration.SharedFilesEnabled()
	ui.Column(c.Key("work-files")).FillWidth().Gap(9).Children(func() {
		if !enabled {
			ui.Text(c, t("频道已关闭文件共享。已存文件仍可由你另存为。", "Sharing is off. You can still save existing files.")).FillWidth().FontSize(metaFont).TextColor(p.Muted)
		}
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Text(c, t("共享文件与补丁", "Shared files and patches")).FontSize(sectionTitleFont).FontWeight(600).TextColor(p.Ink).Grow(1)
			if enabled && top.Status != channels.TopicResolved {
				if ui.PrimaryButton(c, t("共享文件…", "Share file…")).Height(26).FontSize(metaFont).Clicked() {
					a.pickTopicArtifact(top.ID)
				}
			}
		})
		if len(st.artifacts) == 0 && !enabled {
			return
		}
		if len(st.artifacts) == 0 {
			ui.Column(c).FillWidth().Padding(16, 14).Radius(12).Gap(5).
				Background(p.Raised).Border(1, p.CardEdge).Children(func() {
				ui.Text(c, t("还没有共享文件", "No shared files yet")).FontSize(listItemFont).FontWeight(600).TextColor(p.Ink)
				ui.Text(c, t("仅本话题成员可通过 MCP 读取。每个文件最多 16 MiB，同名更新保留历史版本。", "Available via MCP to this topic. Up to 16 MiB per file. Reusing a name preserves previous versions.")).
					FillWidth().FontSize(metaFont).TextColor(p.Muted)
			})
			return
		}
		ui.Column(c).FillWidth().Padding(6).Radius(12).Gap(6).
			Background(p.Raised).Border(1, p.CardEdge).Children(func() {
			for _, f := range st.artifacts {
				file := f
				ref := fmt.Sprintf("E%d v%d", file.ID, file.Version)
				pillText := t("文件", "File")
				pillTint := p.Brand
				if file.Kind == "patch" {
					pillText = t("补丁", "Patch")
					pillTint = p.Amber
				}
				a.workCardSurface(ui.Column(c.Key(fmt.Sprintf("artifact:%d", file.Message))).FillWidth().Padding(10, 11).Gap(6), 9).Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
						a.workKindBadge(c, pillText, pillTint)
						ui.Text(c, file.Name).FontSize(listItemFont).FontWeight(600).TextColor(p.Ink).
							Grow(1).MinWidth(0).SingleLine().Ellipsis("…").Tooltip(file.Name)
					})
					ui.Text(c, fmt.Sprintf("%s · %s · %s", ref, file.Author, formatArtifactSize(file.Size))).
						FontSize(metaFont).TextColor(p.Muted)
					ui.Row(c).FillWidth().Wrap().Gap(4).Children(func() {
						if enabled {
							a.workGhostAction(c, fmt.Sprintf("art-cite:%d", file.Message), "", t("引用", "Cite"), "", true, func() {
								draft := a.channels.draftPtr(top.ID)
								*draft += fmt.Sprintf(" #%d (%s) ", file.Message, ref)
								a.channels.refocus = true
							})
						}
						a.workGhostAction(c, fmt.Sprintf("art-save:%d", file.Message), "", t("另存为", "Save as"), "", false, func() {
							a.saveTopicArtifact(top.ID, file)
						})
						a.workGhostAction(c, fmt.Sprintf("art-sha:%d", file.Message), "copy", "SHA-256", file.Digest, false, func() {
							c.WriteClipboard(file.Digest)
						})
					})
				})
			}
		})
		if !enabled {
			return
		}
		ui.Text(c, t("仅本话题成员可通过 MCP 读取，单文件上限 16 MiB。", "Accessible via MCP within this topic, up to 16 MiB per file.")).
			FillWidth().FontSize(metaFont).TextColor(p.Muted)
	})
}

func (a *App) channelWorkspaceHistory(c *ui.Context, top channels.Topic, turns int) {
	st := &a.channels.dock
	w := st.work
	p := a.palette

	// 1. Usage summary tray with elevated metric cards.
	ui.Column(c.Key("work-usage")).FillWidth().Gap(7).Children(func() {
		ui.Text(c, t("调用与用量", "Calls and usage")).FontSize(sectionTitleFont).FontWeight(600).TextColor(p.Ink)
		ui.Column(c).FillWidth().Padding(8).Radius(12).Gap(8).
			Background(p.Raised).Border(1, p.CardEdge).Children(func() {
			ui.Row(c).FillWidth().Gap(6).Children(func() {
				metric := func(val, label string) {
					a.workCardSurface(ui.Column(c).Grow(1).MinWidth(0).Padding(8, 6).AlignItems(ui.Center).Gap(2), 8).Children(func() {
						ui.Text(c, val).FontSize(14).FontWeight(700).TextColor(p.Ink).SingleLine()
						ui.Text(c, label).FontSize(badgeFont).TextColor(p.Muted).SingleLine()
					})
				}
				metric(fmt.Sprint(turns), t("成员调用", "Turns"))
				metric(fmt.Sprint(w.Tools), t("工具调用", "Tools"))
				metric(fmt.Sprintf("%.1fs", float64(w.Millis)/1000), t("累计耗时", "Duration"))
			})
			if w.Reported > 0 {
				ui.Text(c, fmt.Sprintf(t("上下文增长 %d Token（%d 次上报）", "Context growth %d tokens (%d reports)"), w.Tokens, w.Reported)).
					FontSize(metaFont).TextColor(p.Muted).Padding(0, 2)
			}
			var costs []string
			for currency, amount := range w.Costs {
				costs = append(costs, fmt.Sprintf("%.5f %s", amount, currency))
			}
			sort.Strings(costs)
			if len(costs) > 0 {
				ui.Text(c, t("已上报费用 · ", "Reported cost · ")+strings.Join(costs, " · ")).FontSize(metaFont).TextColor(p.Ink).Padding(0, 2)
			}
		})
	})

	// 2. Topic history search card.
	ui.Column(c.Key("work-search")).FillWidth().Gap(7).Children(func() {
		ui.Text(c, t("查阅话题历史", "Search topic history")).FontSize(sectionTitleFont).FontWeight(600).TextColor(p.Ink)
		ui.Column(c).FillWidth().Padding(8).Radius(12).Gap(7).
			Background(p.Raised).Border(1, p.CardEdge).Children(func() {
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
			ui.Row(c).FillWidth().Gap(6).Children(func() {
				inp := ui.TextInput(c, &st.query).Grow(1).MinWidth(0).Placeholder(t("关键词或 #编号", "Keyword or #ID"))
				inp.OnTextKey(func(k ui.TextKey) bool {
					if k.Key == ui.KeyEnter && k.Mods == 0 {
						runSearch()
						return true
					}
					return false
				})
				if ui.Button(c, t("查找", "Search")).Height(toolButtonSize).Clicked() {
					runSearch()
				}
			})
			if st.result != "" {
				a.workCardSurface(ui.Column(c).FillWidth().Padding(9, 10).Gap(6), 8).Children(func() {
					ui.Text(c, st.result).FillWidth().FontSize(actionFont).TextColor(p.Ink)
					a.workGhostAction(c, "copy-search", "copy", t("复制结果", "Copy results"), "", false, func() {
						c.WriteClipboard(st.result)
					})
				})
			}
		})
	})

	// 3. Task history timeline cards.
	ui.Column(c.Key("work-turns")).FillWidth().Gap(7).Children(func() {
		ui.Text(c, t("任务记录", "Task history")).FontSize(sectionTitleFont).FontWeight(600).TextColor(p.Ink)
		if len(w.Turns) == 0 {
			ui.Column(c).FillWidth().Padding(12).Radius(11).Background(p.Raised).Border(1, p.CardEdge).Children(func() {
				ui.Text(c, t("暂无任务记录", "No task history yet")).FontSize(metaFont).TextColor(p.Muted)
			})
			return
		}
		ui.Column(c).FillWidth().Padding(6).Radius(12).Gap(6).
			Background(p.Raised).Border(1, p.CardEdge).Children(func() {
			for i := len(w.Turns) - 1; i >= 0; i-- {
				r := w.Turns[i]
				if r.Action != "" {
					if len(r.Requests) > 0 || r.Action == "task_update" || r.Action == "task_complete" || r.Action == "verify_report" {
						a.workCardSurface(ui.Column(c.Key(fmt.Sprintf("turn-act:%d:%d", r.ID, i))).FillWidth().Padding(9, 10).Gap(4), 8).Children(func() {
							ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
								ui.Text(c, r.Author).FontSize(listItemFont).FontWeight(600).TextColor(p.Ink)
								a.workRefTag(c, fmt.Sprintf("#%d", r.ID))
								ui.Box(c).Grow(1)
							})
							ui.Text(c, r.Summary).FillWidth().FontSize(metaFont).TextColor(p.Muted).MaxLines(3).Tooltip(r.Summary)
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
				a.workCardSurface(ui.Column(c.Key(fmt.Sprintf("turn:%d:%d", r.ID, i))).FillWidth().Padding(9, 10).Gap(5), 8).Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
						a.workAuthorAvatar(c, r.Member, r.Author)
						ui.Text(c, r.Author).FontSize(listItemFont).FontWeight(600).TextColor(p.Ink).SingleLine().Ellipsis("…")
						a.workRefTag(c, fmt.Sprintf("#%d", r.ID))
						ui.Box(c).Grow(1)
						a.workKindBadge(c, status, statusTint)
					})
					if r.Task != "" {
						ui.Text(c, fmt.Sprintf("↩ #%d  %s", r.Trigger, r.Task)).FillWidth().FontSize(metaFont).TextColor(p.Muted).MaxLines(2).Tooltip(r.Task)
					}
					if r.Millis > 0 {
						ui.Text(c, fmt.Sprintf(t("%.1f 秒 · 工具 %d", "%.1fs · %d tools"), float64(r.Millis)/1000, r.Tools)).
							FontSize(badgeFont).TextColor(p.Faint)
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
