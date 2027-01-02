package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/htmlbundle"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
)

func (a *App) loadTopicWork(id string) {
	bundle, err := a.channelGW().WorkspaceBundle(id)
	if err != nil {
		if a.channels.dock.topicID == id {
			a.channels.dock.workErr = err.Error()
		}
		a.err = err.Error()
		return
	}
	a.applyTopicWork(id, bundle)
}

// Apply a previously fetched bundle on the window thread.
func (a *App) applyTopicWork(id string, bundle channelWorkspaceBundle) {
	w := bundle.Workspace
	if a.channels.dock.topicID != id {
		a.channels.dock.resetTopic(id, a.channels.activeID)
	}
	a.channels.dock.workErr = ""
	a.channels.dock.work = w
	if a.channels.pendingByTopic == nil {
		a.channels.pendingByTopic = map[string]int{}
	}
	a.channels.pendingByTopic[id] = len(workspacePendingNotes(w))
	a.channels.dock.artifacts = bundle.Artifacts
	if a.channels.artifactsByTopic == nil {
		a.channels.artifactsByTopic = map[string][]channels.Artifact{}
	}
	a.channels.artifactsByTopic[id] = bundle.Artifacts
	a.channels.dock.worktrees = bundle.Worktrees
	if bundle.Sync != nil || bundle.Latest != 0 {
		if a.channels.memberSync == nil {
			a.channels.memberSync = map[string]map[string]channels.TopicMemberSync{}
		}
		if a.channels.topicPubLatest == nil {
			a.channels.topicPubLatest = map[string]int64{}
		}
		a.channels.memberSync[id] = bundle.Sync
		a.channels.topicPubLatest[id] = bundle.Latest
	}
	a.channels.revision++
	a.notifyChannelsUI()
}

