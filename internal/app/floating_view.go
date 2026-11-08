package app

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

// floatingLook is the panel's own colours: the main window's palette supplies
// the ink, and these add the pieces a floating card needs — the glass face, its
// hairline, and the accent tints the design calls for.
type floatingLook struct {
	p        Palette
	dark     bool
	glass    ui.Color // the card's face over the material
	hairline ui.Color // the card's 1pt edge, as the design's rgba(255,255,255,.95)
	shadow   ui.Color
	// tint is the selected agent's accent, tintFill its plate and tintInk the
	// text on that plate, as Claude's #FBEAE3 / #A8472A pair.
	tint     ui.Color
	tintFill ui.Color
	tintInk  ui.Color
	chip     ui.Color
	chipLine ui.Color
	kbd      ui.Color
	kbdLine  ui.Color
	dim      ui.Color
	ink      ui.Color
	danger   ui.Color
	folder   *ui.SVG
	// message is the bubble a session's prompt wears.
	message ui.Color
}

// floatingLookFor builds the panel's look from an agent's accent.
func floatingLookFor(p Palette, dark bool, accent int) floatingLook {
	accentColor := ui.RGB(uint8(accent>>16), uint8(accent>>8), uint8(accent))
	look := floatingLook{
		p:        p,
		dark:     dark,
		ink:      p.Ink,
		dim:      p.Muted,
		danger:   p.Red,
		chip:     p.Chip,
		chipLine: p.Separator,
		kbd:      p.Chip,
		kbdLine:  p.Separator,
		tint:     accentColor,
	}
	if dark {
		// The design's light face is 88% white; the dark one is a lifted black
		// so the material behind still reads through the card.
		look.glass = hexa(0x1C1C1E, 0.86)
		look.hairline = hexa(0xFFFFFF, 0.10)
		look.shadow = hexa(0x000000, 0.55)
		look.tintFill = mixColor(look.glass, accentColor, 0.22)
		look.tintInk = mixColor(accentColor, ui.RGB(0xFF, 0xFF, 0xFF), 0.45)
		look.message = hex(0x2C2C2E)
	} else {
		look.glass = hexa(0xFFFFFF, 0.88)
		look.hairline = hexa(0xFFFFFF, 0.95)
		look.shadow = hexa(0x14141E, 0.22)
		look.tintFill = tintFillForAccent(accent)
		look.tintInk = tintInkForAccent(accent)
		look.message = hex(0xF0F0F2)
	}
	look.folder = Chrome("folder")
	return look
}

// tintFillForAccent is the light plate an accent's selected chip wears. Only
// the agents the design names have a plate; the rest get a 12% tint of their
// own hue, which is the same recipe.
func tintFillForAccent(accent int) ui.Color {
	switch accent {
	case 0xD97757: // Claude
		return hex(0xFBEAE3)
	case 0x4D6BFE: // DeepSeek
		return hex(0xEAEEFF)
	case 0x10A37F: // Codex
		return hex(0xE8F5F0)
	}
	c := ui.RGB(uint8(accent>>16), uint8(accent>>8), uint8(accent))
	return mixColor(ui.RGB(0xFF, 0xFF, 0xFF), c, 0.12)
}

// tintInkForAccent is the text colour on that plate: dark enough on light that
// the pair reaches 4.5:1.
func tintInkForAccent(accent int) ui.Color {
	switch accent {
	case 0xD97757: // Claude: the design's #A8472A
		return hex(0xA8472A)
	case 0x4D6BFE: // DeepSeek
		return hex(0x2740B8)
	case 0x10A37F: // Codex
		return hex(0x0A6B52)
	}
	c := ui.RGB(uint8(accent>>16), uint8(accent>>8), uint8(accent))
	return mixColor(c, ui.RGB(0x00, 0x00, 0x00), 0.35)
}

// floatingFocused reports whether the panel has the keyboard, which is what
// gates its own shortcuts: with the focus elsewhere the keys belong to the app
// behind, whose terminal may use them itself.
func (a *App) floatingFocused() bool {
	if a.floating.win == nil {
		return false
	}
	return a.floating.win.IsFocused()
}

