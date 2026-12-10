package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

// decodeBase64 reads the base64 payload an image block carries.
func decodeBase64(s string) ([]byte, error) { return base64.StdEncoding.DecodeString(s) }

// The agent conversation's own measure: a reading column centred in the card,
// cards a touch tighter than the home cover, and a composer that reads as one
// input rather than a row of loose controls.
const (
	agentColumnWidth float32 = 860
	agentCardRadius  float32 = 10
	agentGap         float32 = 14
	agentChipH       float32 = 24
	agentChipRadius  float32 = 7
	agentChipFont    float32 = 11.5
	agentBodyFont    float32 = 13
	agentSmallFont   float32 = 11.5
)

// thoughtOpen and toolOpen return the stable disclosure state of one entry.
func (t *Tab) thoughtOpen(i int) *bool {
	if t.agentThoughtOpen == nil {
		t.agentThoughtOpen = map[int]*bool{}
	}
	if t.agentThoughtOpen[i] == nil {
		t.agentThoughtOpen[i] = new(bool)
	}
	return t.agentThoughtOpen[i]
}

func (t *Tab) processOpen(i int) *bool {
	if t.agentProcessOpen == nil {
		t.agentProcessOpen = map[int]*bool{}
	}
	if t.agentProcessCollapsed == nil {
		t.agentProcessCollapsed = map[int]bool{}
	}
	if t.agentProcessOpen[i] == nil {
		// Open by default so a running turn can be watched; the conclusion
		// auto-collapses it once.
		t.agentProcessOpen[i] = new(bool)
		*t.agentProcessOpen[i] = true
	}
	return t.agentProcessOpen[i]
}

func (t *Tab) toolOpen(i int) *bool {
	if t.agentToolOpen == nil {
		t.agentToolOpen = map[int]*bool{}
	}
	if t.agentToolOpen[i] == nil {
		t.agentToolOpen[i] = new(bool)
	}
	return t.agentToolOpen[i]
}

// agentTabView is the middle column for an ACP conversation: a session toolbar,
// the timeline, the turn's change summary, the composer and a status bar.
func (a *App) agentTabView(c *ui.Context, tab *Tab) {
	a.focusedTerm = nil
	// The empty page's language carries into the conversation: the wash stays,
	// messages and composer sit flat on it, no boxes.
	running := tab.agentStatus == acpservice.StatusRunning || tab.agentStatus == acpservice.StatusStarting
	if running || agentActivityActive(tab) {
		c.After(120 * time.Millisecond)
	}
	ui.Column(c).Grow(1).MinHeight(0).Children(func() {
		a.agentTranscript(c, tab)
		if !tab.agentList.AtEnd() && tab.agentUnread > 0 {
			ui.Row(c).Justify(ui.End).Padding(0, 18, 4, 18).Children(func() {
				if ui.Button(c, fmt.Sprintf(t("↓ 回最新 (%d)", "↓ Latest (%d)"), tab.agentUnread)).FontSize(11).Clicked() {
					tab.agentList.ScrollToEnd()
					tab.agentUnread = 0
				}
			})
		}
		a.agentActivityBar(c, tab)
		a.agentChangesBar(c, tab)
		ui.Column(c).FillWidth().Padding(6, 16, 12, 16).Gap(6).AlignItems(ui.Center).Children(func() {
			a.agentComposerView(c, tab)
		})
	})
}

// agentTimelineItem is one row of the transcript: a single entry, or a run of
// thinking + tool calls folded into one collapsible process block.
type agentTimelineItem struct {
	start, end int
	grouped    bool
}

func agentTimelineItems(entries []acp.Entry) []agentTimelineItem {
	var items []agentTimelineItem
	for i := 0; i < len(entries); {
		kind := entries[i].Kind
		if kind == acp.EntryThought || kind == acp.EntryTool {
			j := i
			for j < len(entries) && (entries[j].Kind == acp.EntryThought || entries[j].Kind == acp.EntryTool) {
				j++
			}
			items = append(items, agentTimelineItem{i, j, true})
			i = j
			continue
		}
		items = append(items, agentTimelineItem{i, i + 1, false})
		i++
	}
	return items
}

// agentTranscript draws the timeline as a virtual list: only the rows the
// place shows are built each frame, so a thousand-message session scrolls
// like a ten-message one. FollowEnd keeps the tail in view while the reader
// sits at the bottom; the process block stays open while the turn runs and
// auto-collapses once a conclusion follows.
func (a *App) agentTranscript(c *ui.Context, tab *Tab) {
	if tab.agentList == nil {
		tab.agentList = &ui.ListState{FollowEnd: true, FollowAnimation: &ui.Smooth}
	}
	items := agentTimelineItems(tab.agentEntries)
	n := len(items)
	if tab.agentRequest != nil {
		n++
	}
	live := tab.agentStatus == acpservice.StatusRunning || tab.agentStatus == acpservice.StatusStarting
	if live {
		n++ // the DSH-style "still working" line pinned to the tail
	}
	if n == 0 {
		n = 1 // the empty state
	}
	ui.List(c, tab.agentList, n, func(i int) {
		// A centred reading column: equal air on both sides.
		ui.Column(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Column(c).FillWidth().MaxWidth(agentColumnWidth).Children(func() {
				switch {
				case i < len(items):
					it := items[i]
					if it.grouped {
						a.agentProcessGroup(c, tab, it.start, tab.agentEntries[it.start:it.end], agentHasConclusionAfter(tab.agentEntries, it.end))
					} else {
						a.agentEntryView(c, tab, it.start, tab.agentEntries[it.start])
					}
				case i == len(items) && tab.agentRequest != nil:
					a.agentRequestCard(c, tab)
				case live && i == n-1:
					a.agentLiveRow(c, tab)
				default:
					a.agentEmptyState(c, tab)
				}
			})
		})
	}).Grow(1).MinHeight(0).Padding(18, 18, 12, 18).Gap(agentGap)
}

// agentHasConclusionAfter reports whether an agent answer follows the process
// block, i.e. the turn has produced its conclusion.
func agentHasConclusionAfter(entries []acp.Entry, from int) bool {
	for _, e := range entries[from:] {
		if e.Kind == acp.EntryAgent {
			return true
		}
	}
	return false
}