func workLabel(v string) string {
	labels := map[string]string{
		"已回复": "Answered", "等待响应": "Awaiting response", "执行中": "Running", "进行中": "In progress", "失败": "Failed", "中断": "Interrupted",
		"成员不可用": "Member unavailable",
		"待决":    "Decision",
		"已处理":   "Handled",
		"完成":    "Complete",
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
	case "完成":
		return p.Green
	case "已回复":
		return p.Brand
	case "待决", "阻塞", "暂停", "上限":
		return p.Amber
	case "成员不可用":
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
		fg = p.primaryInk()
		btn.Style(panelPrimaryStyle(p))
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
	ui.Row().Style(style.Height(22), style.Padding(0, 7), style.Radius(panelBadgeRadius), style.NoShrink(true), style.Align(style.Center), style.Gap(4), style.Background(hexaAlpha(tint, 0.11))).Children(func() {
		ui.Box().Style(style.Width(5), style.Height(5), style.Radius(3), style.NoShrink(true), style.Background(tint))
		ui.Text(text).Style(style.FontSize(badgeFont), style.FontWeight(600), style.TextColor(tint), style.SingleLine(true))
	})
}

func (a *App) workRefTag(ref string) {
	p := a.palette
	ui.Row().Style(style.Height(22), style.Padding(0, 6), style.Radius(panelBadgeRadius), style.NoShrink(true), style.Align(style.Center), style.Background(p.Chip)).Children(func() {
		ui.Text(ref).Style(style.Font(homeMonoFont), style.FontSize(11), style.TextColor(p.Muted), style.SingleLine(true))
	})
}

func (a *App) workRefJumpTag(key, topicID string, msgID int64) {
	if msgID <= 0 {
		return
	}
	p := a.palette
	ref := fmt.Sprintf("#%d", msgID)
	btn := ui.ButtonBase().Key(key).Style(style.Height(22), style.Padding(0, 6), style.Radius(panelBadgeRadius), style.NoShrink(true), style.Align(style.Center), style.Background(p.Chip)).Label(t("跳转到 ", "Jump to ") + ref).Tooltip(t("跳转到消息 ", "Jump to message ") + ref)
	btn.Style(style.Hover(style.Background(hexaAlpha(p.Brand, 0.16))))
	btn.Children(func() {
		ui.Text(ref).Style(style.Font(homeMonoFont), style.FontSize(11), style.TextColor(p.Brand), style.SingleLine(true))
	})
	btn.OnClick(func() {
		a.jumpToChannelMessage(topicID, msgID)
	})
}

func formatTokenCount(n uint64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 10_000:
		return fmt.Sprintf("%.0fk", float64(n)/1000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	default:
		return fmt.Sprint(n)
	}
}

func taskRelationStatusColor(status string, p Palette) style.Color {
	switch status {
	case "完成":
		return p.Green
	case "执行中", "进行中":
		return p.Brand
	case "失败":
		return p.Red
	case "中断", "待决", "阻塞", "等待响应":
		return p.Amber
	default:
		return p.Muted
	}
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

type channelDockTab struct {
	icon, label         string
	count               int
	showCount, alertDot bool
}

func (a *App) channelDockTabs(key string, selected int, tabs []channelDockTab, selectTab func(int)) {
	p := a.palette
	gap := float32(18)
	if key == "topic" || key == "thread" || key == "dm" {
		gap = 0
	}
	ui.Row().Key(key+"-tabs").Style(style.Width(style.Fill), style.NoShrink(true), style.Gap(gap), style.Padding(0, 10)).Children(func() {
		for i, item := range tabs {
			idx := i
			label := item.label
			active := selected == idx
			aria := label
			if item.showCount {
				aria = fmt.Sprintf("%s %d", label, item.count)
			}
			tab := ui.Column().Key(fmt.Sprintf("%s-tab:%d", key, idx)).Label(aria).Style(style.MinWidth(0), style.Height(36), style.Radius(6))
			if key == "topic" || key == "thread" || key == "dm" {
				tab.Style(style.Grow(1), style.Basis(0))
				if key != "thread" {
					label = []string{t("概览", "Overview"), t("成果", "Results"), t("知识", "Knowledge")}[idx]
				}
			}
			color := p.Muted
			if active {
				color = p.Ink
			}
			if !active {
				tab.Style(style.Hover(style.Background(p.Hover)))
			}
			tab.Children(func() {
				ui.Row().Style(style.Height(34), style.Align(style.Center), style.Justify(style.Center), style.Gap(5)).Children(func() {
					if key != "topic" && key != "thread" && key != "dm" {
						ui.Icon(Chrome(item.icon)).Style(style.Width(14), style.Height(14), style.TextColor(color), style.NoShrink(true))
					}
					ui.Text(label).Style(style.FontSize(12), style.FontWeight(500), style.TextColor(color), style.SingleLine(true))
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
					selectTab(idx)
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
			a.memberAgentAvatar(desktopMemberPortraitKey(m), m.AgentKind, 20, m.Enabled)
			return
		}
	}
	initial := "?"
	if r := []rune(strings.TrimSpace(author)); len(r) > 0 {
		initial = strings.ToUpper(string(r[0]))
	}
	ui.Box().Style(style.Width(20), style.Height(20), style.Radius(6), style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center), style.Background(hexaAlpha(p.Brand, 0.12))).Children(func() {
		ui.Text(initial).Style(style.FontSize(10.5), style.FontWeight(700), style.TextColor(p.Brand))
	})
}

func (a *App) channelWorkspaceOverview(top channels.Topic, pending []channels.Note) {
	p := a.palette
	// Put decisions and blockers before the task list.
	if len(pending) > 0 {
		ui.Column().Key("work-pending").Style(style.Width(style.Fill), style.Gap(7)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
				ui.Box().Style(style.Width(6), style.Height(6), style.Radius(3), style.NoShrink(true), style.Background(p.Amber))
				ui.Text(t("待你处理", "Needs attention")).Style(style.FontSize(sectionTitleFont), style.FontWeight(600), style.TextColor(p.Ink))
				ui.Row().Style(style.Height(22), style.Padding(0, 7), style.Radius(11), style.Align(style.Center), style.Background(hexaAlpha(p.Amber, 0.14))).Children(func() {
					ui.Text(fmt.Sprint(len(pending))).Style(style.FontSize(badgeFont), style.FontWeight(600), style.TextColor(p.Amber))
				})
			})
			ui.Column().Style(style.Width(style.Fill), style.Padding(6), style.Radius(12), style.Gap(6), style.Background(hexaAlpha(p.Amber, 0.08)), style.BorderWidth(1), style.BorderColor(hexaAlpha(p.Amber, 0.22))).Children(func() {
				for i, n := range pending {
					note := n
					ui.Row().Key(fmt.Sprintf("pending-item:%d:%d", note.Source, i)).Style(style.Width(style.Fill), style.Padding(10, 11), style.Gap(9), style.Radius(panelRowRadius), style.Background(p.DrawerWell)).Children(func() {
						ui.Box().Style(style.Width(3), style.Height(style.Fill), style.Radius(2), style.NoShrink(true), style.Background(p.Amber))
						ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(6)).Children(func() {
							ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
								a.workKindBadge(workLabel(note.Kind), p.Amber)
								a.workRefJumpTag(fmt.Sprintf("pending-source:%d:%d", note.Source, i), top.ID, note.Source)
								ui.Box().Style(style.Grow(1))
								a.workGhostAction(fmt.Sprintf("p-cite:%d:%d", note.Source, i), "", t("引用", "Cite"), "", false, func() {
									draft := a.channels.draftPtr(top.ID)
									*draft += fmt.Sprintf(" #%d ", note.Source)
									a.channels.refocus = true
								})
								a.workGhostAction(fmt.Sprintf("p-close:%d:%d", note.Source, i), "check", t("已处理", "Done"),
									t("仅标记已处理，不会授权或启动任务", "Marks handled without authorizing work"), true, func() {
										if err := a.channelGW().CloseNote(top.ID, note); err != nil {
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

	a.channelWorkspaceTaskRelations(top, a.channels.dock.work)
}

func (a *App) channelWorkspaceFiles(top channels.Topic) {
	c := ui.Current()
	st := &a.channels.dock
	p := a.palette
	ch, ok := a.activeChannel()
	enabled := ok && ch.Collaboration.SharedFilesEnabled()
	ui.Column().Key("work-files").Style(style.Width(style.Fill), style.Gap(9)).Children(func() {
		if !enabled {
			ui.Text(t("群聊已关闭文件共享。已存文件仍可由你另存为。", "Sharing is off. You can still save existing files.")).Style(style.Width(style.Fill), style.FontSize(metaFont), style.TextColor(p.Muted))
		}
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
			ui.Text(t("共享文件与补丁", "Shared files and patches")).Style(style.FontSize(sectionTitleFont), style.FontWeight(600), style.TextColor(p.Ink), style.Grow(1))
			if enabled && top.Status != channels.TopicResolved {
				panelPrimaryButton(t("共享文件…", "Share file…")).Style(style.Height(26), style.FontSize(metaFont)).OnClick(func() {
					a.pickTopicArtifact(top.ID)
				})
			}
		})
		if len(st.artifacts) == 0 && !enabled {
			return
		}
		if len(st.artifacts) == 0 {
			ui.Column().Style(style.Width(style.Fill), style.Padding(16, 14), style.Gap(5), panelCardStyle(p)).Children(func() {
				ui.Text(t("还没有共享文件", "No shared files yet")).Style(style.FontSize(listItemFont), style.FontWeight(600), style.TextColor(p.Ink))
				ui.Text(t("仅本话题成员可通过 MCP 读取。每个文件最多 16 MiB，同名更新保留历史版本。", "Available via MCP to this topic. Up to 16 MiB per file. Reusing a name preserves previous versions.")).
					Style(style.Width(style.Fill), style.FontSize(metaFont), style.TextColor(p.Muted))
			})
			return
		}
		ui.Column().Style(style.Width(style.Fill), style.Padding(6), style.Gap(6), panelCardStyle(p)).Children(func() {
			for _, f := range st.artifacts {
				file := f
				ref := fmt.Sprintf("E%d v%d", file.ID, file.Version)
				pillText := t("文件", "File")
				pillTint := p.Brand
				if file.Kind == "patch" {
					pillText = t("补丁", "Patch")
					pillTint = p.Amber
				}
				ui.Column().Key(fmt.Sprintf("artifact:%d", file.Message)).Style(style.Width(style.Fill), style.Padding(10, 11), style.Gap(6), style.Radius(panelRowRadius), style.Background(p.DrawerWell)).Children(func() {
					ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
						a.workKindBadge(pillText, pillTint)
						ui.Text(file.Name).Style(style.FontSize(listItemFont), style.FontWeight(600), style.TextColor(p.Ink), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…")).Tooltip(file.Name)
					})
					ui.Textf("%s · %s · %s", ref, file.Author, formatArtifactSize(file.Size)).
						Style(style.FontSize(metaFont), style.TextColor(p.Muted))
					ui.Row().Style(style.Width(style.Fill), style.Wrap(true), style.Gap(4)).Children(func() {
						a.workGhostAction(fmt.Sprintf("art-preview:%d", file.Message), "expand", t("预览", "Preview"), "", true, func() {
							a.openArtifactPreview(top.ID, file)
						})
						if enabled {
							a.workGhostAction(fmt.Sprintf("art-cite:%d", file.Message), "", t("引用", "Cite"), "", false, func() {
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
							c.AddToast(ui.Toast{ID: "artifact-copy-sha", Title: t("SHA-256 已复制", "SHA-256 copied"), Type: "success"})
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
		if len(st.worktrees) > 0 {
			ui.Column().Key("work-worktrees").Style(style.Width(style.Fill), style.Gap(6), style.Padding(8, 0, 0, 0)).Children(func() {
				ui.Text(t("隔离 Worktree", "Isolated worktrees")).Style(style.FontSize(sectionTitleFont), style.FontWeight(600), style.TextColor(p.Ink))
				for _, wt := range st.worktrees {
					item := wt
					panelCard(ui.Column().Key("wt:"+item.MemberID).Style(style.Width(style.Fill), style.Padding(8, 10), style.Gap(4)), a.palette).Children(func() {
						ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
							a.workKindBadge(item.Branch, p.Brand)
							ui.Box().Style(style.Grow(1))
							a.workGhostAction("wt-rm:"+item.MemberID, "trash", t("清理", "Clean"), t("移除该隔离 worktree", "Remove isolated worktree"), false, func() {
								if err := a.channelRemoveWorktree(top.ID, item.MemberID, false); err != nil {
									a.err = err.Error()
								} else {
									a.loadTopicWork(top.ID)
								}
							})
						})
						ui.Text(item.WorktreePath).Style(style.Font(homeMonoFont), style.FontSize(11), style.TextColor(p.Muted), style.MaxLines(2)).Tooltip(item.WorktreePath)
					})
				}
			})
		}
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
		ui.Column().Style(style.Width(style.Fill), style.Padding(8), style.Gap(8), panelCardStyle(p)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
				metric := func(val, label string) {
					ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Padding(8, 6), style.Align(style.Center), style.Gap(2), style.Radius(panelRowRadius), style.Background(p.DrawerWell)).Children(func() {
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

	// 1b. Per-member context usage, compaction/reset count & sync cursor.
	a.channelWorkspaceContextPanel(top, w)

	// 2. Topic history search card.
	ui.Column().Key("work-search").Style(style.Width(style.Fill), style.Gap(7)).Children(func() {
		ui.Text(t("查阅话题历史", "Search topic history")).Style(style.FontSize(sectionTitleFont), style.FontWeight(600), style.TextColor(p.Ink))
		ui.Column().Style(style.Width(style.Fill), style.Padding(8), style.Gap(7), panelCardStyle(p)).Children(func() {
			runSearch := func() {
				q := strings.TrimSpace(st.query)
				if q == "" {
					return
				}
				v, err := a.channelGW().Search(top.ID, q)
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
				ui.Column().Style(style.Width(style.Fill), style.Padding(9, 10), style.Gap(6), style.Radius(panelRowRadius), style.Background(p.DrawerWell)).Children(func() {
					ui.Text(st.result).Style(style.Width(style.Fill), style.FontSize(actionFont), style.TextColor(p.Ink))
					a.workGhostAction("copy-search", "copy", t("复制结果", "Copy results"), "", false, func() {
						c.WriteClipboard(st.result)
						c.AddToast(ui.Toast{ID: "channel-copy-search", Title: t("搜索结果已复制", "Results copied"), Type: "success"})
					})
				})
			}
		})
	})

	a.channelActivityTimeline(top, w)
}

func (a *App) channelActivityTimeline(top channels.Topic, w channels.Workspace) {
	p := a.palette
	ui.Column().Key("work-turns").Style(style.Width(style.Fill), style.Gap(7)).Children(func() {
		ui.Text(t("任务记录", "Task history")).Style(style.FontSize(sectionTitleFont), style.FontWeight(600), style.TextColor(p.Ink))
		if len(w.Turns) == 0 {
			ui.Column().Style(style.Width(style.Fill), style.Padding(12), panelCardStyle(p)).Children(func() {
				ui.Text(t("暂无任务记录", "No task history yet")).Style(style.FontSize(metaFont), style.TextColor(p.Muted))
			})
			return
		}
		ui.Column().Style(style.Width(style.Fill), style.Padding(6), style.Gap(6), panelCardStyle(p)).Children(func() {
			for i := len(w.Turns) - 1; i >= 0; i-- {
				r := w.Turns[i]
				if r.Action != "" {
					if len(r.Requests) > 0 || r.Action == "task_update" || r.Action == "task_complete" || r.Action == "verify_report" {
						ui.Column().Key(fmt.Sprintf("turn-act:%d:%d", r.ID, i)).Style(style.Width(style.Fill), style.Padding(9, 10), style.Gap(4), style.Radius(panelRowRadius), style.Background(p.DrawerWell)).Children(func() {
							ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
								ui.Text(r.Author).Style(style.FontSize(listItemFont), style.FontWeight(600), style.TextColor(p.Ink))
								a.workRefJumpTag(fmt.Sprintf("turn-source:%d:%d", r.ID, i), top.ID, r.ID)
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
				if status == "" {
					status = t("未知", "Unknown")
				}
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
				ui.Column().Key(fmt.Sprintf("turn:%d:%d", r.ID, i)).Style(style.Width(style.Fill), style.Padding(9, 10), style.Gap(5), style.Radius(panelRowRadius), style.Background(p.DrawerWell)).Children(func() {
					ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
						a.workAuthorAvatar(r.Member, r.Author)
						ui.Text(r.Author).Style(style.FontSize(listItemFont), style.FontWeight(600), style.TextColor(p.Ink), style.SingleLine(true), style.Ellipsis("…"))
						a.workRefJumpTag(fmt.Sprintf("turn-source:%d:%d", r.ID, i), top.ID, r.ID)
						ui.Box().Style(style.Grow(1))
						a.workKindBadge(status, statusTint)
					})
					if r.Task != "" {
						ui.Textf("↩ #%d  %s", r.Trigger, r.Task).Style(style.Width(style.Fill), style.FontSize(metaFont), style.TextColor(p.Muted), style.MaxLines(2)).Tooltip(r.Task)
					}
					if r.Millis > 0 {
						ui.Textf(t("%.1f 秒 · 工具 %d", "%.1fs · %d tools"), float64(r.Millis)/1000, r.Tools).
							Style(style.FontSize(badgeFont), style.TextColor(p.Faint))
					} else {
						ui.Text(t("耗时未知", "Duration unknown")).Style(style.FontSize(badgeFont), style.TextColor(p.Faint))
					}
				})
			}
		})
	})
}

func cleanArtifactFilename(filename string) string {
	name := strings.ReplaceAll(strings.TrimSpace(filename), "\\", "/")
	name = filepath.Base(name)
	name = strings.ReplaceAll(name, "\x00", "")
	name = strings.ReplaceAll(name, "/", "_")
	name = strings.ReplaceAll(name, ":", "_")
	if name == "" || name == "." || name == ".." {
		return "file"
	}
	return name
}

// defaultSavePath returns an absolute path in an existing writable directory.
// Passing a bare filename to mygo.Dialog.Save on macOS turns into directoryURL
// "." which can hang SavePanelService when the .app cwd is "/".
func defaultSavePath(filename string) string {
	name := cleanArtifactFilename(filename)
	dir := ""
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		downloads := filepath.Join(home, "Downloads")
		if info, err := os.Stat(downloads); err == nil && info.IsDir() {
			dir = downloads
		} else if info, err := os.Stat(home); err == nil && info.IsDir() {
			dir = home
		}
	}
	if dir == "" {
		dir = os.TempDir()
	}
	candidate := filepath.Join(dir, name)
	if info, err := os.Stat(candidate); err == nil && info.IsDir() {
		candidate += ".file"
	}
	return filepath.Clean(candidate)
}

func (a *App) pickTopicArtifact(topic string) {
	if !a.channelStoreReady() {
		return
	}
	gw := a.channelGW()
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Title: t("共享给本话题的成员", "Share with members of this topic"), ButtonLabel: t("共享", "Share")})
		if err == nil && len(paths) > 0 {
			err = gw.PublishFile(topic, filepath.Base(paths[0]), paths[0])
		}
		if err != nil {
			a.post(func() { a.err = err.Error() })
		}
	}()
}

func (a *App) saveTopicArtifact(topic string, f channels.Artifact) {
	if !a.channelStoreReady() {
		return
	}
	if !a.artifactSaveBusy.CompareAndSwap(false, true) {
		return
	}
	gw := a.channelGW()
	channelID := a.deliverableChannelForTopic(topic)
	defaultPath := defaultSavePath(f.Name)
	go func() {
		defer a.artifactSaveBusy.Store(false)
		dest, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Title:             t("另存为", "Save as"),
			DefaultPath:       defaultPath,
			ButtonLabel:       t("保存", "Save"),
			CreateDirectories: true,
		})
		if err == nil && dest != "" {
			var data []byte
			if f.SourceOnly || f.Size > 2*1024*1024 {
				_, data, err = gw.readDeliverableArtifact(channelID, topic, f)
			} else {
				_, data, err = gw.Artifact(topic, f.ID, f.Version)
			}
			if err == nil {
				err = a.writeBytes(context.Background(), "", dest, data)
			}
			if err == nil {
				a.post(func() { a.notifyFileSaved("file-saved", dest) })
				return
			}
		}
		if err != nil {
			a.post(func() { a.err = err.Error() })
		}
	}()
}

func (a *App) openTopicArtifactExternal(topic string, f channels.Artifact) {
	if isDeliverableHTML(f) {
		a.openDeliverableHTML(topic, f)
		return
	}
	if !a.channelStoreReady() {
		return
	}
	gw := a.channelGW()
	channelID := a.deliverableChannelForTopic(topic)
	go func() {
		var data []byte
		var err error
		if f.SourceOnly || f.Size > 2*1024*1024 {
			_, data, err = gw.readDeliverableArtifact(channelID, topic, f)
		} else {
			_, data, err = gw.Artifact(topic, f.ID, f.Version)
		}
		if err != nil {
			a.post(func() { a.err = err.Error() })
			return
		}
		dir, err := os.MkdirTemp("", "codebay-artifact-*")
		if err != nil {
			a.post(func() { a.err = err.Error() })
			return
		}
		tmpPath := filepath.Join(dir, cleanArtifactFilename(f.Name))
		if err := a.writeBytes(context.Background(), "", tmpPath, data); err != nil {
			a.post(func() { a.err = err.Error() })
			return
		}
		if err := mygo.Shell.OpenPath(tmpPath); err != nil {
			a.post(func() { a.err = err.Error() })
		}
	}()
}

const maxArtifactPreviewBytes = 256 << 10

func isArtifactPatch(f channels.Artifact) bool {
	if f.Kind == "patch" {
		return true
	}
	ext := strings.ToLower(filepath.Ext(f.Name))
	return ext == ".patch" || ext == ".diff"
}

func isArtifactSVG(f channels.Artifact) bool {
	return strings.HasSuffix(strings.ToLower(f.Name), ".svg") || strings.HasPrefix(strings.ToLower(f.Mime), "image/svg+xml")
}

func isArtifactImage(f channels.Artifact) bool {
	if isArtifactSVG(f) || strings.HasPrefix(strings.ToLower(f.Mime), "image/") {
		return true
	}
	_, ok := imageMime(f.Name)
	return ok
}

func isArtifactText(f channels.Artifact, data []byte) bool {
	if isArtifactPatch(f) {
		return true
	}
	mime := strings.ToLower(f.Mime)
	if strings.HasPrefix(mime, "text/") || strings.Contains(mime, "json") || strings.Contains(mime, "xml") || strings.Contains(mime, "javascript") || strings.Contains(mime, "yaml") {
		if !bytes.ContainsRune(data, 0) && utf8.Valid(data) {
			return true
		}
	}
	if len(data) == 0 {
		return true
	}
	return !bytes.ContainsRune(data, 0) && utf8.Valid(data)
}

func (d *channelDockState) resetFilePreview() {
	if d.previewLink != nil && d.previewLink.cancel != nil {
		d.previewLink.cancel()
	}
	d.previewLink = nil
	d.previewLoading = false
	d.previewToken = nil
	d.previewText = ""
	d.previewTruncated = false
	d.previewImageSrc = nil
	d.previewImageRaw = nil
	d.previewImageW = 0
	d.previewImageH = 0
	d.previewBinary = false
	d.previewErr = ""
}

func (a *App) openArtifactPreview(topicID string, f channels.Artifact) {
	if isDeliverableHTML(f) {
		a.openDeliverableHTML(topicID, f)
		return
	}
	if f.SourceOnly || f.Size > 2*1024*1024 {
		a.openDeliverableArtifact(topicID, f)
		return
	}
	if a.channels == nil {
		return
	}
	d := &a.channels.dock
	d.previewTopic = topicID
	d.previewArtifact = f
	d.resetFilePreview()
	d.previewOpen = true

	file, data, err := a.channelGW().Artifact(topicID, f.ID, f.Version)
	a.applyArtifactPreview(d, file, data, err)
}

// The deliverable view may read a large or source-only artifact on demand.
// Keep that potentially remote operation off the UI thread.
func (a *App) openDeliverableArtifact(topicID string, f channels.Artifact) {
	if isDeliverableHTML(f) {
		a.openDeliverableHTML(topicID, f)
		return
	}
	if a.channels == nil {
		return
	}
	d := &a.channels.dock
	d.resetFilePreview()
	token := &struct{ nonce byte }{1}
	d.previewToken = token
	d.previewTopic, d.previewArtifact, d.previewOpen, d.previewLoading = topicID, f, true, true
	gw := a.channelGW()
	channelID := a.deliverableChannelForTopic(topicID)
	a.notifyChannelsUI()
	go func() {
		meta, data, err := gw.readDeliverableArtifact(channelID, topicID, f)
		if err == nil && (meta.ID != f.ID || meta.Version != f.Version || (f.Digest != "" && meta.Digest != f.Digest)) {
			err = fmt.Errorf("artifact version mismatch")
		}
		a.post(func() {
			if a.channels == nil || a.channels.dock.previewToken != token {
				return
			}
			d.previewLoading = false
			a.applyArtifactPreview(d, meta, data, err)
		})
	}()
}

func (a *App) applyArtifactPreview(d *channelDockState, file channels.Artifact, data []byte, err error) {
	if err != nil {
		d.previewErr = deliverableReadError(err)
		a.notifyChannelsUI()
		return
	}
	d.previewArtifact = file
	if isArtifactSVG(file) && len(data) <= 2<<20 {
		// SVG may have been stored as text/plain by a legacy publisher.
		// Parse it as an inert vector image, never as an executable page.
		if src, srcErr := ui.ParseSVG(data); srcErr == nil {
			w, h := ui.ImageSize(src)
			if w > 0 && h > 0 && w <= 8192 && h <= 8192 {
				d.previewImageSrc, d.previewImageRaw = src, data
				d.previewImageW, d.previewImageH = int(w), int(h)
				a.notifyChannelsUI()
				return
			}
		}
	}
	if isArtifactImage(file) {
		if cfg, _, cfgErr := image.DecodeConfig(bytes.NewReader(data)); cfgErr == nil && cfg.Width > 0 && cfg.Height > 0 && int64(cfg.Width)*int64(cfg.Height) <= 24_000_000 {
			if src, srcErr := ui.DecodeImage(data); srcErr == nil {
				d.previewImageSrc = src
				d.previewImageRaw = data
				d.previewImageW = cfg.Width
				d.previewImageH = cfg.Height
				a.notifyChannelsUI()
				return
			}
		}
	}
	if isArtifactText(file, data) {
		if len(data) > maxArtifactPreviewBytes {
			cut := maxArtifactPreviewBytes
			for cut > 0 && !utf8.RuneStart(data[cut]) {
				cut--
			}
			d.previewText = string(data[:cut])
			d.previewTruncated = true
		} else {
			d.previewText = string(data)
		}
	} else {
		d.previewBinary = true
	}
	a.notifyChannelsUI()
}

func (a *App) closeArtifactPreview() {
	if a.channels == nil {
		return
	}
	d := &a.channels.dock
	d.previewOpen = false
	d.resetFilePreview()
	a.notifyChannelsUI()
}

func (a *App) channelArtifactPreviewModal() {
	if a.channels == nil || !a.channels.dock.previewOpen {
		return
	}
	c := ui.Current()
	p := a.palette
	d := &a.channels.dock
	f := d.previewArtifact
	link := d.previewLink
	loading := d.previewLoading || (link != nil && link.loading)
	topicID := d.previewTopic
	modalW := dialogWidth(780, 96)
	bodyH := dialogHeight(520, 220)
	if !isArtifactPatch(f) && !isMarkdownPath(f.Name) && editor.LanguageFor(f.Name) != nil {
		modalW = dialogWidth(960, 96)
		bodyH = dialogHeight(640, 220)
	}

	renderMarkdown := isMarkdownPath(f.Name) && !isArtifactPatch(f) && d.previewText != ""
	source := ui.NewSignal(false)
	open := ui.NewSignal(true)
	panelDialog(open, func(panel ui.Element) {
		title := t("共享文件预览弹窗", "Shared file preview dialog")
		if link != nil {
			title = t("文件预览弹窗", "File preview dialog")
		}
		panel.Label(title).Style(
			style.Width(modalW),
			style.Padding(14),
			style.MaxWidth(style.Percent(100)),
			style.Overflow(style.Clip),
		)
		panel.Children(func() {
			pillText := t("文件", "File")
			pillTint := p.Brand
			if f.Kind == "patch" {
				pillText = t("补丁", "Patch")
				pillTint = p.Amber
			}
			ui.Column().Style(style.Width(style.Fill), style.Gap(10)).Children(func() {
				// Header bar.
				ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center), style.Wrap(true)).Children(func() {
					if link != nil && !loading && d.previewErr == "" {
						if link.Source == "deliverable" {
							pillText, pillTint = t("成果快照", "Deliverable snapshot"), p.Green
						} else {
							pillText, pillTint = t("实时文件", "Live file"), p.Amber
						}
					}
					a.workKindBadge(pillText, pillTint)
					ui.Column().Style(style.Grow(1), style.MinWidth(180), style.Gap(2)).Children(func() {
						ui.Text(f.Name).Style(panelTitle(p.Ink), style.SingleLine(true), style.Ellipsis("…")).Tooltip(f.Name)
						meta := fmt.Sprintf("E%d v%d · %s · %s", f.ID, f.Version, f.Author, formatArtifactSize(f.Size))
						if link != nil {
							meta = fmt.Sprintf("#%d · %s", f.Message, formatArtifactSize(f.Size))
							if loading || d.previewErr != "" {
								meta = fmt.Sprintf("#%d", f.Message)
							} else if link.StartLine > 0 {
								meta += channelPreviewLineLabel(link)
							}
							if link.Source == "deliverable" && len(link.Digest) >= 12 {
								meta += " · SHA-256 " + link.Digest[:12]
							}
						}
						if link == nil && !d.previewTruncated && d.previewText != "" {
							lines := 1 + strings.Count(strings.TrimSuffix(d.previewText, "\n"), "\n")
							meta += fmt.Sprintf(t(" · 共 %d 行", " · %d lines"), lines)
						}
						if d.previewImageW > 0 && d.previewImageH > 0 {
							meta += fmt.Sprintf(" · %d × %d", d.previewImageW, d.previewImageH)
						}
						ui.Text(meta).Style(style.FontSize(11), style.TextColor(p.Muted), style.SingleLine(true), style.Ellipsis("…"))
					})
					if renderMarkdown {
						ui.DynamicOn(source.Get, func(raw bool) {
							label := t("源码", "Source")
							if raw {
								label = t("预览", "Preview")
							}
							a.workGhostAction("art-prev-source", "", label, "", false, func() { source.Set(!raw) })
						})
					}
					if d.previewImageSrc != nil {
						if isArtifactSVG(f) {
							a.workGhostAction("art-prev-copy-svg", "copy", t("复制 SVG 源码", "Copy SVG source"), "", false, func() { c.WriteClipboard(string(d.previewImageRaw)) })
						} else {
							a.workGhostAction("art-prev-copy-img", "copy", t("复制图片", "Copy image"), "", false, func() {
								a.copyPreviewImage(c, d.previewImageRaw)
							})
						}
					} else if !loading && d.previewErr == "" && !d.previewBinary {
						a.workGhostAction("art-prev-copy-text", "copy", t("复制内容", "Copy"), "", false, func() {
							c.WriteClipboard(d.previewText)
							c.AddToast(ui.Toast{ID: "artifact-copy", Title: t("已复制内容", "Copied"), Type: "success"})
						})
					}
					if link == nil && !loading && d.previewErr == "" {
						a.workGhostAction("art-prev-open", "folder-open", t("用系统打开", "Open externally"), "", false, func() {
							a.openTopicArtifactExternal(topicID, f)
						})
						a.workGhostAction("art-prev-save", "save", t("另存为", "Save as"), "", true, func() {
							a.saveTopicArtifact(topicID, f)
						})
					}
					a.iconButton("x", t("关闭", "Close"), func() { open.Set(false) })
				})
				ui.Box().Style(style.Width(style.Fill), style.Height(1), style.Background(p.Hairline))

				// Body content.
				switch {
				case loading:
					ui.Text(t("正在加载文件…", "Loading file…")).Style(style.Padding(20), style.TextColor(p.Muted))
				case d.previewErr != "":
					ui.Column().Style(style.Width(style.Fill), style.Padding(20), style.Gap(6), style.Align(style.Center)).Children(func() {
						ui.Text(t("无法预览该文件", "Could not preview this file")).Style(style.FontSize(13), style.FontWeight(600), style.TextColor(p.Red))
						ui.Text(d.previewErr).Style(style.FontSize(12), style.TextColor(p.Muted))
					})
				case d.previewImageSrc != nil:
					imgW, imgH := float32(d.previewImageW), float32(d.previewImageH)
					drawW := func() float32 { w, _ := imagePreviewSize(imgW, imgH, modalW(), bodyH()+120); return w }
					drawH := func() float32 { _, h := imagePreviewSize(imgW, imgH, modalW(), bodyH()+120); return h }
					ui.Row().Style(style.Width(style.Fill), style.Justify(style.Center), style.Align(style.Center), style.Padding(8)).Children(func() {
						ui.Box().Style(style.Width(drawW), style.Height(drawH), style.Radius(8), style.BorderWidth(1), style.BorderColor(p.Hairline), style.Background(p.Raised), style.Overflow(style.Clip)).Children(func() {
							ui.Image(func() ui.ImageSource { return d.previewImageSrc }).Fit(ui.Contain).Label(t("预览图片", "Preview image")).Style(style.Width(style.Fill), style.Height(style.Fill))
						})
					})
				case d.previewBinary:
					ui.Column().Style(style.Width(style.Fill), style.Padding(18), style.Gap(8), panelCardStyle(p)).Children(func() {
						ui.Text(t("二进制文件，暂不支持直接预览。", "Binary file; inline preview is not available.")).Style(style.FontSize(13), style.FontWeight(600), style.TextColor(p.Ink))
						infoRow := func(k, v string) {
							if v == "" {
								return
							}
							ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
								ui.Text(k).Style(style.Width(72), style.FontSize(11.5), style.TextColor(p.Muted), style.NoShrink(true))
								ui.Text(v).Style(style.Grow(1), style.MinWidth(0), style.Font(homeMonoFont), style.FontSize(11), style.TextColor(p.Ink), style.SingleLine(true), style.Ellipsis("…")).Tooltip(v)
							})
						}
						infoRow(t("文件名", "Name"), f.Name)
						infoRow(t("MIME 类型", "MIME"), f.Mime)
						infoRow(t("文件大小", "Size"), formatArtifactSize(f.Size))
						if link != nil {
							return
						}
						infoRow("SHA-256", f.Digest)
						ui.Row().Style(style.Gap(8), style.Padding(6, 0, 0, 0)).Children(func() {
							ui.Button(t("用系统打开", "Open externally")).OnClick(func() { a.openTopicArtifactExternal(topicID, f) })
							panelPrimaryButton(t("另存为", "Save as")).OnClick(func() { a.saveTopicArtifact(topicID, f) })
						})
					})
				default:
					if d.previewTruncated && link != nil {
						ui.Text(t("仅显示部分文件内容", "Showing part of the file")).Style(style.FontSize(11.5), style.TextColor(p.Amber))
					} else if d.previewTruncated {
						ui.Row().Style(style.Width(style.Fill), style.Padding(6, 10), style.Radius(7), style.Background(hexaAlpha(p.Amber, 0.10)), style.Align(style.Center)).Children(func() {
							ui.Text(t("文件较大，仅展示前 256 KB 内容。可点击「另存为」或「用系统打开」查看完整文件。", "Large file; showing first 256 KB. Use Save as or Open externally for the full file.")).Style(style.FontSize(11.5), style.TextColor(p.Amber))
						})
					}
					content := d.previewText
					ui.DynamicOn(source.Get, func(raw bool) {
						a.artifactTextBody(topicID, f, link, content, renderMarkdown && !raw, bodyH)
					})
				}
			})
		})
	})
	ui.Watch(open.Get, func(shown, _ bool) {
		if !shown {
			a.closeArtifactPreview()
		}
	})
}

func channelPreviewLineLabel(link *channelLinkedPreview) string {
	label := fmt.Sprintf(t(" · 共 %d 行", " · %d lines"), link.TotalLines)
	if link.Truncated {
		label = fmt.Sprintf(t(" · 已加载第 %d–%d 行", " · Loaded lines %d–%d"), link.StartLine, link.EndLine)
	}
	if link.highlight {
		if link.TargetEndLine > link.TargetLine {
			label += fmt.Sprintf(t(" · 引用第 %d–%d 行", " · Referenced lines %d–%d"), link.TargetLine, link.TargetEndLine)
		} else {
			label += fmt.Sprintf(t(" · 引用第 %d 行", " · Referenced line %d"), link.TargetLine)
		}
	}
	return label
}

func (a *App) channelCodeEditor(name, content string, link *channelLinkedPreview) *editor.State {
	st := newReadOnlyFileEditor(name, content)
	a.applyEditorOptions(st)
	st.Theme = a.readOnlyEditorTheme()
	st.LineNumbers = editor.LineNumbersOn
	if link != nil && link.highlight && link.TargetLine >= 1 && link.TargetLine <= link.EndLine {
		first := link.TargetLine - 1
		st.GoTo(editor.Pos{Line: first})
		st.LineBackgrounds = []editor.LineBackground{{First: first, Last: min(link.TargetEndLine, link.EndLine) - 1, Color: a.palette.Amber.Alpha(0.18)}}
	}
	return st
}

func (a *App) artifactTextBody(topicID string, f channels.Artifact, link *channelLinkedPreview, content string, rendered bool, bodyH func() float32) {
	p := a.palette
	patch := isArtifactPatch(f)
	if !rendered && !patch && !isMarkdownPath(f.Name) && content != "" && editor.LanguageFor(f.Name) != nil {
		st := a.channelCodeEditor(f.Name, content, link)
		ui.Box().Style(style.Width(style.Fill), style.Height(bodyH), style.Radius(9), style.Overflow(style.Clip), style.BorderWidth(1), style.BorderColor(p.CardEdge)).Children(func() {
			editor.View(st).Style(style.Width(style.Fill), style.Height(style.Fill))
		})
		return
	}
	key := fmt.Sprintf("art-prev-scroll:%s:%d:%d:%s:%t", topicID, f.Message, f.Version, f.Name, rendered)
	if link != nil {
		key += fmt.Sprintf(":%s:%d", link.Path, link.TargetLine)
	}
	ui.ScrollView().TrackScroll(a.scrollState(key)).Key(key).Style(style.Width(style.Fill), style.Height(bodyH), style.Padding(10, 12), style.Radius(9), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.CardEdge), style.Gap(1)).Children(func() {
		if rendered {
			ui.Column().Style(style.Width(style.Fill), style.Padding(6, 8)).Children(func() {
				markdown.View(content, &markdown.Options{Theme: a.markdownTheme(), WrapCode: true, OnLink: func(url string) bool {
					if strings.HasPrefix(url, "http://") || strings.HasPrefix(url, "https://") || strings.HasPrefix(url, "mailto:") {
						a.openPreviewLink(url)
					}
					return true
				}})
			})
			return
		}
		if content == "" {
			content = t("（空文件）", "(empty file)")
		}
		for index, ln := range strings.Split(content, "\n") {
			fg := p.Ink
			var bg style.Color
			hasBg := false
			if patch {
				switch {
				case strings.HasPrefix(ln, "+++") || strings.HasPrefix(ln, "---") || strings.HasPrefix(ln, "diff ") || strings.HasPrefix(ln, "index "):
					fg = p.Muted
				case strings.HasPrefix(ln, "@@"):
					fg = p.Brand
					bg = hexaAlpha(p.Brand, 0.08)
					hasBg = true
				case strings.HasPrefix(ln, "+"):
					fg = p.Green
					bg = hexaAlpha(p.Green, 0.10)
					hasBg = true
				case strings.HasPrefix(ln, "-"):
					fg = p.Red
					bg = hexaAlpha(p.Red, 0.10)
					hasBg = true
				}
			}
			row := ui.Row().Style(style.Width(style.Fill), style.Padding(0, 4), style.Radius(3))
			if link != nil && link.highlight {
				line := link.StartLine + index
				if line >= link.TargetLine && line <= link.TargetEndLine {
					bg = hexaAlpha(p.Brand, 0.15)
					hasBg = true
				}
			}
			if hasBg {
				row.Style(style.Background(bg))
			}
			row.Children(func() {
				ui.Text(ln).Style(style.Font(homeMonoFont), style.FontSize(11.5), style.TextColor(fg), style.Width(style.Fill))
			})
		}
	})
}

func (a *App) channelWorkspaceTaskRelations(top channels.Topic, w channels.Workspace) {
	rels := w.TaskRelations()
	if len(rels) == 0 {
		ui.Text(t("暂无任务。向成员发送消息后，可在这里查看进度和结果。", "No tasks yet. Send a message to see progress and results here.")).Style(style.Width(style.Fill), style.FontSize(actionFont), style.TextColor(a.palette.Muted))
		return
	}
	// Keep work that needs attention ahead of answered requests.
	priority := func(status string) int {
		switch status {
		case "待决", "阻塞", "失败":
			return 0
		case "进行中", "执行中", "等待响应":
			return 1
		default:
			return 2
		}
	}
	sort.SliceStable(rels, func(i, j int) bool { return priority(rels[i].Status) < priority(rels[j].Status) })
	st := &a.channels.dock
	p := a.palette
	const initialRelLimit = 4
	limit := len(rels)
	if !st.workRelationsAll && limit > initialRelLimit {
		limit = initialRelLimit
	}
	ui.Column().Key("work-task-relations").Style(style.Width(style.Fill), style.Gap(7)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
			ui.Text(t("当前任务", "Current tasks")).Style(style.FontSize(sectionTitleFont), style.FontWeight(600), style.TextColor(p.Ink))
			ui.Row().Style(style.Height(22), style.Padding(0, 7), style.Radius(11), style.Align(style.Center), style.Background(p.Chip)).Children(func() {
				ui.Text(fmt.Sprint(len(rels))).Style(style.FontSize(11), style.FontWeight(600), style.TextColor(p.Muted))
			})
			ui.Box().Style(style.Grow(1))
		})
		ui.Column().Style(style.Width(style.Fill), style.Padding(6), style.Gap(6), panelCardStyle(p)).Children(func() {
			for i := 0; i < limit; i++ {
				rel := rels[i]
				tint := taskRelationStatusColor(rel.Status, p)
				ui.Column().Key(fmt.Sprintf("task-rel:%d:%d", rel.RootID, i)).Style(style.Width(style.Fill), style.Padding(10, 11), style.Gap(6), style.Radius(panelRowRadius), style.Background(p.DrawerWell)).Children(func() {
					taskText := cleanChannelPreviewText(rel.Task)
					ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
						a.workRefJumpTag(fmt.Sprintf("rel-root:%d:%d", rel.RootID, i), top.ID, rel.RootID)
						ui.Text(taskText).Style(style.FontSize(listItemFont), style.FontWeight(600), style.TextColor(p.Ink), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…")).Tooltip(taskText)
						a.workKindBadge(workLabel(rel.Status), tint)
					})
					var chain []string
					if len(rel.Assignees) > 0 {
						chain = append(chain, fmt.Sprintf(t("负责人 %s", "Owner %s"), strings.Join(rel.Assignees, "、")))
					}
					if len(rel.Verifiers) > 0 {
						verText := strings.Join(rel.Verifiers, "、")
						if rel.Verdict != "" {
							verText += " (" + rel.Verdict + ")"
						}
						chain = append(chain, fmt.Sprintf(t("验证 %s", "Verified %s"), verText))
					}
					open := st.workDetailRoot == rel.RootID
					ui.Row().Style(style.Width(style.Fill), style.Gap(4), style.Align(style.Center)).Children(func() {
						label := strings.Join(chain, " → ")
						ui.Text(label).Style(style.Grow(1), style.MinWidth(0), style.FontSize(metaFont), style.TextColor(p.Muted), style.MaxLines(2)).Tooltip(label)
						more := t("任务详情", "Task details")
						if open {
							more = t("收起详情", "Hide details")
						}
						a.workGhostAction(fmt.Sprintf("task-details:%d", rel.RootID), "", more, "", false, func() {
							if open {
								st.workDetailRoot = 0
							} else {
								st.workDetailRoot = rel.RootID
							}
						})
					})
					if rel.Result != "" {
						resultText := cleanChannelPreviewText(rel.Result)
						ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
							ui.Text(t("结果：", "Result: ")+resultText).Style(style.FontSize(metaFont), style.TextColor(p.Ink), style.Grow(1), style.MinWidth(0), style.MaxLines(2), style.Ellipsis("…")).Tooltip(resultText)
							if rel.LatestID > 0 && rel.LatestID != rel.RootID {
								a.workRefJumpTag(fmt.Sprintf("rel-last:%d:%d", rel.LatestID, i), top.ID, rel.LatestID)
							}
						})
					}
					if open {
						a.channelTaskDetails(top, w, rel)
					}
				})
			}
		})
		if len(rels) > initialRelLimit {
			moreLabel := fmt.Sprintf(t("展开剩余 %d 个任务", "Show %d more tasks"), len(rels)-initialRelLimit)
			if st.workRelationsAll {
				moreLabel = t("收起任务", "Show fewer tasks")
			}
			moreBtn := ui.ButtonBase().Key("work-rels-more").Style(style.Width(style.Fill), style.Height(30), style.Radius(9), style.Align(style.Center), style.Justify(style.Center), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.CardEdge)).Label(moreLabel)
			moreBtn.Style(style.Hover(style.Background(p.Hover)))
			moreBtn.Children(func() {
				ui.Text(moreLabel).Style(style.FontSize(metaFont), style.FontWeight(500), style.TextColor(p.Muted))
			})
			moreBtn.OnClick(func() {
				st.workRelationsAll = !st.workRelationsAll
			})
		}
	})
}

// Expand only the selected task, keeping the overview independent of history size.
func (a *App) channelTaskDetails(top channels.Topic, w channels.Workspace, rel channels.TaskRelation) {
	p := a.palette
	st := &a.channels.dock
	files := map[int64]channels.Artifact{}
	for _, file := range st.artifacts {
		files[file.Message] = file
	}
	type taskStep struct {
		turn      channels.WorkTurn
		line      string
		badge     string
		badgeTint style.Color
		file      channels.Artifact
		hasFile   bool
	}
	var steps []taskStep
	for _, turn := range w.Turns {
		if turn.Root != rel.RootID {
			continue
		}
		line := cleanChannelPreviewText(turn.Summary)
		badge := ""
		badgeTint := p.Muted
		switch turn.Status {
		case channels.MessageStreaming:
			line = t("执行中", "Running")
			badge = t("执行中", "Running")
			badgeTint = p.Brand
		case channels.MessageError:
			line = t("执行失败", "Failed")
			badge = t("失败", "Failed")
			badgeTint = p.Red
		case channels.MessageCancelled:
			line = t("已取消", "Cancelled")
			badge = t("已取消", "Cancelled")
			badgeTint = p.Amber
		default:
			switch {
			case turn.Action == "verify_report" && turn.Verdict == "pass":
				badge = t("验收通过", "Verified pass")
				badgeTint = p.Green
			case turn.Action == "verify_report" && turn.Verdict == "fail":
				badge = t("验收未通过", "Verification failed")
				badgeTint = p.Red
			case turn.Action == "verify_report" && turn.Verdict == "blocked":
				badge = t("验收阻塞", "Verification blocked")
				badgeTint = p.Amber
			case turn.Action == "verify_request":
				badge = t("等待验收", "Pending verify")
				badgeTint = p.Amber
			case turn.Action == "member_assign" || turn.Action == "member_ask":
				badge = t("派发", "Dispatch")
				badgeTint = p.Brand
			case turn.Action == "task_complete" || turn.Stop == "完成":
				badge = t("已完成", "Completed")
				badgeTint = p.Green
			case turn.Action == "task_block" || turn.Stop == "阻塞":
				badge = t("阻塞", "Blocked")
				badgeTint = p.Amber
			case turn.Action == "task_request_decision" || turn.Stop == "待决":
				badge = t("待决", "Decision")
				badgeTint = p.Amber
			}
		}
		file, hasFile := files[turn.ID]
		if hasFile {
			line = fmt.Sprintf("%s · v%d", file.Name, file.Version)
			if badge == "" {
				badge = t("交付物", "Artifact")
				badgeTint = p.Brand
			}
		}
		if line == "" {
			continue
		}
		steps = append(steps, taskStep{
			turn:      turn,
			line:      line,
			badge:     badge,
			badgeTint: badgeTint,
			file:      file,
			hasFile:   hasFile,
		})
	}
	if len(steps) == 0 {
		return
	}
	ui.Box().Style(style.Width(style.Fill), style.Height(1), style.Background(p.Hairline))
	for i, step := range steps {
		branch := "├─"
		if i == len(steps)-1 {
			branch = "└─"
		}
		ui.Row().Style(style.Width(style.Fill), style.Gap(5), style.Align(style.Center)).Children(func() {
			ui.Text(branch).Style(style.Font(homeMonoFont), style.FontSize(11), style.TextColor(p.Faint), style.NoShrink(true))
			a.workRefJumpTag(fmt.Sprintf("task-step:%d", step.turn.ID), top.ID, step.turn.ID)
			label := step.turn.Author + " · " + step.line
			ui.Text(label).Style(style.Grow(1), style.MinWidth(0), style.FontSize(metaFont), style.TextColor(p.Ink), style.MaxLines(3)).Tooltip(label)
			if step.badge != "" {
				a.workKindBadge(step.badge, step.badgeTint)
			}
			if step.hasFile {
				a.workGhostAction(fmt.Sprintf("task-file-prev:%d", step.turn.ID), "expand", t("预览", "Preview"), step.file.Name, true, func() { a.openArtifactPreview(top.ID, step.file) })
				a.workGhostAction(fmt.Sprintf("task-file:%d", step.turn.ID), "folder", t("另存为", "Save as"), step.file.Name, false, func() { a.saveTopicArtifact(top.ID, step.file) })
			}
		})
	}
}

func (a *App) channelWorkspaceContextPanel(top channels.Topic, w channels.Workspace) {
	ch, ok := a.activeChannel()
	if !ok || len(ch.Members) == 0 {
		return
	}
	p := a.palette
	var syncMap map[string]channels.TopicMemberSync
	var latestMsgID int64
	if a.channels != nil {
		syncMap = a.channels.memberSync[top.ID]
		latestMsgID = a.channels.topicPubLatest[top.ID]
	}
	ui.Column().Key("work-context-mgmt").Style(style.Width(style.Fill), style.Gap(7)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
			ui.Text(t("上下文管理", "Context management")).Style(style.FontSize(sectionTitleFont), style.FontWeight(600), style.TextColor(p.Ink), style.Grow(1))
			if latestMsgID > 0 {
				a.workRefTag(fmt.Sprintf(t("最新 #%d", "Latest #%d"), latestMsgID))
			}
		})
		ui.Column().Style(style.Width(style.Fill), style.Padding(6), style.Gap(6), panelCardStyle(p)).Children(func() {
			for _, m := range ch.Members {
				if !m.Enabled {
					continue
				}
				mem := m
				snap := a.channelSessionSnapshot(ch.ID, top.ID, mem.ID)
				sy, hasSync := syncMap[mem.ID]
				ui.Column().Key("ctx-mem:"+mem.ID).Style(style.Width(style.Fill), style.Padding(10, 11), style.Gap(6), style.Radius(panelRowRadius), style.Background(p.DrawerWell)).Children(func() {
					ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
						a.workAuthorAvatar(mem.ID, mem.Label())
						ui.Text(mem.Label()).Style(style.FontSize(listItemFont), style.FontWeight(600), style.TextColor(p.Ink), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
						switch {
						case !ch.Collaboration.SharedChatEnabled():
							a.workKindBadge(t("未共享", "Not shared"), p.Muted)
						case !hasSync || (sy.LastSeenMsgID == 0 && sy.UnreadCount == 0):
							a.workKindBadge(t("尚未同步", "Not synced"), p.Muted)
						case sy.UnreadCount > 0:
							a.workKindBadge(fmt.Sprintf(t("未读 %d", "%d unread"), sy.UnreadCount), p.Amber)
						default:
							a.workKindBadge(t("已同步", "Synced"), p.Green)
						}
					})
					var usageText string
					source := t("客户端 ", "Client ")
					if mem.BillionContext {
						if last := latestMeasuredContext(a.channels.messages[top.ID], mem.ID); last != nil {
							snap.UsageUsed, snap.UsageSize = last.WindowUsed(), last.Size
							source = t("上轮实测 ", "Last measured ")
						}
					}
					var pct float64
					usageTint := p.Brand
					switch {
					case snap.UsageUsed > 0 && snap.UsageSize > 0:
						pct = float64(snap.UsageUsed) / float64(snap.UsageSize)
						if pct > 1 {
							pct = 1
						}
						usageText = fmt.Sprintf("%s / %s (%.0f%%)", formatTokenCount(snap.UsageUsed), formatTokenCount(snap.UsageSize), pct*100)
						if mem.BillionContext && source == t("客户端 ", "Client ") {
							usageTint = p.Muted
						} else if pct >= 0.90 {
							usageTint = p.Red
						} else if pct >= 0.75 {
							usageTint = p.Amber
						}
					case snap.UsageUsed > 0:
						usageText = fmt.Sprintf("%s tokens", formatTokenCount(snap.UsageUsed))
					case w.MemberTokens[mem.ID] > 0:
						usageText = fmt.Sprintf(t("累计 +%s tokens", "+%s tokens"), formatTokenCount(w.MemberTokens[mem.ID]))
					default:
						usageText = t("未上报", "Unreported")
					}
					ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
						ui.Text(t("上下文用量", "Context")).Style(style.FontSize(metaFont), style.TextColor(p.Muted), style.NoShrink(true))
						ui.Text(source+usageText).Style(style.FontSize(metaFont), style.FontWeight(500), style.TextColor(p.Ink), style.Grow(1), style.TextAlign(style.End), style.SingleLine(true), style.Ellipsis("…"))
					})
					if snap.UsageUsed > 0 && snap.UsageSize > 0 {
						ui.Box().Style(style.Width(style.Fill), style.Height(4), style.Radius(2), style.Background(p.Chip)).Children(func() {
							ui.Box().Style(style.Width(style.Percent(float32(pct*100))), style.Height(style.Fill), style.Radius(2), style.Background(usageTint))
						})
					}
					ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
						compText := fmt.Sprintf(t("估算压缩 %d 次", "~%d compactions"), snap.Compactions)
						if snap.Resets > 0 {
							compText += fmt.Sprintf(t(" · 重置 %d 次", " · %d resets"), snap.Resets)
						}
						ui.Text(compText).Style(style.FontSize(badgeFont), style.TextColor(p.Muted), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
						if hasSync && sy.LastSeenMsgID > 0 {
							ui.Row().Style(style.Align(style.Center), style.Gap(4), style.NoShrink(true)).Children(func() {
								ui.Text(t("同步至", "Synced")).Style(style.FontSize(badgeFont), style.TextColor(p.Muted))
								a.workRefJumpTag("ctx-sync:"+mem.ID, top.ID, sy.LastSeenMsgID)
							})
						}
					})
				})
			}
		})
	})
}

func (a *App) chatTaskSummaries(ch channels.Channel, top channels.Topic) map[int64]string {
	if ch.IsDM() || !settingsBool(a.settingsValues, false, "ui", "showCollaborationSummary") || a.channels.dock.topicID != top.ID {
		return nil
	}
	result := map[int64]string{}
	for _, rel := range a.channels.dock.work.TaskRelations() {
		if len(rel.Assignees) < 2 {
			continue
		}
		result[rel.RootID] = fmt.Sprintf(t("协作 · %s · %s", "Team · %s · %s"), strings.Join(rel.Assignees, ", "), workLabel(rel.Status))
	}
	return result
}

func artifactThumbnailEligible(f channels.Artifact) bool {
	return !f.SourceOnly && f.ID > 0 && f.Version > 0 && f.Digest != "" &&
		f.Size > 0 && f.Size <= channels.MaxReplicatedArtifact &&
		(isDeliverableHTML(f) || isArtifactImage(f) || strings.HasSuffix(strings.ToLower(f.Name), ".svg"))
}

func (a *App) channelArtifactThumbnails(channelID, topicID string, files []channels.Message, artifacts map[int64]channels.Artifact) map[int64]bool {
	rendered := map[int64]bool{}
	var visual []channels.Artifact
	for _, msg := range files {
		f := artifacts[msg.ID]
		if artifactThumbnailEligible(f) && (!isDeliverableHTML(f) || a.win != nil) {
			visual = append(visual, f)
			if len(visual) == 2 {
				break
			}
		}
	}
	if len(visual) == 0 {
		return rendered
	}
	ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Padding(5, 14, 0, 14), style.Align(style.Start)).Children(func() {
		for _, f := range visual {
			rendered[f.Message] = a.channelArtifactThumbnail(channelID, topicID, f)
		}
	})
	return rendered
}

func (a *App) channelArtifactThumbnail(channelID, topicID string, f channels.Artifact) bool {
	p := a.palette
	key := fmt.Sprintf("%s:%s:%d:%d:%s", channelID, topicID, f.ID, f.Version, f.Digest)
	c := &a.channels.artifactThumbs
	e := c.acquire(key)
	if e == nil {
		return false
	}
	ui.OnCleanup(func() { c.release(key, e) })
	rev := ui.NewSignal(e.rev)
	ui.OnFrame(func(ui.Frame) bool {
		if e.phase == "queued" && c.active < artifactThumbWorkers {
			a.loadArtifactThumbnail(channelID, topicID, f, c, key, e)
		}
		rev.Set(e.rev)
		return e.phase != "ready" && e.phase != "unavailable"
	})
	open := func() {
		if isDeliverableHTML(f) {
			a.openDeliverableHTML(topicID, f)
		} else {
			a.openArtifactPreview(topicID, f)
		}
	}
	ui.Column().Key("artifact-thumb:"+key).Style(style.Grow(1), style.MinWidth(0), style.MaxWidth(420), style.Radius(10), style.Background(p.Raised), style.Gap(4)).Children(func() {
		ui.DynamicOn(rev.Get, func(uint64) {
			if e.phase == "rendering" && e.web != nil {
				ui.WebView(e.web).Style(style.Width(style.Fill), style.Height(170))
				ui.AfterFrame(func() {
					if c.items[key] == e && e.phase == "rendering" && !e.loadStarted {
						e.loadStarted = true
						if err := e.web.Page().LoadURL(e.preview.URL); err != nil {
							c.finish(e, nil)
						}
					}
				})
				return
			}
			if e.src != nil {
				ui.ButtonBase().Label(t("预览 ", "Preview ")+f.Name).Style(style.Width(style.Fill), style.Height(170), style.Padding(0), style.Radius(10)).OnClick(open).Children(func() {
					ui.Image(func() ui.ImageSource { return e.src }).Fit(ui.Contain).Style(style.Width(style.Fill), style.Height(style.Fill), style.Radius(10))
				})
				return
			}
			label := t("正在生成预览…", "Preparing preview…")
			height := float32(170)
			if e.phase == "unavailable" {
				label = t("点击打开完整预览", "Open full preview")
				height = 64
			}
			ui.ButtonBase().Style(style.Width(style.Fill), style.Height(height), style.Radius(10)).Label(label).OnClick(open).Children(func() {
				ui.Text(label).Style(style.FontSize(12), style.TextColor(p.Muted))
			})
		})
		ui.ButtonBase().Style(style.Width(style.Fill), style.Padding(6, 9), style.Radius(7), style.Hover(style.Background(p.Hover))).Label(f.Name).Tooltip(t("打开完整预览", "Open full preview")).OnClick(open).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
				ui.Text(f.Name).Style(style.Grow(1), style.SingleLine(true), style.Ellipsis("…"), style.FontSize(12), style.TextColor(p.Ink))
			})
		})
	})
	return true
}