// floatingView draws the panel as it currently is: the capsule while it is
// collapsed or under the pointer, the full card while it is open.
func (a *App) floatingView(c *ui.Context) {
	f := &a.floating
	// The panel follows the sessions its window owns; the host below draws
	// them, and answers the panel's keys before any child sees one.
	if m := buildFloatingModel(a.floatingTabs(), f.model.currentAgentKind(), f.model.tabID); len(m.agents) > 0 || f.model.empty() {
		f.model = m
	}
	a.floatingCardHost(c)
}

// floatingShortcuts answers the panel's own chords. They only arrive here when
// the panel has the keyboard: the window is a panel, so the app behind keeps
// the focus whenever this one does not.
//
// Only the key's press counts. ui.Context.Shortcut reports a press for as long
// as its event is waiting, and a keyboard sends a release right after, so
// asking it for every chord in one frame would answer each twice — once for
// ← and once again for the ↑ of the same press, which is how a ⌘← would step
// two agents. The chords below ask in an if/else, so a frame answers once.
func (a *App) floatingShortcuts(c *ui.Context) {
	f := &a.floating
	switch {
	case c.Shortcut(ui.Cmd, ui.KeyLeft):
		f.model = f.model.stepAgent(-1)
		a.floatingRemember()
	case c.Shortcut(ui.Cmd, ui.KeyRight):
		f.model = f.model.stepAgent(1)
		a.floatingRemember()
	case c.Shortcut(ui.Cmd, ui.KeyUp):
		f.model = f.model.stepSession(-1)
		a.floatingRemember()
	case c.Shortcut(ui.Cmd, ui.KeyDown):
		f.model = f.model.stepSession(1)
		a.floatingRemember()
	case c.Shortcut(ui.Cmd, ui.KeyW), c.Shortcut(ui.Cmd, ui.KeyEscape):
		a.hideFloating()
	}
}

// floatingCard draws the open panel, from the drag bar to the key hints. The
// card paints its own glass face: the window is transparent so the material
// behind it shows through, and a face over that material is what the design's
// .glass rule does.
func (a *App) floatingCard(c *ui.Context, look floatingLook, m floatingModel, now time.Time) {
	card := ui.Column(c).Fill().Background(look.glass).Radius(floatingCorner)
	if !look.dark {
		card.Border(1, look.hairline)
	}
	card.Children(func() {
		a.floatingCardBody(c, look, m, now)
	})
}

