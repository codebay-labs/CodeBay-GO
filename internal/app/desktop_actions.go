package app

import (
	"fmt"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"
	"path/filepath"
	"sort"
	"strings"
)

// desktopAction is a real command, shared by compact popovers and the
// centered action sheet. Neither surface owns an independent business state.
type desktopAction struct {
	icon, label                                     string
	checked, disabled, danger, separator, navigates bool
	run                                             func()
}

func (a *App) desktopActionRows(actions []desktopAction, close func(), large bool) {
	p := a.palette
	for _, act := range actions {
		act := act
		if act.separator {
			ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Separator), style.Margin(5, 4))
			continue
		}
		height, size, glyph := float32(32), float32(12), float32(15)
		if large {
			height, size, glyph = 43, 14, 17
		}
		ink := p.Ink
		if act.danger {
			ink = p.Red
		}
		if act.disabled {
			ink = p.Faint
		}
		row := ui.ButtonBase().Style(style.Width(style.Fill), style.Height(height), style.Padding(0, 10), style.Gap(10), style.Radius(6), style.Align(style.Center), style.Hover(style.Background(p.Hover))).Label(act.label).Disabled(act.disabled)
		row.Children(func() {
			if svg := Chrome(act.icon); svg != nil {
				ui.Icon(svg).Style(style.Width(glyph), style.Height(glyph), style.TextColor(ink), style.NoShrink(true))
			}
			ui.Text(act.label).Style(style.FontSize(size), style.FontWeight(400), style.TextColor(ink), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
			if act.checked {
				ui.Icon(Chrome("check")).Style(style.Width(14), style.Height(14), style.TextColor(p.Brand), style.NoShrink(true))
			} else if act.navigates {
				ui.Icon(Chrome("chevron-right")).Style(style.Width(14), style.Height(14), style.TextColor(p.Faint), style.NoShrink(true))
			}
		})
		if act.run != nil {
			row.OnClick(func() { close(); act.run() })
		}
	}
}

// One native backdrop pass, only while an action sheet is visible. Fall back
// to the native dim layer if the backend cannot compile the effect.
var desktopActionBackdrop, _ = shader.Compile(`package main
func Fragment(dst vec4, pos vec2) vec4 {
	return backdropAt(pos)
}
`)

func desktopModalBackdrop(back ui.Element) {
	back.Style(style.Background(style.RGBA(0, 0, 0, .27)), style.Padding(24))
	if desktopActionBackdrop != nil {
		back.Draw(func(p *ui.Painter, r ui.Rect) { desktopActionBackdrop.Draw(p, r, shader.Options{BackdropBlur: 3}) })
	}
}

// desktopTitleBandButton keeps interactive chrome centered in the traffic-light
// band even when a title has a second line below it.
func (a *App) desktopTitleBandButton(icon, label string, on bool, run func()) ui.Element {
	return a.desktopTopButton(icon, label, on, run).Style(style.AlignSelf(style.Start), style.Margin((lightsRowHeight-toolButtonSize)/2, 0, 0, 0))
}

func (a *App) desktopTopButton(icon, label string, on bool, run func()) ui.Element {
	p := a.palette
	ink := p.Muted
	btn := ui.ButtonBase().Style(style.Width(toolButtonSize), style.Height(toolButtonSize), style.Radius(6), style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center), style.Hover(style.Background(p.Hover))).Label(label).Tooltip(label)
	if on {
		btn.Style(style.Background(p.SelectedRow))
		ink = p.Ink
	}
	btn.Children(func() {
		if svg := Chrome(icon); svg != nil {
			ui.Icon(svg).Style(style.Width(18), style.Height(18), style.TextColor(ink))
		}
	})
	if run != nil {
		btn.OnClick(run)
	}
	return btn
}

// A full conversation or repository command list is modal like Soft9. The
// SDK owns outside click, focus return and Escape rather than a custom layer.
func (a *App) desktopActionSheet(button ui.Element, title string, actions func() []desktopAction) {
	button.OnClick(func() {
		a.desktopActionsTitle = title
		a.desktopActionsList = actions()
		a.desktopActionsOpen = true
	})
}

// Keep the modal at the window root, so streamed messages or a file status
// refresh cannot remount its trigger and unexpectedly close it.
func (a *App) desktopActionSheetOverlay() {
	open := bindUI(&a.desktopActionsOpen)
	panelDialog(open, func(panel ui.Element) {
		title := a.desktopActionsTitle
		actions := a.desktopActionsList
		panel.Style(style.Width(dialogWidth(540, 48)), style.MaxWidth(540))
		a.desktopDialogHeader(title, t("关闭", "Close"), func() { open.Set(false) })
		ui.ScrollView().TrackScroll(a.scrollState("action-sheet:"+title)).Style(style.Width(style.Fill), style.MaxHeight(dialogHeight(540, 126)), style.Gap(1)).Children(func() {
			a.desktopActionRows(actions, func() { open.Set(false) }, true)
		})
	})
}

