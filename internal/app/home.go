package app

import (
	"fmt"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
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
	return tab.Term() == nil
}

// homeInkTarget is where the wash sits: 0 showing on the empty cover, 1 gone
// once the cover draft has text, and a soft translucent veil during an active
// ACP conversation so the ink stays as quiet paper texture without competing
// with message contrast.
func (a *App) homeInkTarget() float32 {
	if tab := a.runs.Get(a.activeTab); tab != nil && tab.IsAgent() && !tab.cover && (a.frontKind() == "run" || a.centerChat()) {
		if a.palette.Dark {
			return 0.66
		}
		return 0.72
	}
	if strings.TrimSpace(*a.homeDraft()) != "" || len(a.draftAttachments) > 0 || len(a.draftImages) > 0 {
		return 1
	}
	return 0
}

// drawHomeInk paints the wash at the top of the middle card. The card calls it
// between its own fill and its children, so the art sits under every control and
// takes no pointer events of its own; fading it means veiling it in the card's
// ground, the terminal theme's, as the wash now fades to that ground.
func (a *App) drawHomeInk(p *ui.Painter, r ui.Rect, fade float32) {
	// Studio uses the same quiet surface as Crew; keep legacy Agent theme artwork for its separate view.
	if a.mode() == workspace.Code {
		return
	}
	art := homeArt(a.palette.Dark)
	if art == nil {
		return
	}
	ground := a.terminalGround()
	veilOf := func(alpha float32) s.Color {
		return s.RGBA(ground.R, ground.G, ground.B, alpha)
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
func (a *App) homeEmpty() {
	tk := homeTokensFor(a.palette.Dark)
	ui.ScrollView().TrackScroll(a.scrollState("home-empty")).Style(s.Grow(1)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(homeTopInset, homeSideInset, homeSideInset, homeSideInset), s.Align(s.Center)).Children(func() {
			// The column is a fixed measure, centred in a wider card: the wash
			// stays a full-width backdrop while the type keeps its line length.
			column := ui.Column().Style(s.MaxWidth(homeColumnWidth), s.Width(s.Fill), s.Align(s.Center))
			column.Children(func() {
				ui.Box().Style(s.Width(homeMarkSize), s.Height(homeMarkSize), s.Radius(homeMarkRadius), s.Background(tk.Mark), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					ui.Text("</>").Style(s.Font(homeMonoFont), s.FontSize(homeMarkGlyphSize), s.FontWeight(s.Bold), s.TextColor(tk.MarkGlyph))
				})
				ui.Box().Style(s.Height(homeTitleGap))
				ui.Text(t("一张白纸，从哪儿下笔？", "A clean slate. Where do we start?")).
					Style(s.FontSize(homeTitleSize), s.FontWeight(s.Bold), s.LetterSpacing(homeTitleSpacing), s.TextColor(tk.Text))
				ui.Box().Style(s.Height(homePickerGap))
				a.homeProjectPicker(tk)
				ui.Text(a.activeProjectPath()).Style(s.Font(homeMonoFont), s.FontSize(homePathSize), s.TextColor(tk.Path), s.Padding(homePathPadY, 0, homePathPadY, 0))
				ui.Box().Style(s.Height(homeCardGap))
				a.watchCoverSession()
				a.homeComposer()
				project, ok := a.project(a.activeProject)
				if !ok {
					return
				}
				a.homeRecent(project, tk)
			})
		})
	})
}

// homeProjectPicker names the project the next session will start in, and opens
// the same menu the rail's projects do.
func (a *App) homeProjectPicker(tk homeTokens) {
	switcher := ui.ButtonBase().Style(s.Padding(homePickerPadY, homePickerPadX), s.Radius(homePickerRadius), s.Gap(homePickerIconGap)).Label(a.activeProjectName())
	switcher.Style(s.Hover(s.Background(tk.Hover)))
	switcher.Children(func() {
		ui.Text(a.activeProjectName()).Style(s.FontSize(homePickerSize), s.TextColor(tk.Muted))
		if svg := Chrome("chevron-down"); svg != nil {
			ui.Icon(svg).Style(s.Width(homePickerChevron), s.Height(homePickerChevron), s.TextColor(tk.Muted))
		}
	})
	if a.mode() == workspace.Code {
		switcher.OnClick(a.openProjectPicker)
		return
	}
	switcher.PopoverMenuButton(func(m *ui.Menu) {
		// Same grouping as the rail's switcher: local first, then one section
		// per SSH host, each headed by its name.
		groups := a.railGroups()
		remotes := make([]string, len(groups))
		for i, group := range groups {
			remotes[i] = group.projects[0].Remote
		}
		hosts := hostOrder(remotes)
		for hi, host := range hosts {
			if len(hosts) > 1 {
				if hi > 0 {
					m.Separator()
				}
				m.Item(hostLabel(host)).Disabled(true)
			}
			for _, group := range groups {
				if group.projects[0].Remote != host {
					continue
				}
				m.Item(group.name).Checked(a.activeProject == group.projects[0].ID).OnClick(func() {
					a.switchProject(group.projects[0].ID)
					a.loadSessions(group.projects[0].ID)
				})
			}
		}
		if project, ok := a.project(a.activeProject); ok {
			m.Separator()
			m.Item(t("重命名当前项目…", "Rename current project…")).OnClick(func() {
				a.beginRename(project)
			})
		}
	})
}

