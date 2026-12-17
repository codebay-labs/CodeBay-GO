package app

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/gitlog"
	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/gitwrite"
)

// ==================== 1. IDEA Push Commits Dialog (⌘⇧K) ====================

type wbPushEntry struct {
	repo              *wbRepo
	checked           bool
	remote            string
	remotes           []string
	localBranch       string
	targetBranch      string
	isNewRemoteBranch bool
	commits           []gitlog.Commit
	loading           bool
	err               string
}

type wbPushDialog struct {
	open            bool
	entries         []*wbPushEntry
	activeIndex     int
	selectedCommit  int
	commitFiles     map[string][]gitread.CommitFile // key: repoKey+"\x00"+hash
	commitFilesBusy map[string]bool
	pushTags        bool
	forceWithLease  bool
	busy            bool
	err             string
}

// openWBPushModal opens the IDEA-style multi-repo Push Commits dialog and
// asynchronously loads unpushed commits and remotes for every visible repo.
func (a *App) openWBPushModal(preselectRepoKeys []string) {
	st := a.workbench
	if st == nil || len(st.repos) == 0 {
		return
	}
	preselect := map[string]bool{}
	for _, k := range preselectRepoKeys {
		preselect[k] = true
	}
	dlg := &wbPushDialog{
		open:            true,
		commitFiles:     map[string][]gitread.CommitFile{},
		commitFilesBusy: map[string]bool{},
	}
	for _, repo := range st.repos {
		if repo.root == "" || repo.branch == "" {
			continue
		}
		defRemote := "origin"
		var remoteNames []string
		for _, rm := range repo.remotes {
			remoteNames = append(remoteNames, rm.Name)
		}
		if len(remoteNames) > 0 {
			defRemote = remoteNames[0]
		} else {
			remoteNames = []string{"origin"}
		}
		targetBranch := repo.branch
		isNew := repo.upstream == ""
		if repo.upstream != "" {
			if rm, br, ok := strings.Cut(repo.upstream, "/"); ok {
				defRemote = rm
				targetBranch = br
			}
		}
		checked := false
		if len(preselect) > 0 {
			checked = preselect[repo.key()]
		} else {
			checked = repo.ahead > 0 || isNew
		}
		dlg.entries = append(dlg.entries, &wbPushEntry{
			repo:              repo,
			checked:           checked,
			remote:            defRemote,
			remotes:           remoteNames,
			localBranch:       repo.branch,
			targetBranch:      targetBranch,
			isNewRemoteBranch: isNew,
			loading:           true,
		})
	}
	if len(dlg.entries) == 0 {
		st.status = t("没有可推送的分支。", "No pushable branch found.")
		st.statusErr = true
		return
	}
	for i, e := range dlg.entries {
		if e.checked {
			dlg.activeIndex = i
			break
		}
	}
	st.push = dlg

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		logReader, logErr := a.gitLog()
		gitReader, _ := a.gitReader()
		var wg sync.WaitGroup
		for _, entry := range dlg.entries {
			wg.Add(1)
			go func(e *wbPushEntry) {
				defer wg.Done()
				var commits []gitlog.Commit
				var errStr string
				if logErr != nil {
					errStr = logErr.Error()
				} else {
					var err error
					commits, err = logReader.Unpushed(ctx, e.repo.root, e.repo.upstream, 100)
					if err != nil {
						errStr = err.Error()
					}
				}
				var remoteNames []string
				if rems, rerr := gitReader.Remotes(ctx, e.repo.root); rerr == nil && len(rems) > 0 {
					for _, rm := range rems {
						remoteNames = append(remoteNames, rm.Name)
					}
				}
				a.post(func() {
					if a.workbench != st || st.push != dlg {
						return
					}
					e.loading = false
					e.commits = commits
					e.err = errStr
					if len(remoteNames) > 0 {
						e.remotes = remoteNames
					}
					if len(preselect) == 0 && len(commits) == 0 && !e.isNewRemoteBranch {
						e.checked = false
					}
					if dlg.activeIndex >= 0 && dlg.activeIndex < len(dlg.entries) && dlg.entries[dlg.activeIndex] == e && len(commits) > 0 {
						a.wbPushLoadCommitFiles(dlg, e, commits[0].Hash)
					}
				})
			}(entry)
		}
		wg.Wait()
	}()
}

func (a *App) wbPushLoadCommitFiles(dlg *wbPushDialog, entry *wbPushEntry, hash string) {
	if dlg == nil || entry == nil || hash == "" {
		return
	}
	key := entry.repo.key() + "\x00" + hash
	if _, ok := dlg.commitFiles[key]; ok || dlg.commitFilesBusy[key] {
		return
	}
	dlg.commitFilesBusy[key] = true
	root := entry.repo.root
	st := a.workbench
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		reader, err := a.gitReader()
		var files []gitread.CommitFile
		if err == nil {
			files, _ = reader.CommitFiles(ctx, root, hash)
		}
		a.post(func() {
			if a.workbench != st || st.push != dlg {
				return
			}
			dlg.commitFilesBusy[key] = false
			dlg.commitFiles[key] = files
		})
	}()
}