func (a *App) loadArtifactThumbnail(channelID, topicID string, f channels.Artifact, c *artifactThumbnailCache, key string, e *artifactThumbnail) {
	e.phase = "fetching"
	c.active++
	gw := a.channelGW()
	html := isDeliverableHTML(f)
	// A headless tester has no native surface to snapshot.
	if html && a.win == nil {
		c.finish(e, nil)
		return
	}
	go func() {
		_, data, err := gw.readDeliverableArtifact(channelID, topicID, f)
		var src ui.ImageSource
		var pv *htmlbundle.Preview
		if err == nil {
			if html {
				mime := f.Mime
				if mime != htmlbundle.MIME {
					mime = "text/html"
				}
				pv, err = htmlbundle.StartRenderedThumbnailPreview(data, mime)
			} else {
				svg := strings.HasSuffix(strings.ToLower(f.Name), ".svg") || strings.HasPrefix(f.Mime, "image/svg")
				src = decodeArtifactThumbnail(data, svg)
			}
		}
		a.post(func() {
			if c.items[key] != e {
				c.active--
				if pv != nil {
					pv.Close()
				}
				return
			}
			if err != nil || pv == nil {
				c.finish(e, src)
				return
			}
			if e.refs == 0 {
				pv.Close()
				c.active--
				delete(c.items, key)
				return
			}
			e.preview = pv
			web, err := newThumbnailWebView(a.win, pv)
			if err != nil {
				c.finish(e, nil)
				return
			}
			e.web, e.phase = web, "rendering"
			e.rev++
			var once sync.Once
			web.Page().OnDidFinishLoad(func() {
				once.Do(func() {
					go func() {
						// Wait for a script-driven document's first actual render;
						// retry a blank or early snapshot within a strict deadline.
						var bitmap ui.ImageSource
						for _, settle := range []time.Duration{600 * time.Millisecond, 900 * time.Millisecond, 1400 * time.Millisecond} {
							time.Sleep(settle)
							if web.IsDestroyed() {
								break
							}
							png, captureErr := web.CapturePage()
							if captureErr == nil && nonBlankArtifactCapture(png) {
								bitmap = decodeArtifactThumbnail(png, false)
								if bitmap != nil {
									break
								}
							}
						}
						a.post(func() {
							if c.items[key] == e && e.phase == "rendering" {
								c.finish(e, bitmap)
							}
						})
					}()
				})
			})
			time.AfterFunc(10*time.Second, func() {
				a.post(func() {
					if c.items[key] == e && e.phase == "rendering" {
						c.finish(e, nil)
					}
				})
			})
		})
	}()
}