// floatingCardBody is the card's content, inside its face.
func (a *App) floatingCardBody(c *ui.Context, look floatingLook, m floatingModel, now time.Time) {
	p := look.p
	// The drag bar: the grab handle the design puts at the top of the card.
	dragBar := ui.Column(c).FillWidth().Padding(8, 0, 2, 0).AlignItems(ui.Center).Gap(0)
	dragBar.Children(func() {
		ui.Box(c).Width(36).Height(4).Radius(2).Background(mixColor(look.glass, p.Ink, 0.22))
	})
	dragBar.DragWindow()
	dragBar.Cursor(ui.CursorPointer)
	dragBar.Label(t("拖动悬浮窗", "Drag the floating window"))

	agent, tab, hasAgent := m.current()
	if !hasAgent && tab == nil {
		// No session at all: the empty state carries everything, and a strip of
		// an agent that is not there would only be a dot and a plus.
		a.floatingEmptyCard(c, look)
		return
	}
	// The header: project and branch on the left, the window's buttons right.
	header := ui.Row(c).FillWidth().Padding(0, 10, 10, 16).Gap(8).AlignItems(ui.Center)
	header.Children(func() {
		a.floatingProjectChip(c, look, tab)
		ui.Spacer(c)
		a.floatingTopButton(c, look, "pin", t("置顶", "Pin"), a.floating.alwaysOnTop, func() {
			a.toggleFloatingOnTop()
		})
		a.floatingTopButton(c, look, "collapse", t("折叠", "Collapse"), false, a.collapseFloating)
		a.floatingTopButton(c, look, "close", t("关闭", "Close"), false, a.hideFloating)
	})

	// The agent strip: arrows either side of the name and its page dots.
	strip := ui.Row(c).FillWidth().Padding(0, 16, 4, 16).Gap(6).AlignItems(ui.Center)
	strip.Children(func() {
		arrowColor := p.Chip
		if m.agent > 0 {
			if ui.Row(c).Width(30).Height(30).Radius(15).Background(arrowColor).Center().Label(t("上一个 Agent", "Previous agent")).Children(func() {
				if svg := Chrome("chevron-left"); svg != nil {
					ui.Icon(c, svg).Size(14, 14).TextColor(look.dim)
				}
			}).Clicked() {
				a.selectPrevAgent()
			}
		} else {
			ui.Spacer(c).Width(30)
		}
		// The name alone: no page dots and no "1/3" counter. The arrows on either
		// side are what the strip shows, and the session is named by the bubble
		// under it, so a row of chrome there was noise over the conversation.
		row := ui.Row(c).Grow(1).Gap(7).AlignItems(ui.Center).Justify(ui.Center)
		row.Children(func() {
			nameColor := look.ink
			if hasAgent {
				nameColor = look.tintInk
			}
			ui.Box(c).Width(8).Height(8).Radius(4).Background(look.tint).Shrink(0)
			ui.Text(c, agent.Name).FontSize(13.5).Bold().TextColor(nameColor).MaxLines(1).Ellipsis("…").Shrink(1)
			if !hasAgent {
				// No session yet: the panel starts one itself, on its own surface.
				add := ui.Row(c).Width(22).Height(22).Radius(11).Background(look.chip).
					Center().Shrink(0).Label(t("新建 Agent 会话", "New agent session"))
				add.Cursor(ui.CursorPointer)
				add.Children(func() {
					if svg := Chrome("plus"); svg != nil {
						ui.Icon(c, svg).Size(11, 11).TextColor(look.dim)
					}
				})
				if add.Clicked() {
					a.startFloatingSession(a.draftAgentKind())
				}
			}
		})
		if m.agent < len(m.agents)-1 {
			if ui.Row(c).Width(30).Height(30).Radius(15).Background(arrowColor).Center().Label(t("下一个 Agent", "Next agent")).Children(func() {
				if svg := Chrome("chevron-right"); svg != nil {
					ui.Icon(c, svg).Size(14, 14).TextColor(look.dim)
				}
			}).Clicked() {
				a.selectNextAgent()
			}
		} else {
			ui.Spacer(c).Width(30)
		}
	})

	// Session tabs, one column of them: the design lists sessions above the
	// conversation, and ⌘↑/⌘↓ walk the same list.
	a.floatingPrompts(c, look, m)
	a.floatingTranscript(c, look, tab)
	a.floatingComposer(c, look, m, tab)
	a.floatingStatusRow(c, look, tab)
	a.floatingKeyHints(c, look)
}

// floatingEmptyCard is the open panel with no session: the card's own face is
// drawn by floatingCard, so this adds the project it would start in and the way
// to start one. The drag bar it draws is the card's, not a second one.
func (a *App) floatingEmptyCard(c *ui.Context, look floatingLook) {
	header := ui.Row(c).FillWidth().Padding(0, 10, 10, 16).Gap(8).AlignItems(ui.Center)
	header.Children(func() {
		a.floatingProjectChip(c, look, nil)
		ui.Spacer(c)
		a.floatingTopButton(c, look, "pin", t("置顶", "Pin"), a.floating.alwaysOnTop, func() {
			a.toggleFloatingOnTop()
		})
		a.floatingTopButton(c, look, "collapse", t("折叠", "Collapse"), false, a.collapseFloating)
		a.floatingTopButton(c, look, "close", t("关闭", "Close"), false, a.hideFloating)
	})
	ui.Column(c).Grow(1).FillWidth().Children(func() {
		a.floatingEmptyState(c, look)
	})
	a.floatingKeyHints(c, look)
}

// floatingProjectChip is the project and branch pill under the drag bar.
func (a *App) floatingProjectChip(c *ui.Context, look floatingLook, tab *Tab) {
	name, branch := a.floatingProjectAndBranch(tab)
	if name == "" {
		name = t("没有打开的项目", "No project")
	}
	chip := ui.Row(c).Height(28).Padding(0, 12, 0, 10).Radius(14).
		Background(look.chip).Gap(6).AlignItems(ui.Center).Label(t("项目与分支", "Project and branch"))
	chip.Children(func() {
		if look.folder != nil {
			ui.Icon(c, look.folder).Size(13, 13).TextColor(look.ink)
		}
		ui.Text(c, name).FontSize(13).Bold().TextColor(look.ink).MaxLines(1).Ellipsis("…")
		if branch != "" {
			if svg := Chrome("git-branch"); svg != nil {
				ui.Icon(c, svg).Size(12, 12).TextColor(look.dim)
			}
			ui.Text(c, branch).FontSize(12).TextColor(look.dim).MaxLines(1).Ellipsis("…")
		}
	})
	if chip.Clicked() {
		a.showWindow()
	}
}