// agentProcessGroup is the collapsible "thinking + tools" region of one turn:
// a master line carrying the workspace once and the block's total span, then
// one single-line step per entry, each opening a light drawer on demand.
func (a *App) agentProcessGroup(c *ui.Context, tab *Tab, start int, group []acp.Entry, concluded bool) {
	p := a.palette
	open := tab.processOpen(start)
	// Auto-collapse once when the conclusion lands; the user may reopen after.
	if concluded && !tab.agentProcessCollapsed[start] {
		*open = false
		tab.agentProcessCollapsed[start] = true
	}
	running := tab.agentStatus == acpservice.StatusRunning || tab.agentStatus == acpservice.StatusStarting
	label := fmt.Sprintf(t("思考与工具 · %d 步", "Thinking & tools · %d steps"), len(group))
	if running && !concluded {
		label = fmt.Sprintf(t("正在思考与执行 · %d 步", "Thinking & running · %d steps"), len(group))
	}
	ui.Column(c).FillWidth().Children(func() {
		row := ui.Row(c).FillWidth().Height(26).Padding(0, 6).Gap(6).Radius(6).AlignItems(ui.Center)
		if row.Hovered() {
			row.Background(p.Hover)
		}
		row.Children(func() {
			chevron := "chevron-right"
			if *open {
				chevron = "chevron-down"
			}
			if svg := Chrome(chevron); svg != nil {
				ui.Icon(c, svg).Size(11, 11).TextColor(p.Faint)
			}
			ui.Text(c, label).FontSize(12.5).TextColor(p.Ink)
			// The workspace reads once here, not on every step below.
			if project, ok := a.project(tab.ProjectID); ok {
				ui.Row(c).Height(18).Padding(0, 6).Gap(4).Radius(5).Background(p.Chip).AlignItems(ui.Center).Children(func() {
					if svg := Chrome("folder"); svg != nil {
						ui.Icon(c, svg).Size(10, 10).TextColor(p.Faint)
					}
					ui.Text(c, shortPath(project.Path)).Font(homeMonoFont).FontSize(10).TextColor(p.Muted)
				})
			}
			ui.Spacer(c)
			if span := agentGroupSpan(group); span > 0 {
				dot := p.Green
				if running && !concluded {
					dot = p.Brand
				}
				ui.Box(c).Width(5).Height(5).Radius(2.5).Background(dot)
				ui.Text(c, t("总耗时 ", "total ")+agentDuration(span)).Font(homeMonoFont).FontSize(10.5).TextColor(p.Faint)
			}
		})
		if row.Clicked() {
			*open = !*open
		}
		if *open {
			ui.Column(c).FillWidth().Gap(1).Padding(2, 0, 4, 0).Children(func() {
				for k, e := range group {
					a.agentEntryView(c, tab, start+k, e)
				}
			})
		}
	})
}

// agentGroupSpan is the wall time a process block covers, first start to last
// end; zero while nothing in it has finished yet.
func agentGroupSpan(group []acp.Entry) int64 {
	var start, end int64
	for _, e := range group {
		st, en := e.StartedMs, e.EndedMs
		if e.Tool != nil {
			st, en = e.Tool.StartedMs, e.Tool.EndedMs
		}
		if st > 0 && (start == 0 || st < start) {
			start = st
		}
		if en > end {
			end = en
		}
	}
	if start == 0 || end <= start {
		return 0
	}
	return end - start
}

func (a *App) agentEmptyState(c *ui.Context, tab *Tab) {
	p := a.palette
	ui.Column(c).FillWidth().Gap(6).Padding(24, 0).Children(func() {
		ui.Text(c, tab.AgentName).FontSize(16).Bold().TextColor(p.Ink)
		ui.Text(c, t("描述一个任务开始对话。输入 / 选择命令，附上文件或图片，随时切换模型与思考强度。",
			"Describe a task to begin. Type / for commands, attach files or images, and switch model or effort any time.")).
			FontSize(12.5).TextColor(p.Muted)
		if tab.agentStatus == acpservice.StatusStarting {
			ui.Text(c, agentStatusText(tab.agentStatus)).FontSize(12).TextColor(p.Faint)
			// Skeleton bars while the handshake runs, not a blank hole.
			ui.Column(c).Gap(8).Padding(12, 0).Children(func() {
				for _, w := range []float32{220, 320, 180} {
					ui.Box(c).Width(w).Height(10).Radius(5).Background(p.Hover)
				}
			})
		}
	})
}

// agentConfigButton draws one session setting as a menu button: the current
// value's name, and a check beside it in the list of the agent's options.
func (a *App) agentConfigButton(c *ui.Context, tab *Tab, category, icon string) ui.Element {
	if tab == nil {
		tab = &Tab{} // no session yet: the chip still draws its default
	}
	opt, ok := acp.FindConfig(tab.agentConfig, category)
	hasOptions := ok && len(opt.Options) > 0
	p := a.palette
	label := t("默认", "Default")
	if hasOptions {
		label = configValueName(opt, opt.CurrentValue)
	}
	button := ui.ButtonBase(c).Height(agentChipH).Padding(0, 8).Gap(5).Radius(agentChipRadius).
		Background(p.Chip).Label(opt.Name)
	if button.Hovered() {
		button.Background(p.ChipHover)
	}
	button.Children(func() {
		if svg := Chrome(icon); svg != nil {
			ui.Icon(c, svg).Size(12, 12).TextColor(p.Muted)
		}
		ui.Text(c, label).FontSize(agentChipFont).TextColor(p.Ink).MaxWidth(150).SingleLine().Ellipsis("…")
		if svg := Chrome("chevron-down"); svg != nil {
			ui.Icon(c, svg).Size(10, 10).TextColor(p.Faint)
		}
	})
	if !hasOptions {
		// Nothing fetched (yet): one checked default, the agent decides.
		button.PopoverMenuButton(func(m *ui.Menu) {
			m.Item(t("默认（由 Agent 决定）", "Default (agent decides)")).Checked(true)
		})
		return button
	}
	if category == "model" {
		// Dozens of models would span the window as a menu: a capped popover
		// with a search field and provider groups instead.
		if button.Clicked() {
			tab.modelPickerOpen = !tab.modelPickerOpen
		}
		ui.Popover(c, button, &tab.modelPickerOpen, func() {
			a.agentModelPicker(c, tab, opt)
		})
		return button
	}
	button.PopoverMenuButton(func(m *ui.Menu) {
		for _, v := range opt.Options {
			name := v.Name
			if name == "" {
				name = acp.HumanValue(v.Value)
			}
			if m.Item(name).Checked(v.Value == opt.CurrentValue).Chosen() {
				a.agentSetConfig(tab, opt.ID, v.Value)
			}
		}
	})
	return button
}

