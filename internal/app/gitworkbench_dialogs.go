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

	"github.com/egoist/mygo/style"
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
	defer a.refreshModel()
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

func (a *App) wbPushModal() {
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

	modalUI(&dlg.open, func() {
		ui.Column().Style(style.Width(860), style.Height(520), style.Gap(0)).Children(func() {
			// Header
			ui.Row().Style(style.Height(38), style.Padding(0, 4), style.Gap(8), style.Align(style.Center)).Children(func() {
				if svg := Chrome("arrow-up"); svg != nil {
					ui.Icon(svg).Style(style.Width(14), style.Height(14), style.TextColor(p.Brand))
				}
				ui.Text(t("推送提交 (Push Commits)", "Push Commits")).Style(style.FontSize(14), style.FontWeight(style.Bold), style.TextColor(p.Ink))
				ui.Text("⌘⇧K").Style(style.Font(homeMonoFont), style.FontSize(10), style.TextColor(p.Faint))
				ui.Spacer()
				a.iconButton("x", t("关闭", "Close"), func() {
					dlg.open = false
					st.push = nil
				})
			})
			ui.Box().Style(style.Height(1), style.Background(p.Separator))

			// 3 Columns
			ui.Row().Style(style.Grow(1), style.MinHeight(0), style.Align(style.Stretch)).Children(func() {
				// Col 1: Repositories & remote targets
				ui.Column().Style(style.Width(295), style.NoShrink(true), style.MinHeight(0), style.Padding(8, 8, 8, 0), style.Gap(6)).Children(func() {
					ui.Text(t("仓库与远端目标", "Repositories & Targets")).Style(style.FontSize(10), style.FontWeight(style.Bold), style.TextColor(p.Muted))
					ui.ScrollView().Style(style.Grow(1), style.MinHeight(0), style.Gap(4)).Children(func() {
						for i, entry := range dlg.entries {
							idx := i
							e := entry
							active := dlg.activeIndex == idx
							card := ui.Column().Key("push:"+e.repo.key()).Style(style.Padding(6, 8), style.Gap(4), style.Radius(6), style.BorderWidth(1), style.BorderColor(p.Separator))
							if active {
								card.Style(style.Background(p.SelectedRow), style.BorderWidth(1), style.BorderColor(p.Brand))
							} else {
								card.Style(style.Hover(style.Background(p.Hover)))
							}
							card.Children(func() {
								ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
									ui.Checkbox(bindUI(&e.checked), "")
									ui.Box().Style(style.Width(6), style.Height(6), style.Radius(3), style.Background(e.repo.repoColor(p)), style.NoShrink(true))
									ui.Text(e.repo.displayName()).Style(style.FontSize(11), style.FontWeight(style.Bold), style.TextColor(p.Ink), style.Grow(1), style.MaxLines(1), style.Ellipsis("…"))
									switch {
									case e.loading:
										ui.Text("…").Style(style.FontSize(9.5), style.TextColor(p.Faint))
									case len(e.commits) > 0:
										ui.Textf(t("%d 提交", "%d"), len(e.commits)).Style(style.FontSize(9.5), style.FontWeight(style.Bold), style.TextColor(p.Brand))
									default:
										ui.Text(t("0 提交", "0")).Style(style.FontSize(9.5), style.TextColor(p.Faint))
									}
								})
								// local -> remote : targetBranch
								ui.Row().Style(style.PaddingStart(20), style.Gap(4), style.Align(style.Center)).Children(func() {
									ui.Text(e.localBranch).Style(style.Font(homeMonoFont), style.FontSize(10), style.TextColor(p.Ink), style.MaxWidth(80), style.MaxLines(1), style.Ellipsis("…"))
									ui.Text("→").Style(style.FontSize(10), style.TextColor(p.Faint))
									remBtn := ui.Button(e.remote).Style(style.FontSize(9.5), style.Height(20))
									remBtn.PopoverMenuButton(func(m *ui.Menu) {
										for _, rm := range e.remotes {
											rm := rm
											m.Item(rm).Checked(e.remote == rm).OnClick(func() {
												e.remote = rm
											})
										}
									})
									ui.Text(":").Style(style.FontSize(10), style.TextColor(p.Faint))
									ui.TextInput(bindUI(&e.targetBranch)).Style(style.FontSize(10), style.Width(95))
								})
								if e.isNewRemoteBranch {
									ui.Row().Style(style.PaddingStart(20)).Children(func() {
										ui.Text(t("新建远端分支 (--set-upstream)", "New remote branch (-u)")).Style(style.FontSize(9), style.TextColor(p.Green))
									})
								}
								if e.err != "" {
									ui.Text(e.err).Style(style.FontSize(9), style.TextColor(p.Red), style.PaddingStart(20), style.MaxLines(2))
								}
							})
							card.OnClick(func() {
								dlg.activeIndex = idx
								dlg.selectedCommit = 0
								if len(e.commits) > 0 {
									a.wbPushLoadCommitFiles(dlg, e, e.commits[0].Hash)
								}
							})
						}
					})
				})

				ui.Box().Style(style.Width(1), style.Height(style.Fill), style.Background(p.Separator))

				// Col 2: Pending commits for active repo
				var activeEntry *wbPushEntry
				if dlg.activeIndex >= 0 && dlg.activeIndex < len(dlg.entries) {
					activeEntry = dlg.entries[dlg.activeIndex]
				}
				ui.Column().Style(style.Grow(1), style.MinWidth(0), style.MinHeight(0), style.Padding(8), style.Gap(6)).Children(func() {
					title := t("待推送提交", "Outgoing Commits")
					if activeEntry != nil {
						title = fmt.Sprintf("%s (%s)", title, activeEntry.repo.displayName())
					}
					ui.Text(title).Style(style.FontSize(10), style.FontWeight(style.Bold), style.TextColor(p.Muted))
					ui.ScrollView().Style(style.Grow(1), style.MinHeight(0), style.Gap(2)).Children(func() {
						if activeEntry == nil {
							return
						}
						if activeEntry.loading {
							ui.Text(t("正在读取待推送提交…", "Loading outgoing commits…")).Style(style.FontSize(11), style.TextColor(p.Faint), style.Padding(8))
							return
						}
						if len(activeEntry.commits) == 0 {
							ui.Text(t("该仓库没有待推送的新提交。", "No outgoing commits in this repository.")).Style(style.FontSize(11), style.TextColor(p.Faint), style.Padding(8))
							return
						}
						for ci, cm := range activeEntry.commits {
							ci := ci
							cm := cm
							sel := dlg.selectedCommit == ci
							row := ui.Column().Key("pc:"+cm.Hash).Style(style.Padding(5, 8), style.Gap(2), style.Radius(5))
							if sel {
								row.Style(style.Background(p.SelectedRow))
							} else {
								row.Style(style.Hover(style.Background(p.Hover)))
							}
							row.Children(func() {
								ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
									ui.Box().Style(style.Width(6), style.Height(6), style.Radius(3), style.Background(p.Green), style.NoShrink(true))
									ui.Text(cm.Subject).Style(style.FontSize(11), style.TextColor(p.Ink), style.Grow(1), style.MaxLines(1), style.Ellipsis("…"))
								})
								ui.Row().Style(style.PaddingStart(12), style.Gap(6), style.Align(style.Center)).Children(func() {
									ui.Text(wbShortHash(cm.Hash)).Style(style.Font(homeMonoFont), style.FontSize(9.5), style.TextColor(p.Faint))
									ui.Text("·").Style(style.FontSize(9.5), style.TextColor(p.Faint))
									ui.Text(cm.AuthorName).Style(style.FontSize(9.5), style.TextColor(p.Muted), style.MaxLines(1), style.Ellipsis("…"))
									ui.Spacer()
									ui.Text(wbCommitDate(cm)).Style(style.FontSize(9.5), style.TextColor(p.Faint))
								})
							})
							row.OnClick(func() {
								dlg.selectedCommit = ci
								a.wbPushLoadCommitFiles(dlg, activeEntry, cm.Hash)
							})
						}
					})
				})

				ui.Box().Style(style.Width(1), style.Height(style.Fill), style.Background(p.Separator))

				// Col 3: Changed files of selected commit
				ui.Column().Style(style.Width(235), style.NoShrink(true), style.MinHeight(0), style.Padding(8, 0, 8, 8), style.Gap(6)).Children(func() {
					ui.Text(t("变更文件", "Changed Files")).Style(style.FontSize(10), style.FontWeight(style.Bold), style.TextColor(p.Muted))
					ui.ScrollView().Style(style.Grow(1), style.MinHeight(0), style.Gap(2)).Children(func() {
						if activeEntry == nil || dlg.selectedCommit < 0 || dlg.selectedCommit >= len(activeEntry.commits) {
							ui.Text(t("选择提交查看文件。", "Select a commit to inspect files.")).Style(style.FontSize(10.5), style.TextColor(p.Faint), style.Padding(6))
							return
						}
						cm := activeEntry.commits[dlg.selectedCommit]
						fKey := activeEntry.repo.key() + "\x00" + cm.Hash
						if dlg.commitFilesBusy[fKey] {
							ui.Text(t("读取文件…", "Reading files…")).Style(style.FontSize(10.5), style.TextColor(p.Faint), style.Padding(6))
							return
						}
						files, loaded := dlg.commitFiles[fKey]
						if !loaded {
							a.wbPushLoadCommitFiles(dlg, activeEntry, cm.Hash)
							return
						}
						for _, file := range files {
							a.wbCommitFileRow(activeEntry.repo.project, cm, file)
						}
						if len(files) == 0 {
							ui.Text(t("无文件变更。", "No changed files.")).Style(style.FontSize(10), style.TextColor(p.Faint), style.Padding(6))
						}
					})
				})
			})

			ui.Box().Style(style.Height(1), style.Background(p.Separator))

			// Footer options & Push button
			checkedRepos, totalCommits := 0, 0
			for _, e := range dlg.entries {
				if e.checked {
					checkedRepos++
					totalCommits += len(e.commits)
				}
			}
			if dlg.err != "" {
				ui.Text(dlg.err).Style(style.FontSize(10), style.TextColor(p.Red), style.Padding(4, 4, 0, 4), style.MaxLines(2))
			}
			ui.Row().Style(style.Height(42), style.Padding(6, 4, 0, 4), style.Gap(12), style.Align(style.Center)).Children(func() {
				ui.Checkbox(bindUI(&dlg.pushTags), t("推送标签 (--tags)", "Push Tags")).Style(style.FontSize(10.5))
				ui.Checkbox(bindUI(&dlg.forceWithLease), t("安全强推 (--force-with-lease)", "Force (--force-with-lease)")).Style(style.FontSize(10.5))
				ui.Spacer()
				ui.Button(t("取消", "Cancel")).OnClick(func() {
					dlg.open = false
					st.push = nil
				})
				pushLabel := fmt.Sprintf(t("推送 %d 仓库 (%d 提交)", "Push %d Repos (%d)"), checkedRepos, totalCommits)
				if dlg.forceWithLease {
					pushLabel = fmt.Sprintf(t("强制推送 %d 仓库", "Force Push %d Repos"), checkedRepos)
				}
				if dlg.busy {
					pushLabel = t("正在推送…", "Pushing…")
				}
				btn := ui.PrimaryButton(pushLabel).Disabled(dlg.busy || checkedRepos == 0)
				if dlg.forceWithLease {
					btn = ui.Button(pushLabel).Style(style.Background(p.Red), style.TextColor(hex(0xFFFFFF))).Disabled(dlg.busy || checkedRepos == 0)
				}
				btn.OnClick(func() {
					a.wbExecutePush(dlg)
				})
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
	defer a.refreshModel()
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

func (a *App) wbUpdateModal() {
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
	modalUI(&dlg.open, func() {
		ui.Column().Style(style.Width(480), style.Gap(10)).Children(func() {
			ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
				if svg := Chrome("arrow-down"); svg != nil {
					ui.Icon(svg).Style(style.Width(14), style.Height(14), style.TextColor(p.Green))
				}
				ui.Text(t("更新项目 (Update Project)", "Update Project")).Style(style.FontSize(14), style.FontWeight(style.Bold), style.TextColor(p.Ink))
				ui.Text("⌘T").Style(style.Font(homeMonoFont), style.FontSize(10), style.TextColor(p.Faint))
				ui.Spacer()
				a.iconButton("x", t("关闭", "Close"), func() {
					dlg.open = false
					st.update = nil
				})
			})
			ui.Box().Style(style.Height(1), style.Background(p.Separator))

			// Merge vs Rebase strategy
			ui.Column().Style(style.Gap(6)).Children(func() {
				ui.Text(t("更新策略", "Update Strategy")).Style(style.FontSize(10.5), style.FontWeight(style.Bold), style.TextColor(p.Muted))
				ui.Row().Style(style.Gap(6)).Children(func() {
					mergeBtn := ui.Button(t("合并 (Merge)", "Merge (--no-rebase)")).Style(style.FontSize(11), style.Height(28), style.Grow(1))
					if !dlg.rebase {
						mergeBtn.Style(style.Background(p.SelectedRow))
					}
					mergeBtn.OnClick(func() {
						dlg.rebase = false
					})
					rebaseBtn := ui.Button(t("变基 (Rebase)", "Rebase (--rebase)")).Style(style.FontSize(11), style.Height(28), style.Grow(1))
					if dlg.rebase {
						rebaseBtn.Style(style.Background(p.SelectedRow))
					}
					rebaseBtn.OnClick(func() {
						dlg.rebase = true
					})
				})
				ui.Checkbox(bindUI(&dlg.autostash), t("自动贮藏本地未提交改动 (--autostash)", "Autostash dirty worktree (--autostash)")).Style(style.FontSize(10.5))
			})

			// Repositories checklist
			ui.Text(t("选择要拉取的仓库", "Repositories")).Style(style.FontSize(10.5), style.FontWeight(style.Bold), style.TextColor(p.Muted))
			ui.ScrollView().Style(style.MaxHeight(220), style.Gap(3)).Children(func() {
				for _, entry := range dlg.entries {
					e := entry
					ui.Row().Key("up:"+e.repo.key()).Style(style.Height(28), style.Padding(0, 8), style.Gap(6), style.Radius(6), style.Background(p.Raised), style.Align(style.Center)).Children(func() {
						ui.Checkbox(bindUI(&e.checked), "")
						ui.Box().Style(style.Width(6), style.Height(6), style.Radius(3), style.Background(e.repo.repoColor(p)), style.NoShrink(true))
						ui.Text(e.repo.displayName()).Style(style.FontSize(11), style.FontWeight(style.Bold), style.TextColor(p.Ink), style.MaxLines(1), style.Ellipsis("…"))
						ui.Text("⎇ "+e.repo.branchLabel()).Style(style.Font(homeMonoFont), style.FontSize(9.5), style.TextColor(p.Faint), style.Grow(1), style.MaxLines(1), style.Ellipsis("…"))
						switch {
						case e.repo.upstream == "":
							ui.Text(t("无上游", "No upstream")).Style(style.FontSize(9.5), style.TextColor(p.Faint))
						case e.repo.behind > 0:
							ui.Textf(t("↓ %d 新提交", "↓ %d incoming"), e.repo.behind).Style(style.FontSize(9.5), style.FontWeight(style.Bold), style.TextColor(p.Amber))
						default:
							ui.Text(t("已最新", "Up to date")).Style(style.FontSize(9.5), style.TextColor(p.Green))
						}
					})
				}
			})

			if dlg.err != "" {
				ui.Text(dlg.err).Style(style.FontSize(10), style.TextColor(p.Red), style.MaxLines(3))
			}

			checked := 0
			for _, e := range dlg.entries {
				if e.checked {
					checked++
				}
			}
			ui.Row().Style(style.Gap(8), style.Justify(style.End)).Children(func() {
				ui.Button(t("取消", "Cancel")).OnClick(func() {
					dlg.open = false
					st.update = nil
				})
				lbl := fmt.Sprintf(t("更新 %d 仓库", "Update %d Repos"), checked)
				if dlg.busy {
					lbl = t("正在拉取…", "Pulling…")
				}
				ui.PrimaryButton(lbl).Disabled(dlg.busy || checked == 0).OnClick(func() {
					a.wbExecuteUpdate(dlg)
				})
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

func (a *App) wbBranchesCapsule() {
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

	btn := ui.Row().Style(style.Height(toolButtonSize), style.Padding(0, 9), style.Gap(5), style.Radius(6), style.Background(p.Chip), style.Align(style.Center)).Label(t("分支管理", "Git Branches"))
	btn.Style(style.Hover(style.Background(p.ChipHover)))
	btn.Children(func() {
		if svg := Chrome("git-branch"); svg != nil {
			ui.Icon(svg).Style(style.Width(12), style.Height(12), style.TextColor(p.Brand))
		}
		ui.Text(label).Style(style.Font(homeMonoFont), style.FontSize(actionFont), style.TextColor(p.Ink), style.MaxWidth(150), style.MaxLines(1), style.Ellipsis("…"))
		if ahead > 0 {
			ui.Textf("↑%d", ahead).Style(style.FontSize(badgeFont), style.FontWeight(style.Bold), style.TextColor(p.Brand))
		}
		if behind > 0 {
			ui.Textf("↓%d", behind).Style(style.FontSize(badgeFont), style.FontWeight(style.Bold), style.TextColor(p.Amber))
		}
		if svg := Chrome("chevron-down"); svg != nil {
			ui.Icon(svg).Style(style.Width(10), style.Height(10), style.TextColor(p.Faint))
		}
	})
	btn.OnClick(func() {
		st.branchesMenuOpen = !st.branchesMenuOpen
	})
	ui.Popover(btn, bindUI(&st.branchesMenuOpen), func(ui.Element) {
		a.wbBranchesPopoverBody()
	})
}

func (a *App) wbBranchesPopoverBody() {
	st := a.workbench
	p := a.palette

	// Collect branch panels for every visible repo.
	panels := make([]*branchPanel, len(st.repos))
	for i, repo := range st.repos {
		panels[i] = a.ensureBranches(repo.project, repo.root)
	}

	ui.Column().Style(style.Width(360), style.Padding(8), style.Gap(6)).Children(func() {
		ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
			ui.Text(t("Git 分支", "Git Branches")).Style(style.FontSize(12), style.FontWeight(style.Bold), style.TextColor(p.Ink), style.Grow(1))
			btnLabel := t("+ 新建分支…", "+ New Branch…")
			if len(st.repos) > 1 {
				btnLabel = t("+ 全部仓库新建…", "+ New in All Repos…")
			}
			ui.Button(btnLabel).Style(style.FontSize(9.5), style.Height(22)).OnClick(func() {
				st.branchesMenuOpen = false
				a.openWBNewBranchModal(st.repos, "")
			})
		})

		ui.TextInput(bindUI(&st.branchesQuery)).Placeholder(t("搜索本地 / 远程分支…", "Search local / remote branches…")).Style(style.FontSize(11), style.Width(style.Fill))

		watchUI(func() string { return strings.ToLower(strings.TrimSpace(st.branchesQuery)) }, func(q string) {
			ui.ScrollView().Style(style.MaxHeight(380), style.Gap(6)).Children(func() {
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
						ui.Text(t("公共分支（一键同步全部仓库）", "Common Branches (Sync All Repos)")).Style(style.FontSize(9.5), style.FontWeight(style.Bold), style.TextColor(p.Muted))
						for _, name := range matched {
							name := name
							allCurrent := true
							for _, r := range st.repos {
								if r.branch != name {
									allCurrent = false
									break
								}
							}
							row := ui.Row().Key("cbr:"+name).Style(style.Height(26), style.Padding(0, 8), style.Gap(6), style.Radius(5), style.Align(style.Center))
							if allCurrent {
								row.Style(style.Background(p.SelectedRow))
							} else {
								row.Style(style.Hover(style.Background(p.Hover)))
							}
							row.Children(func() {
								dot := p.Faint
								if allCurrent {
									dot = p.Green
								}
								ui.Box().Style(style.Width(6), style.Height(6), style.Radius(3), style.Background(dot))
								ui.Text(name).Style(style.Font(homeMonoFont), style.FontSize(11), style.TextColor(p.Ink), style.Grow(1), style.MaxLines(1), style.Ellipsis("…"))
								if allCurrent {
									ui.Text(t("全部当前", "All current")).Style(style.FontSize(9), style.TextColor(p.Green))
								} else {
									ui.Button(t("全部检出", "Checkout All")).Style(style.FontSize(9), style.Height(18)).OnClick(func() {
										st.branchesMenuOpen = false
										a.wbCheckoutAllRepos(name)
									})
								}
							})
						}
						ui.Box().Style(style.Height(1), style.Background(p.Separator))
					}
				}

				// Per-repository branches
				for i, repo := range st.repos {
					repo := repo
					panel := panels[i]
					ui.Column().Style(style.Gap(2)).Children(func() {
						if len(st.repos) > 1 {
							ui.Row().Style(style.Height(22), style.Gap(5), style.Align(style.Center)).Children(func() {
								ui.Box().Style(style.Width(6), style.Height(6), style.Radius(3), style.Background(repo.repoColor(p)))
								ui.Text(repo.displayName()).Style(style.FontSize(10.5), style.FontWeight(style.Bold), style.TextColor(p.Ink), style.Grow(1), style.MaxLines(1), style.Ellipsis("…"))
								ui.Text("⎇ "+repo.branchLabel()).Style(style.Font(homeMonoFont), style.FontSize(9.5), style.TextColor(p.Brand))
							})
						}
						if panel.loading {
							ui.Text(t("读取分支…", "Loading branches…")).Style(style.FontSize(10), style.TextColor(p.Faint), style.Padding(2, 6))
							return
						}
						locals := localBranches(panel.branches)
						remotes := remoteBranches(panel.branches)
						branchData := &panelData{root: repo.root, branch: repo.branch}
						if len(locals) > 0 {
							if len(st.repos) == 1 {
								ui.Text(t("本地分支", "Local")).Style(style.FontSize(9.5), style.FontWeight(style.Bold), style.TextColor(p.Faint), style.Padding(2, 4))
							}
							for _, b := range locals {
								if q != "" && !strings.Contains(strings.ToLower(b.Name), q) {
									continue
								}
								a.branchRow(repo.project, b, branchData)
							}
						}
						if len(remotes) > 0 {
							ui.Text(t("远程分支", "Remote")).Style(style.FontSize(9.5), style.FontWeight(style.Bold), style.TextColor(p.Faint), style.Padding(4, 4, 2, 4))
							for _, b := range remotes {
								if q != "" && !strings.Contains(strings.ToLower(b.Name), q) {
									continue
								}
								a.branchRow(repo.project, b, branchData)
							}
						}
					})
				}
			})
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
	defer a.refreshModel()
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

func (a *App) wbNewBranchModal() {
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
	modalUI(&dlg.open, func() {
		ui.Column().Style(style.Width(380), style.Gap(10)).Children(func() {
			title := t("新建分支", "New Branch")
			if len(dlg.repos) > 1 {
				title = fmt.Sprintf(t("在 %d 个仓库新建分支", "New Branch in %d Repos"), len(dlg.repos))
			}
			ui.Text(title).Style(style.FontSize(14), style.FontWeight(style.Bold), style.TextColor(p.Ink))
			if dlg.startPoint != "" {
				ui.Text(t("起点：", "Start point: ")+wbShortHash(dlg.startPoint)).Style(style.Font(homeMonoFont), style.FontSize(10), style.TextColor(p.Faint))
			}
			draft := bindUI(&dlg.name)
			input := ui.TextInput(draft).Placeholder("feat/your-branch")
			input.AutoFocus()
			input.Style(style.Width(style.Fill))
			ui.Checkbox(bindUI(&dlg.checkout), t("创建后立即检出 (Checkout)", "Checkout branch after creation")).Style(style.FontSize(10.5))
			if dlg.err != "" {
				ui.Text(dlg.err).Style(style.FontSize(10), style.TextColor(p.Red), style.MaxLines(2))
			}
			currentName := func() string { return strings.TrimSpace(draft.Get()) }
			ui.Row().Style(style.Gap(8), style.Justify(style.End)).Children(func() {
				ui.Button(t("取消", "Cancel")).OnClick(func() {
					dlg.open = false
					st.newBranch = nil
				})
				create := ui.PrimaryButton(t("创建", "Create")).Disabled(func() bool { return currentName() == "" || st.busy })
				submit := func() {

					name := currentName()
					if name != "" {
						dlg.open = false
						st.newBranch = nil
						a.wbCreateBranchInRepos(dlg.repos, name, dlg.startPoint, dlg.checkout)
					}
				}
				input.OnSubmit(submit)
				create.OnClick(submit)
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
	defer a.refreshModel()
	if a.workbench == nil || repo == nil {
		return
	}
	a.workbench.newTag = &wbNewTagDialog{open: true, repo: repo, revision: revision}
}

func (a *App) wbNewTagModal() {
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
	modalUI(&dlg.open, func() {
		ui.Column().Style(style.Width(380), style.Gap(10)).Children(func() {
			ui.Text(t("新建标签 (New Tag)", "New Tag")).Style(style.FontSize(14), style.FontWeight(style.Bold), style.TextColor(p.Ink))
			ui.Textf("%s · %s", dlg.repo.displayName(), wbShortHash(dlg.revision)).Style(style.Font(homeMonoFont), style.FontSize(10), style.TextColor(p.Faint))
			draft := bindUI(&dlg.name)
			ui.TextInput(draft).Placeholder("v1.0.0").AutoFocus().Style(style.Width(style.Fill))
			ui.TextArea(bindUI(&dlg.message)).Placeholder(t("标签说明（留空创建轻量标签）", "Tag message (leave empty for lightweight tag)")).Style(style.Height(60), style.FontSize(11), style.Width(style.Fill))
			currentName := func() string { return strings.TrimSpace(draft.Get()) }
			ui.Row().Style(style.Gap(8), style.Justify(style.End)).Children(func() {
				ui.Button(t("取消", "Cancel")).OnClick(func() {
					dlg.open = false
					st.newTag = nil
				})
				ui.PrimaryButton(t("创建标签", "Create Tag")).Disabled(func() bool { return currentName() == "" || st.busy }).OnClick(func() {

					name := currentName()
					repo, rev, msg := dlg.repo, dlg.revision, strings.TrimSpace(dlg.message)
					dlg.open = false
					st.newTag = nil
					a.wbWrite(repo, t("创建标签失败", "Create tag failed"), func(ctx context.Context, writer *gitwrite.Writer) error {
						_, err := writer.CreateTag(ctx, repo.root, name, rev, msg)
						return err
					})
				})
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
	defer a.refreshModel()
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

func (a *App) wbRollbackModal() {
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
	modalUI(&dlg.open, func() {
		ui.Column().Style(style.Width(460), style.Gap(10)).Children(func() {
			ui.Text(t("回滚改动 (Rollback)", "Rollback Changes")).Style(style.FontSize(14), style.FontWeight(style.Bold), style.TextColor(p.Red))
			ui.Text(t("勾选的文件改动将被丢弃并回到 HEAD 状态，无法撤销。", "Checked files will be restored to HEAD; this cannot be undone.")).Style(style.FontSize(10.5), style.TextColor(p.Muted), style.MaxLines(2))
			ui.ScrollView().Style(style.MaxHeight(260), style.Gap(2)).Children(func() {
				for _, item := range dlg.items {
					it := item
					ui.Row().Key("rb:"+it.repo.key()+":"+it.change.Path).Style(style.Height(26), style.Padding(0, 6), style.Gap(6), style.Radius(4), style.Background(p.Raised), style.Align(style.Center)).Children(func() {
						ui.Checkbox(bindUI(&it.checked), "")
						ui.Text(markOf(it.change)).Style(style.FontSize(9), style.FontWeight(style.Bold), style.TextColor(colorOf(p, it.change)), style.Width(11), style.TextAlign(style.Center))
						if len(st.repos) > 1 {
							ui.Text(it.repo.displayName()).Style(style.FontSize(10), style.FontWeight(style.Bold), style.TextColor(p.Muted), style.MaxLines(1))
						}
						ui.Text(it.change.Path).Style(style.FontSize(10.5), style.TextColor(p.Ink), style.Grow(1), style.MaxLines(1), style.Ellipsis("…"))
					})
				}
			})
			if dlg.err != "" {
				ui.Text(dlg.err).Style(style.FontSize(10), style.TextColor(p.Red), style.MaxLines(2))
			}
			checked := 0
			for _, it := range dlg.items {
				if it.checked {
					checked++
				}
			}
			ui.Row().Style(style.Gap(8), style.Justify(style.End)).Children(func() {
				ui.Button(t("取消", "Cancel")).OnClick(func() {
					dlg.open = false
					st.rollback = nil
				})
				ui.Button(fmt.Sprintf(t("确认回滚 (%d)", "Rollback (%d)"), checked)).Style(style.Background(p.Red), style.TextColor(hex(0xFFFFFF))).Disabled(dlg.busy || checked == 0).OnClick(func() {
					a.wbExecuteRollback(dlg)
				})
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
	defer a.refreshModel()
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

func (a *App) wbStashModal() {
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
	modalUI(&dlg.open, func() {
		ui.Column().Style(style.Width(420), style.Gap(10)).Children(func() {
			ui.Text(t("贮藏改动 (Stash Changes)", "Stash Changes")).Style(style.FontSize(14), style.FontWeight(style.Bold), style.TextColor(p.Ink))
			if len(dlg.repos) > 1 {
				cur := dlg.repos[dlg.repoIndex]
				btn := ui.Button(fmt.Sprintf("%s (%d)", cur.displayName(), len(cur.changes))).Style(style.FontSize(11), style.Width(style.Fill))
				btn.PopoverMenuButton(func(m *ui.Menu) {
					for i, r := range dlg.repos {
						i := i
						m.Item(fmt.Sprintf("%s (%d)", r.displayName(), len(r.changes))).Checked(dlg.repoIndex == i).OnClick(func() {
							dlg.repoIndex = i
						})
					}
				})
			} else if len(dlg.repos) == 1 {
				ui.Textf("%s · ⎇ %s", dlg.repos[0].displayName(), dlg.repos[0].branchLabel()).Style(style.FontSize(10.5), style.TextColor(p.Muted))
			}
			ui.TextInput(bindUI(&dlg.message)).Placeholder(t("贮藏说明（可选）", "Stash message (optional)")).AutoFocus().Style(style.Width(style.Fill))
			ui.Checkbox(bindUI(&dlg.includeUntracked), t("包含未跟踪文件 (-u)", "Include untracked files (-u)")).Style(style.FontSize(10.5))
			if dlg.err != "" {
				ui.Text(dlg.err).Style(style.FontSize(10), style.TextColor(p.Red), style.MaxLines(2))
			}
			ui.Row().Style(style.Gap(8), style.Justify(style.End)).Children(func() {
				ui.Button(t("取消", "Cancel")).OnClick(func() {
					dlg.open = false
					st.stashDialog = nil
				})
				ui.PrimaryButton(t("创建 Stash", "Create Stash")).Disabled(st.busy || len(dlg.repos) == 0).OnClick(func() {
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
				})
			})
		})
	})
}

// wbStashView renders the multi-repo Stash management panel inside the workbench.
func (a *App) wbStashView() {
	st := a.workbench
	if st == nil {
		return
	}
	a.wbInitMaps()
	p := a.palette
	ui.Column().Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0), style.Padding(12, 16), style.Gap(10)).Children(func() {
		ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
			ui.Column().Style(style.Grow(1), style.Gap(2)).Children(func() {
				ui.Text(t("Stash 贮藏管理", "Stash Manager")).Style(style.FontSize(13), style.FontWeight(style.Bold), style.TextColor(p.Ink))
				ui.Text(t("按仓库查看、应用 (Apply)、弹出 (Pop) 或删除 (Drop) 临时贮藏。", "Inspect, Apply, Pop, or Drop stashes across repositories.")).Style(style.FontSize(10.5), style.TextColor(p.Faint))
			})
			ui.PrimaryButton(t("+ 新建 Stash…", "+ Stash Changes…")).Style(style.FontSize(11), style.Height(28)).OnClick(func() {
				a.openWBStashModal()
			})
		})
		ui.Box().Style(style.Height(1), style.Background(p.Separator))
		ui.ScrollView().Style(style.Grow(1), style.MinHeight(0), style.Gap(10)).Children(func() {
			for _, repo := range st.repos {
				repo := repo
				ui.Column().Style(style.Padding(10, 12), style.Gap(6), style.Radius(8), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.Separator)).Children(func() {
					ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
						ui.Box().Style(style.Width(7), style.Height(7), style.Radius(3.5), style.Background(repo.repoColor(p)))
						ui.Text(repo.displayName()).Style(style.FontSize(11.5), style.FontWeight(style.Bold), style.TextColor(p.Ink))
						ui.Text("⎇ "+repo.branchLabel()).Style(style.Font(homeMonoFont), style.FontSize(10), style.TextColor(p.Faint))
						ui.Textf("(%d)", len(repo.stashes)).Style(style.FontSize(10), style.TextColor(p.Muted))
						ui.Spacer()
					})
					if len(repo.stashes) == 0 {
						ui.Text(t("暂无贮藏。", "No stashes.")).Style(style.FontSize(10.5), style.TextColor(p.Faint), style.PaddingStart(12))
						return
					}
					for _, s := range repo.stashes {
						s := s
						sKey := repo.key() + "\x00" + s.Ref
						selected := st.stashSelected == sKey
						box := ui.Column().Key("st:"+sKey).Style(style.Padding(6, 8), style.Gap(4), style.Radius(6), style.Background(p.Surface), style.BorderWidth(1), style.BorderColor(p.Separator))
						if selected {
							box.Style(style.BorderWidth(1), style.BorderColor(p.Brand))
						}
						box.Children(func() {
							ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
								ui.Text(s.Ref).Style(style.Font(homeMonoFont), style.FontSize(10), style.TextColor(p.Brand))
								ui.Text(s.Message).Style(style.FontSize(11), style.TextColor(p.Ink), style.Grow(1), style.MaxLines(1), style.Ellipsis("…"))
								ui.Button("Apply").Style(style.FontSize(9.5), style.Height(22)).Disabled(st.busy).OnClick(func() {
									a.wbWrite(repo, t("Apply Stash 失败", "Stash apply failed"), func(ctx context.Context, w *gitwrite.Writer) error {
										_, err := w.StashApply(ctx, repo.root, s.Ref)
										return err
									})
								})
								ui.PrimaryButton("Pop").Style(style.FontSize(9.5), style.Height(22)).Disabled(st.busy).OnClick(func() {
									a.wbWrite(repo, t("Pop Stash 失败", "Stash pop failed"), func(ctx context.Context, w *gitwrite.Writer) error {
										_, err := w.StashPopRef(ctx, repo.root, s.Ref)
										return err
									})
								})
								ui.Button("Drop").Style(style.FontSize(9.5), style.Height(22)).Disabled(st.busy).OnClick(func() {
									a.wbWrite(repo, t("Drop Stash 失败", "Stash drop failed"), func(ctx context.Context, w *gitwrite.Writer) error {
										_, err := w.StashDrop(ctx, repo.root, s.Ref)
										return err
									})
								})
							})
							if selected {
								files := st.stashFiles[sKey]
								if len(files) > 0 {
									ui.Text(strings.Join(files, "  ·  ")).Style(style.Font(homeMonoFont), style.FontSize(9.5), style.TextColor(p.Muted), style.MaxLines(3), style.Ellipsis("…"))
								}
							}
						})
						box.OnClick(func() {
							st.stashSelected = sKey
							a.wbLoadStashFiles(repo, s.Ref)
						})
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
	defer a.refreshModel()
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

func (a *App) wbConflictModalView() {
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
	modalUI(&dlg.open, func() {
		ui.Column().Style(style.Width(940), style.Height(560), style.Gap(8)).Children(func() {
			ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
				ui.Text(t("冲突三方合并", "3-Way Conflict Merge")).Style(style.FontSize(14), style.FontWeight(style.Bold), style.TextColor(p.Red))
				ui.Text(dlg.repo.displayName()+" / "+dlg.change.Path).Style(style.Font(homeMonoFont), style.FontSize(11), style.TextColor(p.Ink), style.Grow(1), style.MaxLines(1), style.Ellipsis("…"))
				a.iconButton("x", t("关闭", "Close"), func() {
					dlg.open = false
					st.conflictModal = nil
				})
			})
			ui.Box().Style(style.Height(1), style.Background(p.Separator))

			switch {
			case dlg.loading:
				ui.Column().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
					ui.Text(t("正在读取三方冲突版本…", "Reading Base / Ours / Theirs…")).Style(style.FontSize(11), style.TextColor(p.Faint))
				})
			case dlg.err != "":
				ui.Text(dlg.err).Style(style.FontSize(11), style.TextColor(p.Red), style.MaxLines(4))
			case dlg.binary:
				ui.Column().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center), style.Gap(10)).Children(func() {
					ui.Text(t("二进制文件冲突，请直接选择保留我方或对方版本。", "Binary conflict: choose Ours or Theirs.")).Style(style.FontSize(11.5), style.TextColor(p.Muted))
					ui.Row().Style(style.Gap(8)).Children(func() {
						ui.Button(t("保留我方版本", "Keep Ours")).OnClick(func() {
							dlg.open = false
							st.conflictModal = nil
							a.wbResolve(dlg.repo, dlg.change, gitwrite.Ours)
						})
						ui.Button(t("保留对方版本", "Keep Theirs")).OnClick(func() {
							dlg.open = false
							st.conflictModal = nil
							a.wbResolve(dlg.repo, dlg.change, gitwrite.Theirs)
						})
					})
				})
			default:
				// Quick resolution bar
				ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
					ui.Button(t("全部采用我方 (Ours)", "Accept Ours")).Style(style.FontSize(10), style.Height(24)).OnClick(func() {
						dlg.result = dlg.ours
					})
					ui.Button(t("全部采用对方 (Theirs)", "Accept Theirs")).Style(style.FontSize(10), style.Height(24)).OnClick(func() {
						dlg.result = dlg.theirs
					})
					ui.Button(t("合并两者 (Ours + Theirs)", "Keep Both")).Style(style.FontSize(10), style.Height(24)).OnClick(func() {
						dlg.result = dlg.ours + "\n" + dlg.theirs
					})
					ui.Spacer()
					ui.Text(t("中间列可直接编辑，保存后自动 git add 标记解决", "Edit the middle result column directly; saving runs git add.")).Style(style.FontSize(9.5), style.TextColor(p.Faint))
				})

				// 3 Columns: Ours | Result | Theirs
				ui.Row().Style(style.Grow(1), style.MinHeight(0), style.Gap(8), style.Align(style.Stretch)).Children(func() {
					// Ours
					ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Radius(6), style.BorderWidth(1), style.BorderColor(p.Separator)).Children(func() {
						ui.Text(t("我方 (HEAD / Ours)", "Ours (HEAD)")).Style(style.FontSize(10), style.FontWeight(style.Bold), style.TextColor(p.Brand), style.Padding(5, 8))
						ui.Box().Style(style.Height(1), style.Background(p.Separator))
						ui.ScrollView().Style(style.Grow(1), style.MinHeight(0), style.Padding(6, 8)).Children(func() {
							ui.Text(dlg.ours).Style(style.Font(homeMonoFont), style.FontSize(10.5), style.TextColor(p.Ink))
						})
					})
					// Editable Result
					ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Radius(6), style.BorderWidth(1), style.BorderColor(p.Brand)).Children(func() {
						ui.Text(t("合并结果（可编辑）", "Merged Result (Editable)")).Style(style.FontSize(10), style.FontWeight(style.Bold), style.TextColor(p.Green), style.Padding(5, 8))
						ui.Box().Style(style.Height(1), style.Background(p.Separator))
						ui.TextArea(bindUI(&dlg.result)).Style(style.FontSize(10.5), style.Grow(1), style.Width(style.Fill))
					})
					// Theirs
					ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Radius(6), style.BorderWidth(1), style.BorderColor(p.Separator)).Children(func() {
						ui.Text(t("对方 (Incoming / Theirs)", "Theirs (Incoming)")).Style(style.FontSize(10), style.FontWeight(style.Bold), style.TextColor(p.Purple), style.Padding(5, 8))
						ui.Box().Style(style.Height(1), style.Background(p.Separator))
						ui.ScrollView().Style(style.Grow(1), style.MinHeight(0), style.Padding(6, 8)).Children(func() {
							ui.Text(dlg.theirs).Style(style.Font(homeMonoFont), style.FontSize(10.5), style.TextColor(p.Ink))
						})
					})
				})

				ui.Row().Style(style.Gap(8), style.Justify(style.End)).Children(func() {
					ui.Button(t("取消", "Cancel")).OnClick(func() {
						dlg.open = false
						st.conflictModal = nil
					})
					ui.PrimaryButton(t("保存并标记已解决", "Save & Mark Resolved")).Disabled(st.busy || dlg.repo.project.Remote != "").OnClick(func() {
						repo, change, content := dlg.repo, dlg.change, dlg.result
						dlg.open = false
						st.conflictModal = nil
						a.wbSaveResolvedConflict(repo, change, content)
					})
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

type wbDialogKey struct {
	push                                      *wbPushDialog
	update                                    *wbUpdateDialog
	rollback                                  *wbRollbackDialog
	stash                                     *wbStashDialog
	conflict                                  *wbConflictModal
	branch                                    *wbNewBranchDialog
	tag                                       *wbNewTagDialog
	rebase                                    *wbRebasePlan
	confirm                                   *wbConfirm
	active, selected, loading, checked, files int
	busy, mode, force                         bool
	closed                                    [9]bool
	err                                       string
	details                                   string
}

func (a *App) wbDialogKey() wbDialogKey {
	st := a.workbench
	if st == nil {
		return wbDialogKey{}
	}
	k := wbDialogKey{push: st.push, update: st.update, rollback: st.rollback, stash: st.stashDialog, conflict: st.conflictModal, branch: st.newBranch, tag: st.newTag, rebase: st.rebase, confirm: st.confirm}
	if d := k.push; d != nil {
		k.closed[0] = !d.open
		k.active = d.activeIndex
		k.selected = d.selectedCommit
		k.busy = d.busy
		k.force = d.forceWithLease
		k.force = k.force || d.pushTags
		k.err = d.err
		k.files = len(d.commitFiles)
		var details strings.Builder
		for _, e := range d.entries {
			if e.loading {
				k.loading++
			}
			if e.checked {
				k.checked++
			}
			fmt.Fprintf(&details, "%p:%t:%s:%d:%t;", e, e.checked, e.remote, len(e.commits), e.loading)
		}
		k.details = details.String()
	}
	if d := k.update; d != nil {
		k.closed[1] = !d.open
		k.mode = d.rebase
		k.busy = d.busy
		k.err = d.err
		for _, e := range d.entries {
			if e.checked {
				k.checked++
			}
		}
	}
	if d := k.rollback; d != nil {
		k.closed[2] = !d.open
		k.busy = d.busy
		k.err = d.err
		for _, e := range d.items {
			if e.checked {
				k.checked++
			}
		}
	}
	if d := k.stash; d != nil {
		k.closed[3] = !d.open
		k.active = d.repoIndex
		k.err = d.err
	}
	if d := k.conflict; d != nil {
		k.closed[4] = !d.open
		k.busy = d.loading
		k.err = d.err
	}
	if d := k.branch; d != nil {
		k.closed[5] = !d.open
		k.err = d.err
	}
	if d := k.tag; d != nil {
		k.closed[6] = !d.open
	}
	if d := k.rebase; d != nil {
		k.closed[7] = !d.open
		k.selected = d.selected
		k.mode = d.showTodo
		k.err = d.err
		var plan strings.Builder
		for _, e := range d.entries {
			fmt.Fprintf(&plan, "%s:%s:%s;", e.Hash, e.Action, e.Message)
		}
		k.details = plan.String()
	}
	if d := k.confirm; d != nil {
		k.closed[8] = !d.open
	}
	return k
}