// floatingTopButton is one round chrome button of the card's header.
func (a *App) floatingTopButton(c *ui.Context, look floatingLook, icon, label string, on bool, run func()) {
	button := ui.Row(c).Width(30).Height(30).Radius(15).Center().Shrink(0).Label(label)
	if on {
		button.Background(look.tintFill)
	} else if button.Hovered() {
		button.Background(look.p.Hover)
	}
	color := look.dim
	if on {
		color = look.tintInk
	}
	button.Children(func() {
		switch icon {
		case "collapse":
			ui.Box(c).Width(14).Height(1.6).Radius(1).Background(color)
		default:
			if svg := Chrome(icon); svg != nil {
				ui.Icon(c, svg).Size(14, 14).TextColor(color)
			}
		}
	})
	if button.Clicked() && run != nil {
		run()
	}
}

// floatingSessionStrip is the pager under the agent's name: the sessions of the
// agent in front, as dots. The list itself is not drawn — the header already
// names the session, and a column of rows pushed the conversation off the card.

// statusColor is the dot a session's state wears.
func statusColor(look floatingLook, status sessionStatus) ui.Color {
	switch status {
	case statusRunning:
		return look.tint
	case statusWaiting:
		return look.danger
	case statusFinished:
		return look.p.Green
	case statusExited:
		return look.dim
	}
	return mixColor(look.dim, look.glass, 0.45)
}

// floatingPrompts shows the prompt the session started with, as the design's
// grey bubble above the conversation.
func (a *App) floatingPrompts(c *ui.Context, look floatingLook, m floatingModel) {
	tab := m.currentTab()
	if tab == nil {
		return
	}
	// A tab remembers what it was opened with; the terminal itself is the
	// conversation below.
	prompt := strings.TrimSpace(tab.Prompt)
	if prompt == "" {
		prompt = strings.TrimSpace(tab.Title)
	}
	if prompt == "" {
		return
	}
	if i := strings.IndexByte(prompt, '\n'); i >= 0 {
		prompt = prompt[:i]
	}
	ui.Row(c).FillWidth().Padding(0, 16, 6, 16).Children(func() {
		bubble := ui.Row(c).FillWidth().Padding(6, 12).Radius(10).Background(look.message).Gap(6).AlignItems(ui.Center)
		bubble.Children(func() {
			ui.Text(c, "›").FontSize(12.5).TextColor(look.dim)
			ui.Text(c, prompt).FontSize(12.5).TextColor(look.ink).MaxLines(1).Ellipsis("…")
		})
	})
}

// floatingTranscript shows the session's terminal, which is the conversation:
// the bytes the agent wrote, laid out by the same terminal the window uses.
func (a *App) floatingTranscript(c *ui.Context, look floatingLook, tab *Tab) {
	body := ui.Column(c).Grow(1).MinHeight(0).FillWidth().Padding(0, 12, 4, 12)
	body.Children(func() {
		if tab == nil || tab.Term() == nil {
			a.floatingEmptyState(c, look)
			return
		}
		if exited, code := tab.Exited(); exited {
			ui.Row(c).FillWidth().Padding(4, 8).Radius(8).Background(look.chip).Gap(6).Children(func() {
				ui.Text(c, fmt.Sprintf(t("会话已退出（%d）", "Session exited (%d)"), code)).FontSize(11).TextColor(look.dim)
			})
		}
		viewport := ui.Column(c).Grow(1).MinHeight(0).FillWidth().Clip()
		viewport.Children(func() {
			terminal.View(c, tab.Term()).Fill()
		})
	})
}