// agentModelPicker lists the agent's models in a scroll of capped height,
// grouped by the provider prefix of their value and filtered by the search
// field: a provider's dozens of models must not span the window.
func (a *App) agentModelPicker(c *ui.Context, tab *Tab, opt acp.ConfigOption) {
	p := a.popoverPalette()
	query := strings.ToLower(strings.TrimSpace(tab.modelQuery))
	type modelGroup struct {
		name  string
		items []acp.ConfigValue
	}
	var groups []modelGroup
	groupAt := map[string]int{}
	for _, v := range opt.Options {
		name := v.Name
		if name == "" {
			name = acp.HumanValue(v.Value)
		}
		if query != "" && !strings.Contains(strings.ToLower(name), query) &&
			!strings.Contains(strings.ToLower(v.Value), query) {
			continue
		}
		provider := v.Value
		if i := strings.IndexByte(provider, '/'); i >= 0 {
			provider = provider[:i]
		} else {
			provider = t("其他", "Other")
		}
		gi, ok := groupAt[provider]
		if !ok {
			gi = len(groups)
			groupAt[provider] = gi
			groups = append(groups, modelGroup{name: provider})
		}
		groups[gi].items = append(groups[gi].items, v)
	}
	ui.Column(c).Width(300).Padding(4).Gap(4).Children(func() {
		ui.SearchField(c, &tab.modelQuery).Label(t("搜索模型", "Search models")).
			Placeholder(t("搜索模型…", "Search models…"))
		ui.Scroll(c).MaxHeight(320).Children(func() {
			ui.Column(c).Gap(1).Children(func() {
				if len(groups) == 0 {
					ui.Text(c, t("没有匹配的模型", "No matching models")).FontSize(12).
						TextColor(p.Muted).Padding(6, 8)
					return
				}
				for _, g := range groups {
					ui.Text(c, g.name).FontSize(10.5).TextColor(p.Faint).Padding(6, 8, 2, 8)
					for _, v := range g.items {
						name := v.Name
						if name == "" {
							name = acp.HumanValue(v.Value)
						}
						row := ui.Row(c).Height(26).Padding(0, 8).Gap(6).Radius(rowRadius).AlignItems(ui.Center)
						if row.Hovered() {
							row.Background(p.Hover)
						}
						row.Children(func() {
							ui.Text(c, name).FontSize(12).TextColor(p.Ink).Grow(1).MaxLines(1).Ellipsis("…")
							if v.Value == opt.CurrentValue {
								if svg := Chrome("check"); svg != nil {
									ui.Icon(c, svg).Size(11, 11).TextColor(p.Ink)
								}
							}
						})
						if row.Clicked() {
							a.agentSetConfig(tab, opt.ID, v.Value)
							tab.modelPickerOpen = false
						}
					}
				}
			})
		})
	})
}

func configValueName(opt acp.ConfigOption, value string) string {
	for _, v := range opt.Options {
		if v.Value == value {
			if v.Name != "" {
				return v.Name
			}
			return acp.HumanValue(v.Value)
		}
	}
	if value == "" {
		return opt.Name
	}
	return acp.HumanValue(value)
}

func agentTokens(u *acp.Usage) string {
	return fmt.Sprintf("%s / %s", kTokens(u.Used), kTokens(u.Size))
}

func kTokens(n uint64) string {
	if n >= 1000 {
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	}
	return fmt.Sprintf("%d", n)
}

// agentEntryView draws one timeline entry by its kind.
func (a *App) agentEntryView(c *ui.Context, tab *Tab, index int, entry acp.Entry) {
	switch entry.Kind {
	case acp.EntryUser:
		a.agentUserCard(c, tab, index, entry)
	case acp.EntryAgent:
		a.agentMessageView(c, tab, index, entry)
	case acp.EntryThought:
		a.agentThoughtCard(c, tab, index, entry)
	case acp.EntryTool:
		a.agentToolCard(c, tab, index, entry.Tool)
	case acp.EntryPlan:
		a.agentPlanCard(c, entry)
	case acp.EntryError:
		a.agentErrorCard(c, entry)
	}
}

func (a *App) agentUserCard(c *ui.Context, tab *Tab, index int, entry acp.Entry) {
	p := a.palette
	// The user's turn is a right-aligned card: a raised bubble with a hairline
	// edge tells it from the agent's flat markdown at a glance.
	ui.Column(c).AlignSelf(ui.End).MaxWidth(560).Gap(6).Children(func() {
		if len(entry.Images) > 0 {
			// Pictures lead the turn and hug the right edge, like the bubble.
			ui.Row(c).Justify(ui.End).Children(func() {
				a.agentImageRow(c, tab, index, 0, entry.Images)
			})
		}
		if entry.Text != "" {
			ui.Column(c).Padding(9, 12).Radius(agentCardRadius).
				Background(p.Raised).Border(1, p.Hairline).Children(func() {
				ui.Text(c, entry.Text).FontSize(agentBodyFont).TextColor(p.Ink).Selectable()
			})
		}
		if len(entry.Attachments) > 0 {
			ui.Row(c).Gap(6).Justify(ui.End).Children(func() {
				for _, name := range entry.Attachments {
					a.agentFileChip(c, nil, name, "", false)
				}
			})
		}
	})
}