func (a *App) wbPushModal(c *ui.Context) {
	st := a.workbench
	if st == nil || st.push == nil {
		return
	}
	dlg := st.push
	p := a.palette
	if !dlg.open {
		st.push = nil
		return
	}

	ui.Modal(c, &dlg.open, func() {
		ui.Column(c).Width(860).Height(520).Gap(0).Children(func() {
			// Header
			ui.Row(c).Height(38).Padding(0, 4).Gap(8).AlignItems(ui.Center).Children(func() {
				if svg := Chrome("arrow-up"); svg != nil {
					ui.Icon(c, svg).Size(14, 14).TextColor(p.Brand)
				}
				ui.Text(c, t("推送提交 (Push Commits)", "Push Commits")).FontSize(14).Bold().TextColor(p.Ink)
				ui.Text(c, "⌘⇧K").Font(homeMonoFont).FontSize(10).TextColor(p.Faint)
				ui.Spacer(c)
				a.iconButton(c, "x", t("关闭", "Close"), func() {
					dlg.open = false
					st.push = nil
				})
			})
			ui.Box(c).Height(1).Background(p.Separator)

			// 3 Columns
			ui.Row(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
				// Col 1: Repositories & remote targets
				ui.Column(c).Width(295).Shrink(0).MinHeight(0).Padding(8, 8, 8, 0).Gap(6).Children(func() {
					ui.Text(c, t("仓库与远端目标", "Repositories & Targets")).FontSize(10).Bold().TextColor(p.Muted)
					ui.Scroll(c).Grow(1).MinHeight(0).Gap(4).Children(func() {
						for i, entry := range dlg.entries {
							idx := i
							e := entry
							active := dlg.activeIndex == idx
							card := ui.Column(c).Key("push:"+e.repo.key()).Padding(6, 8).Gap(4).Radius(6).Border(1, p.Separator)
							if active {
								card.Background(p.SelectedRow).Border(1, p.Brand)
							} else if card.Hovered() {
								card.Background(p.Hover)
							}
							card.Children(func() {
								ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
									ui.Checkbox(c, &e.checked, "")
									ui.Box(c).Width(6).Height(6).Radius(3).Background(e.repo.repoColor(p)).Shrink(0)
									ui.Text(c, e.repo.displayName()).FontSize(11).Bold().TextColor(p.Ink).Grow(1).MaxLines(1).Ellipsis("…")
									switch {
									case e.loading:
										ui.Text(c, "…").FontSize(9.5).TextColor(p.Faint)
									case len(e.commits) > 0:
										ui.Text(c, fmt.Sprintf(t("%d 提交", "%d"), len(e.commits))).FontSize(9.5).Bold().TextColor(p.Brand)
									default:
										ui.Text(c, t("0 提交", "0")).FontSize(9.5).TextColor(p.Faint)
									}
								})
								// local -> remote : targetBranch
								ui.Row(c).PaddingStart(20).Gap(4).AlignItems(ui.Center).Children(func() {
									ui.Text(c, e.localBranch).Font(homeMonoFont).FontSize(10).TextColor(p.Ink).MaxWidth(80).MaxLines(1).Ellipsis("…")
									ui.Text(c, "→").FontSize(10).TextColor(p.Faint)
									remBtn := ui.Button(c, e.remote).FontSize(9.5).Height(20)
									remBtn.PopoverMenuButton(func(m *ui.Menu) {
										for _, rm := range e.remotes {
											rm := rm
											if m.Item(rm).Checked(e.remote == rm).Chosen() {
												e.remote = rm
											}
										}
									})
									ui.Text(c, ":").FontSize(10).TextColor(p.Faint)
									ui.TextInput(c, &e.targetBranch).FontSize(10).Width(95)
								})
								if e.isNewRemoteBranch {
									ui.Row(c).PaddingStart(20).Children(func() {
										ui.Text(c, t("新建远端分支 (--set-upstream)", "New remote branch (-u)")).FontSize(9).TextColor(p.Green)
									})
								}
								if e.err != "" {
									ui.Text(c, e.err).FontSize(9).TextColor(p.Red).PaddingStart(20).MaxLines(2)
								}
							})
							if card.Clicked() {
								dlg.activeIndex = idx
								dlg.selectedCommit = 0
								if len(e.commits) > 0 {
									a.wbPushLoadCommitFiles(dlg, e, e.commits[0].Hash)
								}
							}
						}
					})
				})

				ui.Box(c).Width(1).FillHeight().Background(p.Separator)

				// Col 2: Pending commits for active repo
				var activeEntry *wbPushEntry
				if dlg.activeIndex >= 0 && dlg.activeIndex < len(dlg.entries) {
					activeEntry = dlg.entries[dlg.activeIndex]
				}
				ui.Column(c).Grow(1).MinWidth(0).MinHeight(0).Padding(8).Gap(6).Children(func() {
					title := t("待推送提交", "Outgoing Commits")
					if activeEntry != nil {
						title = fmt.Sprintf("%s (%s)", title, activeEntry.repo.displayName())
					}
					ui.Text(c, title).FontSize(10).Bold().TextColor(p.Muted)
					ui.Scroll(c).Grow(1).MinHeight(0).Gap(2).Children(func() {
						if activeEntry == nil {
							return
						}
						if activeEntry.loading {
							ui.Text(c, t("正在读取待推送提交…", "Loading outgoing commits…")).FontSize(11).TextColor(p.Faint).Padding(8)
							return
						}
						if len(activeEntry.commits) == 0 {
							ui.Text(c, t("该仓库没有待推送的新提交。", "No outgoing commits in this repository.")).FontSize(11).TextColor(p.Faint).Padding(8)
							return
						}
						for ci, cm := range activeEntry.commits {
							ci := ci
							cm := cm
							sel := dlg.selectedCommit == ci
							row := ui.Column(c).Key("pc:"+cm.Hash).Padding(5, 8).Gap(2).Radius(5)
							if sel {
								row.Background(p.SelectedRow)
							} else if row.Hovered() {
								row.Background(p.Hover)
							}
							row.Children(func() {
								ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
									ui.Box(c).Width(6).Height(6).Radius(3).Background(p.Green).Shrink(0)
									ui.Text(c, cm.Subject).FontSize(11).TextColor(p.Ink).Grow(1).MaxLines(1).Ellipsis("…")
								})
								ui.Row(c).PaddingStart(12).Gap(6).AlignItems(ui.Center).Children(func() {
									ui.Text(c, wbShortHash(cm.Hash)).Font(homeMonoFont).FontSize(9.5).TextColor(p.Faint)
									ui.Text(c, "·").FontSize(9.5).TextColor(p.Faint)
									ui.Text(c, cm.AuthorName).FontSize(9.5).TextColor(p.Muted).MaxLines(1).Ellipsis("…")
									ui.Spacer(c)
									ui.Text(c, wbCommitDate(cm)).FontSize(9.5).TextColor(p.Faint)
								})
							})
							if row.Clicked() {
								dlg.selectedCommit = ci
								a.wbPushLoadCommitFiles(dlg, activeEntry, cm.Hash)
							}
						}
					})
				})

				ui.Box(c).Width(1).FillHeight().Background(p.Separator)

				// Col 3: Changed files of selected commit
				ui.Column(c).Width(235).Shrink(0).MinHeight(0).Padding(8, 0, 8, 8).Gap(6).Children(func() {
					ui.Text(c, t("变更文件", "Changed Files")).FontSize(10).Bold().TextColor(p.Muted)
					ui.Scroll(c).Grow(1).MinHeight(0).Gap(2).Children(func() {
						if activeEntry == nil || dlg.selectedCommit < 0 || dlg.selectedCommit >= len(activeEntry.commits) {
							ui.Text(c, t("选择提交查看文件。", "Select a commit to inspect files.")).FontSize(10.5).TextColor(p.Faint).Padding(6)
							return
						}
						cm := activeEntry.commits[dlg.selectedCommit]
						fKey := activeEntry.repo.key() + "\x00" + cm.Hash
						if dlg.commitFilesBusy[fKey] {
							ui.Text(c, t("读取文件…", "Reading files…")).FontSize(10.5).TextColor(p.Faint).Padding(6)
							return
						}
						files, loaded := dlg.commitFiles[fKey]
						if !loaded {
							a.wbPushLoadCommitFiles(dlg, activeEntry, cm.Hash)
							return
						}
						for _, file := range files {
							a.wbCommitFileRow(c, activeEntry.repo.project, cm, file)
						}
						if len(files) == 0 {
							ui.Text(c, t("无文件变更。", "No changed files.")).FontSize(10).TextColor(p.Faint).Padding(6)
						}
					})
				})
			})

			ui.Box(c).Height(1).Background(p.Separator)

			// Footer options & Push button
			checkedRepos, totalCommits := 0, 0
			for _, e := range dlg.entries {
				if e.checked {
					checkedRepos++
					totalCommits += len(e.commits)
				}
			}
			if dlg.err != "" {
				ui.Text(c, dlg.err).FontSize(10).TextColor(p.Red).Padding(4, 4, 0, 4).MaxLines(2)
			}
			ui.Row(c).Height(42).Padding(6, 4, 0, 4).Gap(12).AlignItems(ui.Center).Children(func() {
				ui.Checkbox(c, &dlg.pushTags, t("推送标签 (--tags)", "Push Tags")).FontSize(10.5)
				ui.Checkbox(c, &dlg.forceWithLease, t("安全强推 (--force-with-lease)", "Force (--force-with-lease)")).FontSize(10.5)
				ui.Spacer(c)
				if ui.Button(c, t("取消", "Cancel")).Clicked() {
					dlg.open = false
					st.push = nil
				}
				pushLabel := fmt.Sprintf(t("推送 %d 仓库 (%d 提交)", "Push %d Repos (%d)"), checkedRepos, totalCommits)
				if dlg.forceWithLease {
					pushLabel = fmt.Sprintf(t("强制推送 %d 仓库", "Force Push %d Repos"), checkedRepos)
				}
				if dlg.busy {
					pushLabel = t("正在推送…", "Pushing…")
				}
				btn := ui.PrimaryButton(c, pushLabel).Disabled(dlg.busy || checkedRepos == 0)
				if dlg.forceWithLease {
					btn = ui.Button(c, pushLabel).Background(p.Red).TextColor(hex(0xFFFFFF)).Disabled(dlg.busy || checkedRepos == 0)
				}
				if btn.Clicked() {
					a.wbExecutePush(dlg)
				}
			})
		})
	})
}

