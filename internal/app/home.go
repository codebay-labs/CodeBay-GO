package app

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

// The new-session page is the app's cover: it exists only while the middle card
// has no session to show. Its colours and sizes live in home_tokens.go; the ink
// wash is painted by the card itself, under everything the page draws.

// homeShowsInk reports whether the wash belongs under the middle card's
// contents: only the agent mode's blank page, never a session or another mode.
func (a *App) homeShowsInk() bool {
	if a.mode() != workspace.Agent {
		return false
	}
	tab := a.runs.Get(a.activeTab)
	if tab == nil {
		return true
	}
	return !tab.IsWeb() && tab.Term() == nil
}

// homeInkTarget is where the wash sits: 0 showing, 1 gone once the user has
// something to say. An empty draft keeps it, so the page opens with the wash and
// the first keystroke starts the fade.
func (a *App) homeInkTarget() float32 {
	if strings.TrimSpace(a.draft) != "" || len(a.draftAttachments) > 0 {
		return 1
	}
	return 0
}

// drawHomeInk paints the wash at the top of the middle card. The card calls it
// between its own fill and its children, so the art sits under every control and
// takes no pointer events of its own; fading it means veiling it in the card's
// ground, the terminal theme's, as the wash now fades to that ground.
func (a *App) drawHomeInk(p *ui.Painter, r ui.Rect, fade float32) {
	art := homeArt(a.palette.Dark)
	if art == nil {
		return
	}
	ground := a.terminalGround()
	veilOf := func(alpha float32) ui.Color {
		return ui.RGBA(ground.R, ground.G, ground.B, alpha)
	}
	p.Clip(r, cardRadius, func() {
		// One DIP in from the edge keeps the card's own rule and radius clean.
		border := homeCardBorder
		artRect := ui.Rect{X: r.X + border, Y: r.Y + border, W: r.W - 2*border, H: (r.W - 2*border) / 2}
		p.Image(art, artRect, ui.FillBox)
		if veil := homeInkVeil(a.palette.Dark, artRect.W); veil > 0 {
			p.Fill(artRect, veilOf(veil), 0)
		}
		// The crop leaves the art ending just below its own fade, so the cut
		// edge is feathered back into the ground instead of ruled off.
		if feather := artRect.H * homeInkFeather; feather > 0 {
			top := artRect.Y + artRect.H - feather
			band := feather / float32(homeInkFeatherSteps)
			for i := 0; i < homeInkFeatherSteps; i++ {
				step := float32(i+1) / float32(homeInkFeatherSteps)
				p.Fill(ui.Rect{X: artRect.X, Y: top + band*float32(i), W: artRect.W, H: band + 1}, veilOf(step*step), 0)
			}
		}
		if fade > 0 {
			// The wash fades into the ground, not into transparency: a
			// translucent veil would still show the art through it.
			p.Fill(artRect, veilOf(fade), 0)
		}
	})
}

// homeInkVeil is the strength of the mist that keeps a narrow card's peaks from
// sitting right behind the headline.
func homeInkVeil(dark bool, width float32) float32 {
	k := (homeInkVeilWidth - width) / homeInkVeilRange
	if k <= 0 {
		return 0
	}
	if k > 1 {
		k = 1
	}
	if dark {
		return homeInkVeilDark * k
	}
	return homeInkVeilLight * k
}

// homeEmpty is what the middle column shows when no tab is open: the cover.
func (a *App) homeEmpty(c *ui.Context) {
	tk := homeTokensFor(c.Theme().Dark)
	ui.Scroll(c).Grow(1).Children(func() {
		ui.Column(c).FillWidth().Padding(homeTopInset, homeSideInset, homeSideInset, homeSideInset).
			AlignItems(ui.Center).Children(func() {
			// The column is a fixed measure, centred in a wider card: the wash
			// stays a full-width backdrop while the type keeps its line length.
			column := ui.Column(c).MaxWidth(homeColumnWidth).FillWidth().AlignItems(ui.Center)
			column.Children(func() {
				ui.Box(c).Width(homeMarkSize).Height(homeMarkSize).Radius(homeMarkRadius).
					Background(tk.Mark).Center().Children(func() {
					ui.Text(c, "</>").Font(homeMonoFont).FontSize(homeMarkGlyphSize).Bold().TextColor(tk.MarkGlyph)
				})
				ui.Box(c).Height(homeTitleGap)
				ui.Text(c, t("一张白纸，从哪儿下笔？", "A clean slate. Where do we start?")).
					FontSize(homeTitleSize).Bold().LetterSpacing(homeTitleSpacing).TextColor(tk.Text)
				ui.Box(c).Height(homePickerGap)
				a.homeProjectPicker(c, tk)
				ui.Text(c, a.activeProjectPath()).Font(homeMonoFont).FontSize(homePathSize).
					TextColor(tk.Path).PaddingY(homePathPadY)
				ui.Box(c).Height(homeCardGap)
				a.homeComposer(c, tk)
				project, ok := a.project(a.activeProject)
				if !ok {
					return
				}
				a.homeRecent(c, project, tk)
			})
		})
	})
}