// File/view settings are small anchored panels in Soft9, not heavyweight
// dialogs. Use the same line icons, spacing and hover state as the sheet.
func (a *App) desktopActionPopover(button ui.Element, title string, width float32, side ui.Side, actions func() []desktopAction) {
	a.desktopActionPopoverWith(button, title, width, side, nil, actions)
}

func (a *App) desktopActionPopoverWith(button ui.Element, title string, width float32, side ui.Side, content func(), actions func() []desktopAction) {
	p := a.palette
	open := ui.NewSignal(false)
	button.OnClick(func() { open.Set(!open.Peek()) })
	ui.Popover(button, open, func(panel ui.Element) {
		panel.Style(style.Width(width), style.Padding(7), style.Gap(3), style.Radius(9), style.Background(p.PopoverGround), style.BorderWidth(1), style.BorderColor(p.Separator))
		ui.Row().Style(style.Height(25), style.Padding(0, 6), style.Align(style.Center)).Children(func() {
			ui.Text(title).Style(style.FontSize(12), style.TextColor(p.Muted), style.Grow(1))
			a.headerButton("x", t("关闭", "Close"), false, func() { open.Set(false) })
		})
		if content != nil {
			content()
		}
		ui.ScrollView().TrackScroll(a.scrollState("action-popover:"+title)).Style(style.Width(style.Fill), style.MaxHeight(dialogHeight(420, 110))).Children(func() {
			a.desktopActionRows(actions(), func() { open.Set(false) }, false)
		})
	}, ui.Placement{Side: side, Align: style.End, Offset: 4})
}

type studioFileView struct {
	scope string
	flat  bool
}

func (a *App) setStudioFileView(projectID string, view studioFileView) {
	if a.studioFileViews == nil {
		a.studioFileViews = map[string]studioFileView{}
	}
	a.studioFileViews[projectID] = view
	a.explorerExpanded = true
	a.refreshModel()
}

// Scope is always project-relative. The remote tree uses the same path and
// keeps loading directory levels on demand.
func studioFileScopes(project protocol.Project, data *panelData) []string {
	seen := map[string]bool{}
	add := func(root string) {
		rel, err := filepath.Rel(project.Path, root)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			return
		}
		seen[filepath.ToSlash(rel)] = true
	}
	for root := range data.repoBranches {
		add(root)
	}
	for _, root := range data.repos {
		add(root)
	}
	var roots []string
	for root := range seen {
		roots = append(roots, root)
	}
	sort.Strings(roots)
	return roots
}

func studioFilesInScope(paths []string, scope string) []string {
	if scope == "" {
		return paths
	}
	var result []string
	for _, name := range paths {
		if strings.HasPrefix(name, scope+"/") {
			result = append(result, name)
		}
	}
	return result
}

func (a *App) desktopSettingChoice(label, value string, options func(*ui.Menu)) {
	p := a.palette
	ui.Row().Style(style.Width(style.Fill), style.Height(29), style.Padding(0, 6), style.Align(style.Center), style.Gap(5)).Children(func() {
		ui.Text(label).Style(style.FontSize(11), style.TextColor(p.Muted), style.Grow(1))
		button := ui.ButtonBase().Style(style.Height(25), style.MaxWidth(137), style.Padding(0, 6), style.Radius(5), style.Gap(5), style.Align(style.Center), style.Hover(style.Background(p.Hover))).Label(label + ": " + value)
		button.Children(func() {
			ui.Text(value).Style(style.FontSize(11), style.TextColor(p.Ink), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
			ui.Icon(Chrome("chevron-down")).Style(style.Width(10), style.Height(10), style.TextColor(p.Muted))
		})
		button.PopoverMenuButton(options, ui.PopoverMenuButtonOptions{Placement: ui.Placement{Side: ui.SideBottom, Align: style.End}})
	})
}

// Reuse the native worktree face in the modal, with the same management
// confirmations and live repository state rather than an illustrative tree.
func (a *App) studioWorktreeDialog() {
	panelDialog(bindUI(&a.studioWorktreesOpen), func(panel ui.Element) {
		panel.Style(desktopDialogSurface(a.palette))
		panelForm(500).Style(style.Height(dialogHeight(520, dialogInsets)), style.MinHeight(0)).Children(func() {
			a.desktopDialogHeader(t("工作树管理", "Worktree management"), t("关闭", "Close"), func() { a.studioWorktreesOpen = false })
			pr, ok := a.project(a.activeProject)
			if !ok {
				return
			}
			a.ensurePanels(pr)
			data := a.panelsFor(pr.ID)
			watchUI(func() string {
				return fmt.Sprintf("%t|%s|%d|%d|%s", data.loading, data.root, len(data.repos), len(data.worktrees), a.worktreeGroupsKey())
			}, func(string) {
				a.dockSt().headClose = false
				a.worktreesFace(pr, data)
			})
		})
	})
}