func (a *App) agentMessageView(c *ui.Context, tab *Tab, index int, entry acp.Entry) {
	p := a.palette
	theme := markdown.DefaultTheme(p.Theme())
	theme.Link = p.Brand
	theme.FontSize = agentBodyFont
	// The agent's turn is flat markdown on the wash, spanning the reading
	// column. Its own Selectable scope (no ShareSelection without a container)
	// is what lets the reader drag-select and copy any passage.
	ui.Column(c).AlignSelf(ui.Start).FillWidth().Gap(4).Children(func() {
		markdown.View(c, entry.Text, &markdown.Options{
			Theme: theme, OnLink: a.openPreviewLink, WrapCode: true,
		})
		a.agentImageRow(c, tab, index, 0, entry.Images)
		running := tab.agentStatus == acpservice.StatusRunning || tab.agentStatus == acpservice.StatusStarting
		if running && index == len(tab.agentEntries)-1 {
			// A breathing caret says the turn is still writing. The box stays
			// mounted while it breathes: unmounting it shrinks the column and
			// the bottom-pinned timeline jumps twice a second.
			caret := ui.Box(c).Width(7).Height(agentBodyFont + 2).Radius(1).Label(t("正在写入", "Writing"))
			if (time.Now().UnixMilli()/500)%2 == 0 {
				caret.Background(p.Brand)
			}
		}
		if agentTurnConclusion(tab, index) {
			a.agentTurnFooter(c, tab, index, entry)
		}
	})
}

// agentTurnConclusion reports whether index is the last agent message of a
// turn that has finished: a later user message closed it, or the session is
// no longer working on it.
func agentTurnConclusion(tab *Tab, index int) bool {
	entries := tab.agentEntries
	for j := index + 1; j < len(entries); j++ {
		switch entries[j].Kind {
		case acp.EntryUser:
			return true
		case acp.EntryAgent:
			return false
		}
	}
	switch tab.agentStatus {
	case acpservice.StatusStarting, acpservice.StatusRunning, acpservice.StatusNeedsInput:
		return false
	}
	return true
}

// agentTurnSpan returns the turn's start and end stamps: the user message's
// start and the last end stamp before the next user message.
func agentTurnSpan(entries []acp.Entry, index int) (start, end int64) {
	for i := index; i >= 0; i-- {
		if entries[i].Kind == acp.EntryUser {
			start = entries[i].StartedMs
			break
		}
	}
	for j := index; j < len(entries) && entries[j].Kind != acp.EntryUser; j++ {
		if entries[j].EndedMs > end {
			end = entries[j].EndedMs
		}
	}
	return start, end
}

// agentTurnFooter closes a finished turn: a rule under the answer, then the
// copy button and what the turn cost in time, tokens and money.
func (a *App) agentTurnFooter(c *ui.Context, tab *Tab, index int, entry acp.Entry) {
	p := a.palette
	ui.Column(c).FillWidth().Gap(6).Padding(4, 0, 0, 0).Children(func() {
		ui.Divider(c)
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			button := ui.ButtonBase(c).Height(20).Padding(0, 6).Radius(6).
				Label(t("复制回复", "Copy reply")).Tooltip(t("复制回复", "Copy reply"))
			if button.Hovered() {
				button.Background(p.ChipHover)
			}
			button.Children(func() {
				if svg := Chrome("copy"); svg != nil {
					ui.Icon(c, svg).Size(12, 12).TextColor(p.Muted)
				}
			})
			if button.Clicked() {
				c.WriteClipboard(entry.Text)
				a.status = t("已复制回复", "Reply copied")
			}
			start, end := agentTurnSpan(tab.agentEntries, index)
			if start > 0 && end > start {
				ui.Text(c, agentDuration(end-start)).FontSize(10.5).TextColor(p.Faint)
			}
			if entry.Tokens > 0 {
				ui.Text(c, fmt.Sprintf(t("消耗 %s tokens", "%s tokens"), kTokens(entry.Tokens))).
					FontSize(10.5).TextColor(p.Faint)
			}
			if entry.Cost != nil {
				ui.Text(c, formatCost(entry.Cost)).FontSize(10.5).TextColor(p.Faint)
			}
		})
	})
}

func (a *App) agentImageRow(c *ui.Context, tab *Tab, index, base int, images []acp.Image) {
	if len(images) == 0 {
		return
	}
	ui.Row(c).Gap(8).Children(func() {
		for i, img := range images {
			key := [2]int{index, base + i}
			src, ok := tab.agentImages[key]
			if !ok {
				data, err := decodeBase64(img.Data)
				if err != nil {
					continue
				}
				src, err = ui.DecodeImage(data)
				if err != nil {
					continue
				}
				if tab.agentImages == nil {
					tab.agentImages = map[[2]int]ui.ImageSource{}
				}
				tab.agentImages[key] = src
			}
			// ponytail: first decode still runs on the main thread and the cache
			// lives until the session resets; move decoding to entry ingest if a
			// huge first picture ever janks a frame.
			if ui.Image(c, src).Width(160).Height(120).Fit(ui.Contain).Radius(6).Shrink(0).Clicked() {
				a.previewAttachmentData(fmt.Sprintf("%s %d", t("图片", "Image"), i+1), img.Data, img.MimeType)
			}
		}
	})
}

func (a *App) agentThoughtCard(c *ui.Context, tab *Tab, index int, entry acp.Entry) {
	p := a.palette
	open := tab.thoughtOpen(index)
	dur := ""
	if entry.EndedMs > entry.StartedMs && entry.StartedMs > 0 {
		dur = agentDuration(entry.EndedMs - entry.StartedMs)
	} else if tab.agentStatus == acpservice.StatusRunning && index == len(tab.agentEntries)-1 {
		dur = t("思考中…", "thinking…")
	}
	brief := strings.TrimSpace(strings.SplitN(entry.Text, "\n", 2)[0])
	a.agentStepRow(c, *open, func() { *open = !*open }, p.Faint, false, func() {
		ink := p.Muted
		if *open {
			ink = p.Ink
		}
		ui.Text(c, t("深度思考", "Reasoning")).FontSize(12).TextColor(ink)
		if brief != "" {
			ui.Text(c, "· "+brief).FontSize(11).TextColor(p.Faint).Grow(1).MaxLines(1).Ellipsis("…")
		}
	}, func() {
		if dur != "" {
			ui.Text(c, dur).Font(homeMonoFont).FontSize(10.5).TextColor(p.Faint)
		}
	})
	if *open {
		a.agentStepDrawer(c, func() {
			ui.Text(c, entry.Text).FontSize(12).TextColor(p.Muted).Selectable()
		})
	}
}

