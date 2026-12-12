package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/gitwrite"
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
func (a *App) wbCommitMenu(c *ui.Context, m *ui.Menu, log *wbLog, index int) {
	if log == nil || index < 0 || index >= len(log.entries) {
		return
	}
	entry := log.entries[index]
	repo := entry.repo
	commit := entry.commit

	if m.Item(t("复制 Revision Hash", "Copy Revision Hash")).Chosen() {
		c.WriteClipboard(commit.Hash)
		a.workbench.status = t("已复制 Hash：", "Copied hash: ") + wbShortHash(commit.Hash)
		a.workbench.statusErr = false
	}
	if m.Item(t("复制提交信息", "Copy Commit Message")).Chosen() {
		full := commit.Subject
		if strings.TrimSpace(commit.Body) != "" {
			full += "\n\n" + strings.TrimSpace(commit.Body)
		}
		c.WriteClipboard(full)
		a.workbench.status = t("已复制提交信息。", "Copied commit message.")
		a.workbench.statusErr = false
	}
	if m.Item(t("在新标签打开提交", "Open Commit in Tab")).Chosen() {
		a.openCommitTab(repo.project, commit.Hash)
	}
	m.Separator()
	if m.Item(t("从此处新建分支…", "New Branch from Here…")).Chosen() {
		a.openWBNewBranchModal([]*wbRepo{repo}, commit.Hash)
	}
	if m.Item(t("新建标签 (New Tag)…", "New Tag…")).Chosen() {
		a.openWBNewTagModal(repo, commit.Hash)
	}
	m.Separator()
	if !log.multi && m.Item(t("从此提交开始交互式变基…", "Interactive Rebase from Here…")).Chosen() {
		a.openWBInteractiveRebase(log, index)
	}
	a.wbCommitMenuExtra(m, log, index)
	m.Separator()
	if m.Item(t("推送此仓库…", "Push Repository…")).Chosen() {
		a.openWBPushModal([]string{repo.key()})
	}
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
}

func (a *App) wbRebaseModal(c *ui.Context) {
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
	ui.Modal(c, &plan.open, func() {
		ui.Column(c).Width(740).Gap(10).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Text(c, t("交互式变基 (Interactive Rebase)", "Interactive Rebase")).FontSize(14).Bold().TextColor(p.Ink).Grow(1)
				ui.Text(c, fmt.Sprintf(t("%d 个提交", "%d commits"), len(plan.entries))).FontSize(10.5).TextColor(p.Faint)
			})
			ui.Text(c, t("从旧到新重放选中的提交到 HEAD；支持调整顺序、改信息、合并与丢弃。",
				"Replays commits from oldest to newest; reorder, reword, squash, fixup, or drop before starting.")).
				FontSize(10).TextColor(p.Faint).MaxLines(2)
			ui.Box(c).Height(1).Background(p.Separator)
			ui.Scroll(c).MaxHeight(300).Children(func() {
				for i := range plan.entries {
					a.wbRebaseRow(c, plan, i)
				}
			})
			if plan.selected >= 0 && plan.selected < len(plan.entries) {
				entry := &plan.entries[plan.selected]
				if wbRebaseNeedsMessage(entry.Action) {
					ui.Text(c, t("新提交信息", "New commit message")).FontSize(9.5).Bold().TextColor(p.Muted)
					ui.TextArea(c, &entry.Message).FillWidth().Height(64).FontSize(11).Placeholder(t("提交信息", "Commit message"))
				} else {
					ui.Text(c, t("选择 reword 或 squash 后可编辑提交信息。", "Choose reword or squash to edit the commit message.")).
						FontSize(10).TextColor(p.Faint)
				}
			}
			if plan.showTodo {
				var lines []string
				for _, e := range plan.entries {
					lines = append(lines, fmt.Sprintf("%s %s %s", e.Action, wbShortHash(e.Hash), e.Subject))
				}
				ui.Column(c).Padding(8, 10).Radius(6).Background(p.Raised).Border(1, p.Separator).Children(func() {
					ui.Text(c, strings.Join(lines, "\n")).Font(homeMonoFont).FontSize(10).TextColor(p.Muted)
				})
			}
			if plan.err != "" {
				ui.Text(c, plan.err).FontSize(10).TextColor(p.Red).MaxLines(3)
			}
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				todoLabel := t("查看 Git Todo", "View Git Todo")
				if plan.showTodo {
					todoLabel = t("隐藏 Git Todo", "Hide Git Todo")
				}
				if ui.Button(c, todoLabel).FontSize(10).Clicked() {
					plan.showTodo = !plan.showTodo
				}
				if ui.Button(c, t("重置", "Reset")).FontSize(10).Clicked() {
					plan.entries = append([]wbRebaseEntry(nil), plan.initial...)
					plan.selected = 0
					plan.err = ""
				}
				ui.Spacer(c)
				if ui.Button(c, t("取消", "Cancel")).Clicked() {
					plan.open = false
					st.rebase = nil
				}
				if ui.PrimaryButton(c, t("开始变基", "Start Rebase")).Disabled(st.busy).Clicked() {
					if err := wbRebasePlanError(plan); err != "" {
						plan.err = err
						return
					}
					plan.open = false
					st.rebase = nil
					a.wbRebaseStart(plan)
				}
			})
		})
	})
}