func (a *App) wbExecutePush(dlg *wbPushDialog) {
	st := a.workbench
	if st == nil || dlg == nil || dlg.busy {
		return
	}
	var targets []*wbPushEntry
	for _, e := range dlg.entries {
		if e.checked {
			targets = append(targets, e)
		}
	}
	if len(targets) == 0 {
		return
	}
	dlg.busy = true
	dlg.err = ""
	st.busy = true
	st.status = fmt.Sprintf(t("正在推送 %d 个仓库…", "Pushing %d repositories…"), len(targets))
	st.statusErr = false
	timeout := a.wbNetworkTimeout()
	pushTags, force := dlg.pushTags, dlg.forceWithLease

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		writer, err := a.gitWriter()
		var okNames []string
		var failNames []string
		var firstErr error
		if err != nil {
			firstErr = err
		} else {
			for _, e := range targets {
				opt := gitwrite.PushOptions{
					Remote:         strings.TrimSpace(e.remote),
					Branch:         strings.TrimSpace(e.localBranch),
					TargetBranch:   strings.TrimSpace(e.targetBranch),
					SetUpstream:    e.isNewRemoteBranch,
					ForceWithLease: force,
					Tags:           pushTags,
				}
				if _, perr := writer.Push(ctx, e.repo.root, opt); perr != nil {
					failNames = append(failNames, e.repo.displayName())
					if firstErr == nil {
						firstErr = perr
					}
					continue
				}
				okNames = append(okNames, fmt.Sprintf("%s→%s/%s", e.repo.displayName(), opt.Remote, opt.TargetBranch))
			}
		}
		a.post(func() {
			if a.workbench != st {
				return
			}
			st.busy = false
			dlg.busy = false
			switch {
			case firstErr == nil:
				dlg.open = false
				st.push = nil
				st.status = t("推送完成：", "Pushed: ") + strings.Join(okNames, " · ")
				st.statusErr = false
			case len(okNames) == 0:
				dlg.err = wbNetworkError(firstErr)
				st.status = t("推送失败：", "Push failed: ") + wbNetworkError(firstErr)
				st.statusErr = true
			default:
				dlg.err = fmt.Sprintf(t("%d 成功，%d 失败（%s）：%s", "%d pushed, %d failed (%s): %s"),
					len(okNames), len(failNames), strings.Join(failNames, ", "), wbNetworkError(firstErr))
				st.status = dlg.err
				st.statusErr = true
			}
			a.refreshWorkbench()
		})
	}()
}

// ==================== 2. IDEA Update Project Dialog (⌘T) ====================

type wbUpdateEntry struct {
	repo    *wbRepo
	checked bool
}

type wbUpdateDialog struct {
	open      bool
	rebase    bool
	autostash bool
	entries   []*wbUpdateEntry
	busy      bool
	err       string
}

func (a *App) openWBUpdateModal() {
	st := a.workbench
	if st == nil || len(st.repos) == 0 {
		return
	}
	dlg := &wbUpdateDialog{
		open:      true,
		rebase:    a.wbPullRebases(),
		autostash: true,
	}
	for _, repo := range st.repos {
		if repo.root == "" {
			continue
		}
		dlg.entries = append(dlg.entries, &wbUpdateEntry{
			repo:    repo,
			checked: repo.upstream != "",
		})
	}
	if len(dlg.entries) == 0 {
		return
	}
	st.update = dlg
}

func (a *App) wbUpdateModal(c *ui.Context) {
	st := a.workbench
	if st == nil || st.update == nil {
		return
	}
	dlg := st.update
	if !dlg.open {
		st.update = nil
		return
	}
	p := a.palette
	ui.Modal(c, &dlg.open, func() {
		ui.Column(c).Width(480).Gap(10).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if svg := Chrome("arrow-down"); svg != nil {
					ui.Icon(c, svg).Size(14, 14).TextColor(p.Green)
				}
				ui.Text(c, t("更新项目 (Update Project)", "Update Project")).FontSize(14).Bold().TextColor(p.Ink)
				ui.Text(c, "⌘T").Font(homeMonoFont).FontSize(10).TextColor(p.Faint)
				ui.Spacer(c)
				a.iconButton(c, "x", t("关闭", "Close"), func() {
					dlg.open = false
					st.update = nil
				})
			})
			ui.Box(c).Height(1).Background(p.Separator)

			// Merge vs Rebase strategy
			ui.Column(c).Gap(6).Children(func() {
				ui.Text(c, t("更新策略", "Update Strategy")).FontSize(10.5).Bold().TextColor(p.Muted)
				ui.Row(c).Gap(6).Children(func() {
					mergeBtn := ui.Button(c, t("合并 (Merge)", "Merge (--no-rebase)")).FontSize(11).Height(28).Grow(1)
					if !dlg.rebase {
						mergeBtn.Background(p.SelectedRow)
					}
					if mergeBtn.Clicked() {
						dlg.rebase = false
					}
					rebaseBtn := ui.Button(c, t("变基 (Rebase)", "Rebase (--rebase)")).FontSize(11).Height(28).Grow(1)
					if dlg.rebase {
						rebaseBtn.Background(p.SelectedRow)
					}
					if rebaseBtn.Clicked() {
						dlg.rebase = true
					}
				})
				ui.Checkbox(c, &dlg.autostash, t("自动贮藏本地未提交改动 (--autostash)", "Autostash dirty worktree (--autostash)")).FontSize(10.5)
			})

			// Repositories checklist
			ui.Text(c, t("选择要拉取的仓库", "Repositories")).FontSize(10.5).Bold().TextColor(p.Muted)
			ui.Scroll(c).MaxHeight(220).Gap(3).Children(func() {
				for _, entry := range dlg.entries {
					e := entry
					ui.Row(c).Key("up:"+e.repo.key()).Height(28).Padding(0, 8).Gap(6).Radius(6).Background(p.Raised).AlignItems(ui.Center).Children(func() {
						ui.Checkbox(c, &e.checked, "")
						ui.Box(c).Width(6).Height(6).Radius(3).Background(e.repo.repoColor(p)).Shrink(0)
						ui.Text(c, e.repo.displayName()).FontSize(11).Bold().TextColor(p.Ink).MaxLines(1).Ellipsis("…")
						ui.Text(c, "⎇ "+e.repo.branchLabel()).Font(homeMonoFont).FontSize(9.5).TextColor(p.Faint).Grow(1).MaxLines(1).Ellipsis("…")
						switch {
						case e.repo.upstream == "":
							ui.Text(c, t("无上游", "No upstream")).FontSize(9.5).TextColor(p.Faint)
						case e.repo.behind > 0:
							ui.Text(c, fmt.Sprintf(t("↓ %d 新提交", "↓ %d incoming"), e.repo.behind)).FontSize(9.5).Bold().TextColor(p.Amber)
						default:
							ui.Text(c, t("已最新", "Up to date")).FontSize(9.5).TextColor(p.Green)
						}
					})
				}
			})

			if dlg.err != "" {
				ui.Text(c, dlg.err).FontSize(10).TextColor(p.Red).MaxLines(3)
			}

			checked := 0
			for _, e := range dlg.entries {
				if e.checked {
					checked++
				}
			}
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, t("取消", "Cancel")).Clicked() {
					dlg.open = false
					st.update = nil
				}
				lbl := fmt.Sprintf(t("更新 %d 仓库", "Update %d Repos"), checked)
				if dlg.busy {
					lbl = t("正在拉取…", "Pulling…")
				}
				if ui.PrimaryButton(c, lbl).Disabled(dlg.busy || checked == 0).Clicked() {
					a.wbExecuteUpdate(dlg)
				}
			})
		})
	})
}