func (a *App) agentToolCard(c *ui.Context, tab *Tab, index int, tool *acp.Tool) {
	if tool == nil {
		return
	}
	p := a.palette
	open := tab.toolOpen(index)
	color := toolColor(p, tool.Status)
	core := agentCoreCommand(tool.Command)
	dur := ""
	if tool.EndedMs > tool.StartedMs && tool.StartedMs > 0 {
		dur = agentDuration(tool.EndedMs - tool.StartedMs)
	}
	// One quiet line at rest: the command that matters, its kind, and the
	// status dot with the span. Everything else lives in the drawer.
	a.agentStepRow(c, *open, func() { *open = !*open }, color, true, func() {
		if core != "" {
			ui.Text(c, core).Font(homeMonoFont).FontSize(11.5).TextColor(p.Ink).
				MaxLines(1).Ellipsis("…").Tooltip(tool.Command)
			ui.Text(c, "· "+toolKindLabel(tool.Kind)).FontSize(11).TextColor(p.Faint).MaxLines(1)
		} else {
			ui.Text(c, tool.Title).FontSize(12).TextColor(p.Ink).Grow(1).MaxLines(1).Ellipsis("…").Tooltip(tool.Title)
		}
	}, func() {
		if tool.Status == "pending" || tool.Status == "in_progress" || tool.Status == "running" {
			// A turning glyph instead of a static dot: the call is alive.
			frames := []string{"◐", "", "◑", "◒"}
			ui.Text(c, frames[(time.Now().UnixMilli()/120)%4]).FontSize(9.5).TextColor(color)
		} else {
			ui.Box(c).Width(5).Height(5).Radius(2.5).Background(color)
		}
		if dur != "" {
			ui.Text(c, dur).Font(homeMonoFont).FontSize(10.5).TextColor(p.Faint)
		}
	})
	if !*open {
		return
	}
	a.agentStepDrawer(c, func() {
		if tool.Command != "" {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, t("完整执行命令", "Full command")).FontSize(10).TextColor(p.Faint).Grow(1)
				a.agentCopyButton(c, t("复制命令", "Copy command"), tool.Command)
			})
			ui.Row(c).FillWidth().Padding(4, 8).Gap(6).Radius(6).
				Background(p.Raised).Border(1, p.Hairline).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "$").Font(homeMonoFont).FontSize(10.5).TextColor(p.Faint)
				ui.Text(c, tool.Command).Font(homeMonoFont).FontSize(10.5).TextColor(p.Muted).
					Grow(1).MaxLines(2).Ellipsis("…").Tooltip(tool.Command)
			})
		}
		if len(tool.Diffs) > 0 {
			ui.Row(c).Gap(4).Children(func() {
				for _, d := range tool.Diffs {
					a.agentDiffChip(c, tab, d)
				}
			})
		}
		if len(tool.Locations) > 0 {
			ui.Row(c).Gap(4).Children(func() {
				for _, loc := range tool.Locations {
					a.agentFileChip(c, tab, shortPath(loc), loc, true)
				}
			})
		}
		a.agentImageRow(c, tab, index, 1<<20, tool.Images)
		if tool.Output != "" {
			lines := strings.Split(strings.TrimRight(tool.Output, "\n"), "\n")
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, fmt.Sprintf(t("输出 (%d 行)", "Output (%d lines)"), len(lines))).FontSize(10).TextColor(p.Faint).Grow(1)
				a.agentCopyButton(c, t("复制输出", "Copy output"), tool.Output)
			})
			ui.Scroll(c).MaxHeight(176).Children(func() {
				ui.Column(c).FillWidth().Gap(1).Padding(2, 0).Children(func() {
					for i, line := range lines {
						ui.Row(c).FillWidth().Gap(8).Padding(0, 6).Children(func() {
							ui.Text(c, fmt.Sprintf("%3d", i+1)).Font(homeMonoFont).FontSize(9.5).TextColor(p.Faint)
							ui.Text(c, line).Font(homeMonoFont).FontSize(10.5).TextColor(p.Muted).Grow(1)
						})
					}
				})
			})
		}
	})
}

// agentStepRow is one timeline step as a single quiet line: marker dot,
// chevron, the title content, and the right-hand status. No card at rest;
// hover only lights a faint wash. Clicking opens the step's drawer.
func (a *App) agentStepRow(c *ui.Context, open bool, toggle func(), marker ui.Color, ring bool, content, right func()) {
	p := a.palette
	row := ui.Row(c).FillWidth().Height(26).Padding(0, 6).Gap(6).Radius(6).AlignItems(ui.Center)
	if row.Hovered() {
		row.Background(p.Hover)
	}
	row.Children(func() {
		if ring {
			ui.Row(c).Width(8).Height(8).Radius(4).Border(1, marker).
				AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				ui.Box(c).Width(3).Height(3).Radius(1.5).Background(marker)
			})
		} else {
			ui.Box(c).Width(6).Height(6).Radius(3).Background(marker)
		}
		chevron := "chevron-right"
		if open {
			chevron = "chevron-down"
		}
		if svg := Chrome(chevron); svg != nil {
			ui.Icon(c, svg).Size(10, 10).TextColor(p.Faint)
		}
		content()
		ui.Spacer(c)
		right()
	})
	if row.Clicked() {
		toggle()
	}
}

// agentStepDrawer is the light sheet a step opens into: a hairline edge and a
// soft shadow on the page wash, indented under the step's title.
func (a *App) agentStepDrawer(c *ui.Context, body func()) {
	p := a.palette
	ui.Column(c).FillWidth().Padding(2, 0, 6, 24).Children(func() {
		ui.Column(c).FillWidth().Padding(8, 10).Gap(6).Radius(8).
			Background(p.Surface).Border(1, p.Hairline).
			Shadow(0, 2, 12, 0, p.CardShadow).Children(body)
	})
}