// homeProjectPicker names the project the next session will start in, and opens
// the same menu the rail's projects do.
func (a *App) homeProjectPicker(c *ui.Context, tk homeTokens) {
	switcher := ui.ButtonBase(c).Padding(homePickerPadY, homePickerPadX).Radius(homePickerRadius).Gap(homePickerIconGap).Label(a.activeProjectName())
	if switcher.Hovered() {
		switcher.Background(tk.Hover)
	}
	switcher.Children(func() {
		ui.Text(c, a.activeProjectName()).FontSize(homePickerSize).TextColor(tk.Muted)
		if svg := Chrome("chevron-down"); svg != nil {
			ui.Icon(c, svg).Size(homePickerChevron, homePickerChevron).TextColor(tk.Muted)
		}
	})
	switcher.PopoverMenuButton(func(m *ui.Menu) {
		for _, group := range a.railGroups() {
			if m.Item(group.name).Checked(a.activeProject == group.projects[0].ID).Chosen() {
				a.switchProject(group.projects[0].ID)
				a.loadSessions(group.projects[0].ID)
			}
		}
	})
}

// homeComposer is the input card: a sheet that holds the workspace, the prompt,
// and the row of actions that starts the session.
func (a *App) homeComposer(c *ui.Context, tk homeTokens) {
	card := ui.Column(c).FillWidth().Radius(homeCardRadius).
		Padding(homeCardPadY, homeCardPadR, homeCardPadB, homeCardPadL).Gap(homeInputGap).
		Background(tk.Card).Border(homeCardBorder, tk.CardBorder).
		Shadow(0, homeCardShadowNearY, homeCardShadowNearBlur, 0, tk.CardShadowNear).
		Shadow(0, homeCardShadowFarY, homeCardShadowFarBlur, 0, tk.CardShadowFar)
	if card.FileDragOver() {
		card.Border(homeCardBorder, a.palette.Brand)
	}
	if dropped := card.DroppedFiles(); len(dropped) > 0 {
		a.addDraftAttachments(dropped)
	}
	card.Children(func() {
		a.workspacePicker(c)
		a.draftAttachmentsRow(c)
		input := ui.TextAreaBase(c, &a.draft).Lines(homeInputMinLines, homeInputMaxLines).
			FontSize(homeInputFont).LineHeight(homeInputLineHeight).FillWidth().
			Placeholder(t("描述任务，/ 调用命令，@ 引用文件", "Describe a task, / for commands, @ for files")).
			PlaceholderColor(tk.Placeholder)
		input.OnPaste(func(text string) bool { return a.pasteClipboardAttachments(c, text) })
		ui.Row(c).FillWidth().Gap(homeChipGap).AlignItems(ui.Center).Children(func() {
			a.homeAttachButton(c, tk)
			a.composerAgentButton(c)
			a.homeRewriteButton(c, tk)
			note := a.status
			if a.rewriteNote != "" {
				note = a.rewriteNote
			}
			if note != "" {
				ui.Text(c, note).FontSize(homeNoteFont).TextColor(tk.Muted).Grow(1).MaxLines(1).Ellipsis("…")
			} else {
				ui.Spacer(c)
			}
			a.newWorktreeChip(c)
			a.homeSendButton(c, tk)
		})
	})
	if c.Shortcut(ui.Cmd, ui.KeyV) {
		a.pasteClipboardAttachments(c, "")
	}
}

// homeAttachButton picks the files the prompt will carry.
func (a *App) homeAttachButton(c *ui.Context, tk homeTokens) {
	button := ui.ButtonBase(c).Width(homeControlSize).Height(homeControlSize).Radius(homeControlRadius).Shrink(0).
		Label(t("添加附件", "Add attachments"))
	if button.Hovered() {
		button.Background(tk.Hover)
	}
	button.Children(func() {
		if svg := Chrome("plus"); svg != nil {
			ui.Icon(c, svg).Size(homeControlGlyph, homeControlGlyph).TextColor(tk.Muted)
		}
	})
	if button.Clicked() {
		a.pickAttachments()
	}
}

