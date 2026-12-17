package app

import (
	"fmt"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

type projectMachine struct {
	host  string
	items []projects.Project
}

// Keep SSH aliases distinct, including different logins on the same host.
func projectMachines(list []projects.Project, hosts ...string) []projectMachine {
	byHost := make(map[string][]projects.Project)
	byHost[""] = nil
	for _, host := range hosts {
		byHost[host] = nil
	}
	for _, pr := range list {
		host := strings.TrimSpace(pr.Remote)
		byHost[host] = append(byHost[host], pr)
	}
	groups := make([]projectMachine, 0, len(byHost))
	for host, items := range byHost {
		groups = append(groups, projectMachine{host, items})
	}
	sort.Slice(groups, func(i, j int) bool { return groups[i].host < groups[j].host })
	return groups
}

func (a *App) projectTile(c *ui.Context, pr projects.Project, latest string) {
	p := a.palette
	card := ui.Column(c.Key(pr.ID)).Width(0).Grow(1).MinWidth(0).Padding(10, 12).Gap(7).Radius(10).Background(p.Surface).Border(1, p.CardEdge)
	if card.Hovered() {
		card.Border(1, hexaAlpha(p.Brand, 0.42))
	}
	card.Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(7).Children(func() {
			a.projectMark(c, pr, 22)
			ui.Text(c, pr.Name).FontSize(sectionTitleFont).FontWeight(600).TextColor(p.Ink).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").Tooltip(pr.Name)
			a.chromeButton(c, "ellipsis", controlSize, t("项目操作", "Project actions"), false, nil).PopoverMenuButton(func(m *ui.Menu) {
				if m.Item(t("重命名", "Rename")).Chosen() {
					a.beginRename(pr)
				}
				if pr.Remote != "" && m.Item(t("项目设置", "Project settings")).Chosen() {
					a.beginProjectSettings(pr)
				}
				if m.Item(t("移除项目…", "Remove project…")).Danger().Chosen() {
					a.uiSt().removeID, a.uiSt().removeName = pr.ID, pr.Name
				}
			})
		})
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(7).Children(func() {
			path := pr.Path
			if pr.Remote == "" {
				path = shorten(path)
			}
			ui.Icon(c, Chrome("folder")).Size(12, 12).TextColor(p.Faint)
			ui.Text(c, path).FontSize(metaFont).TextColor(p.Muted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").Tooltip(pr.Path)
		})
		ui.Box(c).FillWidth().Height(1).Background(p.DrawerDivider)
		ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
			if latest == "" && !pr.CreatedAt.IsZero() {
				latest = fmt.Sprintf(t("%s 添加", "Added %s"), pr.CreatedAt.Local().Format("2006-01-02"))
			}
			ui.Text(c, latest).FontSize(metaFont).TextColor(p.Muted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			copyLabel := t("复制路径", "Copy path")
			a.chromeButton(c, "copy", controlSize, copyLabel, false, func() { a.copyEntryPath(c, pr, "", false) }).Tooltip(copyLabel)
			editLabel := t("在编辑器中打开", "Open in editor")
			a.chromeButton(c, "code", controlSize, editLabel, false, func() { a.switchProject(pr.ID); a.navigate(workspace.Code) }).Tooltip(editLabel)
		})
	})
}

func (a *App) projectGuide(c *ui.Context) {
	st := a.uiSt()
	ui.Modal(c, &st.projectGuideOpen, func() {
		ui.Column(c).Width(430).Gap(12).Children(func() {
			ui.Text(c, t("配置指南", "Setup guide")).FontSize(19).Bold().TextColor(a.palette.Ink)
			section := func(title, detail string) {
				ui.Text(c, title).FontSize(14).Bold().TextColor(a.palette.Ink)
				ui.Text(c, detail).FontSize(13).TextColor(a.palette.Muted)
			}
			section(t("添加机器", "Add a machine"), t("本机可直接使用。点击机器列表的 ＋，填写 SSH 别名或 user@host。首次连接会在远程安装并启动 CodeBay 服务。", "Use this Mac directly. To add a remote, click + and enter an SSH alias or user@host. The first connection installs and starts the CodeBay service."))
			section(t("添加项目", "Add a project"), t("先选中机器，再添加项目。本机选择仓库根目录，远程填写服务器上的绝对路径。项目保存在各自机器下。", "Select a machine first. Choose a local repository root or enter an absolute path on the remote host."))
			section(t("多台机器如何协作？", "How do machines collaborate?"), t("频道不会自动同步代码。独立仓库使用分支推送和拉取提交。共享挂载的改动会彼此可见，建议使用不同工作树，避免同时改写同一文件。", "Channels do not sync code. Push and pull branches between clones. For shared mounts use separate worktrees to avoid concurrent edits."))
			if ui.Button(c, t("关闭", "Close")).Clicked() {
				st.projectGuideOpen = false
			}
		})
	})
}