// floatingComposer is the message field: typing there writes to the session's
// stdin, which is the same channel the keyboard of the main window uses.
func (a *App) floatingComposer(c *ui.Context, look floatingLook, m floatingModel, tab *Tab) {
	f := &a.floating
	if tab == nil {
		return
	}
	agent, _, _ := m.current()
	placeholder := fmt.Sprintf(t("给 %s 发消息…", "Message %s…"), agent.Name)
	if agent.Name == "" {
		placeholder = t("发消息…", "Message…")
	}
	ui.Row(c).FillWidth().Padding(0, 14, 6, 14).Children(func() {
		field := ui.Row(c).FillWidth().Height(40).Padding(0, 5, 0, 16).Radius(20).
			Background(look.p.Surface).Border(1, look.chipLine).Gap(8).AlignItems(ui.Center)
		field.Children(func() {
			ui.TextInput(c, &f.draft).Grow(1).MinWidth(0).FontSize(13.5).
				Placeholder(placeholder).PlaceholderColor(look.dim).Border(0, ui.Transparent).Background(ui.Transparent)
			send := ui.Row(c).Width(30).Height(30).Radius(15).Center().Shrink(0).Label(t("发送", "Send"))
			switch {
			case strings.TrimSpace(f.draft) != "":
				send.Background(look.tintFill)
			case send.Hovered():
				send.Background(look.chip)
			default:
				send.Background(look.chip)
			}
			send.Children(func() {
				iconColor := look.dim
				if strings.TrimSpace(f.draft) != "" {
					iconColor = look.tintInk
				}
				if svg := Chrome("arrow-up-send"); svg != nil {
					ui.Icon(c, svg).Size(13, 13).TextColor(iconColor)
				}
			})
			// Enter sends, as a chat field does; Shift+Enter would want a
			// multiline field, which this is not.
			if send.Clicked() {
				a.floatingSend(tab)
			}
		})
	})
}

// floatingStatusRow names the model, the effort and the permission mode the
// session runs with, as the design's last line does.
func (a *App) floatingStatusRow(c *ui.Context, look floatingLook, tab *Tab) {
	if tab == nil {
		return
	}
	model, effort, permission := a.floatingSessionMeta(tab)
	ui.Row(c).FillWidth().Padding(0, 20, 4, 20).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, model+" · "+effort).FontSize(10.5).TextColor(look.dim).MaxLines(1).Ellipsis("…")
		ui.Spacer(c)
		ui.Text(c, permission).FontSize(10.5).TextColor(look.danger).MaxLines(1).Ellipsis("…")
	})
}

// floatingKeyHints is the footer that teaches the panel's two shortcut pairs.
//
// It is one quiet line rather than a row of boxed keys: the keys are the same
// for both pairs, so the arrows carry them, and a card this narrow reads a line
// of text better than four tiles of chrome.
func (a *App) floatingKeyHints(c *ui.Context, look floatingLook) {
	ui.Row(c).FillWidth().Padding(0, 14, 12, 14).Justify(ui.Center).Gap(16).AlignItems(ui.Center).Children(func() {
		a.floatingKeyHint(c, look, "⌘←→", t("切换 Agent", "Switch agent"))
		a.floatingKeyHint(c, look, "⌘↑↓", t("切换会话", "Switch session"))
	})
}

// floatingKeyHint is one pair: its chord in the monospace of the terminal, then
// what it does in the quiet grey of secondary text.
func (a *App) floatingKeyHint(c *ui.Context, look floatingLook, chord, label string) {
	ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
		ui.Text(c, chord).FontSize(10.5).Font(monoFamilyChain(a.floatingMonoFamily())).
			TextColor(mixColor(look.dim, look.ink, 0.35)).MaxLines(1)
		ui.Text(c, label).FontSize(10.5).TextColor(look.dim).MaxLines(1)
	})
}

// floatingMonoFamily is the terminal's font family, which the panel's chords
// are drawn in: they are keycaps, and the terminal's font is the one the user
// reads them in.
func (a *App) floatingMonoFamily() string {
	family := settingsString(a.settingsValues, "terminal", "fontName")
	if family == "" {
		family = defaultMonoFamily()
	}
	return family
}