// homeComposer is the shared input card, with the cover session as its tab.
func (a *App) homeComposer() {
	type homeComposerKey struct {
		tab       *Tab
		agentKind string
		workspace string
	}
	watchUI(func() homeComposerKey {
		tab := a.coverTab()
		if tab == nil {
			return homeComposerKey{}
		}
		return homeComposerKey{tab: tab, agentKind: tab.AgentKind, workspace: tab.WorkspacePath}
	}, func(k homeComposerKey) {
		a.agentComposerView(k.tab)
	})
}

// homeAttachButton picks the files the prompt will carry.
func (a *App) homeAttachButton(tk homeTokens) {
	button := ui.ButtonBase().Style(s.Width(homeControlSize), s.Height(homeControlSize), s.Radius(homeControlRadius), s.NoShrink(true)).
		Label(t("添加附件", "Add attachments"))
	button.Style(s.Hover(s.Background(tk.Hover)))
	button.Children(func() {
		if svg := Chrome("plus"); svg != nil {
			ui.Icon(svg).Style(s.Width(homeControlGlyph), s.Height(homeControlGlyph), s.TextColor(tk.Muted))
		}
	})
	button.OnClick(func() {
		a.pickAttachments()
	})
}

// homeRewriteButton has the model turn the draft into a prompt for the agent.
func (a *App) homeRewriteButton(tk homeTokens) {
	button := ui.ButtonBase().Style(s.Width(homeControlSize), s.Height(homeControlSize), s.Radius(homeControlRadius), s.NoShrink(true)).
		Label(t("让 AI 把这段话改写成给 Agent 的提示", "Have AI rewrite this into an agent prompt"))
	button.Style(s.Hover(s.Background(tk.Hover)))
	button.Children(func() {
		if svg := Chrome("sparkles"); svg != nil {
			ui.Icon(svg).Style(s.Width(homeControlGlyph), s.Height(homeControlGlyph), s.TextColor(tk.Muted))
		}
	})
	button.OnClick(func() {
		if !a.rewriteBusy {
			a.rewriteDraft()
		}
	})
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
func (a *App) homeRecent(project projects.Project, tk homeTokens) {
	watchUI(func() string { return fmt.Sprintf("%s|%v", project.ID, a.sessionsOf(project.ID)) }, func(string) {
		a.homeRecentView(project, tk)
	})
}

func (a *App) homeRecentView(project projects.Project, tk homeTokens) {
	titled := make([]agentsession.AgentSession, 0, len(a.sessionsOf(project.ID)))
	for _, session := range a.sessionsOf(project.ID) {
		if homeSessionTitle(session) != "" {
			titled = append(titled, session)
		}
	}
	if len(titled) == 0 {
		return
	}
	ui.Box().Style(s.Height(homeRecentTop))
	ui.Column().Style(s.Width(s.Fill), s.Gap(homeRecentListGap)).Children(func() {
		ui.Text(t("继续上次", "Continue")).Style(s.FontSize(homeRecentHeadSize), s.TextColor(tk.Muted), s.Padding(0, homeRecentHeadPad))
		for _, session := range firstN(titled, homeRecentLimit) {
			a.homeRecentRow(project, session, tk)
		}
	})
}

// homeRecentRow is one line of "继续上次": the agent's mark, the title, and how
// long ago the session ran. Only a double click opens it: a stray single click
// must not resume a conversation.
func (a *App) homeRecentRow(project projects.Project, session agentsession.AgentSession, tk homeTokens) {
	title := homeSessionTitle(session)
	if title == "" {
		return
	}
	row := ui.Row().Key("recent:"+session.StableIdentity()).Style(s.Width(s.Fill), s.Height(homeRecentRow), s.Padding(0, homeRecentRowPad), s.Gap(homeRecentRowGap), s.Radius(homeRecentRadius), s.Align(s.Center))
	row.Style(s.Hover(s.Background(tk.Hover)))
	row.Children(func() {
		AgentMark(string(session.Agent), homeAgentMarkSize, agentColor(a.palette, session.Agent))
		ui.Text(title).Style(s.FontSize(homeRecentTitle), s.TextColor(tk.Text), s.Grow(1), s.MaxLines(1), s.Ellipsis("…"))
		ui.Text(relative(session.LastActiveAt)).Style(s.FontSize(homeRecentTime), s.TextColor(tk.Muted))
	})
	row.OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind == ui.PointerPress && ev.Button == 0 && ev.Clicks == 2 {
			a.openSession(project, session)
		}
	})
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