const machineHostsKey = "projectMachineHosts"

func (a *App) machines() []projectMachine {
	return projectMachines(a.projectList, settingsStringList(a.settingsValues, machineHostsKey)...)
}

func (g projectMachine) title() string {
	if g.host == "" {
		return t("本机", "This Mac")
	}
	return g.host
}

func (a *App) machineStatus(host string) (string, ui.Color) {
	p := a.palette
	if host == "" {
		return t("可用", "Available"), p.Green
	}
	if a.remoteBackendFor(host) != nil {
		return t("已连接", "Connected"), p.Green
	}
	busy, failure := a.remoteConnection(host)
	if busy {
		return t("连接中…", "Connecting…"), p.Amber
	}
	if a.remotePasswordPrompt(host) {
		return t("等待认证", "Authentication required"), p.Amber
	}
	if failure != "" {
		return t("连接失败", "Connection failed"), p.Red
	}
	return t("未连接", "Disconnected"), p.Faint
}

func (a *App) machineSidebar(c *ui.Context) {
	p, st := a.palette, a.uiSt()
	machines := a.machines()
	openMachine := func() { st.machineOpen = true; st.machineDraft = ""; st.machineError = "" }

	a.railTitleRow(c, t("机器列表", "Machines"), fmt.Sprint(len(machines)), p.Brand, func() {
		label := t("添加机器", "Add machine")
		a.chromeButton(c, "plus", controlSize, label, false, openMachine).Tooltip(label)
	})
	a.railSearchWell(c, t("搜索机器…", "Search machines…"), &st.machineSearch, nil, nil)
	query := strings.ToLower(strings.TrimSpace(st.machineSearch))
	ui.Scroll(c).Grow(1).MinHeight(0).Padding(6, 10, 12, 10).Gap(2).Children(func() {
		shown := false
		for _, g := range machines {
			if !strings.Contains(strings.ToLower(g.title()), query) {
				continue
			}
			shown = true
			label, tint := a.machineStatus(g.host)
			row := ui.ButtonBase(c.Key("machine:"+g.host)).FillWidth().Height(40).Radius(7).Padding(0, 9).Label(g.title()).Tooltip(g.title())
			ink := p.DrawerMuted
			if st.machineHost == g.host {
				ink = p.Ink
				row.Background(p.DrawerSelected).Border(1, p.DrawerSelectedEdge)
			} else if row.Hovered() {
				row.Background(p.DrawerHover)
			}
			row.Children(func() {
				ui.Row(c).Fill().Gap(8).AlignItems(ui.Center).Children(func() {
					icon := "machine-remote"
					if g.host == "" {
						icon = "machine-local"
					}
					ui.Icon(c, Chrome(icon)).Size(16, 16).TextColor(p.DrawerMuted)
					ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
						ui.Text(c, g.title()).FontSize(sectionTitleFont).FontWeight(600).TextColor(ink).SingleLine().Ellipsis("…")
						ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
							ui.Box(c).Size(5, 5).Radius(3).Background(tint)
							ui.Text(c, label).FontSize(metaFont).TextColor(p.DrawerMuted)
						})
					})
					ui.Text(c, fmt.Sprint(len(g.items))).FontSize(metaFont).TextColor(p.DrawerFaint)
				})
			})
			if row.Clicked() {
				st.machineHost = g.host
			}
		}
		if !shown {
			ui.Text(c, t("没有匹配的机器", "No matching machines")).FontSize(metaFont).TextColor(p.DrawerMuted).Padding(8)
		}
	})
}