// floatingCapsule draws the collapsed window: the agent's dot, its name and the
// session's state, with the expand button the design puts on the card's side.
func (a *App) floatingCapsule(c *ui.Context, look floatingLook, m floatingModel, now time.Time, dragging bool, snap snapCandidate) {
	f := &a.floating
	if dragging && f.dragFrame.Width > 0 {
		// The window is the whole work area for the drag: paint the zone and
		// the bar where it would land.
		a.floatingSnapZone(c, look, m, now, snap, f.dragFrame, f.dragFrame, f.dragPointerX, f.dragPointerY)
		return
	}
	card, _, _ := a.floatingCapsuleContent(c, look, m, now)
	card.FillWidth().FillHeight()
}

// floatingCapsuleContent draws the bar itself and returns it, so a drag can
// place it anywhere inside a larger frame.
func (a *App) floatingCapsuleContent(c *ui.Context, look floatingLook, m floatingModel, now time.Time) (ui.Element, string, string) {
	name, status, style := capsuleText(m, now)
	// The bar's corners: the design rounds only the side the user sees, so a
	// capsule half of which is past the screen edge reads as one piece with the
	// edge rather than a sausage with both ends round.
	corners := floatingCapsuleCorners(a.floating.edge)
	card := ui.Row(c).Padding(0, capsuleIconRoom, 0, 16).Gap(10).AlignItems(ui.Center)
	card.Radius(corners[0], corners[1], corners[2], corners[3])
	// The bar paints its own face over the window's material, as the card does.
	card.Background(look.glass).Border(1, look.hairline)
	// The bar is the handle: a press starts a drag, and the moves and the
	// release go to the same element wherever the pointer is, which is what
	// HandleInput's contract promises once the press is taken.
	// The bar is a handle and a button at once, so the press is held until the
	// pointer says which: a move past the threshold drags the bar, and a press
	// and release that never moved is a click that opens the card.
	card.HandleInput(func(ev ui.InputEvent) bool {
		f := &a.floating
		switch ev.Kind {
		case ui.InputPointerDown:
			if ev.Button != 0 {
				return false
			}
			f.pressX, f.pressY = ev.X, ev.Y
			f.pressing = true
			f.dragging = false
			return true
		case ui.InputPointerMove:
			if !f.pressing {
				return false
			}
			if !f.dragging {
				dx, dy := ev.X-f.pressX, ev.Y-f.pressY
				if dx*dx+dy*dy < floatingDragSlop*floatingDragSlop {
					return true // still a click, not yet a drag
				}
				f.dragging = true
				a.beginFloatingDrag()
			}
			a.dragFloatingBy(ev.X, ev.Y)
			return true
		case ui.InputPointerUp:
			if !f.pressing {
				return false
			}
			f.pressing = false
			if f.dragging {
				f.dragging = false
				a.finishFloatingDrag()
				return true
			}
			// Never moved: a click opens the card.
			a.expandFloating()
			return true
		}
		return false
	})
	card.Cursor(ui.CursorPointer)
	// Taking input would otherwise draw the toolkit's focus ring around the
	// bar, which reads as a blue outline on a card that has no chrome: the bar
	// is a handle, not a control.
	card.FocusRing(false)
	// The latest line is what the bar shows under the pointer, as the design's
	// "悬停预览最新一条" asks: the label names it for anything reading the window.
	preview := previewLine(m.currentTab(), 40)
	label := name + " " + status
	if preview != "" {
		label += " · " + preview
	}
	card.Label(label)
	card.Children(func() {
		// The mark: the agent's dot, ringed while the session asks for the user
		// so the bar reads at a glance without relying on colour alone.
		dotColor := look.tint
		if style == reminderPulse || style == reminderTint {
			dotColor = reminderColor(look, style)
		}
		mark := ui.Row(c).Width(14).Height(14).Center().Shrink(0)
		mark.Children(func() {
			ui.Box(c).Width(9).Height(9).Radius(4.5).Background(dotColor)
		})
		if style == reminderPulse || style == reminderTint {
			// A ring in the reminder colour, which the pulse animation breathes:
			// the bar then reads as asking for the user without depending on the
			// colour alone.
			mark.Border(1.5, reminderColor(look, style)).Radius(7).FocusRing(false)
		}
		ui.Text(c, name).FontSize(13).Bold().TextColor(look.ink).MaxLines(1).Shrink(1)
		if hovered := card.Hovered(); hovered && preview != "" {
			// Under the pointer the bar previews the newest line instead of the
			// status, as the design's third frame says it does.
			ui.Text(c, preview).FontSize(12.5).TextColor(look.dim).MaxLines(1).Ellipsis("…")
		} else if status != "" {
			statusColor := look.dim
			switch style {
			case reminderPulse:
				statusColor = look.danger
			case reminderTint:
				statusColor = mixColor(look.tint, look.ink, 0.3)
			}
			ui.Text(c, status).FontSize(12).TextColor(statusColor).MaxLines(1)
		}
		ui.Spacer(c)
		expand := ui.Row(c).Width(28).Height(28).Radius(14).Center().Shrink(0).
			Label(t("展开悬浮窗", "Expand the floating window")).Cursor(ui.CursorPointer)
		if expand.Hovered() {
			expand.Background(look.p.Hover)
		}
		expand.Children(func() {
			icon := "chevron-left"
			if a.floating.edge == edgeLeft {
				icon = "chevron-right"
			}
			if svg := Chrome(icon); svg != nil {
				ui.Icon(c, svg).Size(13, 13).TextColor(look.dim)
			}
		})
		if expand.Clicked() {
			if a.floating.win == nil {
				a.floating.clickExpand = true
				a.floating.phase = phaseExpanded
				return
			}
			a.expandFloating()
		}
	})
	return card, name, status
}