func (a *App) wbExecuteUpdate(dlg *wbUpdateDialog) {
	st := a.workbench
	if st == nil || dlg == nil || dlg.busy {
		return
	}
	var targets []*wbRepo
	for _, e := range dlg.entries {
		if e.checked {
			targets = append(targets, e.repo)
		}
	}
	if len(targets) == 0 {
		return
	}
	mode := "merge"
	if dlg.rebase {
		mode = "rebase"
	}
	a.persistGitSettings(map[string]any{"pullMode": mode})

	dlg.busy = true
	dlg.err = ""
	st.busy = true
	st.status = fmt.Sprintf(t("正在拉取 %d 个仓库…", "Updating %d repositories…"), len(targets))
	st.statusErr = false
	timeout := a.wbNetworkTimeout()
	rebase, autostash := dlg.rebase, dlg.autostash

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		writer, err := a.gitWriter()
		var okNames, failNames []string
		var firstErr error
		if err != nil {
			firstErr = err
		} else {
			for _, repo := range targets {
				if _, perr := writer.Pull(ctx, repo.root, gitwrite.PullOptions{
					Rebase:    rebase,
					Autostash: autostash,
				}); perr != nil {
					failNames = append(failNames, repo.displayName())
					if firstErr == nil {
						firstErr = perr
					}
					continue
				}
				okNames = append(okNames, repo.displayName())
			}
		}
		a.post(func() {
			if a.workbench != st {
				return
			}
			st.busy = false
			dlg.busy = false
			switch {
			case firstErr == nil:
				dlg.open = false
				st.update = nil
				st.status = fmt.Sprintf(t("已更新 %d 个仓库。", "Updated %d repositories."), len(okNames))
				st.statusErr = false
			case len(okNames) == 0:
				dlg.err = wbNetworkError(firstErr)
				st.status = t("更新失败：", "Update failed: ") + wbNetworkError(firstErr)
				st.statusErr = true
			default:
				dlg.err = fmt.Sprintf(t("%d 成功，%d 失败（%s）：%s", "%d updated, %d failed (%s): %s"),
					len(okNames), len(failNames), strings.Join(failNames, ", "), wbNetworkError(firstErr))
				st.status = dlg.err
				st.statusErr = true
			}
			a.refreshWorkbench()
		})
	}()
}

// ==================== 3. IDEA Branches Aggregate Popup (Synchronous Multi-Repo Control) ====================

func (a *App) wbBranchesCapsule(c *ui.Context) {
	st := a.workbench
	if st == nil {
		return
	}
	p := a.palette
	unique := map[string]bool{}
	var firstBranch string
	for _, repo := range st.repos {
		bl := repo.branchLabel()
		if firstBranch == "" {
			firstBranch = bl
		}
		unique[bl] = true
	}
	label := firstBranch
	if label == "" {
		label = t("无仓库", "No repo")
	} else if len(unique) > 1 {
		label = fmt.Sprintf(t("%d 个分支", "%d branches"), len(unique))
	}
	ahead, behind := a.wbTotalDrift()

	btn := ui.Row(c).Height(toolButtonSize).Padding(0, 9).Gap(5).Radius(6).Background(p.Chip).AlignItems(ui.Center).Label(t("分支管理", "Git Branches"))
	if btn.Hovered() {
		btn.Background(p.ChipHover)
	}
	btn.Children(func() {
		if svg := Chrome("git-branch"); svg != nil {
			ui.Icon(c, svg).Size(12, 12).TextColor(p.Brand)
		}
		ui.Text(c, label).Font(homeMonoFont).FontSize(actionFont).TextColor(p.Ink).MaxWidth(150).MaxLines(1).Ellipsis("…")
		if ahead > 0 {
			ui.Text(c, fmt.Sprintf("↑%d", ahead)).FontSize(badgeFont).Bold().TextColor(p.Brand)
		}
		if behind > 0 {
			ui.Text(c, fmt.Sprintf("↓%d", behind)).FontSize(badgeFont).Bold().TextColor(p.Amber)
		}
		if svg := Chrome("chevron-down"); svg != nil {
			ui.Icon(c, svg).Size(10, 10).TextColor(p.Faint)
		}
	})
	if btn.Clicked() {
		st.branchesMenuOpen = !st.branchesMenuOpen
	}
	ui.Popover(c, btn, &st.branchesMenuOpen, func() {
		a.wbBranchesPopoverBody(c)
	})
}

func (a *App) wbBranchesPopoverBody(c *ui.Context) {
	st := a.workbench
	p := a.palette
	q := strings.ToLower(strings.TrimSpace(st.branchesQuery))

	// Collect branch panels for every visible repo.
	panels := make([]*branchPanel, len(st.repos))
	for i, repo := range st.repos {
		panels[i] = a.ensureBranches(repo.project, repo.root)
	}

	ui.Column(c).Width(360).Padding(8).Gap(6).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, t("Git 分支", "Git Branches")).FontSize(12).Bold().TextColor(p.Ink).Grow(1)
			btnLabel := t("+ 新建分支…", "+ New Branch…")
			if len(st.repos) > 1 {
				btnLabel = t("+ 全部仓库新建…", "+ New in All Repos…")
			}
			if ui.Button(c, btnLabel).FontSize(9.5).Height(22).Clicked() {
				st.branchesMenuOpen = false
				a.openWBNewBranchModal(st.repos, "")
			}
		})

		ui.TextInput(c, &st.branchesQuery).Placeholder(t("搜索本地 / 远程分支…", "Search local / remote branches…")).FontSize(11).FillWidth()

		ui.Scroll(c).MaxHeight(380).Gap(6).Children(func() {
			// Synchronous Common Branches (when >1 repo)
			if len(st.repos) > 1 {
				common := wbCommonLocalBranches(panels)
				var matched []string
				for _, name := range common {
					if q == "" || strings.Contains(strings.ToLower(name), q) {
						matched = append(matched, name)
					}
				}
				if len(matched) > 0 {
					ui.Text(c, t("公共分支（一键同步全部仓库）", "Common Branches (Sync All Repos)")).FontSize(9.5).Bold().TextColor(p.Muted)
					for _, name := range matched {
						name := name
						allCurrent := true
						for _, r := range st.repos {
							if r.branch != name {
								allCurrent = false
								break
							}
						}
						row := ui.Row(c).Key("cbr:"+name).Height(26).Padding(0, 8).Gap(6).Radius(5).AlignItems(ui.Center)
						if allCurrent {
							row.Background(p.SelectedRow)
						} else if row.Hovered() {
							row.Background(p.Hover)
						}
						row.Children(func() {
							dot := p.Faint
							if allCurrent {
								dot = p.Green
							}
							ui.Box(c).Width(6).Height(6).Radius(3).Background(dot)
							ui.Text(c, name).Font(homeMonoFont).FontSize(11).TextColor(p.Ink).Grow(1).MaxLines(1).Ellipsis("…")
							if allCurrent {
								ui.Text(c, t("全部当前", "All current")).FontSize(9).TextColor(p.Green)
							} else if ui.Button(c, t("全部检出", "Checkout All")).FontSize(9).Height(18).Clicked() {
								st.branchesMenuOpen = false
								a.wbCheckoutAllRepos(name)
							}
						})
					}
					ui.Box(c).Height(1).Background(p.Separator)
				}
			}

			// Per-repository branches
			for i, repo := range st.repos {
				repo := repo
				panel := panels[i]
				ui.Column(c).Gap(2).Children(func() {
					if len(st.repos) > 1 {
						ui.Row(c).Height(22).Gap(5).AlignItems(ui.Center).Children(func() {
							ui.Box(c).Width(6).Height(6).Radius(3).Background(repo.repoColor(p))
							ui.Text(c, repo.displayName()).FontSize(10.5).Bold().TextColor(p.Ink).Grow(1).MaxLines(1).Ellipsis("…")
							ui.Text(c, "⎇ "+repo.branchLabel()).Font(homeMonoFont).FontSize(9.5).TextColor(p.Brand)
						})
					}
					if panel.loading {
						ui.Text(c, t("读取分支…", "Loading branches…")).FontSize(10).TextColor(p.Faint).Padding(2, 6)
						return
					}
					locals := localBranches(panel.branches)
					remotes := remoteBranches(panel.branches)
					branchData := &panelData{root: repo.root, branch: repo.branch}
					if len(locals) > 0 {
						if len(st.repos) == 1 {
							ui.Text(c, t("本地分支", "Local")).FontSize(9.5).Bold().TextColor(p.Faint).Padding(2, 4)
						}
						for _, b := range locals {
							if q != "" && !strings.Contains(strings.ToLower(b.Name), q) {
								continue
							}
							a.branchRow(c, repo.project, b, branchData)
						}
					}
					if len(remotes) > 0 {
						ui.Text(c, t("远程分支", "Remote")).FontSize(9.5).Bold().TextColor(p.Faint).Padding(4, 4, 2, 4)
						for _, b := range remotes {
							if q != "" && !strings.Contains(strings.ToLower(b.Name), q) {
								continue
							}
							a.branchRow(c, repo.project, b, branchData)
						}
					}
				})
			}
		})
	})
}