// retargetCover moves the blank page onto the project in front. The strip is
// global, so the cover tab outlives a project switch still bound to the old
// project: its agent, model menus and first send would stay the old project's.
// Rebinding drops the old pre-start and menus; ensureCoverSession then starts
// (or loads the catalog of) the new project's agent.
func (a *App) retargetCover() {
	tab := a.runs.Get(a.activeTab)
	if tab == nil || a.activeProject == "" || tab.ProjectID == a.activeProject || tab.Term() != nil {
		return
	}
	if tab.IsAgent() && (!tab.cover || len(tab.agentEntries) > 0) {
		return // a conversation keeps the project it started in
	}
	project, ok := a.project(a.activeProject)
	if !ok {
		return
	}
	if tab.cover {
		a.agentClose(tab) // against the old project's host, before the rebind
		a.runs.RevertBlank(tab)
	}
	tab.agentConfig = nil
	tab.agentModes = nil
	tab.agentCommands = nil
	tab.agentCurrentMode = ""
	tab.pendingConfig = nil
	tab.remote = project.Remote
	a.runs.Retarget(tab, project.ID, project.Path)
	a.coverStartKey = ""
	a.coverFails = 0
	a.coverError = ""
	a.coverStartedAt = time.Time{}
}

// ensureCoverSession pre-starts the ACP session the cover composes into, so
// slash commands and the agent's menus work before the first message.
func (a *App) ensureCoverSession() {
	a.retargetCover()
	if a.coverTab() != nil {
		return
	}
	tab := a.runs.Get(a.activeTab)
	if tab == nil {
		a.ensureBlankTab()
		tab = a.runs.Get(a.activeTab)
	}
	if tab == nil || tab.Term() != nil || tab.IsAgent() {
		return // a conversation or a shell terminal draws itself, not the cover
	}
	project, ok := a.project(a.activeProject)
	if !ok {
		return
	}
	// A remote scope must answer before a cover picks an agent: until the
	// backend's settings are cached every agent reads as disabled, and starting
	// through that gap would report "not enabled" for one that is.
	if !a.settingsScopeReady(project.Remote) {
		return
	}
	kind := a.draftAgentKind()
	if kind == "" {
		return
	}
	// Remote covers pre-start too, once the host backend is up (acpEnabledFor
	// reads its cached settings): the blank page carries the agent's model,
	// effort and permission menus before the first message, as local does.
	if project.Remote == "" && a.agentRPC == nil {
		return // no daemon yet (headless render): nothing to pre-start
	}
	key := project.ID + "|" + kind + "|" + a.draftWorkspace
	if a.coverStartKey != key {
		a.coverStartKey = key
		a.coverFails = 0
		a.coverError = ""
		a.coverStartedAt = time.Time{}
	}
	if a.coverFails >= 3 {
		return // a persistently refused start must not respawn every frame
	}
	if a.coverClosing {
		return // the previous session's close must land before the retry
	}
	dir := a.draftWorkspace
	if dir == "" {
		dir = project.Path
	}
	// A fresh catalog answers the menus with no session at all; only a missing
	// or stale one pays for a pre-start.
	if a.coverFromCatalog(tab, project.Remote, kind, dir) {
		return
	}
	// The daemon outlives app runs: a stale session under this tab id (last
	// run's cover) would answer busy. Close it once per choice; the gate orders
	// the start behind the ack.
	if a.coverPreClosed != key {
		a.coverPreClosed = key
		a.closeCoverSession(tab)
		if a.coverClosing {
			return
		}
	}
	a.startACPSessionOn(tab, project, launch.Kind(kind), dir, "", "", false)
}