func (a *App) addMachine(host string) error {
	host = strings.TrimSpace(host)
	h, port := launch.SplitSSHPort(host)
	if h == "" || strings.HasPrefix(h, "-") || strings.ContainsAny(h, " \t\r\n/:") || strings.HasSuffix(h, "@") || strings.HasPrefix(h, "@") || strings.Count(h, "@") > 1 {
		return fmt.Errorf("%s", t("请输入有效的 SSH 目标或别名。", "Enter a valid SSH destination or alias."))
	}
	if port != "" {
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return fmt.Errorf("%s", t("端口应在 1 到 65535 之间。", "Use a port between 1 and 65535."))
		}
	}
	hosts := settingsStringList(a.settingsValues, machineHostsKey)
	if !slices.Contains(hosts, host) {
		if err := a.saveSetting([]string{machineHostsKey}, stringListValue(append(hosts, host))); err != nil {
			return err
		}
	}
	a.uiSt().machineSearch = ""
	a.uiSt().machineHost = host
	return nil
}

func (a *App) machineDialog(c *ui.Context) {
	st := a.uiSt()
	ui.Modal(c, &st.machineOpen, func() {
		ui.Column(c).Width(380).Gap(12).Children(func() {
			ui.Text(c, t("添加远程机器", "Add remote machine")).FontSize(18).Bold()
			ui.Text(c, t("SSH 目标", "SSH destination")).FontSize(13)
			input := ui.TextInput(c, &st.machineDraft).AutoFocus().FillWidth().Placeholder(t("用户名@主机:端口 或 SSH 别名", "user@host:port or SSH alias"))
			ui.Text(c, t("也可以填写 ~/.ssh/config 中的别名。首次连接会在远程安装并启动 CodeBay 服务。", "You can use an alias from ~/.ssh/config. The first connection installs and starts the CodeBay service.")).FontSize(12).TextColor(a.palette.Muted)
			if st.machineError != "" {
				ui.Text(c, st.machineError).FontSize(12).TextColor(a.palette.Red)
			}
			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, t("取消", "Cancel")).Clicked() {
					st.machineOpen = false
				}
				if ui.PrimaryButton(c, t("添加并连接", "Add and connect")).Clicked() || input.Submitted() {
					if err := a.addMachine(st.machineDraft); err != nil {
						st.machineError = err.Error()
						return
					}
					st.machineOpen = false
					a.connectMachine(st.machineHost)
				}
			})
		})
	})
}

func (a *App) connectMachine(host string) {
	if a.remotePasswordPrompt(host) {
		a.pwModalHost = host
		return
	}
	if busy, _ := a.remoteConnection(host); !busy {
		a.retryRemoteConnect(host)
	}
}

