package app

import (
	"path/filepath"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/projects"
	s "github.com/egoist/mygo/style"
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

func (a *App) editorWelcome(tab *Tab) {
	pr, ok := a.project(a.activeProject)
	if !ok {
		return
	}
	p := a.palette
	file := a.readerActive
	ui.ScrollView().Key("welcome:"+tab.ID).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(18, 14, 12, 14), s.Gap(14)).Children(func() {
			hero := ui.Column().Style(s.Width(s.Fill), s.Padding(14), s.Gap(7), s.Radius(12), s.Overflow(s.Clip), s.Background(p.Surface), s.BorderWidth(1), s.BorderColor(p.CardEdge))
			hero.Draw(func(painter *ui.Painter, r ui.Rect) {
				offset := max(0, r.W*0.27-r.H*0.5)
				r.Y -= offset
				r.H += offset
				a.drawHomeInk(painter, r, 0.08)
			})
			hero.Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(7), s.Align(s.Center)).Children(func() {
					a.projectMark(pr, 18)
					ui.Text(pr.Name).Style(s.FontSize(listItemFont), s.FontWeight(600), s.TextColor(p.Muted), s.Grow(1), s.SingleLine(true), s.Ellipsis("…"))
				})
				title := t("从哪里开始？", "Where shall we start?")
				detail := t("可以先了解项目，也可以直接描述你的任务。", "Explore the project or describe your task below.")
				if file != nil {
					title = filepath.Base(file.path)
					detail = t("选中代码后按 ⌘L 引用选区，未选中时引用整个文件。", "Use ⌘L to quote a selection or attach the file.")
				}
				ui.Text(title).Style(s.FontSize(17), s.FontWeight(s.Bold), s.TextColor(p.Ink), s.SingleLine(true), s.Ellipsis("…"))
				ui.Text(detail).Style(s.FontSize(metaFont), s.TextColor(p.Muted))
			})
			ui.Column().Style(s.Width(s.Fill), s.Gap(7)).Children(func() {
				ui.Text(t("快捷任务", "Quick tasks")).Style(s.FontSize(sectionTitleFont), s.FontWeight(600), s.TextColor(p.Ink))
				action := func(icon, label, prompt string, quote bool) {
					row := ui.ButtonBase().Style(s.Width(s.Fill), s.Height(36), s.Radius(rowRadius), s.Padding(0, 10), s.Background(p.Surface), s.BorderWidth(1), s.BorderColor(p.CardEdge)).Label(label).Tooltip(t("填入输入框，确认后再发送", "Insert into the draft for review"))
					row.Style(s.Hover(s.Background(p.Hover)))
					row.Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
							ui.Icon(Chrome(icon)).Style(s.Width(14), s.Height(14), s.TextColor(p.Muted))
							ui.Text(label).Style(s.FontSize(listItemFont), s.TextColor(p.Ink), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
							ui.Icon(Chrome("chevron-right")).Style(s.Width(11), s.Height(11), s.TextColor(p.Faint))
						})
					})
					row.OnClick(func() {
						if quote {
							a.quoteEditor(file)
						}
						draft := a.homeDraft()
						if *draft != "" && !strings.HasSuffix(*draft, "\n") {
							*draft += "\n"
						}
						*draft += prompt
						tab.agentRefocus = true
					})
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
			ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Height(28), s.Align(s.Center)).Children(func() {
					ui.Text(t("继续上次", "Continue working")).Style(s.FontSize(sectionTitleFont), s.FontWeight(600), s.TextColor(p.Ink), s.Grow(1))
					more := ui.ButtonBase().Label(t("全部会话", "All sessions")).Style(s.Padding(4))
					more.Children(func() {
						ui.Text(t("全部会话", "All sessions")).Style(s.FontSize(metaFont), s.TextColor(p.Brand))
					})
					more.OnClick(func() {
						a.editorHistory = true
					})
				})
				if len(rows) == 0 {
					ui.Text(t("此项目的最近会话会显示在这里。", "Recent conversations in this project will appear here.")).Style(s.FontSize(metaFont), s.TextColor(p.Muted))
				}
				for _, r := range firstN(rows, 4) {
					a.homeRecentRow(pr, r.session, homeTokensFor(a.palette.Dark))
				}
			})
		})
	})
}