// The selection is independent of the current conversation. Each read is bound
// to the exact published version; changing files revokes the previous web origin.
type deliverableDemo struct {
	title              string
	channelID, topicID string
	file               channels.Artifact
	entries            []channels.Artifact
	loading            bool
	err                string
	preview            *htmlbundle.Preview
	web                *mygo.WebView
	image              ui.ImageSource
	text               string
	binary             bool
	mobile             bool
	load               func() ([]byte, string, error)
	rev, generation    uint64
	returnAnchor       *channelTimelineAnchor
}

func demoContainsArtifact(entries []channels.Artifact, f channels.Artifact) bool {
	return slices.ContainsFunc(entries, func(e channels.Artifact) bool { return e.ID == f.ID && e.Version == f.Version })
}

func (d *deliverableDemo) versions() []channels.Artifact {
	if d.file.ID == 0 {
		return nil
	}
	var found []channels.Artifact
	for _, f := range d.entries {
		if f.ID == d.file.ID && !demoContainsArtifact(found, f) {
			found = append(found, f)
		}
	}
	if !demoContainsArtifact(found, d.file) {
		found = append(found, d.file)
	}
	slices.SortFunc(found, func(x, y channels.Artifact) int { return y.Version - x.Version })
	return found
}

func (d *deliverableDemo) files() []channels.Artifact {
	var out []channels.Artifact
	seen := map[int64]bool{}
	for _, f := range d.entries {
		if f.ID == 0 {
			continue
		}
		if !seen[f.ID] {
			if f.ID == d.file.ID {
				f = d.file
			}
			seen[f.ID] = true
			out = append(out, f)
		}
	}
	if d.file.ID > 0 && !seen[d.file.ID] {
		out = append(out, d.file)
	}
	return out
}