// homeRewriteButton has the model turn the draft into a prompt for the agent.
func (a *App) homeRewriteButton(c *ui.Context, tk homeTokens) {
	button := ui.ButtonBase(c).Width(homeControlSize).Height(homeControlSize).Radius(homeControlRadius).Shrink(0).
		Label(t("让 AI 把这段话改写成给 Agent 的提示", "Have AI rewrite this into an agent prompt"))
	if button.Hovered() {
		button.Background(tk.Hover)
	}
	button.Children(func() {
		if svg := Chrome("sparkles"); svg != nil {
			ui.Icon(c, svg).Size(homeControlGlyph, homeControlGlyph).TextColor(tk.Muted)
		}
	})
	if button.Clicked() && !a.rewriteBusy {
		a.rewriteDraft()
	}
}

// homeSendButton starts the session. It is quiet until the draft says something.
func (a *App) homeSendButton(c *ui.Context, tk homeTokens) {
	empty := strings.TrimSpace(a.draft) == "" && len(a.draftAttachments) == 0
	fill, glyph := tk.SendFill, tk.SendGlyph
	if empty {
		fill, glyph = tk.SendIdleFill, tk.SendIdleGlyph
	}
	send := ui.ButtonBase(c).Width(homeSendSize).Height(homeSendSize).
		Radius(homeSendSize / 2).Shrink(0).Background(fill).Label(t("发送", "Send"))
	send.Children(func() {
		if svg := Chrome("arrow-up"); svg != nil {
			ui.Icon(c, svg).Size(homeSendGlyph, homeSendGlyph).TextColor(glyph)
		}
	})
	if !empty && send.Clicked() {
		a.startDraft()
	}
}

// homeSessionTitle is the name a session is listed under. A session that never
// got a title, or whose title is still its id, has none: the list leaves it out
// rather than showing an id as if it were a name.
func homeSessionTitle(session agentsession.AgentSession) string {
	title := strings.TrimSpace(session.Title)
	if title == "" || title == session.ID {
		return ""
	}
	return title
}

// homeRecent is the list of the project's last named sessions, newest first.
func (a *App) homeRecent(c *ui.Context, project projects.Project, tk homeTokens) {
	titled := make([]agentsession.AgentSession, 0, len(a.sessionsOf(project.ID)))
	for _, session := range a.sessionsOf(project.ID) {
		if homeSessionTitle(session) != "" {
			titled = append(titled, session)
		}
	}
	if len(titled) == 0 {
		return
	}
	ui.Box(c).Height(homeRecentTop)
	ui.Column(c).FillWidth().Gap(homeRecentListGap).Children(func() {
		ui.Text(c, t("继续上次", "Continue")).FontSize(homeRecentHeadSize).
			TextColor(tk.Muted).Padding(0, homeRecentHeadPad)
		for _, session := range firstN(titled, homeRecentLimit) {
			a.homeRecentRow(c, project, session, tk)
		}
	})
}

// homeRecentRow is one line of "继续上次": a dot, the title, and how long ago
// the session ran.
func (a *App) homeRecentRow(c *ui.Context, project projects.Project, session agentsession.AgentSession, tk homeTokens) {
	title := homeSessionTitle(session)
	if title == "" {
		return
	}
	row := ui.Row(c).Key("recent:"+session.StableIdentity()).FillWidth().Height(homeRecentRow).
		Padding(0, homeRecentRowPad).Gap(homeRecentRowGap).Radius(homeRecentRadius).AlignItems(ui.Center)
	if row.Hovered() {
		row.Background(tk.Hover)
	}
	row.Children(func() {
		ui.Box(c).Width(homeRecentDot).Height(homeRecentDot).
			Radius(homeRecentDot / 2).Background(tk.SessionDot)
		ui.Text(c, title).FontSize(homeRecentTitle).TextColor(tk.Text).
			Grow(1).MaxLines(1).Ellipsis("…")
		ui.Text(c, relative(session.LastActiveAt)).FontSize(homeRecentTime).TextColor(tk.Muted)
	})
	if row.Clicked() {
		a.openSession(project, session)
	}
}