func wbCommonLocalBranches(panels []*branchPanel) []string {
	if len(panels) == 0 {
		return nil
	}
	counts := map[string]int{}
	for _, p := range panels {
		if p == nil || !p.loaded {
			return nil
		}
		seen := map[string]bool{}
		for _, b := range localBranches(p.branches) {
			if !seen[b.Name] {
				seen[b.Name] = true
				counts[b.Name]++
			}
		}
	}
	var common []string
	for name, n := range counts {
		if n == len(panels) {
			common = append(common, name)
		}
	}
	sort.Strings(common)
	return common
}

func (a *App) wbCheckoutAllRepos(branchName string) {
	st := a.workbench
	if st == nil || st.busy {
		return
	}
	repos := append([]*wbRepo(nil), st.repos...)
	st.busy = true
	st.status = fmt.Sprintf(t("正在同步检出 %s…", "Checking out %s across repos…"), branchName)
	st.statusErr = false
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		writer, err := a.gitWriter()
		var okN int
		var failed []string
		var firstErr error
		if err != nil {
			firstErr = err
		} else {
			for _, repo := range repos {
				if repo.branch == branchName || repo.root == "" {
					okN++
					continue
				}
				if cerr := writer.Checkout(ctx, repo.root, branchName, nil); cerr != nil {
					failed = append(failed, repo.displayName())
					if firstErr == nil {
						firstErr = cerr
					}
					continue
				}
				okN++
			}
		}
		a.post(func() {
			if a.workbench != st {
				return
			}
			st.busy = false
			if firstErr != nil {
				st.status = fmt.Sprintf(t("部分检出失败（%s）：%s", "Checkout failed (%s): %s"), strings.Join(failed, ", "), firstErr.Error())
				st.statusErr = true
			} else {
				st.status = fmt.Sprintf(t("已将 %d 个仓库同步检出到 %s。", "Checked out %s in %d repositories."), okN, branchName)
				st.statusErr = false
			}
			if dst, ok := a.dockState.(*dockUI); ok {
				dst.branches = map[string]*branchPanel{}
			}
			a.refreshWorkbench()
		})
	}()
}

// ==================== 4. New Branch & New Tag Dialogs ====================

type wbNewBranchDialog struct {
	open       bool
	repos      []*wbRepo
	startPoint string
	name       string
	checkout   bool
	err        string
}

func (a *App) openWBNewBranchModal(repos []*wbRepo, startPoint string) {
	if a.workbench == nil || len(repos) == 0 {
		return
	}
	a.workbench.newBranch = &wbNewBranchDialog{
		open:       true,
		repos:      append([]*wbRepo(nil), repos...),
		startPoint: startPoint,
		checkout:   true,
	}
}

func (a *App) wbNewBranchModal(c *ui.Context) {
	st := a.workbench
	if st == nil || st.newBranch == nil {
		return
	}
	dlg := st.newBranch
	if !dlg.open {
		st.newBranch = nil
		return
	}
	p := a.palette
	ui.Modal(c, &dlg.open, func() {
		ui.Column(c).Width(380).Gap(10).Children(func() {
			title := t("新建分支", "New Branch")
			if len(dlg.repos) > 1 {
				title = fmt.Sprintf(t("在 %d 个仓库新建分支", "New Branch in %d Repos"), len(dlg.repos))
			}
			ui.Text(c, title).FontSize(14).Bold().TextColor(p.Ink)
			if dlg.startPoint != "" {
				ui.Text(c, t("起点：", "Start point: ")+wbShortHash(dlg.startPoint)).Font(homeMonoFont).FontSize(10).TextColor(p.Faint)
			}
			input := ui.TextInput(c, &dlg.name).AutoFocus().Placeholder("feat/your-branch").FillWidth()
			ui.Checkbox(c, &dlg.checkout, t("创建后立即检出 (Checkout)", "Checkout branch after creation")).FontSize(10.5)
			if dlg.err != "" {
				ui.Text(c, dlg.err).FontSize(10).TextColor(p.Red).MaxLines(2)
			}
			name := strings.TrimSpace(dlg.name)
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, t("取消", "Cancel")).Clicked() {
					dlg.open = false
					st.newBranch = nil
				}
				create := ui.PrimaryButton(c, t("创建", "Create")).Disabled(name == "" || st.busy)
				if (create.Clicked() || input.Submitted()) && name != "" {
					dlg.open = false
					st.newBranch = nil
					a.wbCreateBranchInRepos(dlg.repos, name, dlg.startPoint, dlg.checkout)
				}
			})
		})
	})
}

func (a *App) wbCreateBranchInRepos(repos []*wbRepo, name, startPoint string, checkout bool) {
	st := a.workbench
	if st == nil || st.busy {
		return
	}
	st.busy = true
	st.status = fmt.Sprintf(t("正在创建分支 %s…", "Creating branch %s…"), name)
	st.statusErr = false
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		writer, err := a.gitWriter()
		var firstErr error
		if err != nil {
			firstErr = err
		} else {
			for _, repo := range repos {
				if repo.root == "" {
					continue
				}
				if checkout {
					var sp *string
					if startPoint != "" {
						s := startPoint
						sp = &s
					} else {
						s := "HEAD"
						sp = &s
					}
					if cerr := writer.Checkout(ctx, repo.root, name, sp); cerr != nil && firstErr == nil {
						firstErr = cerr
					}
				} else {
					if cerr := writer.CreateBranch(ctx, repo.root, name, startPoint); cerr != nil && firstErr == nil {
						firstErr = cerr
					}
				}
			}
		}
		a.post(func() {
			if a.workbench != st {
				return
			}
			st.busy = false
			if firstErr != nil {
				st.status = t("新建分支失败：", "Create branch failed: ") + firstErr.Error()
				st.statusErr = true
			} else {
				st.status = fmt.Sprintf(t("已创建分支 %s。", "Created branch %s."), name)
				st.statusErr = false
			}
			if dst, ok := a.dockState.(*dockUI); ok {
				dst.branches = map[string]*branchPanel{}
			}
			a.refreshWorkbench()
		})
	}()
}