func (a *App) openDeliverableHTML(topicID string, f channelArtifact) {
	if a.channels == nil {
		return
	}
	anchor := a.captureChannelTimeline()
	a.closeDeliverablePreview()
	d := &deliverableDemo{returnAnchor: anchor, title: f.Name, channelID: a.deliverableChannelForTopic(topicID), topicID: topicID, file: f,
		entries: append([]channels.Artifact(nil), a.channelGW().RenderArtifacts(topicID)...)}
	if !demoContainsArtifact(d.entries, f) {
		d.entries = append([]channels.Artifact{f}, d.entries...)
	}
	a.channels.dock.demo = d
	a.loadDemoArtifact(d, f)
	gw := a.channelGW()
	// Fetch metadata only after a user explicitly opens the workspace. File
	// contents are fetched independently on selection, never in a batch.
	go func() {
		files, err := gw.Artifacts(topicID, false)
		a.post(func() {
			if a.channels == nil || a.channels.dock.demo != d || err != nil {
				return
			}
			d.entries = append([]channels.Artifact(nil), files...)
			if !demoContainsArtifact(d.entries, d.file) {
				d.entries = append([]channels.Artifact{d.file}, d.entries...)
			}
			d.rev++
			a.notifyChannelsUI()
		})
	}()
}