func (a *App) projectHub(c *ui.Context, width float32) {
	st, p := a.uiSt(), a.palette
	machines := a.machines()
	g := machines[0]
	for _, machine := range machines {
		if machine.host == st.machineHost {
			g = machine
			break
		}
	}
	st.machineHost = g.host
	cols := min(3, max(1, int((width-20)/270)))
	recent, latest := a.machineRecent(g.items)
	ui.Column(c).Fill().Children(func() {
		ui.Row(c).FillWidth().Height(topBarHeight).Padding(0, 14).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Grow(1).MinWidth(0).Gap(8).AlignItems(ui.Center).DragWindow().Children(func() {
				if width >= 450 {
					ui.Text(c, t("项目管理", "Projects")).FontSize(listItemFont).TextColor(p.Muted)
					ui.Icon(c, Chrome("chevron-right")).Size(10, 10).TextColor(p.Faint)
				}
				ui.Text(c, g.title()).FontSize(workspaceTitleFont).FontWeight(600).TextColor(p.Ink).SingleLine().Ellipsis("…").Tooltip(g.title())
				if width >= 600 {
					info := runtime.GOOS
					if info == "darwin" {
						info = "macOS"
					}
					info += " · " + runtime.GOARCH
					if g.host != "" {
						info = "SSH"
						if b := a.remoteBackendFor(g.host); b != nil && b.arch != "" {
							info += " · " + b.arch
						}
					}
					ui.Text(c, info).FontSize(metaFont).TextColor(p.Faint)
				}
				if g.host != "" && a.remoteBackendFor(g.host) != nil {
					ui.Box(c).Size(5, 5).Radius(3).Background(p.Green)
					ui.Text(c, t("已连接", "Connected")).FontSize(metaFont).TextColor(p.Muted)
				}
			})
			guide := t("配置指南", "Setup guide")
			a.iconButton(c, "help", guide, func() { st.projectGuideOpen = true }).Tooltip(guide)
			label := t("添加项目", "Add project")
			add := ui.ButtonBase(c).Height(26).Padding(0, 9).Radius(7).Label(label).Center().Background(hexaAlpha(p.Brand, 0.09))
			if add.Hovered() {
				add.Background(hexaAlpha(p.Brand, 0.16))
			}
			add.Children(func() {
				ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, Chrome("plus")).Size(12, 12).TextColor(p.Brand)
					ui.Text(c, label).FontSize(listItemFont).FontWeight(500).TextColor(p.Brand)
				})
			})
			if add.Clicked() {
				if g.host == "" {
					a.pickProject()
				} else {
					a.beginRemoteProject()
					st.setHost = g.host
					st.machineProject = true
				}
			}
		})
		ui.Box(c).FillWidth().Height(1).Background(p.DrawerDivider)
		ui.Scroll(c.Key("projects:" + g.host)).Grow(1).MinHeight(0).FillWidth().Background(mixColor(p.Surface, p.Rail, 0.58)).Padding(16).Gap(10).Children(func() {
			if g.host != "" && (a.remoteBackendFor(g.host) == nil || len(g.items) == 0) {
				a.machineConnectionRow(c, g)
			}
			if len(g.items) > 0 {
				ui.Row(c).Gap(7).AlignItems(ui.Center).Children(func() {
					ui.Text(c, t("项目", "Projects")).FontSize(sectionTitleFont).FontWeight(600).TextColor(p.Ink)
					ui.Text(c, fmt.Sprint(len(g.items))).FontSize(metaFont).TextColor(p.Muted)
				})
			}
			if len(g.items) == 0 {
				ui.Column(c).FillWidth().Height(132).Center().Gap(6).Radius(rowRadius).Background(p.Surface).Border(1, p.CardEdge).Children(func() {
					ui.Icon(c, Chrome("folder-plus")).Size(22, 22).TextColor(p.Brand)
					ui.Text(c, t("还没有项目", "No projects yet")).FontSize(workspaceTitleFont).FontWeight(600).TextColor(p.Ink)
					hint := t("点击「添加项目」选择本机上的仓库目录。", "Choose Add project to select a local repository.")
					if g.host != "" {
						hint = t("点击「添加项目」填写远程仓库的绝对路径。", "Choose Add project to enter the absolute remote repository path.")
					}
					ui.Text(c, hint).FontSize(metaFont).TextColor(p.Muted)
				})
			}
			ui.Column(c).FillWidth().Gap(8).Children(func() {
				for start := 0; start < len(g.items); start += cols {
					ui.Row(c).FillWidth().Gap(8).Children(func() {
						for i := start; i < start+cols; i++ {
							if i >= len(g.items) {
								ui.Box(c).Grow(1).Width(0).Padding(10, 12)
								continue
							}
							a.projectTile(c, g.items[i], latest[g.items[i].ID])
						}
					})
				}
			})
			if len(recent) > 0 {
				a.machineRecentList(c, recent)
			}
		})
	})
	if st.machineOpen {
		a.machineDialog(c)
	}
	if st.projectGuideOpen {
		a.projectGuide(c)
	}
}