type wbNewTagDialog struct {
	open     bool
	repo     *wbRepo
	revision string
	name     string
	message  string
}

func (a *App) openWBNewTagModal(repo *wbRepo, revision string) {
	if a.workbench == nil || repo == nil {
		return
	}
	a.workbench.newTag = &wbNewTagDialog{open: true, repo: repo, revision: revision}
}

func (a *App) wbNewTagModal(c *ui.Context) {
	st := a.workbench
	if st == nil || st.newTag == nil {
		return
	}
	dlg := st.newTag
	if !dlg.open {
		st.newTag = nil
		return
	}
	p := a.palette
	ui.Modal(c, &dlg.open, func() {
		ui.Column(c).Width(380).Gap(10).Children(func() {
			ui.Text(c, t("新建标签 (New Tag)", "New Tag")).FontSize(14).Bold().TextColor(p.Ink)
			ui.Text(c, fmt.Sprintf("%s · %s", dlg.repo.displayName(), wbShortHash(dlg.revision))).Font(homeMonoFont).FontSize(10).TextColor(p.Faint)
			ui.TextInput(c, &dlg.name).AutoFocus().Placeholder("v1.0.0").FillWidth()
			ui.TextArea(c, &dlg.message).Placeholder(t("标签说明（留空创建轻量标签）", "Tag message (leave empty for lightweight tag)")).Height(60).FontSize(11).FillWidth()
			name := strings.TrimSpace(dlg.name)
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, t("取消", "Cancel")).Clicked() {
					dlg.open = false
					st.newTag = nil
				}
				if ui.PrimaryButton(c, t("创建标签", "Create Tag")).Disabled(name == "" || st.busy).Clicked() {
					repo, rev, msg := dlg.repo, dlg.revision, strings.TrimSpace(dlg.message)
					dlg.open = false
					st.newTag = nil
					a.wbWrite(repo, t("创建标签失败", "Create tag failed"), func(ctx context.Context, writer *gitwrite.Writer) error {
						_, err := writer.CreateTag(ctx, repo.root, name, rev, msg)
						return err
					})
				}
			})
		})
	})
}

// ==================== 5. IDEA Rollback Changes Dialog ====================

type wbRollbackItem struct {
	repo    *wbRepo
	change  gitread.FileChange
	checked bool
}

type wbRollbackDialog struct {
	open  bool
	items []*wbRollbackItem
	busy  bool
	err   string
}

func (a *App) openWBRollbackModal(singleRepo *wbRepo, singlePath string) {
	st := a.workbench
	if st == nil {
		return
	}
	dlg := &wbRollbackDialog{open: true}
	for _, repo := range st.repos {
		if singleRepo != nil && repo.key() != singleRepo.key() {
			continue
		}
		seen := map[string]bool{}
		for _, ch := range repo.changes {
			if ch.Area == gitread.UntrackedArea || ch.Area == gitread.Conflicted {
				continue
			}
			if singlePath != "" && ch.Path != singlePath {
				continue
			}
			if seen[ch.Path] {
				continue
			}
			seen[ch.Path] = true
			dlg.items = append(dlg.items, &wbRollbackItem{repo: repo, change: ch, checked: true})
		}
	}
	if len(dlg.items) == 0 {
		st.status = t("没有可回滚的已跟踪改动。", "No tracked changes to rollback.")
		st.statusErr = false
		return
	}
	st.rollback = dlg
}

func (a *App) wbRollbackModal(c *ui.Context) {
	st := a.workbench
	if st == nil || st.rollback == nil {
		return
	}
	dlg := st.rollback
	if !dlg.open {
		st.rollback = nil
		return
	}
	p := a.palette
	ui.Modal(c, &dlg.open, func() {
		ui.Column(c).Width(460).Gap(10).Children(func() {
			ui.Text(c, t("回滚改动 (Rollback)", "Rollback Changes")).FontSize(14).Bold().TextColor(p.Red)
			ui.Text(c, t("勾选的文件改动将被丢弃并回到 HEAD 状态，无法撤销。", "Checked files will be restored to HEAD; this cannot be undone.")).FontSize(10.5).TextColor(p.Muted).MaxLines(2)
			ui.Scroll(c).MaxHeight(260).Gap(2).Children(func() {
				for _, item := range dlg.items {
					it := item
					ui.Row(c).Key("rb:"+it.repo.key()+":"+it.change.Path).Height(26).Padding(0, 6).Gap(6).Radius(4).Background(p.Raised).AlignItems(ui.Center).Children(func() {
						ui.Checkbox(c, &it.checked, "")
						ui.Text(c, markOf(it.change)).FontSize(9).Bold().TextColor(colorOf(p, it.change)).Width(11).TextAlign(ui.Center)
						if len(st.repos) > 1 {
							ui.Text(c, it.repo.displayName()).FontSize(10).Bold().TextColor(p.Muted).MaxLines(1)
						}
						ui.Text(c, it.change.Path).FontSize(10.5).TextColor(p.Ink).Grow(1).MaxLines(1).Ellipsis("…")
					})
				}
			})
			if dlg.err != "" {
				ui.Text(c, dlg.err).FontSize(10).TextColor(p.Red).MaxLines(2)
			}
			checked := 0
			for _, it := range dlg.items {
				if it.checked {
					checked++
				}
			}
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, t("取消", "Cancel")).Clicked() {
					dlg.open = false
					st.rollback = nil
				}
				if ui.Button(c, fmt.Sprintf(t("确认回滚 (%d)", "Rollback (%d)"), checked)).Background(p.Red).TextColor(hex(0xFFFFFF)).Disabled(dlg.busy || checked == 0).Clicked() {
					a.wbExecuteRollback(dlg)
				}
			})
		})
	})
}

func (a *App) wbExecuteRollback(dlg *wbRollbackDialog) {
	st := a.workbench
	if st == nil || dlg == nil || dlg.busy {
		return
	}
	byRepo := map[string][]string{}
	repoByKey := map[string]*wbRepo{}
	for _, it := range dlg.items {
		if !it.checked {
			continue
		}
		k := it.repo.key()
		byRepo[k] = append(byRepo[k], it.change.Path)
		repoByKey[k] = it.repo
	}
	if len(byRepo) == 0 {
		return
	}
	dlg.busy = true
	st.busy = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		writer, err := a.gitWriter()
		if err == nil {
			for k, paths := range byRepo {
				plan, perr := writer.PlanDiscard(ctx, repoByKey[k].project.Path, paths)
				if perr != nil {
					err = perr
					break
				}
				if _, aerr := writer.Apply(ctx, plan.Token); aerr != nil {
					err = aerr
					break
				}
			}
		}
		a.post(func() {
			if a.workbench != st {
				return
			}
			st.busy = false
			dlg.busy = false
			if err != nil {
				dlg.err = err.Error()
				return
			}
			dlg.open = false
			st.rollback = nil
			st.status = t("已回滚选中的改动。", "Rolled back selected changes.")
			st.statusErr = false
			a.refreshWorkbench()
		})
	}()
}

// ==================== 6. IDEA Stash Manager & Create Stash Modal ====================

type wbStashDialog struct {
	open             bool
	repoIndex        int
	repos            []*wbRepo
	message          string
	includeUntracked bool
	err              string
}

func (a *App) openWBStashModal() {
	a.openWBStashModalFor(nil)
}

