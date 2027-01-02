package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// wbRebaseActions are the verbs the workbench offers, in menu order.
var wbRebaseActions = []string{"pick", "reword", "edit", "squash", "fixup", "drop"}

type wbRebaseEntry struct {
	Hash    string
	Subject string
	Action  string
	Message string
}

type wbRebasePlan struct {
	open     bool
	root     string
	base     string
	initial  []wbRebaseEntry
	entries  []wbRebaseEntry
	selected int
	showTodo bool
	err      string
}

// wbCommitMenu is a log row's IDEA-style secondary click menu.
func (a *App) wbCommitMenu(m *ui.Menu, log *wbLog, index int) {
	c := ui.Current()
	if log == nil || index < 0 || index >= len(log.entries) {
		return
	}
	entry := log.entries[index]
	repo := entry.repo
	commit := entry.commit

	m.Item(t("复制提交哈希", "Copy Revision Hash")).OnClick(func() {
		c.WriteClipboard(commit.Hash)
		a.workbench.status = t("已复制哈希：", "Copied hash: ") + wbShortHash(commit.Hash)
		a.workbench.statusErr = false
	})
	m.Item(t("复制提交信息", "Copy Commit Message")).OnClick(func() {
		full := commit.Subject
		if strings.TrimSpace(commit.Body) != "" {
			full += "\n\n" + strings.TrimSpace(commit.Body)
		}
		c.WriteClipboard(full)
		a.workbench.status = t("已复制提交信息。", "Copied commit message.")
		a.workbench.statusErr = false
	})
	m.Item(t("在新标签打开提交", "Open Commit in Tab")).OnClick(func() {
		a.openCommitTab(repo.project, commit.Hash)
	})
	m.Separator()
	m.Item(t("从此处新建分支…", "New Branch from Here…")).OnClick(func() {
		a.openWBNewBranchModal([]*wbRepo{repo}, commit.Hash)
	})
	m.Item(t("新建标签…", "New Tag…")).OnClick(func() {
		a.openWBNewTagModal(repo, commit.Hash)
	})
	m.Separator()
	if !log.multi {
		m.Item(t("从此提交开始交互式变基…", "Interactive Rebase from Here…")).OnClick(func() {
			a.openWBInteractiveRebase(log, index)
		})
	}
	a.wbCommitMenuExtra(m, log, index)
	m.Separator()
	m.Item(t("推送此仓库…", "Push Repository…")).OnClick(func() {
		a.openWBPushModal([]string{repo.key()})
	})
}

func (a *App) openWBInteractiveRebase(log *wbLog, index int) {
	st := a.workbench
	if st == nil || log == nil || log.multi || index < 0 || index >= len(log.entries) {
		return
	}
	if strings.TrimSpace(log.filter) != "" || log.author != "" || log.datePreset != "" {
		st.status = t("先清除日志过滤条件再变基。", "Clear log filters before rebasing.")
		st.statusErr = true
		return
	}
	oldest := log.entries[index].commit
	if len(oldest.Parents) == 0 {
		st.status = t("根提交暂不支持交互式变基。", "An interactive rebase cannot start at the root commit.")
		st.statusErr = true
		return
	}
	plan := &wbRebasePlan{
		open:     true,
		root:     log.entries[index].repo.root,
		base:     oldest.Hash + "^",
		selected: 0,
	}
	for i := index; i >= 0; i-- {
		commit := log.entries[i].commit
		msg := commit.Subject
		if strings.TrimSpace(commit.Body) != "" {
			msg += "\n\n" + strings.TrimSpace(commit.Body)
		}
		item := wbRebaseEntry{
			Hash:    commit.Hash,
			Subject: commit.Subject,
			Action:  "pick",
			Message: msg,
		}
		plan.entries = append(plan.entries, item)
		plan.initial = append(plan.initial, item)
	}
	st.rebase = plan
	a.refreshModel()
}