func (a *App) wbRebaseRow(c *ui.Context, plan *wbRebasePlan, i int) {
	p := a.palette
	entry := &plan.entries[i]
	row := ui.Row(c).Key(entry.Hash).Height(28).Padding(0, 4).Gap(6).Radius(4).AlignItems(ui.Center)
	if plan.selected == i {
		row.Background(p.SelectedRow)
	} else if row.Hovered() {
		row.Background(p.Hover)
	}
	row.Children(func() {
		button := ui.Button(c, wbRebaseActionLabel(entry.Action)).FontSize(9.5).Height(20).Width(84)
		button.PopoverMenuButton(func(m *ui.Menu) {
			for _, action := range wbRebaseActions {
				if m.Item(wbRebaseActionLabel(action)).Checked(entry.Action == action).Chosen() {
					entry.Action = action
					if wbRebaseNeedsMessage(action) && strings.TrimSpace(entry.Message) == "" {
						entry.Message = entry.Subject
					}
					plan.selected = i
					plan.err = ""
				}
			}
		})
		ui.Text(c, wbShortHash(entry.Hash)).Font(homeMonoFont).FontSize(9.5).TextColor(p.Faint).Width(58)
		subjColor := p.Ink
		if entry.Action == "drop" {
			subjColor = p.Red
		}
		ui.Text(c, entry.Subject).FontSize(11).TextColor(subjColor).Grow(1).MaxLines(1).Ellipsis("…")
		if entry.Action == "drop" {
			ui.Text(c, t("丢弃", "dropped")).FontSize(9).TextColor(p.Red)
		}
		a.iconButton(c, "chevron-up", t("上移", "Move up"), func() {
			if i > 0 {
				plan.entries[i-1], plan.entries[i] = plan.entries[i], plan.entries[i-1]
				plan.selected = i - 1
				plan.err = ""
			}
		})
		a.iconButton(c, "chevron-down", t("下移", "Move down"), func() {
			if i+1 < len(plan.entries) {
				plan.entries[i+1], plan.entries[i] = plan.entries[i], plan.entries[i+1]
				plan.selected = i + 1
				plan.err = ""
			}
		})
	})
	if row.Clicked() {
		plan.selected = i
	}
}

func wbRebaseNeedsMessage(action string) bool {
	return action == "reword" || action == "squash"
}

func wbRebaseActionLabel(action string) string {
	switch action {
	case "pick":
		return t("保留 (pick)", "Pick")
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
	entries := make([]gitwrite.RebaseEntry, 0, len(plan.entries))
	for _, entry := range plan.entries {
		entries = append(entries, gitwrite.RebaseEntry{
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
		writer, err := a.gitWriter()
		if err == nil {
			err = writer.InteractiveRebase(ctx, plan.root, plan.base, entries)
		}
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