// floatingCapsuleAtPos draws the bar, positioned inside a frame that may be
// larger than it: while a drag shows its snap zone the window covers the zone,
// and the bar is placed in it at the landing point.
func (a *App) floatingCapsuleAtPos(c *ui.Context, look floatingLook, m floatingModel, now time.Time, left, top, width float32) {
	ui.Box(c).Absolute().Left(left).Top(top).Width(width).Height(float32(floatingCapsuleHeight)).Children(func() {
		a.floatingCapsuleContent(c, look, m, now)
	})
}

// floatingSnapZone paints what a release at the pointer would do: the strip
// along the edge it would reach lights up, and a dashed slot marks where the
// bar will land, as the design's second frame shows.
func (a *App) floatingSnapZone(c *ui.Context, look floatingLook, m floatingModel, now time.Time, snap snapCandidate, frame mygo.Rectangle, work mygo.Rectangle, pointerX, pointerY int) {
	if snap.Edge == edgeNone {
		// Free placement: the bar follows the pointer, clamped inside the screen.
		name, status, _ := capsuleText(m, now)
		width := capsuleWidth(name, status)
		body := dragBody(pointerX, pointerY, width, work)
		a.floatingCapsuleAtPos(c, look, m, now,
			float32(body.X-frame.X), float32(body.Y-frame.Y), float32(width))
		return
	}
	name, status, _ := capsuleText(m, now)
	width := capsuleWidth(name, status)
	landing := snapTarget(snap.Edge, work, width, pointerX, pointerY)
	// The strip: a band along the whole edge the bar would attach to.
	strip, ok := snapHighlight(snap.Edge, mygo.Rectangle{X: frame.X, Y: frame.Y, Width: frame.Width, Height: frame.Height}, floatingCapsuleHeight*2)
	if ok {
		bandColor := look.tint
		band := ui.Box(c).Absolute().Left(float32(strip.X)).Top(float32(strip.Y)).
			Width(float32(strip.Width)).Height(float32(strip.Height)).Background(bandColor).Opacity(0.14)
		band.IgnoreInput(true)
		edgeRule := ui.Box(c)
		switch snap.Edge {
		case edgeLeft:
			edgeRule.Absolute().Left(float32(strip.X)).Top(float32(strip.Y)).Width(2).Height(float32(strip.Height))
		case edgeRight:
			edgeRule.Absolute().Left(float32(strip.X + strip.Width - 2)).Top(float32(strip.Y)).Width(2).Height(float32(strip.Height))
		case edgeTop:
			edgeRule.Absolute().Left(float32(strip.X)).Top(float32(strip.Y)).Width(float32(strip.Width)).Height(2)
		case edgeBottom:
			edgeRule.Absolute().Left(float32(strip.X)).Top(float32(strip.Y + strip.Height - 2)).Width(float32(strip.Width)).Height(2)
		}
		edgeRule.Background(look.tint)
		edgeRule.IgnoreInput(true)
	}
	// The landing slot: the bar's own shape where it will sit after the release,
	// drawn as the design's dashed outline with the name inside it.
	// The half of the bar that sits off the screen is not drawn, so its label
	// is pushed clear of that side and the part that shows carries it.
	labelInset := float32(4)
	if snap.Edge == edgeLeft {
		labelInset = float32(width / 2)
	}
	slot := ui.Row(c).Absolute().Left(float32(landing.X-frame.X)).Top(float32(landing.Y-frame.Y)).
		Width(float32(width)).Height(float32(floatingCapsuleHeight)).Radius(floatingCapsuleCorner).
		Border(2, look.tint).IgnoreInput(true).AlignItems(ui.Center).Padding(0, 12, 0, labelInset)
	slot.Children(func() {
		ui.Text(c, name).FontSize(13).Bold().TextColor(look.tintInk).MaxLines(1).Shrink(1)
		if snap.Edge == edgeRight {
			ui.Spacer(c)
		}
	})
	// The bar itself follows the pointer, faintly, so the drag reads as live.
	body := dragBody(pointerX, pointerY, width, work)
	if body != landing {
		dragged := ui.Row(c).Absolute().Left(float32(body.X-frame.X)).Top(float32(body.Y-frame.Y)).
			Width(float32(width)).Height(float32(floatingCapsuleHeight)).Radius(floatingCapsuleCorner).
			Background(look.glass).Border(1, look.hairline).Opacity(0.95).IgnoreInput(true).AlignItems(ui.Center).
			Padding(0, 8, 0, 16).Gap(10)
		dragged.Children(func() {
			ui.Box(c).Width(9).Height(9).Radius(4.5).Background(look.tint)
			ui.Text(c, name).FontSize(13).Bold().TextColor(look.ink).MaxLines(1)
			ui.Spacer(c)
		})
	}
}