func (a *App) openWBStashModalFor(preferred *wbRepo) {
	st := a.workbench
	if st == nil {
		return
	}
	var repos []*wbRepo
	idx := 0
	for _, r := range st.repos {
		if len(r.changes) > 0 {
			if preferred != nil && r.key() == preferred.key() {
				idx = len(repos)
			}
			repos = append(repos, r)
		}
	}
	if len(repos) == 0 {
		st.status = t("当前没有可贮藏的改动。", "No changes to stash.")
		st.statusErr = false
		return
	}
	st.stashDialog = &wbStashDialog{
		open:             true,
		repos:            repos,
		repoIndex:        idx,
		includeUntracked: true,
	}
}

func (a *App) wbStashModal(c *ui.Context) {
	st := a.workbench
	if st == nil || st.stashDialog == nil {
		return
	}
	dlg := st.stashDialog
	if !dlg.open {
		st.stashDialog = nil
		return
	}
	p := a.palette
	ui.Modal(c, &dlg.open, func() {
		ui.Column(c).Width(420).Gap(10).Children(func() {
			ui.Text(c, t("贮藏改动 (Stash Changes)", "Stash Changes")).FontSize(14).Bold().TextColor(p.Ink)
			if len(dlg.repos) > 1 {
				cur := dlg.repos[dlg.repoIndex]
				btn := ui.Button(c, fmt.Sprintf("%s (%d)", cur.displayName(), len(cur.changes))).FontSize(11).FillWidth()
				btn.PopoverMenuButton(func(m *ui.Menu) {
					for i, r := range dlg.repos {
						i := i
						if m.Item(fmt.Sprintf("%s (%d)", r.displayName(), len(r.changes))).Checked(dlg.repoIndex == i).Chosen() {
							dlg.repoIndex = i
						}
					}
				})
			} else if len(dlg.repos) == 1 {
				ui.Text(c, fmt.Sprintf("%s · ⎇ %s", dlg.repos[0].displayName(), dlg.repos[0].branchLabel())).FontSize(10.5).TextColor(p.Muted)
			}
			ui.TextInput(c, &dlg.message).AutoFocus().Placeholder(t("贮藏说明（可选）", "Stash message (optional)")).FillWidth()
			ui.Checkbox(c, &dlg.includeUntracked, t("包含未跟踪文件 (-u)", "Include untracked files (-u)")).FontSize(10.5)
			if dlg.err != "" {
				ui.Text(c, dlg.err).FontSize(10).TextColor(p.Red).MaxLines(2)
			}
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, t("取消", "Cancel")).Clicked() {
					dlg.open = false
					st.stashDialog = nil
				}
				if ui.PrimaryButton(c, t("创建 Stash", "Create Stash")).Disabled(st.busy || len(dlg.repos) == 0).Clicked() {
					repo := dlg.repos[dlg.repoIndex]
					opt := gitwrite.StashPushOptions{
						Message:          strings.TrimSpace(dlg.message),
						IncludeUntracked: dlg.includeUntracked,
					}
					dlg.open = false
					st.stashDialog = nil
					a.wbWrite(repo, t("贮藏失败", "Stash failed"), func(ctx context.Context, writer *gitwrite.Writer) error {
						_, err := writer.StashPushWith(ctx, repo.root, opt)
						return err
					})
				}
			})
		})
	})
}

// wbStashView renders the multi-repo Stash management panel inside the workbench.
func (a *App) wbStashView(c *ui.Context) {
	st := a.workbench
	if st == nil {
		return
	}
	a.wbInitMaps()
	p := a.palette
	ui.Column(c).FillWidth().Grow(1).MinHeight(0).Padding(12, 16).Gap(10).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				ui.Text(c, t("Stash 贮藏管理", "Stash Manager")).FontSize(13).Bold().TextColor(p.Ink)
				ui.Text(c, t("按仓库查看、应用 (Apply)、弹出 (Pop) 或删除 (Drop) 临时贮藏。", "Inspect, Apply, Pop, or Drop stashes across repositories.")).FontSize(10.5).TextColor(p.Faint)
			})
			if ui.PrimaryButton(c, t("+ 新建 Stash…", "+ Stash Changes…")).FontSize(11).Height(28).Clicked() {
				a.openWBStashModal()
			}
		})
		ui.Box(c).Height(1).Background(p.Separator)
		ui.Scroll(c).Grow(1).MinHeight(0).Gap(10).Children(func() {
			for _, repo := range st.repos {
				repo := repo
				ui.Column(c).Padding(10, 12).Gap(6).Radius(8).Background(p.Raised).Border(1, p.Separator).Children(func() {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Box(c).Width(7).Height(7).Radius(3.5).Background(repo.repoColor(p))
						ui.Text(c, repo.displayName()).FontSize(11.5).Bold().TextColor(p.Ink)
						ui.Text(c, "⎇ "+repo.branchLabel()).Font(homeMonoFont).FontSize(10).TextColor(p.Faint)
						ui.Text(c, fmt.Sprintf("(%d)", len(repo.stashes))).FontSize(10).TextColor(p.Muted)
						ui.Spacer(c)
					})
					if len(repo.stashes) == 0 {
						ui.Text(c, t("暂无贮藏。", "No stashes.")).FontSize(10.5).TextColor(p.Faint).PaddingStart(12)
						return
					}
					for _, s := range repo.stashes {
						s := s
						sKey := repo.key() + "\x00" + s.Ref
						selected := st.stashSelected == sKey
						box := ui.Column(c).Key("st:"+sKey).Padding(6, 8).Gap(4).Radius(6).Background(p.Surface).Border(1, p.Separator)
						if selected {
							box.Border(1, p.Brand)
						}
						box.Children(func() {
							ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
								ui.Text(c, s.Ref).Font(homeMonoFont).FontSize(10).TextColor(p.Brand)
								ui.Text(c, s.Message).FontSize(11).TextColor(p.Ink).Grow(1).MaxLines(1).Ellipsis("…")
								if ui.Button(c, "Apply").FontSize(9.5).Height(22).Disabled(st.busy).Clicked() {
									a.wbWrite(repo, t("Apply Stash 失败", "Stash apply failed"), func(ctx context.Context, w *gitwrite.Writer) error {
										_, err := w.StashApply(ctx, repo.root, s.Ref)
										return err
									})
								}
								if ui.PrimaryButton(c, "Pop").FontSize(9.5).Height(22).Disabled(st.busy).Clicked() {
									a.wbWrite(repo, t("Pop Stash 失败", "Stash pop failed"), func(ctx context.Context, w *gitwrite.Writer) error {
										_, err := w.StashPopRef(ctx, repo.root, s.Ref)
										return err
									})
								}
								if ui.Button(c, "Drop").FontSize(9.5).Height(22).Disabled(st.busy).Clicked() {
									a.wbWrite(repo, t("Drop Stash 失败", "Stash drop failed"), func(ctx context.Context, w *gitwrite.Writer) error {
										_, err := w.StashDrop(ctx, repo.root, s.Ref)
										return err
									})
								}
							})
							if selected {
								files := st.stashFiles[sKey]
								if len(files) > 0 {
									ui.Text(c, strings.Join(files, "  ·  ")).Font(homeMonoFont).FontSize(9.5).TextColor(p.Muted).MaxLines(3).Ellipsis("…")
								}
							}
						})
						if box.Clicked() {
							st.stashSelected = sKey
							a.wbLoadStashFiles(repo, s.Ref)
						}
					}
				})
			}
		})
	})
}

func (a *App) wbLoadStashFiles(repo *wbRepo, ref string) {
	st := a.workbench
	if st == nil || repo == nil {
		return
	}
	sKey := repo.key() + "\x00" + ref
	if _, ok := st.stashFiles[sKey]; ok {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		writer, err := a.gitWriter()
		if err != nil {
			return
		}
		files, err := writer.StashFiles(ctx, repo.root, ref)
		if err != nil {
			return
		}
		a.post(func() {
			if a.workbench == st {
				st.stashFiles[sKey] = files
			}
		})
	}()
}