// agentCopyButton copies text to the clipboard and says so in the status line.
func (a *App) agentCopyButton(c *ui.Context, label, text string) {
	p := a.palette
	button := ui.ButtonBase(c).Height(18).Padding(0, 6).Radius(5).Label(label)
	if button.Hovered() {
		button.Background(p.ChipHover)
	}
	button.Children(func() {
		ui.Text(c, label).FontSize(10).TextColor(p.Muted)
	})
	if button.Clicked() {
		c.WriteClipboard(text)
		a.status = t("已复制", "Copied")
	}
}

// agentCoreCommand drops the leading `cd … && ` hop so the step line shows the
// command that matters; the drawer keeps the full line.
func agentCoreCommand(cmd string) string {
	if rest, ok := strings.CutPrefix(cmd, "cd "); ok {
		if i := strings.Index(rest, " && "); i >= 0 {
			return rest[i+4:]
		}
	}
	return cmd
}

// agentDiffChip is one edited file with its line counts; a click opens its diff.
func (a *App) agentDiffChip(c *ui.Context, tab *Tab, d acp.ToolDiff) {
	p := a.palette
	chip := ui.Row(c).Height(20).Padding(0, 6).Gap(4).Radius(6).
		AlignItems(ui.Center).Label(t("查看改动", "View change")).Tooltip(d.Path)
	if chip.Hovered() {
		chip.Background(p.ChipHover)
	}
	chip.Children(func() {
		ui.Text(c, shortPath(d.Path)).FontSize(10).TextColor(p.Muted).MaxWidth(180).SingleLine().Ellipsis("…")
		ui.Text(c, fmt.Sprintf("+%d", d.Added)).FontSize(10).TextColor(p.Green)
		ui.Text(c, fmt.Sprintf("−%d", d.Removed)).FontSize(10).TextColor(p.Red)
	})
	if chip.Clicked() {
		a.agentOpenChange(tab, d.Path, "unstaged")
	}
}

// agentFileChip is a clickable file name; with a path it opens the file.
func (a *App) agentFileChip(c *ui.Context, tab *Tab, name, path string, open bool) {
	p := a.palette
	chip := ui.Row(c).Height(agentChipH).Padding(0, 7).Gap(5).Radius(agentChipRadius).
		Background(p.Chip).AlignItems(ui.Center).Label(name)
	if open {
		chip.Tooltip(path)
	}
	if chip.Hovered() {
		chip.Background(p.ChipHover)
	}
	chip.Children(func() {
		if svg := Chrome("note"); svg != nil {
			ui.Icon(c, svg).Size(11, 11).TextColor(p.Faint)
		}
		ui.Text(c, name).FontSize(10.5).TextColor(p.Muted).MaxWidth(200).SingleLine().Ellipsis("…")
	})
	if open && chip.Clicked() {
		a.agentOpenFile(tab, path)
	}
}

// agentOpenFile opens a file an agent touched. Agents report absolute paths,
// but the reader reads project-relative ones, so a path inside the project is
// relativized; one outside opens read-only as an external file.
func (a *App) agentOpenFile(tab *Tab, path string) {
	project, ok := a.project(tab.ProjectID)
	if !ok {
		return
	}
	path = strings.TrimPrefix(path, "file://")
	rel, external := agentRelPath(project.Path, path)
	if external {
		if a.mode() != workspace.Code {
			a.switchMode(workspace.Code)
		}
		a.readerFocus = true
		a.openReaderTab(tab.ProjectID, path, true)
		return
	}
	a.openPreview(tab.ProjectID, rel)
}

// agentRelPath turns an agent's path into a project-relative one the reader can
// read. An absolute path inside the project is relativized; one outside (or a
// relative path that climbs out) is flagged external for a read-only view.
func agentRelPath(root, path string) (string, bool) {
	if !filepath.IsAbs(path) {
		clean := filepath.ToSlash(filepath.Clean(path))
		if clean == ".." || strings.HasPrefix(clean, "../") {
			return path, true
		}
		return clean, false
	}
	rel, err := filepath.Rel(filepath.Clean(root), path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return path, true
	}
	return filepath.ToSlash(rel), false
}

func (a *App) agentPlanCard(c *ui.Context, entry acp.Entry) {
	p := a.palette
	done := 0
	for _, item := range entry.Plan {
		if item.Status == "completed" {
			done++
		}
	}
	// Flat like the rest of the page: a plan is a list, not a card.
	ui.Column(c).FillWidth().Padding(4, 0).Gap(7).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			if svg := Chrome("list"); svg != nil {
				ui.Icon(c, svg).Size(13, 13).TextColor(p.Brand)
			}
			ui.Text(c, t("任务计划", "Plan")).FontSize(12).Bold().TextColor(p.Ink).Grow(1)
			ui.Text(c, fmt.Sprintf("%d/%d", done, len(entry.Plan))).FontSize(10.5).TextColor(p.Faint)
		})
		ui.Column(c).Gap(5).Children(func() {
			for _, item := range entry.Plan {
				ui.Row(c).Gap(7).AlignItems(ui.Center).Children(func() {
					ui.Text(c, planMark(item.Status)).FontSize(12).TextColor(planColor(p, item.Status))
					color := p.Muted
					if item.Status == "in_progress" {
						color = p.Ink
					}
					ui.Text(c, item.Content).FontSize(12).TextColor(color).Grow(1)
				})
			}
		})
	})
}

func (a *App) agentErrorCard(c *ui.Context, entry acp.Entry) {
	p := a.palette
	ui.Column(c).FillWidth().Padding(9, 11).Radius(agentCardRadius).Gap(4).
		Background(p.Raised).Border(1, p.Red).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			if svg := Chrome("alert"); svg != nil {
				ui.Icon(c, svg).Size(13, 13).TextColor(p.Red)
			}
			ui.Text(c, t("出错", "Error")).FontSize(11.5).Bold().TextColor(p.Red)
		})
		ui.Text(c, entry.Text).FontSize(12).TextColor(p.Muted).Selectable()
	})
}