// reminderColor is the tint a capsule wears when its session wants the user.
// reminderOutline is the bar's edge while it asks for the user: the shared
// reminder colour, so a waiting session and a finished turn differ in weight
// rather than in hue.
func reminderOutline(look floatingLook, style reminderStyle) (ui.Color, bool) {
	switch style {
	case reminderPulse, reminderTint:
		return look.danger, true
	}
	return ui.Color{}, false
}

func reminderColor(look floatingLook, style reminderStyle) ui.Color {
	switch style {
	case reminderPulse, reminderTint:
		return look.danger
	}
	return look.tint
}

// selectPrevAgent and selectNextAgent move the strip, reusing the model's
// wrapping step.
func (a *App) selectPrevAgent() {
	f := &a.floating
	f.model = f.model.stepAgent(-1)
	a.floatingRemember()
}

func (a *App) selectNextAgent() {
	f := &a.floating
	f.model = f.model.stepAgent(1)
	a.floatingRemember()
}

// floatingSend writes the draft into the session as if typed, then clears it.
func (a *App) floatingSend(tab *Tab) {
	f := &a.floating
	text := strings.TrimSpace(f.draft)
	if text == "" || tab == nil || tab.Term() == nil {
		return
	}
	tab.Term().Send([]byte(text + "\r"))
	f.draft = ""
}

// floatingSessionMeta is what the status row says: the model and effort the
// agent registry knows, and the permission mode in the session's launch.
func (a *App) floatingSessionMeta(tab *Tab) (model, effort, permission string) {
	if tab == nil {
		return "—", "—", "—"
	}
	model = settingsString(a.settingsValues, "agents", "model")
	effort = "high"
	if effortSetting := settingsString(a.settingsValues, "agents", "effort"); effortSetting != "" {
		effort = effortSetting
	}
	if model == "" {
		model = tab.AgentName
	}
	permission = t("默认权限", "default permissions")
	for _, arg := range tab.spec.Argv {
		switch {
		case strings.Contains(arg, "bypass"):
			permission = t("绕过权限", "bypass permissions")
		case strings.Contains(arg, "acceptEdits"):
			permission = "accept edits"
		case strings.Contains(arg, "plan"):
			permission = "plan mode"
		}
	}
	return model, effort, permission
}