// ==================== 7. IDEA 3-Way Conflict Merge Modal ====================

type wbConflictModal struct {
	open    bool
	repo    *wbRepo
	change  gitread.FileChange
	loading bool
	err     string
	ours    string
	theirs  string
	base    string
	result  string
	binary  bool
}

func (a *App) openWBConflictModal(repo *wbRepo, change gitread.FileChange) {
	st := a.workbench
	if st == nil || repo == nil {
		return
	}
	dlg := &wbConflictModal{
		open:    true,
		repo:    repo,
		change:  change,
		loading: true,
	}
	st.conflictModal = dlg
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		reader, err := a.gitReader()
		var versions gitread.ConflictVersions
		if err == nil {
			versions, err = reader.ConflictVersions(ctx, repo.root, change.Path)
		}
		var worktreeText string
		if repo.project.Remote == "" {
			if raw, rerr := os.ReadFile(filepath.Join(repo.root, change.Path)); rerr == nil {
				worktreeText = string(raw)
			}
		}
		a.post(func() {
			if a.workbench != st || st.conflictModal != dlg {
				return
			}
			dlg.loading = false
			if err != nil {
				dlg.err = err.Error()
				return
			}
			dlg.binary = bytes.IndexByte(versions.Base, 0) >= 0 ||
				bytes.IndexByte(versions.Ours, 0) >= 0 ||
				bytes.IndexByte(versions.Theirs, 0) >= 0
			dlg.base = string(versions.Base)
			dlg.ours = string(versions.Ours)
			dlg.theirs = string(versions.Theirs)
			if worktreeText != "" {
				dlg.result = worktreeText
			} else if len(versions.Ours) > 0 {
				dlg.result = string(versions.Ours)
			} else {
				dlg.result = string(versions.Theirs)
			}
		})
	}()
}

func (a *App) wbConflictModalView(c *ui.Context) {
	st := a.workbench
	if st == nil || st.conflictModal == nil {
		return
	}
	dlg := st.conflictModal
	if !dlg.open {
		st.conflictModal = nil
		return
	}
	p := a.palette
	ui.Modal(c, &dlg.open, func() {
		ui.Column(c).Width(940).Height(560).Gap(8).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, t("冲突三方合并", "3-Way Conflict Merge")).FontSize(14).Bold().TextColor(p.Red)
				ui.Text(c, dlg.repo.displayName()+" / "+dlg.change.Path).Font(homeMonoFont).FontSize(11).TextColor(p.Ink).Grow(1).MaxLines(1).Ellipsis("…")
				a.iconButton(c, "x", t("关闭", "Close"), func() {
					dlg.open = false
					st.conflictModal = nil
				})
			})
			ui.Box(c).Height(1).Background(p.Separator)

			switch {
			case dlg.loading:
				ui.Column(c).Grow(1).Center().Children(func() {
					ui.Text(c, t("正在读取三方冲突版本…", "Reading Base / Ours / Theirs…")).FontSize(11).TextColor(p.Faint)
				})
			case dlg.err != "":
				ui.Text(c, dlg.err).FontSize(11).TextColor(p.Red).MaxLines(4)
			case dlg.binary:
				ui.Column(c).Grow(1).Center().Gap(10).Children(func() {
					ui.Text(c, t("二进制文件冲突，请直接选择保留我方或对方版本。", "Binary conflict: choose Ours or Theirs.")).FontSize(11.5).TextColor(p.Muted)
					ui.Row(c).Gap(8).Children(func() {
						if ui.Button(c, t("保留我方版本", "Keep Ours")).Clicked() {
							dlg.open = false
							st.conflictModal = nil
							a.wbResolve(dlg.repo, dlg.change, gitwrite.Ours)
						}
						if ui.Button(c, t("保留对方版本", "Keep Theirs")).Clicked() {
							dlg.open = false
							st.conflictModal = nil
							a.wbResolve(dlg.repo, dlg.change, gitwrite.Theirs)
						}
					})
				})
			default:
				// Quick resolution bar
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					if ui.Button(c, t("全部采用我方 (Ours)", "Accept Ours")).FontSize(10).Height(24).Clicked() {
						dlg.result = dlg.ours
					}
					if ui.Button(c, t("全部采用对方 (Theirs)", "Accept Theirs")).FontSize(10).Height(24).Clicked() {
						dlg.result = dlg.theirs
					}
					if ui.Button(c, t("合并两者 (Ours + Theirs)", "Keep Both")).FontSize(10).Height(24).Clicked() {
						dlg.result = dlg.ours + "\n" + dlg.theirs
					}
					ui.Spacer(c)
					ui.Text(c, t("中间列可直接编辑，保存后自动 git add 标记解决", "Edit the middle result column directly; saving runs git add.")).FontSize(9.5).TextColor(p.Faint)
				})

				// 3 Columns: Ours | Result | Theirs
				ui.Row(c).Grow(1).MinHeight(0).Gap(8).AlignItems(ui.Stretch).Children(func() {
					// Ours
					ui.Column(c).Grow(1).MinWidth(0).Radius(6).Border(1, p.Separator).Children(func() {
						ui.Text(c, t("我方 (HEAD / Ours)", "Ours (HEAD)")).FontSize(10).Bold().TextColor(p.Brand).Padding(5, 8)
						ui.Box(c).Height(1).Background(p.Separator)
						ui.Scroll(c).Grow(1).MinHeight(0).Padding(6, 8).Children(func() {
							ui.Text(c, dlg.ours).Font(homeMonoFont).FontSize(10.5).TextColor(p.Ink)
						})
					})
					// Editable Result
					ui.Column(c).Grow(1).MinWidth(0).Radius(6).Border(1, p.Brand).Children(func() {
						ui.Text(c, t("合并结果（可编辑）", "Merged Result (Editable)")).FontSize(10).Bold().TextColor(p.Green).Padding(5, 8)
						ui.Box(c).Height(1).Background(p.Separator)
						ui.TextArea(c, &dlg.result).FontSize(10.5).Grow(1).FillWidth()
					})
					// Theirs
					ui.Column(c).Grow(1).MinWidth(0).Radius(6).Border(1, p.Separator).Children(func() {
						ui.Text(c, t("对方 (Incoming / Theirs)", "Theirs (Incoming)")).FontSize(10).Bold().TextColor(p.Purple).Padding(5, 8)
						ui.Box(c).Height(1).Background(p.Separator)
						ui.Scroll(c).Grow(1).MinHeight(0).Padding(6, 8).Children(func() {
							ui.Text(c, dlg.theirs).Font(homeMonoFont).FontSize(10.5).TextColor(p.Ink)
						})
					})
				})

				ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
					if ui.Button(c, t("取消", "Cancel")).Clicked() {
						dlg.open = false
						st.conflictModal = nil
					}
					if ui.PrimaryButton(c, t("保存并标记已解决", "Save & Mark Resolved")).Disabled(st.busy || dlg.repo.project.Remote != "").Clicked() {
						repo, change, content := dlg.repo, dlg.change, dlg.result
						dlg.open = false
						st.conflictModal = nil
						a.wbSaveResolvedConflict(repo, change, content)
					}
				})
			}
		})
	})
}

func (a *App) wbSaveResolvedConflict(repo *wbRepo, change gitread.FileChange, content string) {
	a.wbWrite(repo, t("保存冲突解决失败", "Saving resolved conflict failed"), func(ctx context.Context, writer *gitwrite.Writer) error {
		target := filepath.Join(repo.root, change.Path)
		if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
			return err
		}
		return writer.Stage(ctx, repo.root, []string{change.Path})
	})
}