// agentRequestCard is the approval the agent waits for: what it wants to do,
// a preview of the command or edit, and the answers it offered.
func (a *App) agentRequestCard(c *ui.Context, tab *Tab) {
	if tab.agentRequest == nil {
		return
	}
	p := a.palette
	request := tab.agentRequest.Request
	// A tinted flat row, not a filled card: attention without breaking the
	// empty page's language.
	ui.Column(c).FillWidth().Padding(11, 13).Radius(agentCardRadius).Gap(8).
		Background(mixColor(p.Surface, p.Amber, 0.08)).Border(1, p.Amber).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			if svg := Chrome("lock"); svg != nil {
				ui.Icon(c, svg).Size(13, 13).TextColor(p.Amber)
			}
			ui.Text(c, t("需要你的确认", "Approval needed")).FontSize(11.5).Bold().TextColor(p.Amber).Grow(1)
			if request.ToolCall.Kind != "" {
				ui.Text(c, toolKindLabel(request.ToolCall.Kind)).FontSize(10).TextColor(p.Faint)
			}
		})
		ui.Text(c, request.ToolCall.Title).FontSize(13).TextColor(p.Ink)
		if cmd := requestCommand(request); cmd != "" {
			ui.Text(c, "$ "+cmd).Font(homeMonoFont).FontSize(11.5).TextColor(p.Muted).
				MaxLines(6).Selectable()
		}
		ui.Row(c).Gap(8).Children(func() {
			for _, option := range request.Options {
				primary := strings.HasPrefix(option.Kind, "allow")
				button := ui.Button(c, option.Name).FontSize(11)
				if primary {
					button.Background(p.Brand).TextColor(ui.RGB(255, 255, 255))
				}
				if button.Clicked() {
					a.agentApprove(tab, option.OptionID)
				}
			}
			if ui.Button(c, t("拒绝", "Reject")).FontSize(11).Clicked() {
				a.agentApprove(tab, "")
			}
		})
	})
}

// agentChangesBar summarises what the turn left changed, and lists the files.
func (a *App) agentChangesBar(c *ui.Context, tab *Tab) {
	if len(tab.agentChanges) == 0 {
		return
	}
	p := a.palette
	ui.Column(c).FillWidth().Padding(0, 16).AlignItems(ui.Center).Children(func() {
		ui.Row(c).FillWidth().MaxWidth(agentColumnWidth).Padding(6, 10).Gap(8).AlignItems(ui.Center).
			Background(p.Raised).Border(1, p.Hairline).Radius(agentCardRadius).Children(func() {
			if svg := Chrome("git-branch"); svg != nil {
				ui.Icon(c, svg).Size(13, 13).TextColor(p.Muted)
			}
			ui.Text(c, fmt.Sprintf(t("本轮改动 %d 个文件", "%d files changed"), len(tab.agentChanges))).
				FontSize(11.5).TextColor(p.Muted)
			ui.Text(c, fmt.Sprintf("+%d", tab.agentChangesAdded)).FontSize(11.5).TextColor(p.Green)
			ui.Text(c, fmt.Sprintf("−%d", tab.agentChangesRemoved)).FontSize(11.5).TextColor(p.Red)
			ui.Spacer(c)
			button := ui.ButtonBase(c).Height(agentChipH).Padding(0, 8).Radius(agentChipRadius).
				Background(p.Chip).Label(t("查看", "Review"))
			if button.Hovered() {
				button.Background(p.ChipHover)
			}
			button.Children(func() {
				ui.Text(c, t("查看改动", "Review changes")).FontSize(agentChipFont).TextColor(p.Ink)
			})
			button.PopoverMenuButton(func(m *ui.Menu) {
				for _, f := range tab.agentChanges {
					label := fmt.Sprintf("%s  +%d −%d", f.Path, f.Added, f.Removed)
					if m.Item(label).Chosen() {
						a.agentOpenChange(tab, f.Path, f.Area)
					}
				}
			})
		})
	})
}

// agentActivityBar lists the background jobs and subagents the session
// started, with their lifecycle status, so long work stays visible even when
// its tool line is folded into a collapsed process block.
func (a *App) agentActivityBar(c *ui.Context, tab *Tab) {
	if len(tab.agentJobs) == 0 && len(tab.agentAgents) == 0 {
		return
	}
	p := a.palette
	ui.Column(c).FillWidth().Padding(0, 16).AlignItems(ui.Center).Children(func() {
		ui.Column(c).FillWidth().MaxWidth(agentColumnWidth).Padding(6, 10).Gap(5).
			Background(p.Raised).Border(1, p.Hairline).Radius(agentCardRadius).Children(func() {
			for _, job := range tab.agentJobs {
				agentActivityRow(c, p, "terminal", job)
			}
			for _, agent := range tab.agentAgents {
				agentActivityRow(c, p, "sparkles", agent)
			}
		})
	})
}

// agentLiveRow is the "still working" line at the timeline tail: a spinning
// frame, what the turn is doing now, and elapsed seconds — so a silent model
// wait still looks alive instead of a frozen page.
func (a *App) agentLiveRow(c *ui.Context, tab *Tab) {
	p := a.palette
	ui.Row(c).Gap(7).AlignItems(ui.Center).Children(func() {
		frames := []string{"◐", "◓", "◑", "◒"}
		ui.Text(c, frames[(time.Now().UnixMilli()/120)%4]).FontSize(11).TextColor(p.Brand)
		ui.Text(c, agentLiveLabel(tab)).FontSize(11.5).TextColor(p.Brand).MaxLines(1).Ellipsis("…")
		secs := int64(0)
		if tab.agentTurnMs > 0 {
			secs = (time.Now().UnixMilli() - tab.agentTurnMs) / 1000
		}
		ui.Text(c, fmt.Sprintf(t("用时 %d 秒", "%ds elapsed"), secs)).FontSize(10.5).TextColor(p.Faint)
	})
}