func (a *App) wbRebaseModal() {
	st := a.workbench
	if st == nil || st.rebase == nil {
		return
	}
	plan := st.rebase
	if !plan.open {
		st.rebase = nil
		return
	}
	p := a.palette
	modalUI(&plan.open, func() {
		panelForm(740).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Text(t("交互式变基", "Interactive Rebase")).Style(desktopDialogTitle(p), s.Grow(1))
				ui.Textf(t("%d 个提交", "%d commits"), len(plan.entries)).Style(s.FontSize(metaFont), s.TextColor(p.Faint))
				a.desktopTopButton("x", t("关闭", "Close"), false, func() { plan.open = false; st.rebase = nil })
			})
			ui.Text(t("从旧到新重放选中的提交到 HEAD；支持调整顺序、改信息、合并与丢弃。",
				"Replays commits from oldest to newest; reorder, reword, squash, fixup, or drop before starting.")).
				Style(s.FontSize(metaFont), s.TextColor(p.Faint), s.MaxLines(2))
			ui.Box().Style(s.Height(1), s.Background(p.Separator))
			ui.ScrollView().TrackScroll(a.scrollState("wb-rebase-entries")).Style(s.MaxHeight(dialogHeight(300, dialogInsets+220))).Children(func() {
				for i := range plan.entries {
					a.wbRebaseRow(plan, i)
				}
			})
			if plan.selected >= 0 && plan.selected < len(plan.entries) {
				entry := &plan.entries[plan.selected]
				if wbRebaseNeedsMessage(entry.Action) {
					ui.Text(t("新提交信息", "New commit message")).Style(s.FontSize(metaFont), s.FontWeight(s.Bold), s.TextColor(p.Muted))
					panelTextArea(p, bindUI(&entry.Message)).Placeholder(t("提交信息", "Commit message")).Style(s.Width(s.Fill), s.Height(64), s.FontSize(listItemFont))
				} else {
					ui.Text(t("选择改信息或合并后可编辑提交信息。", "Choose reword or squash to edit the commit message.")).
						Style(s.FontSize(metaFont), s.TextColor(p.Faint))
				}
			}
			if plan.showTodo {
				var lines []string
				for _, e := range plan.entries {
					lines = append(lines, fmt.Sprintf("%s %s %s", e.Action, wbShortHash(e.Hash), e.Subject))
				}
				ui.Column().Style(s.Padding(8, 10), s.Radius(panelRowRadius), s.Background(p.Raised), s.BorderWidth(1), s.BorderColor(p.Separator)).Children(func() {
					ui.Text(strings.Join(lines, "\n")).Style(s.Font(homeMonoFont), s.FontSize(metaFont), s.TextColor(p.Muted))
				})
			}
			if plan.err != "" {
				ui.Text(plan.err).Style(s.FontSize(metaFont), s.TextColor(p.Red), s.MaxLines(3))
			}
			panelActions().Children(func() {
				todoLabel := t("查看待办列表", "View Git Todo")
				if plan.showTodo {
					todoLabel = t("隐藏待办列表", "Hide Git Todo")
				}
				ui.Button(todoLabel).Style(s.FontSize(actionFont)).OnClick(func() {
					plan.showTodo = !plan.showTodo
				})
				ui.Button(t("重置", "Reset")).Style(s.FontSize(actionFont)).OnClick(func() {
					plan.entries = append([]wbRebaseEntry(nil), plan.initial...)
					plan.selected = 0
					plan.err = ""
				})
				ui.Spacer()
				dialogSecondaryButton(p, t("取消", "Cancel")).OnClick(func() {
					plan.open = false
					st.rebase = nil
				})
				dialogPrimaryButton(t("开始变基", "Start Rebase")).Disabled(st.busy).OnClick(func() {
					if err := wbRebasePlanError(plan); err != "" {
						plan.err = err
						return
					}
					plan.open = false
					st.rebase = nil
					a.wbRebaseStart(plan)
				})
			})
		})
	})
}

