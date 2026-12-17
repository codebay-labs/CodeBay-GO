package app

import (
	"path/filepath"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/egoist/mygo/ui"
)

type blankComposer struct {
	text   string
	files  []string
	images []agentAttachment
	pasted []string
}

func (d blankComposer) empty() bool {
	return d.text == "" && len(d.files)+len(d.images)+len(d.pasted) == 0
}

func (a *App) editorTabs() []*Tab {
	var tabs []*Tab
	for _, tab := range a.mainTabs() {
		if tab.ProjectID == a.activeProject && tab.Term() == nil {
			tabs = append(tabs, tab)
		}
	}
	return tabs
}

func (a *App) editorWelcome(c *ui.Context, tab *Tab) {
	pr, ok := a.project(a.activeProject)
	if !ok {
		return
	}
	p := a.palette
	file := a.readerActive
	ui.Scroll(c.Key("welcome:" + tab.ID)).Grow(1).MinHeight(0).FillWidth().Children(func() {
		ui.Column(c).FillWidth().Padding(18, 14, 12, 14).Gap(14).Children(func() {
			hero := ui.Column(c).FillWidth().Padding(14).Gap(7).Radius(12).Clip().Background(p.Surface).Border(1, p.CardEdge)
			hero.Draw(func(painter *ui.Painter, r ui.Rect) {
				offset := max(0, r.W*0.27-r.H*0.5)
				r.Y -= offset
				r.H += offset
				a.drawHomeInk(painter, r, 0.08)
			})
			hero.Children(func() {
				ui.Row(c).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
					a.projectMark(c, pr, 18)
					ui.Text(c, pr.Name).FontSize(listItemFont).FontWeight(600).TextColor(p.Muted).Grow(1).SingleLine().Ellipsis("…")
				})
				title := t("从哪里开始？", "Where shall we start?")
				detail := t("可以先了解项目，也可以直接描述你的任务。", "Explore the project or describe your task below.")
				if file != nil {
					title = filepath.Base(file.path)
					detail = t("选中代码后按 ⌘L 引用选区，未选中时引用整个文件。", "Use ⌘L to quote a selection or attach the file.")
				}
				ui.Text(c, title).FontSize(17).Bold().TextColor(p.Ink).SingleLine().Ellipsis("…")
				ui.Text(c, detail).FontSize(metaFont).TextColor(p.Muted)
			})
			ui.Column(c).FillWidth().Gap(7).Children(func() {
				ui.Text(c, t("快捷任务", "Quick tasks")).FontSize(sectionTitleFont).FontWeight(600).TextColor(p.Ink)
				action := func(icon, label, prompt string, quote bool) {
					row := ui.ButtonBase(c).FillWidth().Height(36).Radius(rowRadius).Padding(0, 10).Background(p.Surface).Border(1, p.CardEdge).Label(label).Tooltip(t("填入输入框，确认后再发送", "Insert into the draft for review"))
					if row.Hovered() {
						row.Background(p.Hover)
					}
					row.Children(func() {
						ui.Row(c).Fill().AlignItems(ui.Center).Gap(8).Children(func() {
							ui.Icon(c, Chrome(icon)).Size(14, 14).TextColor(p.Muted)
							ui.Text(c, label).FontSize(listItemFont).TextColor(p.Ink).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
							ui.Icon(c, Chrome("chevron-right")).Size(11, 11).TextColor(p.Faint)
						})
					})
					if row.Clicked() {
						if quote {
							a.quoteEditor(file)
						}
						draft := a.homeDraft()
						if *draft != "" && !strings.HasSuffix(*draft, "\n") {
							*draft += "\n"
						}
						*draft += prompt
						tab.agentRefocus = true
					}
				}
				if file != nil {
					action("code", t("解释这段代码", "Explain this code"), t("请解释引用代码的主要职责、执行流程和关键依赖。", "Explain the referenced code, its control flow and key dependencies."), true)
					action("check", t("设计测试用例", "Design test cases"), t("请为引用的代码设计测试用例，覆盖正常流程、边界条件和异常情况。", "Design test cases for the referenced code covering normal flows, boundaries and errors."), true)
				} else {
					action("stack", t("梳理项目结构", "Map the project"), t("请梳理当前项目的目录结构、主要模块和启动入口，列出建议先阅读的文件。", "Map this project’s directories, modules and entry points. Suggest files to read first."), false)
					action("terminal", t("查找启动和测试命令", "Find run and test commands"), t("请根据项目文档和配置，列出本地启动、构建和测试命令以及所需环境，先不要执行。", "Read the documentation and configuration and list prerequisites and commands for running, building and testing. Do not execute them."), false)
				}
				action("git-branch", t("审查当前改动", "Review current changes"), t("请审查当前工作区未提交的改动，按影响程度列出潜在问题和缺失的测试，标注文件和行号。", "Review uncommitted changes for bugs and missing tests. Order findings by impact and include file and line references."), false)
			})
			rows, _ := a.machineRecent([]projects.Project{pr})
			ui.Column(c).FillWidth().Gap(3).Children(func() {
				ui.Row(c).FillWidth().Height(28).AlignItems(ui.Center).Children(func() {
					ui.Text(c, t("继续上次", "Continue working")).FontSize(sectionTitleFont).FontWeight(600).TextColor(p.Ink).Grow(1)
					more := ui.ButtonBase(c).Label(t("全部会话", "All sessions")).Padding(4)
					more.Children(func() { ui.Text(c, t("全部会话", "All sessions")).FontSize(metaFont).TextColor(p.Brand) })
					if more.Clicked() {
						a.editorHistory = true
					}
				})
				if len(rows) == 0 {
					ui.Text(c, t("此项目的最近会话会显示在这里。", "Recent conversations in this project will appear here.")).FontSize(metaFont).TextColor(p.Muted)
				}
				for _, r := range firstN(rows, 4) {
					a.homeRecentRow(c, pr, r.session, homeTokensFor(c.Theme().Dark))
				}
			})
		})
	})
}