func (a *App) machineConnectionRow(c *ui.Context, g projectMachine) {
	p := a.palette
	label, tint := a.machineStatus(g.host)
	busy, errText := a.remoteConnection(g.host)
	ui.Row(c).FillWidth().Padding(5, 10).Radius(rowRadius).Background(p.Surface).Border(1, p.CardEdge).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Size(5, 5).Radius(3).Background(tint)
		ui.Text(c, label).FontSize(listItemFont).FontWeight(500).TextColor(p.Ink)
		if _, step, ok := a.remoteProgressFor(g.host); ok {
			errText = step
		}
		ui.Text(c, errText).Grow(1).MinWidth(0).MaxLines(2).Tooltip(errText).FontSize(metaFont).TextColor(p.Muted)
		if !busy && a.remoteBackendFor(g.host) == nil {
			action := t("连接", "Connect")
			if errText != "" {
				action = t("重试", "Retry")
			}
			if a.remotePasswordPrompt(g.host) {
				action = t("输入密码…", "Password…")
			}
			if ui.Button(c, action).Height(controlSize).FontSize(metaFont).Clicked() {
				a.connectMachine(g.host)
			}
		}
		if !busy && len(g.items) == 0 && ui.Button(c, t("移除机器", "Remove machine")).Clicked() {
			hosts := settingsStringList(a.settingsValues, machineHostsKey)
			if err := a.saveSetting([]string{machineHostsKey}, stringListValue(slices.DeleteFunc(hosts, func(host string) bool { return host == g.host }))); err != nil {
				a.err = err.Error()
			} else {
				a.uiSt().machineHost = ""
			}
		}
	})
}

type projectRecent struct {
	project projects.Project
	session agentsession.AgentSession
	title   string
}

// Read only the in-memory index. Browsing a machine must never start SSH.
func (a *App) machineRecent(items []projects.Project) ([]projectRecent, map[string]string) {
	// Bound the work per frame even for machines with thousands of sessions.
	const limit = 6
	rows := make([]projectRecent, 0, limit+1)
	latest := make(map[string]string, len(items))
	for _, pr := range items {
		var last time.Time
		for _, s := range a.sessionsOf(pr.ID) {
			title := homeSessionTitle(s)
			if title == "" || s.LastActiveAt.IsZero() {
				continue
			}
			if s.LastActiveAt.After(last) {
				last = s.LastActiveAt
			}
			if len(rows) == limit && !s.LastActiveAt.After(rows[limit-1].session.LastActiveAt) {
				continue
			}
			duplicate := slices.IndexFunc(rows, func(r projectRecent) bool { return r.project.ID == pr.ID && r.title == title })
			if duplicate >= 0 {
				if !s.LastActiveAt.After(rows[duplicate].session.LastActiveAt) {
					continue
				}
				rows = slices.Delete(rows, duplicate, duplicate+1)
			}
			pos := sort.Search(len(rows), func(i int) bool { return s.LastActiveAt.After(rows[i].session.LastActiveAt) })
			rows = firstN(slices.Insert(rows, pos, projectRecent{pr, s, title}), limit)
		}
		if !last.IsZero() {
			latest[pr.ID] = fmt.Sprintf(t("最近会话 · %s", "Last session · %s"), relative(last))
		}
	}
	return rows, latest
}

func (a *App) machineRecentList(c *ui.Context, rows []projectRecent) {
	p := a.palette
	ui.Text(c, t("最近会话", "Recent sessions")).PaddingTop(12).FontSize(sectionTitleFont).FontWeight(600).TextColor(p.Ink)
	ui.Column(c).FillWidth().Padding(4).Radius(10).Background(p.Surface).Border(1, p.CardEdge).Children(func() {
		for _, r := range rows {
			row := ui.Row(c.Key(r.project.ID+":"+r.session.StableIdentity())).FillWidth().Height(36).Padding(0, 9).AlignItems(ui.Center).Radius(6).Gap(9).Cursor(ui.CursorPointer).Tooltip(t("双击继续会话", "Double-click to resume"))
			if row.Hovered() {
				row.Background(p.Hover)
			}
			row.Children(func() {
				AgentMark(c, string(r.session.Agent), 15, agentColor(p, r.session.Agent))
				ui.Text(c, r.title).FontSize(listItemFont).TextColor(p.Ink).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				ui.Text(c, r.project.Name).FontSize(metaFont).TextColor(p.Muted).Width(96).SingleLine().Ellipsis("…")
				ui.Text(c, relative(r.session.LastActiveAt)).FontSize(metaFont).TextColor(p.Muted).Width(74).TextAlign(ui.End)
			})
			if row.DoubleClicked() {
				a.openSession(r.project, r.session)
			}
		}
	})
}