func (a *App) loadDemoArtifact(d *deliverableDemo, f channels.Artifact) {
	d.file, d.title = f, f.Name
	gw := a.channelGW()
	channelID, topicID := d.channelID, d.topicID
	d.load = func() ([]byte, string, error) {
		meta, data, err := gw.readDeliverableArtifact(channelID, topicID, f)
		if err == nil && (meta.ID != f.ID || (f.Version > 0 && meta.Version != f.Version) || (f.Digest != "" && meta.Digest != f.Digest)) {
			err = errors.New(t("成果版本校验失败", "Artifact version verification failed"))
		}
		mime := meta.Mime
		if isDeliverableHTML(f) && mime != htmlbundle.MIME {
			mime = "text/html"
		}
		return data, mime, err
	}
	a.loadDemoContent(d)
}

func artifactWorkspaceIcon(f channels.Artifact) string {
	if isDeliverableHTML(f) {
		return "file-code"
	}
	if isArtifactImage(f) || strings.HasSuffix(strings.ToLower(f.Name), ".svg") {
		return "image"
	}
	return "file-text"
}

func (a *App) desktopArtifactPreviewWorkspace(d *deliverableDemo) {
	p := a.palette
	// This is the real middle workspace, not a dialog over the timeline.
	ui.Column().Label(t("隔离 Demo 预览", "Isolated demo preview")).Style(style.Width(style.Fill), style.Height(style.Fill), style.MinHeight(0), style.Gap(0)).Children(func() {
		watchUI(func() uint64 { return d.rev }, func(uint64) {
			ui.Row().Style(style.Width(style.Fill), style.Height(lightsRowHeight), style.Padding(0, 14), style.Gap(8), style.Align(style.Center)).DragWindow().Children(func() {
				a.desktopRevealControls()
				a.desktopTopButton("chevron-left", t("关闭", "Close"), false, func() { a.backFromDeliverablePreview(d) }).Tooltip(t("返回原消息", "Back to conversation"))
				ui.Text(d.title).Style(style.FontSize(16), style.FontWeight(550), style.TextColor(p.Ink), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
				if versions := d.versions(); len(versions) > 0 {
					label := fmt.Sprintf("v%d", d.file.Version)
					if d.file.Version == versions[0].Version {
						label += " " + t("最新", "Latest")
					}
					btn := ui.ButtonBase().Label(t("选择版本", "Select version")).Style(style.Height(29), style.Padding(0, 8), style.Radius(6), style.Gap(5), style.Align(style.Center), style.Background(p.Raised), style.Hover(style.Background(p.Hover)))
					btn.Children(func() {
						ui.Text(label).Style(style.FontSize(12), style.TextColor(p.Ink))
						ui.Icon(Chrome("chevron-down")).Style(style.Width(12), style.Height(12), style.TextColor(p.Muted))
					})
					btn.PopoverMenuButton(func(menu *ui.Menu) {
						for i, f := range versions {
							f := f
							caption := fmt.Sprintf("v%d", f.Version)
							if i == 0 {
								caption += " " + t("最新", "Latest")
							}
							menu.Item(caption).Checked(f.Version == d.file.Version).OnClick(func() {
								if f.Version != d.file.Version {
									a.loadDemoArtifact(d, f)
								}
							})
						}
					})
				}
				ui.Spacer()
				if d.file.ID > 0 {
					a.desktopTopButton("download", t("另存为", "Save as"), false, func() { a.saveTopicArtifact(d.topicID, d.file) })
				}
			})
			ui.Row().Style(style.Width(style.Fill), style.Height(39), style.Align(style.Center), style.Justify(style.Center), style.Gap(7)).Children(func() {
				files := d.files()
				i := slices.IndexFunc(files, func(f channels.Artifact) bool { return f.ID == d.file.ID })
				a.desktopTopButton("chevron-left", t("上一份成果", "Previous artifact"), false, func() {
					if i > 0 {
						a.loadDemoArtifact(d, files[i-1])
					}
				}).Disabled(i <= 0)
				if isDeliverableHTML(d.file) || d.file.ID == 0 {
					a.desktopTopButton("monitor", t("桌面预览", "Desktop preview"), !d.mobile, func() { d.mobile = false; d.rev++; a.notifyChannelsUI() })
					a.desktopTopButton("smartphone", t("手机预览", "Mobile preview"), d.mobile, func() { d.mobile = true; d.rev++; a.notifyChannelsUI() })
				}
				a.desktopTopButton("refresh", t("刷新预览", "Reload preview"), false, func() { a.loadDemoContent(d) }).Disabled(d.loading)
				a.desktopTopButton("chevron-right", t("下一份成果", "Next artifact"), false, func() {
					if i >= 0 && i+1 < len(files) {
						a.loadDemoArtifact(d, files[i+1])
					}
				}).Disabled(i < 0 || i+1 >= len(files))
			})
			ground := mixColor(p.Drawer, p.Brand, .10)
			ui.Box().Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0), style.Padding(16), style.Background(ground), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
				body := ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.MinHeight(0), style.Radius(9), style.Background(p.Surface), style.Overflow(style.Clip))
				if d.mobile && (isDeliverableHTML(d.file) || d.file.ID == 0) {
					body.Style(style.Width(375), style.MaxWidth(style.Percent(100)))
				}
				body.Children(func() {
					switch {
					case d.loading:
						ui.Text(t("正在加载不可变成果…", "Loading immutable artifact…")).Style(style.Padding(20), style.TextColor(p.Muted))
					case d.err != "":
						ui.Text(d.err).Style(style.Padding(20), style.TextColor(p.Red), style.FontSize(13))
						if d.preview != nil {
							ui.Button(t("在浏览器打开隔离预览", "Open isolated preview in browser")).OnClick(func() {
								if err := mygo.Shell.OpenExternal(d.preview.URL); err != nil {
									a.notifyToast(ui.Toast{Title: err.Error(), Type: "error"})
								}
							})
						}
					case d.web != nil:
						ui.WebView(d.web).Label(t("Demo 内容", "Demo content")).Style(style.Width(style.Fill), style.Height(style.Fill))
					case d.preview != nil:
						// The offscreen tester has no native browser surface. An
						// actual window displays the real webview above.
						ui.Text(t("隔离预览已准备就绪", "Isolated preview ready")).Style(style.Padding(16), style.TextColor(p.Muted))
					case d.image != nil:
						ui.Image(func() ui.ImageSource { return d.image }).Fit(ui.Contain).Style(style.Width(style.Fill), style.Height(style.Fill))
					case d.binary:
						ui.Text(t("此文件类型无法直接预览，仍可下载。", "This file type cannot be previewed; you can download it.")).Style(style.Padding(20), style.TextColor(p.Muted))
					default:
						if editor.LanguageFor(d.title) != nil && !isMarkdownPath(d.title) {
							editor.View(a.channelCodeEditor(d.title, d.text, nil)).Style(style.Width(style.Fill), style.Height(style.Fill))
						} else {
							ui.ScrollView().TrackScroll(a.scrollState(fmt.Sprintf("artifact-workspace-text:%s:%d:%d", d.topicID, d.file.ID, d.file.Version))).Style(style.Width(style.Fill), style.Grow(1), style.Padding(20)).Children(func() {
								ui.Text(d.text).Style(style.FontSize(13), style.FontWeight(400), style.TextColor(p.Ink)).Selectable()
							})
						}
					}
				})
			})
			ui.Row().Style(style.Width(style.Fill), style.Height(44), style.Padding(0, 14), style.Align(style.Center), style.Gap(8)).Children(func() {
				ui.Icon(Chrome("shield-check")).Style(style.Width(15), style.Height(15), style.TextColor(p.Muted))
				ui.Text(t("隔离预览 · 不可变版本", "Isolated preview · Immutable version")).Style(style.FontSize(11), style.TextColor(p.Muted), style.Grow(1), style.SingleLine(true), style.Ellipsis("…"))
				if d.file.Message > 0 && d.topicID != "" {
					a.workGhostAction("artifact-workspace-origin", "corner-down-right", t("定位原消息", "Locate original"), "", false, func() { a.returnToArtifactOrigin(d, false) })
					a.workGhostAction("artifact-workspace-feedback", "reply", t("引用并反馈", "Quote and feedback"), "", true, func() { a.returnToArtifactOrigin(d, true) })
				}
			})
		})
	})
}
