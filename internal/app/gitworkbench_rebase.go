package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/gitwrite"
)

// wbRebaseActions are the verbs the workbench offers, in menu order. They are
// git's own names: the todo file is written from them.
var wbRebaseActions = []string{"pick", "reword", "edit", "squash", "fixup", "drop"}

// wbRebaseEntry is one commit in the workbench's rebase plan.
type wbRebaseEntry struct {
	Hash    string
	Subject string
	Action  string
	Message string
}

// wbRebasePlan is the modal's state: the commits from the chosen one to HEAD,
// oldest first, which is the order git's todo uses.
type wbRebasePlan struct {
	open     bool
	root     string
	base     string
	entries  []wbRebaseEntry
	selected int
	err      string
}

// wbCommitMenu is a log row's secondary click.
func (a *App) wbCommitMenu(m *ui.Menu, log *wbLog, index int) {
	if m.Item(t("从此提交开始交互式变基…", "Interactive Rebase from Here…")).Chosen() {
		a.openWBInteractiveRebase(log, index)
	}
	a.wbCommitMenuExtra(m, log, index)
}

// openWBInteractiveRebase fills the plan from the loaded page. A filtered log
// is not contiguous history, so it cannot be a rebase range.
func (a *App) openWBInteractiveRebase(log *wbLog, index int) {
	st := a.workbench
	if st == nil || log == nil || index < 0 || index >= len(log.commits) {
		return
	}
	if strings.TrimSpace(log.filter) != "" {
		st.status = t("先清除日志过滤再变基。", "Clear the log filter before rebasing.")
		return
	}
	oldest := log.commits[index]
	if len(oldest.Parents) == 0 {
		st.status = t("根提交暂不支持交互式变基。", "An interactive rebase cannot start at the root commit.")
		return
	}
	plan := &wbRebasePlan{
		open:     true,
		root:     log.repo,
		base:     oldest.Hash + "^",
		selected: 0,
	}
	for i := index; i >= 0; i-- {
		commit := log.commits[i]
		plan.entries = append(plan.entries, wbRebaseEntry{
			Hash:    commit.Hash,
			Subject: commit.Subject,
			Action:  "pick",
			Message: commit.Subject,
		})
	}
	st.rebase = plan
}

// wbRebaseModal draws the plan editor.
func (a *App) wbRebaseModal(c *ui.Context) {
	st := a.workbench
	if st == nil || st.rebase == nil {
		return
	}
	plan := st.rebase
	p := a.palette
	ui.Modal(c, &plan.open, func() {
		ui.Column(c).Width(700).Gap(10).Children(func() {
			ui.Text(c, t("交互式变基", "Interactive Rebase")).FontSize(15).Bold().TextColor(p.Ink)
			ui.Text(c, t("从选中的提交到 HEAD 按顺序重放。改写历史不可撤销，确认后再开始。",
				"Replays the commits from the chosen one to HEAD, oldest first. Rewriting history cannot be undone.")).
				FontSize(10).TextColor(p.Faint).MaxLines(2)
			ui.Box(c).Height(1).Background(p.Separator)
			ui.Scroll(c).MaxHeight(360).Children(func() {
				for i := range plan.entries {
					a.wbRebaseRow(c, plan, i)
				}
			})
			if plan.selected >= 0 && plan.selected < len(plan.entries) {
				entry := &plan.entries[plan.selected]
				if wbRebaseNeedsMessage(entry.Action) {
					ui.Text(c, t("新提交信息", "New message")).FontSize(9).TextColor(p.Muted)
					ui.TextInput(c, &entry.Message).FillWidth().Placeholder(t("提交信息", "Commit message"))
				} else {
					ui.Text(c, t("选择 reword 或 squash 后可编辑提交信息。", "Choose reword or squash to edit a message.")).
						FontSize(10).TextColor(p.Faint)
				}
			}
			if plan.err != "" {
				ui.Text(c, plan.err).FontSize(10).TextColor(p.Red).MaxLines(3)
			}
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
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

// wbRebaseRow is one commit: its verb menu, the hash, and the subject.
func (a *App) wbRebaseRow(c *ui.Context, plan *wbRebasePlan, i int) {
	p := a.palette
	entry := &plan.entries[i]
	row := ui.Row(c).Key(entry.Hash).Height(28).Padding(0, 4).Gap(8).Radius(4).AlignItems(ui.Center)
	if plan.selected == i {
		row.Background(p.Selection)
	} else if row.Hovered() {
		row.Background(p.Hover)
	}
	row.Children(func() {
		button := ui.Button(c, wbRebaseActionLabel(entry.Action)).FontSize(9).Height(20).Width(78)
		button.PopoverMenu(func(m *ui.Menu) {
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
		ui.Text(c, wbShortHash(entry.Hash)).FontSize(9).TextColor(p.Faint).Width(58)
		ui.Text(c, entry.Subject).FontSize(11).TextColor(p.Ink).Grow(1).MaxLines(1).Ellipsis("…")
		if entry.Action == "drop" {
			ui.Text(c, t("丢弃", "dropped")).FontSize(9).TextColor(p.Red)
		}
	})
	if row.Clicked() {
		plan.selected = i
	}
}

// wbRebaseNeedsMessage reports whether git opens a message editor for the verb.
func wbRebaseNeedsMessage(action string) bool {
	return action == "reword" || action == "squash"
}

// wbRebaseActionLabel is the verb as the UI names it.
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
		return t("合并丢弃信息", "Fixup")
	case "drop":
		return t("丢弃", "Drop")
	}
	return action
}

// wbRebasePlanError is what git would refuse, caught before the worktree is
// rewritten: nothing to replay, a squash with no predecessor, or no message.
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

// wbRebaseStart runs the plan and rereads the log, which is now a different
// history. A conflict leaves the operation banner in the commit column.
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
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Second)
		defer cancel()
		writer, err := gitwrite.New()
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
				return
			}
			st.status = t("变基完成", "Rebase finished")
			a.refreshWorkbench()
		})
	}()
}
