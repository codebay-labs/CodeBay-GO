package app

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/launch"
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
	if strings.TrimSpace(*a.homeDraft()) != "" || len(a.draftAttachments) > 0 {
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
		// With a pre-started session the cover edits its draft and borrows its
		// slash and file menus, so the empty page behaves like the conversation.
		tab := a.coverTab()
		draft := &a.draft
		if tab != nil {
			draft = &tab.agentDraft
		}
		input := ui.TextAreaBase(c, draft).Lines(homeInputMinLines, homeInputMaxLines).
			FontSize(homeInputFont).LineHeight(homeInputLineHeight).FillWidth().
			Placeholder(t("描述任务，/ 调用命令，@ 引用文件", "Describe a task, / for commands, @ for files")).
			PlaceholderColor(tk.Placeholder)
		input.OnPaste(func(text string) bool { return a.pasteClipboardAttachments(c, text) })
		if tab != nil {
			input.OnTextKey(func(k ui.TextKey) bool { return a.agentMenuKey(tab, k) })
			a.agentSlashMenu(c, tab, input)
			a.agentMentionMenu(c, tab, input)
			tab.agentMenuReveal = false
		}
		ui.Row(c).FillWidth().Gap(homeChipGap).AlignItems(ui.Center).Children(func() {
			a.homeAttachButton(c, tk)
			a.composerAgentButton(c)
			a.homeRewriteButton(c, tk)
			if tab != nil && tab.agentStatus != acpservice.StatusReady && tab.agentStatus != acpservice.StatusClosed {
				a.agentStatusChip(c, tab)
			}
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
	if tab := a.coverTab(); tab != nil && c.Shortcut(ui.Cmd, ui.KeyEnter) {
		a.sendCover(tab)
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
	empty := strings.TrimSpace(*a.homeDraft()) == "" && len(a.draftAttachments) == 0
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
		if tab := a.coverTab(); tab != nil {
			a.sendCover(tab)
		} else {
			a.startDraft()
		}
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

// homeRecentRow is one line of "继续上次": the agent's mark, the title, and how
// long ago the session ran. Only a double click opens it: a stray single click
// must not resume a conversation.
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
		AgentMark(c, string(session.Agent), homeAgentMarkSize, agentColor(a.palette, session.Agent))
		ui.Text(c, title).FontSize(homeRecentTitle).TextColor(tk.Text).
			Grow(1).MaxLines(1).Ellipsis("…")
		ui.Text(c, relative(session.LastActiveAt)).FontSize(homeRecentTime).TextColor(tk.Muted)
	})
	if row.DoubleClicked() {
		a.openSession(project, session)
	}
}

// coverTab is the blank page's tab while it carries a pre-started ACP
// session nothing was sent into yet. Resumed and failed tabs draw their own
// view instead, so a refusal never hides behind the cover.
func (a *App) coverTab() *Tab {
	tab := a.runs.Get(a.activeTab)
	if tab == nil || !tab.cover || len(tab.agentEntries) > 0 {
		return nil
	}
	if tab.agentStatus == acpservice.StatusFailed || tab.agentStatus == acpservice.StatusClosed {
		return nil
	}
	return tab
}

// homeDraft is the text the cover's field edits: the live session's draft when
// one is pre-started, the launch draft otherwise.
func (a *App) homeDraft() *string {
	if tab := a.coverTab(); tab != nil {
		return &tab.agentDraft
	}
	return &a.draft
}

// ensureCoverSession pre-starts the ACP session the cover composes into, so
// slash commands and the agent's menus work before the first message.
func (a *App) ensureCoverSession() {
	if a.coverTab() != nil {
		return
	}
	tab := a.runs.Get(a.activeTab)
	if tab == nil {
		a.ensureBlankTab()
		tab = a.runs.Get(a.activeTab)
	}
	if tab == nil || tab.IsWeb() || tab.Term() != nil || tab.IsAgent() {
		return // a conversation or a terminal draws itself, not the cover
	}
	project, ok := a.project(a.activeProject)
	if !ok {
		return
	}
	kind := a.draftAgentKind()
	if kind == "" || !a.acpEnabledFor(project, kind) {
		return
	}
	// ponytail: remote covers skip pre-init (menus arrive with the launch);
	// wire startACPSessionOn through the tunnel bootstrap if that ever matters.
	if project.Remote != "" || a.agentRPC == nil {
		return // no daemon yet (headless render): nothing to pre-start
	}
	key := project.ID + "|" + kind + "|" + a.draftWorkspace
	if a.coverStartKey == key {
		return // a refused start must not retry on every frame
	}
	a.coverStartKey = key
	dir := a.draftWorkspace
	if dir == "" {
		dir = project.Path
	}
	a.startACPSessionOn(tab, project, launch.Kind(kind), dir, "", "", false)
}

// syncCoverSession restarts the pre-started session when the cover's agent or
// workspace changes: slash commands and cwd belong to the running agent.
func (a *App) syncCoverSession() {
	tab := a.coverTab()
	if tab == nil {
		return
	}
	project, ok := a.project(tab.ProjectID)
	if !ok {
		return
	}
	dir := a.draftWorkspace
	if dir == "" {
		dir = project.Path
	}
	kind := a.draftAgentKind()
	if kind == "" || (kind == tab.AgentKind && dir == tab.WorkspacePath) {
		return
	}
	a.coverStartKey = ""
	a.agentClose(tab)
	a.runs.RevertBlank(tab)
	a.startACPSessionOn(tab, project, launch.Kind(kind), dir, "", "", false)
}

// sendCover hands the cover's draft to its pre-started session; the first
// timeline entry turns the cover into the conversation view.
func (a *App) sendCover(tab *Tab) {
	if tab.agentStatus == acpservice.StatusStarting {
		a.status = t("Agent 正在启动，稍候再发送。", "The agent is still starting; send in a moment.")
		return
	}
	if a.draftNewWorktree {
		// The worktree only exists once a launch creates it: hand the draft
		// back to the launch path, which makes it and starts there.
		a.draft = tab.agentDraft
		tab.agentDraft = ""
		a.closeTab(tab.ID)
		a.startDraft()
		return
	}
	if len(a.draftAttachments) > 0 {
		a.agentAddFiles(tab, a.draftAttachments)
		a.draftAttachments = nil
	}
	tab.cover = false // the same tab becomes the conversation from here on
	tab.Title = fallback(tab.agentSession, "", tab.AgentName)
	a.agentSend(tab)
}