func (a *App) wbRebaseRow(plan *wbRebasePlan, i int) {
	p := a.palette
	entry := &plan.entries[i]
	row := ui.Row().Key(entry.Hash).Style(s.Height(32), s.Padding(0, 8), s.Gap(6), s.Radius(panelRowRadius), s.Align(s.Center))
	if plan.selected == i {
		row.Style(s.Background(p.SelectedRow))
	} else {
		row.Style(s.Hover(s.Background(p.Hover)))
	}
	moved := false
	row.Children(func() {
		button := ui.Button(wbRebaseActionLabel(entry.Action)).Style(s.FontSize(metaFont), s.Height(panelCompactHeight), s.Width(104), s.Radius(panelControlRadius))
		button.PopoverMenuButton(func(m *ui.Menu) {
			for _, action := range wbRebaseActions {
				m.Item(wbRebaseActionLabel(action)).Checked(entry.Action == action).OnClick(func() {
					entry.Action = action
					if wbRebaseNeedsMessage(action) && strings.TrimSpace(entry.Message) == "" {
						entry.Message = entry.Subject
					}
					plan.selected = i
					plan.err = ""
				})
			}
		})
		ui.Text(wbShortHash(entry.Hash)).Style(s.Font(homeMonoFont), s.FontSize(metaFont), s.TextColor(p.Faint), s.Width(58))
		subjColor := p.Ink
		if entry.Action == "drop" {
			subjColor = p.Red
		}
		ui.Text(entry.Subject).Style(s.FontSize(listItemFont), s.TextColor(subjColor), s.Grow(1), s.MaxLines(1), s.Ellipsis("…"))
		if entry.Action == "drop" {
			ui.Text(t("丢弃", "dropped")).Style(s.FontSize(metaFont), s.TextColor(p.Red))
		}
		a.iconButton("chevron-up", t("上移", "Move up"), func() {
			moved = true
			if i > 0 {
				plan.entries[i-1], plan.entries[i] = plan.entries[i], plan.entries[i-1]
				plan.selected = i - 1
				plan.err = ""
			}
		})
		a.iconButton("chevron-down", t("下移", "Move down"), func() {
			moved = true
			if i+1 < len(plan.entries) {
				plan.entries[i+1], plan.entries[i] = plan.entries[i], plan.entries[i+1]
				plan.selected = i + 1
				plan.err = ""
			}
		})
	})
	row.OnClick(func() {
		if moved {
			moved = false
			return
		}
		plan.selected = i
	})
	row.OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind == ui.PointerPress && ev.Button == 0 {
			moved = false
		}
	})
}

func wbRebaseNeedsMessage(action string) bool {
	return action == "reword" || action == "squash"
}

func wbRebaseActionLabel(action string) string {
	switch action {
	case "pick":
		return t("保留", "Pick")
	case "reword":
		return t("改信息", "Reword")
	case "edit":
		return t("停下修改", "Edit")
	case "squash":
		return t("合并", "Squash")
	case "fixup":
		return t("合并丢信息", "Fixup")
	case "drop":
		return t("丢弃", "Drop")
	}
	return action
}

func wbRebasePlanError(plan *wbRebasePlan) string {
	kept := 0
	for _, entry := range plan.entries {
		if entry.Action == "squash" || entry.Action == "fixup" {
			if kept == 0 {
				return t("第一个保留的提交不能是合并或合并丢弃信息。",
					"The first kept commit cannot be Squash or Fixup.")
			}
		}
		if entry.Action != "drop" {
			kept++
		}
		if wbRebaseNeedsMessage(entry.Action) && strings.TrimSpace(entry.Message) == "" {
			return t("改信息或合并的提交需要提交信息。", "Reword and Squash need a commit message.")
		}
	}
	if kept == 0 {
		return t("至少保留一个提交。", "Keep at least one commit.")
	}
	return ""
}

func (a *App) wbRebaseStart(plan *wbRebasePlan) {
	st := a.workbench
	if st == nil || st.busy {
		return
	}
	entries := make([]protocol.GitRebaseEntry, 0, len(plan.entries))
	for _, entry := range plan.entries {
		entries = append(entries, protocol.GitRebaseEntry{
			Action:  entry.Action,
			Hash:    entry.Hash,
			Subject: entry.Subject,
			Message: entry.Message,
		})
	}
	st.busy = true
	st.status = t("正在变基…", "Rebasing…")
	st.statusErr = false
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Second)
		defer cancel()
		gateway := a.git()
		if repo := a.wbRepoByRoot(plan.root); repo != nil {
			gateway = a.gitForProject(repo.project)
		}
		err := gateway.InteractiveRebase(ctx, plan.root, plan.base, entries)
		a.post(func() {
			if a.workbench != st {
				return
			}
			st.busy = false
			st.log = nil
			st.logGeneration++
			if err != nil {
				st.status = fmt.Sprintf(t("变基失败：%s", "Rebase failed: %s"), err.Error())
				st.statusErr = true
				a.refreshWorkbench()
				return
			}
			st.status = t("变基完成。", "Rebase finished.")
			st.statusErr = false
			a.refreshWorkbench()
		})
	}()
}