// agentLiveLabel names the current phase from what the timeline already knows:
// a live job/subagent, else the tail entry's kind.
func agentLiveLabel(tab *Tab) string {
	for _, act := range tab.agentJobs {
		if act.Status == "running" && act.Label != "" {
			return act.Label
		}
	}
	for _, act := range tab.agentAgents {
		if act.Status == "running" && act.Label != "" {
			return act.Label
		}
	}
	if n := len(tab.agentEntries); n > 0 {
		e := tab.agentEntries[n-1]
		switch e.Kind {
		case acp.EntryAgent:
			return t("正在输出", "Writing the answer")
		case acp.EntryTool:
			if e.Tool != nil && e.Tool.Status != "completed" && e.Tool.Status != "failed" {
				if e.Tool.Title != "" {
					return fmt.Sprintf(t("调用工具：%s", "Calling %s"), e.Tool.Title)
				}
				return t("调用工具", "Calling a tool")
			}
			return t("正在思考", "Thinking")
		case acp.EntryThought:
			return t("正在思考", "Thinking")
		}
	}
	return t("等待模型响应", "Waiting for the model")
}

func agentActivityRow(c *ui.Context, p Palette, icon string, act acpservice.Activity) {
	ui.Row(c).Gap(7).AlignItems(ui.Center).Children(func() {
		if svg := Chrome(icon); svg != nil {
			ui.Icon(c, svg).Size(12, 12).TextColor(p.Muted)
		}
		label := act.Label
		if label == "" {
			label = act.ID
		}
		ui.Text(c, label).FontSize(11.5).TextColor(p.Muted).Grow(1).MaxLines(1).Ellipsis("…").Tooltip(label)
		color := activityColor(p, act.Status)
		if act.Status == "running" || act.Status == "stopping" {
			frames := []string{"◐", "◓", "◑", "◒"}
			ui.Text(c, frames[(time.Now().UnixMilli()/120)%4]).FontSize(9.5).TextColor(color)
		} else {
			ui.Box(c).Width(5).Height(5).Radius(2.5).Background(color)
		}
		ui.Text(c, activityStatusLabel(act.Status)).FontSize(10.5).TextColor(p.Faint)
	})
}

// agentActivityActive reports whether any job or subagent is still alive, so
// the view keeps redrawing its spinners after the turn itself ended.
func agentActivityActive(tab *Tab) bool {
	for _, act := range tab.agentJobs {
		if act.Status == "running" || act.Status == "stopping" {
			return true
		}
	}
	for _, act := range tab.agentAgents {
		if act.Status == "running" {
			return true
		}
	}
	return false
}

func activityColor(p Palette, status string) ui.Color {
	switch status {
	case "stopping":
		return p.Amber
	case "killed":
		return p.Red
	case "inactive":
		return p.Faint
	}
	return toolColor(p, status)
}

func activityStatusLabel(status string) string {
	switch status {
	case "running":
		return t("运行中", "running")
	case "stopping":
		return t("正在停止", "stopping")
	case "completed":
		return t("完成", "done")
	case "killed":
		return t("已终止", "killed")
	case "failed":
		return t("失败", "failed")
	case "inactive":
		return t("空闲", "idle")
	}
	return status
}

// agentOpenChange opens one changed file's diff in the reader column. A tool
// reports an absolute path; git wants a repository-relative one, so the path is
// relativized and matched against the live status to pick the right area/kind.
func (a *App) agentOpenChange(tab *Tab, path, area string) {
	project, ok := a.project(tab.ProjectID)
	if !ok {
		return
	}
	path = strings.TrimPrefix(path, "file://")
	fallback := gitread.FileChange{Path: path, Kind: gitread.Modified, Area: gitread.Unstaged}
	switch area {
	case "staged":
		fallback.Area = gitread.Staged
	case "untracked":
		fallback.Area = gitread.UntrackedArea
		fallback.Kind = gitread.Added
	case "conflicted":
		fallback.Area = gitread.Conflicted
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		reader, err := a.gitReader()
		if err != nil {
			a.post(func() { a.openDiff(project, fallback) })
			return
		}
		root, err := reader.RepositoryRoot(ctx, project.Path)
		if err != nil {
			root = project.Path
		}
		rel := path
		if filepath.IsAbs(path) {
			if r, e := filepath.Rel(root, path); e == nil && !strings.HasPrefix(r, "..") {
				rel = filepath.ToSlash(r)
			}
		}
		change := gitread.FileChange{Path: rel, Kind: fallback.Kind, Area: fallback.Area}
		if status, e := reader.ReadStatus(ctx, project.Path); e == nil {
			for _, c := range status.Changes {
				if c.Path == rel {
					change = c
					break
				}
			}
		}
		a.post(func() { a.openDiff(project, change) })
	}()
}

func planMark(status string) string {
	switch status {
	case "completed":
		return "✓"
	case "in_progress":
		return "▸"
	}
	return "○"
}

func planColor(p Palette, status string) ui.Color {
	switch status {
	case "completed":
		return p.Green
	case "in_progress":
		return p.Brand
	}
	return p.Faint
}

func toolColor(p Palette, status string) ui.Color {
	switch status {
	case "completed":
		return p.Green
	case "failed":
		return p.Red
	case "pending", "running", "in_progress":
		return p.Amber
	}
	return p.Faint
}

func toolKindLabel(kind string) string {
	switch kind {
	case "read":
		return t("读取", "read")
	case "edit":
		return t("编辑", "edit")
	case "delete":
		return t("删除", "delete")
	case "move":
		return t("移动", "move")
	case "execute":
		return t("执行", "execute")
	case "search":
		return t("搜索", "search")
	case "fetch":
		return t("抓取", "fetch")
	case "think":
		return t("思考", "think")
	}
	return kind
}

func agentDuration(ms int64) string {
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	return fmt.Sprintf("%.1fs", float64(ms)/1000)
}

func shortPath(path string) string {
	path = strings.TrimPrefix(path, "file://")
	parts := strings.Split(path, "/")
	if len(parts) <= 2 {
		return path
	}
	return strings.Join(parts[len(parts)-2:], "/")
}

func requestCommand(req acp.PermissionRequest) string {
	var input struct {
		Command string `json:"command"`
		Cmd     string `json:"cmd"`
	}
	if len(req.ToolCall.RawInput) > 0 {
		if json.Unmarshal(req.ToolCall.RawInput, &input) == nil {
			if input.Command != "" {
				return input.Command
			}
			if input.Cmd != "" {
				return input.Cmd
			}
		}
	}
	return ""
}