// syncCoverSession restarts the pre-started session when the cover's agent or
// workspace changes: slash commands and cwd belong to the running agent.
func (a *App) syncCoverSession() {
	// An explicit agent or workspace choice deserves a fresh try even when a
	// failed pre-start left no cover behind to restart.
	a.coverFails = 0
	a.coverError = ""
	a.coverStartedAt = time.Time{}
	a.coverStartKey = ""
	tab := a.coverTab()
	if tab == nil {
		a.ensureCoverSession()
		return
	}
	project, ok := a.project(tab.ProjectID)
	if !ok {
		return
	}
	if !a.settingsScopeReady(project.Remote) {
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
	a.agentClose(tab)
	a.runs.RevertBlank(tab)
	tab.agentConfig = nil
	tab.agentModes = nil
	tab.agentCommands = nil
	tab.agentCurrentMode = ""
	tab.pendingConfig = nil
	if a.coverFromCatalog(tab, project.Remote, kind, dir) {
		return
	}
	a.startACPSessionOn(tab, project, launch.Kind(kind), dir, "", "", false)
}

// retryCoverSession forces a clean cover pre-start for the active agent.
func (a *App) retryCoverSession() {
	a.coverFails = 0
	a.coverError = ""
	a.coverStartKey = ""
	a.coverStartedAt = time.Time{}
	a.coverPreClosed = ""
	if tab := a.coverTab(); tab != nil {
		a.agentClose(tab)
		a.runs.RevertBlank(tab)
		tab.agentConfig = nil
		tab.agentModes = nil
		tab.agentCommands = nil
		tab.agentCurrentMode = ""
		tab.pendingConfig = nil
	}
	a.ensureCoverSession()
	a.refreshModel()
}

// watchCoverSession re-runs ensureCoverSession whenever cover lifecycle state
// changes (e.g. close ack landed, remote settings became ready, or a transient
// start failure reverted the cover) without remounting the composer input.
func (a *App) watchCoverSession() {
	type coverWakeKey struct {
		tabID      string
		projectID  string
		agentKind  string
		workspace  string
		closing    bool
		fails      int
		scopeReady bool
		hasCover   bool
	}
	watchUI(func() coverWakeKey {
		remote := ""
		if p, ok := a.project(a.activeProject); ok {
			remote = p.Remote
		}
		return coverWakeKey{
			tabID:      a.activeTab,
			projectID:  a.activeProject,
			agentKind:  a.draftAgentKind(),
			workspace:  a.draftWorkspace,
			closing:    a.coverClosing,
			fails:      a.coverFails,
			scopeReady: a.settingsScopeReady(remote),
			hasCover:   a.coverTab() != nil,
		}
	}, func(coverWakeKey) {
		a.ensureCoverSession()
	})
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
		a.setDraft(tab.agentDraft)
		tab.agentDraft = ""
		for _, att := range tab.agentAttachments {
			if att.IsImage {
				a.draftImages = append(a.draftImages, att)
			} else if att.Path != "" {
				a.addDraftAttachments([]string{att.Path})
			}
		}
		a.draftPasted = append(a.draftPasted, tab.agentPasted...)
		a.closeTab(tab.ID)
		a.startDraft()
		return
	}
	if len(a.draftAttachments) > 0 {
		a.agentAddFiles(tab, a.draftAttachments)
		a.draftAttachments = nil
	}
	if len(a.draftPasted) > 0 {
		tab.agentPasted = append(tab.agentPasted, a.draftPasted...)
		a.draftPasted = nil
	}
	if tab.agentSession == "" {
		// Catalog-only cover: the first send pays for the session, carrying the
		// draft as its first prompt and the menu picks as start params.
		text := strings.TrimSpace(tab.agentDraft)
		if tab.agentSlashCmd != "" {
			text = strings.TrimSpace("/" + tab.agentSlashCmd + " " + text)
		}
		text = pastedPrompt(text, tab.agentPasted)
		atts := tab.agentAttachments
		if text == "" && len(atts) == 0 {
			return
		}
		tab.agentDraft = ""
		tab.agentAttachments = nil
		tab.agentPasted = nil
		tab.agentSlashCmd = ""
		project, ok := a.project(tab.ProjectID)
		if !ok {
			return
		}
		dir := tab.WorkspacePath
		if dir == "" {
			dir = project.Path
		}
		a.startACPSessionOn(tab, project, launch.Kind(tab.AgentKind), dir, text, "", false, atts...)
		tab.cover = false
		tab.Title = fallback("", text, tab.AgentName)
		return
	}
	tab.cover = false // the same tab becomes the conversation from here on
	tab.Title = fallback(tab.agentSession, "", tab.AgentName)
	a.agentSend(tab)
}
