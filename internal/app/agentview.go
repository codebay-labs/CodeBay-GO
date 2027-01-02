package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/protocol"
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
	agentChipFont    float32 = actionFont
	agentBodyFont    float32 = 13
	agentSmallFont   float32 = actionFont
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
		t.agentProcessOpen[i] = new(bool)
	}
	return t.agentProcessOpen[i]
}

func (t *Tab) phaseOpen(key string, defaultOpen bool) *bool {
	if t.agentPhaseOpen == nil {
		t.agentPhaseOpen = map[string]*bool{}
	}
	if t.agentPhaseOpen[key] == nil {
		b := defaultOpen
		t.agentPhaseOpen[key] = &b
	}
	return t.agentPhaseOpen[key]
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

// agentSpinnerFrame returns a smooth 10-frame Braille spinner glyph (80ms/frame),
// matching Claude Code, OpenCode, and Zed rather than a choppy 4-frame disc.
func agentSpinnerFrame() string {
	frames := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
	return frames[(time.Now().UnixMilli()/80)%int64(len(frames))]
}

// agentTabView is the middle column for an ACP conversation: a floating minimal
// header, lifecycle banners, the virtualized timeline (optionally paired
// side-by-side with a live diff review pane), a single compact context tray,
// and the composer.
func (a *App) agentTabView(tab *Tab) {
	c := ui.Current()
	a.focusedTerm = nil
	tab.agentUnreadDone = false
	a.agentRefreshBranch(tab)
	// The empty page's language carries into the conversation: the wash stays
	// softly veiled, messages and composer sit flat on it.
	running := tab.agentStatus == acpservice.StatusRunning || tab.agentStatus == acpservice.StatusStarting
	if running || agentActivityActive(tab) {
		c.After(80*time.Millisecond, a.ProbeFrame)
	}
	ui.Column().Style(style.Grow(1), style.MinHeight(0), style.MinWidth(0)).Children(func() {
		a.agentStatusBanners(tab)
		a.agentFindBar(tab)
		a.agentStderrDrawer(tab)
		a.agentTranscript(tab)
		a.agentContextTray(tab)
		ui.Column().Style(style.Width(style.Fill), style.Padding(4, 16, 12, 16), style.Gap(6), style.Align(style.Center)).Children(func() {
			a.agentComposerView(tab)
		})
	})
	a.agentTurnDiffModal(tab)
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
		// Active plan state is pinned cleanly in the bottom context tray so
		// it never duplicates or scrolls out of view inside the transcript.
		if kind == acp.EntryPlan {
			i++
			continue
		}
		if kind == acp.EntryUser || kind == acp.EntryError {
			items = append(items, agentTimelineItem{i, i + 1, false})
			i++
			continue
		}
		// Group an assistant turn's intermediate narrations, thoughts and tools
		// up through the last tool/thought, leaving only the trailing conclusion outside.
		spanStart := i
		lastWork := -1
		for i < len(entries) && entries[i].Kind != acp.EntryUser && entries[i].Kind != acp.EntryError {
			if entries[i].Kind == acp.EntryTool || entries[i].Kind == acp.EntryThought {
				lastWork = i
			}
			i++
		}
		spanEnd := i
		if lastWork >= spanStart {
			items = append(items, agentTimelineItem{spanStart, lastWork + 1, true})
			for k := lastWork + 1; k < spanEnd; k++ {
				if entries[k].Kind == acp.EntryPlan {
					continue
				}
				items = append(items, agentTimelineItem{k, k + 1, false})
			}
			continue
		}
		for k := spanStart; k < spanEnd; k++ {
			if entries[k].Kind == acp.EntryPlan {
				continue
			}
			items = append(items, agentTimelineItem{k, k + 1, false})
		}
	}
	return items
}

// agentTranscript draws the timeline as a virtual list: only the rows the
// place shows are built each frame, so a thousand-message session scrolls
// like a ten-message one. FollowEnd keeps the tail in view while the reader
// sits at the bottom; the process block is closed by default and retains manual
// choices, with only the latest public narration visible until the conclusion.
func (a *App) agentTranscript(tab *Tab) {
	if tab.agentList == nil {
		tab.agentList = &listStateUI{FollowEnd: true, FollowAnimation: &ui.Smooth}
	}
	// ponytail: polls the transcript's summary fields every frame; replace
	// with explicit signals when the transcript becomes append-only.
	watchUI(func() string {
		return agentTranscriptKey(tab) + fmt.Sprint(settingsBool(a.settingsValues, false, "ui", "expandChatTools"))
	}, func(string) {
		items := agentTimelineItems(tab.agentEntries)
		n := len(items)
		live := tab.agentStatus == acpservice.StatusRunning || tab.agentStatus == acpservice.StatusStarting
		if live {
			n++ // the live "still working" line pinned to the tail
		}
		if n == 0 {
			n = 1 // the empty state
		}
		listUI(tab.agentList, n, func(i int) {
			// A centred reading column: equal air on both sides.
			ui.Column().Style(style.Width(style.Fill), style.Align(style.Center)).Children(func() {
				ui.Column().Style(style.Width(style.Fill), style.MaxWidth(agentColumnWidth)).Children(func() {
					switch {
					case i < len(items):
						it := items[i]
						if it.grouped {
							a.agentProcessGroup(tab, it.start, tab.agentEntries[it.start:it.end], agentHasConclusionAfter(tab.agentEntries, it.end))
						} else {
							a.agentEntryView(tab, it.start, tab.agentEntries[it.start])
						}
					case live && i == n-1:
						a.agentLiveRow(tab)
					default:
						a.agentEmptyState(tab)
					}
				})
			})
		}).Style(style.Grow(1), style.MinHeight(0), style.Padding(12, 18, 12, 18), style.Gap(agentGap))
	})
}

// agentTranscriptKey summarizes what changes the timeline rows without hashing
// the whole transcript: status, tail entries, running activities and turn age.
func agentTranscriptKey(tab *Tab) string {
	return agentTranscriptKeyAt(tab, time.Now())
}

func agentTranscriptKeyAt(tab *Tab, now time.Time) string {
	var b strings.Builder
	// Only a live turn renders an elapsed-time row. Clock ticks must not
	// remount an idle transcript (losing its list, focus or scroll state).
	elapsedSeconds := int64(0)
	if (tab.agentStatus == acpservice.StatusRunning || tab.agentStatus == acpservice.StatusStarting) && tab.agentTurnMs > 0 {
		elapsedSeconds = max(0, (now.UnixMilli()-tab.agentTurnMs)/1000)
	}
	fmt.Fprintf(&b, "%s|%d|%d|", tab.agentStatus, len(tab.agentEntries), elapsedSeconds)
	from := len(tab.agentEntries) - 4
	if from < 0 {
		from = 0
	}
	for _, e := range tab.agentEntries[from:] {
		fmt.Fprintf(&b, "%v:%d:%v:", e.Kind, len(e.Text), e.Tool)
	}
	for _, act := range tab.agentJobs {
		fmt.Fprintf(&b, "%s:%s:%s|", act.ID, act.Label, act.Status)
	}
	for _, act := range tab.agentAgents {
		fmt.Fprintf(&b, "%s:%s:%s|", act.ID, act.Label, act.Status)
	}
	return b.String()
}

// agentHasConclusionAfter reports whether an agent answer follows the process
// block, i.e. the turn has produced its conclusion.
func agentHasConclusionAfter(entries []acp.Entry, from int) bool {
	for _, e := range entries[from:] {
		if e.Kind == acp.EntryUser {
			return true
		}
		if e.Kind == acp.EntryAgent && strings.TrimSpace(e.Text) != "" {
			return true
		}
	}
	return false
}

type agentProcessPhaseEntry struct {
	offset int
	entry  acp.Entry
}

type agentProcessPhase struct {
	idx       int
	narration string
	entries   []agentProcessPhaseEntry
}

func agentBuildProcessPhases(group []acp.Entry) ([]agentProcessPhase, bool) {
	var phases []agentProcessPhase
	var pending []string
	hasNarration := false
	inWork := false
	for off, e := range group {
		switch e.Kind {
		case acp.EntryPlan:
			continue
		case acp.EntryAgent:
			if s := strings.TrimSpace(e.Text); s != "" {
				hasNarration = true
				if inWork {
					inWork = false
					pending = pending[:0]
				}
				pending = append(pending, s)
			}
		case acp.EntryThought, acp.EntryTool:
			if !inWork {
				phases = append(phases, agentProcessPhase{
					idx:       len(phases) + 1,
					narration: strings.Join(pending, "\n\n"),
				})
				pending = pending[:0]
				inWork = true
			}
			last := &phases[len(phases)-1]
			last.entries = append(last.entries, agentProcessPhaseEntry{offset: off, entry: e})
		}
	}
	if !hasNarration && len(phases) <= 1 {
		return nil, false
	}
	return phases, len(phases) > 0
}

// agentProcessGroup is the collapsible "thinking + tools" region of one turn:
// a semantic summary line (reads, edits, runs, failures) with any edited file
// chips, then either the Option A phased vertical timeline (when intermediate
// narrations exist) or the flat step list.
func (a *App) agentProcessGroup(tab *Tab, start int, group []acp.Entry, concluded bool) {
	p := a.palette
	open := settingsBool(a.settingsValues, false, "ui", "expandChatTools")
	if saved := tab.agentProcessOpen[start]; saved != nil {
		open = *saved
	}
	hasFail := agentGroupHasFailure(group)
	running := tab.agentStatus == acpservice.StatusRunning || tab.agentStatus == acpservice.StatusStarting
	phases, phased := agentBuildProcessPhases(group)
	summary := agentGroupSummary(group, running && !concluded)
	if phased && len(phases) > 0 {
		summary = fmt.Sprintf(t("%d 个阶段 · ", "%d phases · "), len(phases)) + summary
	}
	diffs := agentGroupDiffs(group)
	openSig := ui.NewSignal(open)
	ui.Column().Style(style.Width(style.Fill)).Children(func() {
		ui.DynamicOn(openSig.Get, func(isOpen bool) {
			row := ui.Row().Style(style.Width(style.Fill), style.Height(26), style.Padding(0, 6), style.Gap(6), style.Radius(6), style.Align(style.Center)).Label(summary)
			row.Style(style.Hover(style.Background(p.Hover)))
			row.Children(func() {
				chevron := "chevron-right"
				if isOpen {
					chevron = "chevron-down"
				}
				if svg := Chrome(chevron); svg != nil {
					ui.Icon(svg).Style(style.Width(11), style.Height(11), style.TextColor(p.Faint))
				}
				ink := p.Ink
				if hasFail {
					ink = p.Red
				}
				ui.Text(summary).Style(style.FontSize(12), style.TextColor(ink), style.SingleLine(true), style.Ellipsis("…"))
				if !isOpen && len(diffs) > 0 {
					for idx, d := range diffs {
						if idx >= 2 {
							ui.Textf("+%d", len(diffs)-2).Style(style.FontSize(badgeFont), style.TextColor(p.Faint))
							break
						}
						a.agentDiffChip(tab, d)
					}
				}
				ui.Spacer()
				if span := agentGroupSpan(group); span > 0 {
					dot := p.Green
					if hasFail {
						dot = p.Red
					} else if running && !concluded {
						dot = p.Brand
					}
					ui.Box().Style(style.Width(5), style.Height(5), style.Radius(2.5), style.Background(dot))
					ui.Text(agentDuration(span)).Style(style.Font(homeMonoFont), style.FontSize(10.5), style.TextColor(p.Faint))
				}
			})
			row.OnClick(func() {
				next := !isOpen
				*tab.processOpen(start) = next
				openSig.Set(next)
			})
			if !isOpen {
				if running && !concluded {
					for i := len(phases) - 1; i >= 0; i-- {
						if narration := strings.TrimSpace(phases[i].narration); narration != "" {
							ui.Text(narration).Style(style.Width(style.Fill), style.Padding(2, 8), style.FontSize(13), style.TextColor(p.Muted), style.Wrap(true))
							break
						}
					}
				}
				return
			}
			if !phased {
				// A subtle vertical guide line visually connects every reasoning
				// and tool call step inside the expanded turn block.
				ui.Row().Style(style.Width(style.Fill), style.Padding(2, 0, 4, 10), style.Gap(8), style.Align(style.Stretch)).Children(func() {
					ui.Box().Style(style.Width(1), style.Background(p.Hairline))
					ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
						for k, e := range group {
							if e.Kind == acp.EntryPlan {
								continue
							}
							a.agentEntryView(tab, start+k, e)
						}
					})
				})
				return
			}
			ui.Column().Style(style.Width(style.Fill), style.Padding(4, 0, 4, 8), style.Gap(8)).Children(func() {
				for pIdx, ph := range phases {
					phaseEntries := make([]acp.Entry, 0, len(ph.entries))
					for _, it := range ph.entries {
						phaseEntries = append(phaseEntries, it.entry)
					}
					phaseActive := running && !concluded && pIdx == len(phases)-1
					phaseFailed := agentGroupHasFailure(phaseEntries)
					defaultOpen := true
					if running && !concluded {
						defaultOpen = pIdx == len(phases)-1
					}
					phaseKey := fmt.Sprintf("%d:%d", start, ph.idx)
					pOpen := tab.phaseOpen(phaseKey, defaultOpen)
					pSig := ui.NewSignal(*pOpen)
					railColor := p.Hairline
					if phaseActive {
						railColor = p.Brand
					} else if phaseFailed {
						railColor = p.Red
					}
					badgeBg := p.Raised
					badgeInk := p.Ink
					if phaseActive {
						badgeBg = p.Brand
						badgeInk = hex(0xffffff)
					}
					label := strings.TrimSpace(ph.narration)
					if label == "" {
						label = fmt.Sprintf(t("阶段 %d", "Phase %d"), ph.idx)
					}
					pillText := agentGroupSummary(phaseEntries, phaseActive)
					phItems := ph.entries
					phIdxNum := ph.idx
					phTip := ph.narration
					ui.Row().Key("ag-phase:"+phaseKey).Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Stretch)).Children(func() {
						ui.Box().Style(style.Width(2), style.Radius(1), style.Background(railColor), style.NoShrink(true))
						ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(4)).Children(func() {
							ui.DynamicOn(pSig.Get, func(expanded bool) {
								hdr := ui.Row().Key("ag-phase-hdr:"+phaseKey).Style(style.Width(style.Fill), style.Padding(3, 6), style.Radius(6), style.Gap(6), style.Align(style.Center)).Label(label)
								hdr.Style(style.Hover(style.Background(p.Hover)))
								if phTip != "" {
									hdr.Tooltip(phTip)
								}
								hdr.Children(func() {
									ui.Row().Style(style.Width(18), style.Height(18), style.Radius(9), style.Background(badgeBg), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true)).Children(func() {
										ui.Textf("%d", phIdxNum).Style(style.FontSize(metaFont), style.FontWeight(600), style.TextColor(badgeInk), style.SingleLine(true))
									})
									ui.Text(label).Style(style.FontSize(actionFont), style.TextColor(p.Ink), style.Grow(1), style.MinWidth(0), style.MaxLines(2), style.Ellipsis("…"))
									ui.Row().Style(style.Padding(1, 6), style.Radius(5), style.Background(p.Surface), style.BorderWidth(1), style.BorderColor(p.Hairline), style.NoShrink(true), style.Align(style.Center)).Children(func() {
										ui.Text(pillText).Style(style.FontSize(metaFont), style.TextColor(p.Muted), style.SingleLine(true))
									})
									chev := "chevron-right"
									if expanded {
										chev = "chevron-down"
									}
									if svg := Chrome(chev); svg != nil {
										ui.Icon(svg).Style(style.Width(11), style.Height(11), style.TextColor(p.Faint), style.NoShrink(true))
									}
								})
								hdr.OnClick(func() {
									next := !expanded
									*pOpen = next
									pSig.Set(next)
								})
								if expanded {
									ui.Column().Style(style.Width(style.Fill), style.Gap(2)).Children(func() {
										for _, it := range phItems {
											a.agentEntryView(tab, start+it.offset, it.entry)
										}
									})
								}
							})
						})
					})
				}
			})
		})
	})
}

func agentGroupHasFailure(group []acp.Entry) bool {
	for _, e := range group {
		if e.Tool != nil && e.Tool.Status == "failed" {
			return true
		}
	}
	return false
}

func agentGroupDiffs(group []acp.Entry) []acp.ToolDiff {
	seen := map[string]int{}
	var out []acp.ToolDiff
	for _, e := range group {
		if e.Tool == nil {
			continue
		}
		for _, d := range e.Tool.Diffs {
			if i, ok := seen[d.Path]; ok {
				out[i] = d
			} else {
				seen[d.Path] = len(out)
				out = append(out, d)
			}
		}
	}
	return out
}

func agentGroupSummary(group []acp.Entry, active bool) string {
	var thoughts, reads, edits, execs, searches, others, failed int
	for _, e := range group {
		if e.Kind == acp.EntryThought {
			thoughts++
			continue
		}
		if e.Tool == nil {
			continue
		}
		if e.Tool.Status == "failed" {
			failed++
		}
		switch e.Tool.Kind {
		case "read":
			reads++
		case "edit", "delete", "move":
			edits++
		case "execute":
			execs++
		case "search", "fetch":
			searches++
		default:
			others++
		}
	}
	var parts []string
	if thoughts > 0 {
		if active {
			parts = append(parts, t("正在思考", "Thinking"))
		} else {
			parts = append(parts, t("思考", "Thought"))
		}
	}
	if reads > 0 {
		parts = append(parts, fmt.Sprintf(t("读 %d", "read %d"), reads))
	}
	if edits > 0 {
		parts = append(parts, fmt.Sprintf(t("改 %d", "edit %d"), edits))
	}
	if execs > 0 {
		parts = append(parts, fmt.Sprintf(t("执行 %d", "run %d"), execs))
	}
	if searches > 0 {
		parts = append(parts, fmt.Sprintf(t("搜索 %d", "search %d"), searches))
	}
	if others > 0 {
		parts = append(parts, fmt.Sprintf(t("工具 %d", "tools %d"), others))
	}
	if failed > 0 {
		parts = append(parts, fmt.Sprintf(t("%d 失败", "%d failed"), failed))
	}
	if len(parts) == 0 {
		if active {
			return fmt.Sprintf(t("正在执行 · %d 步", "Working · %d steps"), len(group))
		}
		return fmt.Sprintf(t("思考与工具 · %d 步", "Thinking & tools · %d steps"), len(group))
	}
	return strings.Join(parts, " · ")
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

func (a *App) agentEmptyState(tab *Tab) {
	p := a.palette
	ui.Column().Style(style.Width(style.Fill), style.Gap(6), style.Padding(24, 0)).Children(func() {
		ui.Text(tab.AgentName).Style(panelTitle(p.Ink))
		ui.Text(t("描述一个任务开始对话。输入 / 选择命令，附上文件或图片，随时切换模型与思考强度。",
			"Describe a task to begin. Type / for commands, attach files or images, and switch model or effort any time.")).
			Style(style.FontSize(12.5), style.TextColor(p.Muted))
		if tab.agentStatus == acpservice.StatusStarting {
			ui.Text(agentStatusText(tab.agentStatus)).Style(style.FontSize(12), style.TextColor(p.Faint))
			// Skeleton bars while the handshake runs, not a blank hole.
			ui.Column().Style(style.Gap(8), style.Padding(12, 0)).Children(func() {
				for _, w := range []float32{220, 320, 180} {
					ui.Box().Style(style.Width(w), style.Height(10), style.Radius(5), style.Background(p.Hover))
				}
			})
		}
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
func (a *App) agentEntryView(tab *Tab, index int, entry acp.Entry) {
	switch entry.Kind {
	case acp.EntryUser:
		a.agentUserCard(tab, index, entry)
	case acp.EntryAgent:
		a.agentMessageView(tab, index, entry)
	case acp.EntryThought:
		a.agentThoughtCard(tab, index, entry)
	case acp.EntryTool:
		a.agentToolCard(tab, index, entry.Tool)
	case acp.EntryPlan:
		a.agentPlanCard(entry)
	case acp.EntryError:
		a.agentErrorCard(tab, entry)
	}
}

func (a *App) agentUserCard(tab *Tab, index int, entry acp.Entry) {
	c := ui.Current()
	p := a.palette
	// Give every turn after the first a subtle top breath so multi-turn
	// conversations read like clean chapters, and reveal copy/edit actions only
	// on hover so the card stays quiet at rest.
	topPad := float32(0)
	if index > 0 {
		topPad = 6
	}
	wrap := ui.Row().Style(style.Width(style.Fill), style.Padding(topPad, 0, 0, 0), style.Justify(style.End), style.Align(style.End), style.Gap(6))
	hovered := ui.NewSignal(false)
	wrap.OnHover(hovered.Set)
	wrap.Children(func() {
		userText := acp.StripNextHintInstruction(entry.Text)
		if userText != "" {
			ui.Show(hovered, func() {
				ui.Row().Style(style.Gap(2), style.Padding(0, 0, 4, 0), style.Align(style.Center)).Children(func() {
					a.agentFooterAction(t("复制", "Copy"), t("复制消息", "Copy message"), func() {
						c.WriteClipboard(userText)
						a.agentSetNote(tab, t("已复制消息", "Message copied"))
					})
					a.agentFooterAction(t("重发", "Reuse"), t("填入输入框重新编辑发送", "Load into composer to edit and resend"), func() {
						tab.agentDraft = userText
						tab.agentRefocus = true
					})
				})
			})
		}
		ui.Column().Style(style.MaxWidth(580), style.MinWidth(0), style.Align(style.End), style.Gap(6)).Children(func() {
			if len(entry.Images) > 0 {
				ui.Row().Style(style.Justify(style.End)).Children(func() {
					a.agentImageRow(tab, index, 0, entry.Images, true)
				})
			}
			if userText != "" {
				// MaxWidthPercent caps the shrink-to-fit floor: an unbreakable
				// word (a long URL) otherwise widens the card past the column
				// via its min-content width.
				fill, edge := p.outgoingBubble()
				ui.Column().Style(style.MaxWidth(style.Percent(100)), style.Padding(8, 12), style.Radius(messageRadius), style.Background(fill), style.BorderWidth(1), style.BorderColor(edge)).Children(func() {
					ui.Text(userText).Style(style.MaxWidth(style.Percent(100)), style.FontSize(agentBodyFont), style.TextColor(p.Ink)).Selectable()
				})
			}
			if len(entry.Attachments) > 0 {
				ui.Row().Style(style.Gap(6), style.Justify(style.End)).Children(func() {
					for _, name := range entry.Attachments {
						a.agentFileChip(nil, name, "", false)
					}
				})
			}
		})
	})
}

// Keep headings proportional to the short lines of a chat pane.
// Slightly lighter native body text matches the optically lighter CSS regular
// in Sage. Explicit Markdown emphasis keeps its own semibold weight.
const conversationReadingWeight style.Weight = 350

// conversationFontFamily names the native Chinese family on macOS. The
// generic CoreText cascade can pick a heavy CJK fallback even when the
// enclosing element requests Regular. On other desktop platforms we retain
// the system family and its native script fallback.
func conversationFontFamily() string {
	if runtime.GOOS == "darwin" {
		return "PingFang SC"
	}
	return ""
}

func conversationMarkdownTheme(p Palette) *markdown.Theme {
	theme := markdown.DefaultTheme(p.Theme())
	theme.Font = conversationFontFamily()
	theme.Link = p.Brand
	theme.FontSize = agentBodyFont
	theme.LineHeight = conversationLineHeight
	theme.BlockSpacing = 0.70
	theme.CodeBlockBackground = p.Raised
	theme.CodeBlockBorder = p.Hairline
	theme.CodeBlockRadius = 8
	theme.CodeFont = homeMonoFont

	for i, size := range [...]float32{16, 15, 14, 13, 13, 13} {
		theme.Headings[i].Size = size / agentBodyFont
		theme.Headings[i].Weight = 600
		theme.Headings[i].Top = .95
		theme.Headings[i].Bottom = .4
	}
	return theme
}

func (a *App) agentMessageView(tab *Tab, index int, entry acp.Entry) {
	p := a.palette
	theme := conversationMarkdownTheme(p)
	running := tab.agentStatus == acpservice.StatusRunning || tab.agentStatus == acpservice.StatusStarting
	streaming := running && index == len(tab.agentEntries)-1

	opts := &markdown.Options{
		Theme:    theme,
		WrapCode: true,
		CodeLink: func(code string) (string, bool) {
			return a.resolveAgentCodeLink(tab, code)
		},
		OnLink: func(url string) bool {
			if rest, ok := strings.CutPrefix(url, "codebay-file://"); ok {
				a.openAgentCodeLink(tab, rest)
				return true
			}
			if strings.HasPrefix(url, "http://") || strings.HasPrefix(url, "https://") || strings.HasPrefix(url, "mailto:") {
				a.openPreviewLink(url)
				return true
			}
			if url != "" && !strings.HasPrefix(url, "#") {
				a.openAgentCodeLink(tab, strings.TrimPrefix(url, "file://"))
			}

			return true
		},
	}

	displayText, _, _ := acp.ExtractNextHint(entry.Text, streaming)
	// The agent's turn is flat markdown on the wash, spanning the reading
	// column. While the last entry is actively streaming, markdown.Stream
	// parses incrementally and smoothly reveals incoming tokens.
	ui.Column().Style(style.AlignSelf(style.Start), style.Width(style.Fill), style.Gap(4)).Children(func() {
		if streaming {
			markdown.Stream(displayText, false, opts).Style(style.FontWeight(conversationReadingWeight))
		} else {
			markdown.View(displayText, opts).Style(style.FontWeight(conversationReadingWeight))
		}
		a.agentImageRow(tab, index, 0, entry.Images, false)
		if streaming {
			// A breathing caret says the turn is still writing. The box stays
			// mounted while it breathes so the bottom-pinned timeline never jumps.
			caret := ui.Box().Style(style.Width(7), style.Height(agentBodyFont+2), style.Radius(1)).Label(t("正在写入", "Writing"))
			if (time.Now().UnixMilli()/500)%2 == 0 {
				caret.Style(style.Background(p.Brand))
			}
		}
		if agentTurnConclusion(tab, index) {
			a.agentTurnFooter(tab, index, entry)
		}
	})
}

// resolveAgentCodeLink detects inline code spans that refer to a real file
// (with optional :line suffix, e.g. `internal/app/agentview.go:42`) so clicking
// them jumps directly into the editor. Elided paths containing "..." / "…" and
// bare filenames are matched against files touched in the session; unresolvable
// elided paths, wildcards, and non-existent local paths are left as plain code.
func (a *App) resolveAgentCodeLink(tab *Tab, code string) (string, bool) {
	s := strings.TrimSpace(code)
	if s == "" || len(s) > 220 || strings.ContainsAny(s, " \t\n\"'`<>|&;$(){}[]*?") || strings.Contains(s, "://") {
		return "", false
	}
	pathPart, linePart := splitPathLine(s)
	if !strings.Contains(pathPart, "/") && !strings.Contains(pathPart, ".") {
		return "", false
	}
	ext := strings.ToLower(filepath.Ext(pathPart))
	switch ext {
	case ".go", ".ts", ".tsx", ".js", ".jsx", ".py", ".rs", ".md", ".json", ".yaml", ".yml",
		".toml", ".sql", ".sh", ".css", ".html", ".swift", ".c", ".h", ".cpp", ".java", ".kt",
		".txt", ".mod", ".sum", ".xml":
	default:
		return "", false
	}

	knownMatch := false
	if strings.Contains(pathPart, "...") || strings.Contains(pathPart, "…") {
		expanded, ok := agentExpandElidedPath(tab, pathPart)
		if !ok {
			return "", false
		}
		pathPart = expanded
		knownMatch = true
	}

	if !strings.Contains(pathPart, "/") {
		if matched, ok := agentMatchBasePath(tab, pathPart); ok {
			pathPart = matched
			knownMatch = true
		}
	}

	clean := filepath.ToSlash(filepath.Clean(pathPart))
	if strings.HasPrefix(clean, "..") || strings.Contains(clean, "...") || strings.Contains(clean, "…") {
		return "", false
	}

	// For a local workspace, avoid turning hypothetical/deleted paths in prose
	// into broken clickable links.
	if tab != nil && tab.remote == "" && tab.ProjectID != "" {
		if project, ok := a.project(tab.ProjectID); ok && project.Remote == "" {
			root := tab.WorkspacePath
			if root == "" {
				root = project.Path
			}
			if !knownMatch {
				knownMatch = agentTabHasPath(tab, clean)
			}
			if filepath.IsAbs(clean) {
				if !a.localFileExistsCached(clean) {
					return "", false
				}
			} else if !knownMatch {
				if root == "" || !a.localFileExistsCached(filepath.Join(root, filepath.FromSlash(clean))) {
					return "", false
				}
			}
		}
	}

	dest := "codebay-file://" + clean
	if linePart != "" {
		dest += "#" + linePart
	}
	return dest, true
}

func splitPathLine(s string) (string, string) {
	if idx := strings.LastIndexByte(s, ':'); idx > 0 {
		tail := s[idx+1:]
		allDigits := len(tail) > 0
		for _, r := range tail {
			if r < '0' || r > '9' {
				allDigits = false
				break
			}
		}
		if allDigits {
			return s[:idx], tail
		}
	}
	return s, ""
}

// agentTabKnownPaths returns file paths touched in tab's timeline and changes,
// most recent first, for resolving elided or bare filenames in prose.
func agentTabKnownPaths(tab *Tab) []string {
	if tab == nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	add := func(raw string) {
		p := strings.TrimSpace(strings.TrimPrefix(raw, "file://"))
		if p == "" {
			return
		}
		p = filepath.ToSlash(filepath.Clean(p))
		if seen[p] {
			return
		}
		seen[p] = true
		out = append(out, p)
	}
	for i := len(tab.agentEntries) - 1; i >= 0; i-- {
		e := tab.agentEntries[i]
		if e.Tool != nil {
			for j := len(e.Tool.Diffs) - 1; j >= 0; j-- {
				add(e.Tool.Diffs[j].Path)
			}
			for j := len(e.Tool.Locations) - 1; j >= 0; j-- {
				add(e.Tool.Locations[j])
			}
		}
		for j := len(e.Attachments) - 1; j >= 0; j-- {
			add(e.Attachments[j])
		}
	}
	for _, f := range tab.agentChanges {
		add(f.Path)
	}
	return out
}

func agentTabHasPath(tab *Tab, clean string) bool {
	for _, p := range agentTabKnownPaths(tab) {
		if p == clean || strings.HasSuffix(p, "/"+clean) {
			return true
		}
	}
	return false
}

func agentMatchBasePath(tab *Tab, base string) (string, bool) {
	for _, p := range agentTabKnownPaths(tab) {
		if filepath.Base(p) == base {
			return p, true
		}
	}
	return "", false
}

// agentExpandElidedPath matches an abbreviated path like
// `/private/var/folders/.../T/opencode/acp-diff-demo.go` against real paths
// touched during the session.
func agentExpandElidedPath(tab *Tab, pattern string) (string, bool) {
	norm := strings.ReplaceAll(strings.TrimPrefix(pattern, "file://"), "…", "...")
	parts := strings.Split(norm, "...")
	if len(parts) < 2 {
		return "", false
	}
	for _, cand := range agentTabKnownPaths(tab) {
		if matchElidedSegments(parts, cand) {
			return cand, true
		}
	}
	return "", false
}

func matchElidedSegments(parts []string, candidate string) bool {
	if len(parts) == 0 {
		return false
	}
	first := parts[0]
	last := parts[len(parts)-1]
	if first != "" && !strings.HasPrefix(candidate, first) {
		return false
	}
	if last != "" && !strings.HasSuffix(candidate, last) {
		return false
	}
	if len(first)+len(last) > len(candidate) {
		return false
	}
	mid := candidate[len(first) : len(candidate)-len(last)]
	for _, seg := range parts[1 : len(parts)-1] {
		if seg == "" {
			continue
		}
		idx := strings.Index(mid, seg)
		if idx < 0 {
			return false
		}
		mid = mid[idx+len(seg):]
	}
	return true
}

type localExistsEntry struct {
	exists bool
	at     time.Time
}

var (
	localExistsMu    sync.Mutex
	localExistsCache = map[string]localExistsEntry{}
)

func (a *App) localFileExistsCached(path string) bool {
	now := time.Now()
	localExistsMu.Lock()
	if ent, ok := localExistsCache[path]; ok && now.Sub(ent.at) < 2*time.Second {
		localExistsMu.Unlock()
		return ent.exists
	}
	localExistsMu.Unlock()

	info, err := a.localInfo(path)
	ok := err == nil && !info.Dir

	localExistsMu.Lock()
	if len(localExistsCache) > 512 {
		clear(localExistsCache)
	}
	localExistsCache[path] = localExistsEntry{exists: ok, at: now}
	localExistsMu.Unlock()
	return ok
}

func (a *App) openAgentCodeLink(tab *Tab, target string) {
	path, lineStr, hasLine := strings.Cut(target, "#")
	if !hasLine {
		var lp string
		path, lp = splitPathLine(path)
		if lp != "" {
			lineStr, hasLine = lp, true
		}
	}
	if strings.Contains(path, "...") || strings.Contains(path, "…") {
		if expanded, ok := agentExpandElidedPath(tab, path); ok {
			path = expanded
		}
	}
	line := 0
	if hasLine {
		for _, r := range lineStr {
			if r >= '0' && r <= '9' {
				line = line*10 + int(r-'0')
			}
		}
	}
	a.agentOpenInspectorFile(tab, path, line)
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

// agentTurnUserEntry returns the EntryUser that started the turn ending at index.
func agentTurnUserEntry(entries []acp.Entry, index int) (acp.Entry, bool) {
	for i := index; i >= 0; i-- {
		if entries[i].Kind == acp.EntryUser {
			return entries[i], true
		}
	}
	return acp.Entry{}, false
}

// agentTurnFooter closes a finished turn: a rule under the answer, then copy,
// quote, retry, optional checkpoint diff/revert controls, and turn consumption.
func (a *App) agentTurnFooter(tab *Tab, index int, entry acp.Entry) {
	c := ui.Current()
	p := a.palette
	userEntry, hasUser := agentTurnUserEntry(tab.agentEntries, index)
	ui.Column().Style(style.Width(style.Fill), style.Gap(6), style.Padding(4, 0, 0, 0)).Children(func() {
		ui.Divider()
		ui.Row().Style(style.Width(style.Fill), style.Wrap(true), style.Gap(6), style.Align(style.Center)).Children(func() {
			button := ui.ButtonBase().Style(style.Height(controlSize), style.Padding(0, 6), style.Radius(6)).
				Label(t("复制回复", "Copy reply")).Tooltip(t("复制回复", "Copy reply"))
			button.Style(style.Hover(style.Background(p.ChipHover)))
			button.Children(func() {
				if svg := Chrome("copy"); svg != nil {
					ui.Icon(svg).Style(style.Width(12), style.Height(12), style.TextColor(p.Muted))
				}
			})
			cleanText := acp.StripNextHintTags(entry.Text)
			button.OnClick(func() {
				c.WriteClipboard(cleanText)
				a.agentSetNote(tab, t("已复制回复", "Reply copied"))
			})
			a.agentFooterAction(t("引用", "Quote"), t("引用此回复到输入框", "Quote this reply into the composer"), func() {
				quote := quoteMarkdown(cleanText)
				if strings.TrimSpace(tab.agentDraft) != "" {
					tab.agentDraft = quote + "\n\n" + tab.agentDraft
				} else {
					tab.agentDraft = quote + "\n\n"
				}
				tab.agentRefocus = true
			})
			if hasUser && strings.TrimSpace(userEntry.Text) != "" {
				a.agentFooterAction(t("重试", "Retry"), t("重新发送本轮提问", "Resend this turn's prompt"), func() {
					a.agentRetryPrompt(tab, userEntry.Text)
				})
			}
			if hasUser && userEntry.Checkpoint != "" {
				a.agentFooterAction(t("本轮 Diff", "Turn diff"), t("查看自此轮快照以来的全部改动", "Inspect changes since this turn's checkpoint"), func() {
					a.agentOpenTurnDiff(tab, userEntry.Checkpoint, firstLineText(userEntry.Text))
				})
				a.agentFooterAction(t("回滚到此轮前", "Revert"), t("将工作区恢复到此轮开始前的快照", "Revert worktree to the snapshot before this turn"), func() {
					a.agentRevertCheckpoint(tab, userEntry.Checkpoint)
				})
			}
			ui.Spacer()
			start, end := agentTurnSpan(tab.agentEntries, index)
			if start > 0 && end > start {
				ui.Text(agentDuration(end-start)).Style(style.FontSize(10.5), style.TextColor(p.Faint))
			}
			if entry.Tokens > 0 {
				ui.Textf(t("消耗 %s tokens", "%s tokens"), kTokens(entry.Tokens)).
					Style(style.FontSize(10.5), style.TextColor(p.Faint))
			}
			if entry.Cost != nil {
				ui.Text(formatCost(entry.Cost)).Style(style.FontSize(10.5), style.TextColor(p.Faint))
			}
		})
	})
}

func (a *App) agentFooterAction(label, tip string, onClick func()) {
	p := a.palette
	btn := ui.ButtonBase().Style(style.Height(controlSize), style.Padding(0, 6), style.Radius(6)).Label(label).Tooltip(tip)
	btn.Style(style.Hover(style.Background(p.ChipHover)))
	btn.Children(func() {
		ui.Text(label).Style(style.FontSize(actionFont), style.TextColor(p.Muted))
	})
	btn.OnClick(func() {
		onClick()
	})
}

func quoteMarkdown(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 400 {
		r := []rune(s)
		if len(r) > 400 {
			s = string(r[:400]) + "…"
		}
	}
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = "> " + l
	}
	return strings.Join(lines, "\n")
}

func firstLineText(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	if r := []rune(s); len(r) > 48 {
		return string(r[:48]) + "…"
	}
	return s
}

func (a *App) agentImageRow(tab *Tab, index, base int, images []acp.Image, alignEnd bool) {
	if len(images) == 0 {
		return
	}
	p := a.palette
	tileW, tileH := float32(168), float32(105)
	if len(images) > 1 {
		tileW, tileH = 112, 80
	}
	row := ui.Row().Style(style.Wrap(true), style.Gap(6))
	if alignEnd {
		row.Style(style.Justify(style.End))
	}
	row.Children(func() {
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
			label := fmt.Sprintf("%s %d", t("图片", "Image"), i+1)
			// ponytail: first decode still runs on the main thread and the cache
			// lives until the session resets; move decoding to entry ingest if a
			// huge first picture ever janks a frame.
			ui.Row().Label(label).Style(
				style.Width(tileW), style.Height(tileH), style.Radius(8), style.NoShrink(true),
				style.Padding(3), style.Background(p.Surface), style.BorderWidth(1), style.BorderColor(p.Hairline),
				style.Overflow(style.Clip),
			).Children(func() {
				ui.Image(func() ui.ImageSource { return src }).Fit(ui.Contain).Style(style.Width(style.Fill), style.Height(style.Fill))
			}).OnClick(func() {
				a.previewAttachmentData(label, img.Data, img.MimeType)
			})
		}
	})
}

func (a *App) agentThoughtCard(tab *Tab, index int, entry acp.Entry) {
	p := a.palette
	open := tab.thoughtOpen(index)
	dur := ""
	if entry.EndedMs > entry.StartedMs && entry.StartedMs > 0 {
		dur = agentDuration(entry.EndedMs - entry.StartedMs)
	} else if tab.agentStatus == acpservice.StatusRunning && index == len(tab.agentEntries)-1 {
		dur = t("思考中…", "thinking…")
	}
	brief := strings.TrimSpace(strings.SplitN(entry.Text, "\n", 2)[0])
	a.agentStepRow(*open, func() { *open = !*open }, p.Faint, false, func() {
		ink := p.Muted
		if *open {
			ink = p.Ink
		}
		ui.Text(t("深度思考", "Reasoning")).Style(style.FontSize(12), style.TextColor(ink))
		if brief != "" {
			ui.Text("· "+brief).Style(style.FontSize(11), style.TextColor(p.Faint), style.Grow(1), style.MaxLines(1), style.Ellipsis("…"))
		}
	}, func() {
		if dur != "" {
			ui.Text(dur).Style(style.Font(homeMonoFont), style.FontSize(10.5), style.TextColor(p.Faint))
		}
	})
	if *open {
		a.agentStepDrawer(func() {
			ui.Text(entry.Text).Style(style.FontSize(12), style.TextColor(p.Muted)).Selectable()
		})
	}
}

func (a *App) agentToolCard(tab *Tab, index int, tool *acp.Tool) {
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
	hasDrawer := strings.TrimSpace(tool.Command) != "" || len(tool.Diffs) > 0 || len(tool.Locations) > 0 || len(tool.Images) > 0 || strings.TrimSpace(tool.Output) != ""
	var toggle func()
	if hasDrawer {
		toggle = func() { *open = !*open }
	}
	titleColor := p.Ink
	if !hasDrawer {
		titleColor = p.Muted
	}
	// One quiet line at rest: the command that matters, its kind, and the
	// status dot with the span. Everything else lives in the drawer.
	a.agentStepRow(*open && hasDrawer, toggle, color, true, func() {
		if core != "" {
			ui.Text(core).Style(style.Font(homeMonoFont), style.FontSize(11.5), style.TextColor(titleColor), style.MaxLines(1), style.Ellipsis("…")).Tooltip(tool.Command)
			ui.Text("· "+toolKindLabel(tool.Kind)).Style(style.FontSize(11), style.TextColor(p.Faint), style.MaxLines(1))
		} else {
			ui.Text(tool.Title).Style(style.FontSize(12), style.TextColor(titleColor), style.Grow(1), style.MaxLines(1), style.Ellipsis("…")).Tooltip(tool.Title)
		}
	}, func() {
		if tool.Status == "pending" || tool.Status == "in_progress" || tool.Status == "running" {
			ui.Text(agentSpinnerFrame()).Style(style.Font(homeMonoFont), style.FontSize(10.5), style.TextColor(color))
		} else {
			ui.Box().Style(style.Width(5), style.Height(5), style.Radius(2.5), style.Background(color))
		}
		if dur != "" {
			ui.Text(dur).Style(style.Font(homeMonoFont), style.FontSize(10.5), style.TextColor(p.Faint))
		}
	})
	if !*open || !hasDrawer {
		return
	}
	a.agentStepDrawer(func() {
		if tool.Command != "" {
			ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
				ui.Text(t("完整执行命令", "Full command")).Style(style.FontSize(metaFont), style.TextColor(p.Faint), style.Grow(1))
				a.agentCopyButton(tab, t("复制命令", "Copy command"), tool.Command)
			})
			ui.Row().Style(style.Width(style.Fill), style.Padding(4, 8), style.Gap(6), style.Radius(6), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.Hairline), style.Align(style.Center)).Children(func() {
				ui.Text("$").Style(style.Font(homeMonoFont), style.FontSize(10.5), style.TextColor(p.Faint))
				ui.Text(tool.Command).Style(style.Font(homeMonoFont), style.FontSize(10.5), style.TextColor(p.Muted), style.Grow(1), style.MaxLines(2), style.Ellipsis("…")).Tooltip(tool.Command).Selectable()
			})
		}
		diffPaths := map[string]bool{}
		if len(tool.Diffs) > 0 {
			var chipOnly []acp.ToolDiff
			for _, d := range tool.Diffs {
				diffPaths[d.Path] = true
				if d.Patch == "" {
					chipOnly = append(chipOnly, d)
				}
			}
			if len(chipOnly) > 0 {
				ui.Row().Style(style.Width(style.Fill), style.Wrap(true), style.Gap(4)).Children(func() {
					for _, d := range chipOnly {
						a.agentDiffChip(tab, d)
					}
				})
			}
			for _, d := range tool.Diffs {
				if d.Patch != "" {
					a.agentInlineDiffPreview(tab, d, 30)
				}
			}
		}
		var extraLocs []string
		for _, loc := range tool.Locations {
			if !diffPaths[loc] {
				extraLocs = append(extraLocs, loc)
			}
		}
		if len(extraLocs) > 0 {
			ui.Row().Style(style.Width(style.Fill), style.Wrap(true), style.Gap(4)).Children(func() {
				for _, loc := range extraLocs {
					a.agentFileChip(tab, shortPath(loc), loc, true)
				}
			})
		}
		a.agentImageRow(tab, index, 1<<20, tool.Images, false)
		if tool.Output != "" {
			lines := strings.Split(strings.TrimRight(tool.Output, "\n"), "\n")
			showAll := tab.agentToolOutputFull != nil && tab.agentToolOutputFull[index]
			shown := lines
			truncated := false
			const tailLimit = 150
			if !showAll && len(lines) > tailLimit {
				shown = lines[len(lines)-tailLimit:]
				truncated = true
			}
			ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
				ui.Textf(t("输出 (%d 行)", "Output (%d lines)"), len(lines)).Style(style.FontSize(metaFont), style.TextColor(p.Faint), style.Grow(1))
				if truncated {
					more := ui.ButtonBase().Style(style.Height(18), style.Padding(0, 6), style.Radius(5)).Label(t("展开全部", "Show all"))
					more.Style(style.Hover(style.Background(p.ChipHover)))
					more.Children(func() {
						ui.Text(t("展开全部", "Show all")).Style(style.FontSize(metaFont), style.TextColor(p.Brand))
					})
					more.OnClick(func() {
						if tab.agentToolOutputFull == nil {
							tab.agentToolOutputFull = map[int]bool{}
						}
						tab.agentToolOutputFull[index] = true
					})
				}
				a.agentCopyButton(tab, t("复制输出", "Copy output"), tool.Output)
			})
			// Render as one selectable monospace block instead of N row widgets
			// so 64KB test outputs stay fast and support drag-to-copy.
			body := strings.Join(shown, "\n")
			if truncated {
				body = fmt.Sprintf("… (%d %s)\n%s", len(lines)-tailLimit, t("行已折叠", "earlier lines hidden"), body)
			}
			ui.ScrollView().TrackScroll(a.scrollState(fmt.Sprintf("agent-tool-output:%s:%d", tab.ID, index))).Style(style.MaxHeight(196), style.Width(style.Fill)).Children(func() {
				ui.Column().Style(style.Width(style.Fill), style.Padding(4, 8), style.Radius(6), style.Background(p.Raised)).Children(func() {
					ui.Text(body).Style(style.Font(homeMonoFont), style.FontSize(10.5), style.TextColor(p.Muted)).Selectable()
				})
			})
		}
	})
}

// agentStepRow is one timeline step as a single quiet line: marker dot,
// chevron, the title content, and the right-hand status. No card at rest;
// hover only lights a faint wash when toggle is non-nil. Clicking opens the step's drawer.
func (a *App) agentStepRow(open bool, toggle func(), marker style.Color, ring bool, content, right func()) {
	p := a.palette
	row := ui.Row().Style(style.Width(style.Fill), style.Height(26), style.Padding(0, 6), style.Gap(6), style.Radius(6), style.Align(style.Center))
	if toggle != nil {
		row.Style(style.Hover(style.Background(p.Hover)))
	}
	row.Children(func() {
		if ring {
			ui.Row().Style(style.Width(8), style.Height(8), style.Radius(4), style.BorderWidth(1), style.BorderColor(marker), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
				ui.Box().Style(style.Width(3), style.Height(3), style.Radius(1.5), style.Background(marker))
			})
		} else {
			ui.Box().Style(style.Width(6), style.Height(6), style.Radius(3), style.Background(marker))
		}
		if toggle != nil {
			chevron := "chevron-right"
			if open {
				chevron = "chevron-down"
			}
			if svg := Chrome(chevron); svg != nil {
				ui.Icon(svg).Style(style.Width(10), style.Height(10), style.TextColor(p.Faint))
			}
		} else {
			ui.Box().Style(style.Width(10), style.Height(10), style.NoShrink(true))
		}
		content()
		ui.Spacer()
		right()
	})
	if toggle != nil {
		row.OnClick(func() {
			toggle()
		})
	}
}

// agentStepDrawer is the light sheet a step opens into: a hairline edge and a
// soft shadow on the page wash, indented under the step's title.
func (a *App) agentStepDrawer(body func()) {
	p := a.palette
	ui.Column().Style(style.Width(style.Fill), style.Padding(2, 0, 6, 24)).Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.Padding(8, 10), style.Gap(6), panelCardStyle(p)).Children(body)
	})
}

// agentCopyButton copies text to the clipboard and flashes a note below the composer.
func (a *App) agentCopyButton(tab *Tab, label, text string) {
	c := ui.Current()
	p := a.palette
	button := ui.ButtonBase().Style(style.Height(18), style.Padding(0, 6), style.Radius(5)).Label(label)
	button.Style(style.Hover(style.Background(p.ChipHover)))
	button.Children(func() {
		ui.Text(label).Style(style.FontSize(metaFont), style.TextColor(p.Muted))
	})
	button.OnClick(func() {
		c.WriteClipboard(text)
		a.agentSetNote(tab, t("已复制", "Copied"))
	})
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

// agentDiffChip is one edited file with its line counts; clicking opens the
// side-by-side split diff right next to the conversation.
func (a *App) agentDiffChip(tab *Tab, d acp.ToolDiff) {
	p := a.palette
	chip := ui.Row().Style(style.Height(20), style.Padding(0, 6), style.Gap(4), style.Radius(6), style.Align(style.Center)).Label(t("查看改动", "View change")).Tooltip(d.Path)
	chip.Style(style.Hover(style.Background(p.ChipHover)))
	chip.Children(func() {
		ui.Text(shortPath(d.Path)).Style(style.FontSize(metaFont), style.TextColor(p.Muted), style.MaxWidth(180), style.SingleLine(true), style.Ellipsis("…"))
		ui.Textf("+%d", d.Added).Style(style.FontSize(metaFont), style.TextColor(p.Green))
		ui.Textf("−%d", d.Removed).Style(style.FontSize(metaFont), style.TextColor(p.Red))
	})
	chip.OnClick(func() {
		a.agentOpenSplitDiffWithPatch(tab, d.Path, "unstaged", d.Patch)
	})
}

// agentFileChip is a clickable file name; with a path it opens the file.
func (a *App) agentFileChip(tab *Tab, name, path string, open bool) {
	p := a.palette
	chip := ui.Row().Style(style.Height(agentChipH), style.Padding(0, 7), style.Gap(5), style.Radius(agentChipRadius), style.Background(p.Chip), style.Align(style.Center)).Label(name)
	if open {
		chip.Tooltip(path)
	}
	chip.Style(style.Hover(style.Background(p.ChipHover)))
	chip.Children(func() {
		if svg := Chrome("note"); svg != nil {
			ui.Icon(svg).Style(style.Width(11), style.Height(11), style.TextColor(p.Faint))
		}
		ui.Text(name).Style(style.FontSize(10.5), style.TextColor(p.Muted), style.MaxWidth(200), style.SingleLine(true), style.Ellipsis("…"))
	})
	chip.OnClick(func() {
		if open {
			a.agentOpenFile(tab, path)
		}
	})
}

// agentOpenFile opens a file an agent touched inside the Agent tab's right-side
// read-only Inspector so the conversation stays visible; the user can promote
// to Code mode with one click whenever they want to edit it.
func (a *App) agentOpenFile(tab *Tab, path string) {
	a.agentOpenInspectorFile(tab, path, 0)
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

func (a *App) agentPlanCard(entry acp.Entry) {
	p := a.palette
	done := 0
	for _, item := range entry.Plan {
		if item.Status == "completed" {
			done++
		}
	}
	// Flat like the rest of the page: a plan is a list, not a card.
	ui.Column().Style(style.Width(style.Fill), style.Padding(4, 0), style.Gap(7)).Children(func() {
		ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
			if svg := Chrome("list"); svg != nil {
				ui.Icon(svg).Style(style.Width(13), style.Height(13), style.TextColor(p.Brand))
			}
			ui.Text(t("任务计划", "Plan")).Style(style.FontSize(12), style.FontWeight(style.Bold), style.TextColor(p.Ink), style.Grow(1))
			ui.Textf("%d/%d", done, len(entry.Plan)).Style(style.FontSize(10.5), style.TextColor(p.Faint))
		})
		ui.Column().Style(style.Gap(5)).Children(func() {
			for _, item := range entry.Plan {
				ui.Row().Style(style.Gap(7), style.Align(style.Center)).Children(func() {
					ui.Text(planMark(item.Status)).Style(style.FontSize(12), style.TextColor(planColor(p, item.Status)))
					color := p.Muted
					if item.Status == "in_progress" {
						color = p.Ink
					}
					ui.Text(item.Content).Style(style.FontSize(12), style.TextColor(color), style.Grow(1))
				})
			}
		})
	})
}

func (a *App) agentErrorCard(tab *Tab, entry acp.Entry) {
	p := a.palette
	ui.Column().Style(style.Width(style.Fill), style.Padding(9, 11), style.Radius(agentCardRadius), style.Gap(6), style.Background(mixColor(p.Surface, p.Red, 0.06)), style.BorderWidth(1), style.BorderColor(p.Red)).Children(func() {
		ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
			if svg := Chrome("alert"); svg != nil {
				ui.Icon(svg).Style(style.Width(13), style.Height(13), style.TextColor(p.Red))
			}
			ui.Text(t("出错", "Error")).Style(style.FontSize(11.5), style.FontWeight(style.Bold), style.TextColor(p.Red), style.Grow(1))
		})
		ui.Text(entry.Text).Style(style.FontSize(12), style.TextColor(p.Muted)).Selectable()
		ui.Row().Style(style.Wrap(true), style.Gap(6), style.Align(style.Center)).Children(func() {
			if last := agentLastUserPrompt(tab); last != "" {
				panelPrimaryButton(t("重试上一轮", "Retry last turn")).Style(style.FontSize(11)).OnClick(func() {
					a.agentRetryPrompt(tab, last)
				})
			}
			ui.Button(t("重启会话", "Restart session")).Style(style.FontSize(11)).OnClick(func() {
				a.agentRestartSession(tab)
			})
			ui.Button(t("查看日志 stderr", "View stderr")).Style(style.FontSize(11)).OnClick(func() {
				tab.agentStderrOpen = !tab.agentStderrOpen
			})
		})
	})
}

// agentRequestCard is the approval the agent waits for: what it wants to do,
// a preview of the command or edit diff, and the answers it offered.
func (a *App) agentRequestCard(tab *Tab) {
	if tab.agentRequest == nil {
		return
	}
	p := a.palette
	request := tab.agentRequest.Request
	diffs := acp.ExtractDiffs(request.ToolCall.Content)
	// A tinted flat row, not a filled card: attention without breaking the
	// empty page's language.
	ui.Column().Style(style.Width(style.Fill), style.Padding(11, 13), style.Radius(agentCardRadius), style.Gap(8), style.Background(mixColor(p.Surface, p.Amber, 0.08)), style.BorderWidth(1), style.BorderColor(p.Amber)).Children(func() {
		ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
			if svg := Chrome("lock"); svg != nil {
				ui.Icon(svg).Style(style.Width(13), style.Height(13), style.TextColor(p.Amber))
			}
			label := t("需要你的确认", "Approval needed")
			if tab.agentRequestPending > 1 {
				label = fmt.Sprintf(t("需要你的确认 (1/%d)", "Approval needed (1/%d)"), tab.agentRequestPending)
			}
			ui.Text(label).Style(style.FontSize(11.5), style.FontWeight(style.Bold), style.TextColor(p.Amber), style.Grow(1))
			if request.ToolCall.Kind != "" {
				ui.Text(toolKindLabel(request.ToolCall.Kind)).Style(style.FontSize(metaFont), style.TextColor(p.Faint))
			}
		})
		ui.Text(request.ToolCall.Title).Style(style.FontSize(13), style.TextColor(p.Ink))
		if cmd := requestCommand(request); cmd != "" {
			ui.Text("$ "+cmd).Style(style.Font(homeMonoFont), style.FontSize(11.5), style.TextColor(p.Muted), style.MaxLines(6)).Selectable()
		}
		if len(request.ToolCall.Locations) > 0 && len(diffs) == 0 {
			ui.Row().Style(style.Width(style.Fill), style.Wrap(true), style.Gap(4)).Children(func() {
				for _, loc := range request.ToolCall.Locations {
					if loc.Path != "" {
						a.agentFileChip(tab, shortPath(loc.Path), loc.Path, true)
					}
				}
			})
		}
		for _, d := range diffs {
			a.agentInlineDiffPreview(tab, d, 16)
		}
		ui.Row().Style(style.Wrap(true), style.Gap(8)).Children(func() {
			rejectShown := false
			for _, option := range request.Options {
				kind := strings.ToLower(strings.TrimSpace(option.Kind))
				primary := strings.HasPrefix(kind, "allow")
				if isRejectPermissionKind(kind) {
					rejectShown = true
				}
				button := ui.Button(permissionOptionLabel(option)).Style(style.FontSize(11))
				if primary {
					button.Style(panelPrimaryStyle(p), style.TextColor(p.primaryInk()))
				}
				button.OnClick(func() {
					a.agentApprove(tab, option.OptionID)
				})
			}
			if !rejectShown {
				ui.Button(t("拒绝", "Reject")).Style(style.FontSize(11)).OnClick(func() {
					a.agentApprove(tab, "")
				})
			}
		})
	})
}

// agentChangesBar summarises what the turn left changed, with both side-by-side
// split review and per-file diff dropdown.
func (a *App) agentChangesBar(tab *Tab) {
	if len(tab.agentChanges) == 0 {
		return
	}
	p := a.palette
	ui.Column().Style(style.Width(style.Fill), style.Padding(0, 16), style.Align(style.Center)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.MaxWidth(agentColumnWidth), style.Padding(6, 10), style.Gap(8), style.Align(style.Center), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.Hairline), style.Radius(agentCardRadius)).Children(func() {
			if svg := Chrome("git-branch"); svg != nil {
				ui.Icon(svg).Style(style.Width(13), style.Height(13), style.TextColor(p.Muted))
			}
			ui.Textf(t("本轮改动 %d 个文件", "%d files changed"), len(tab.agentChanges)).
				Style(style.FontSize(11.5), style.TextColor(p.Muted))
			ui.Textf("+%d", tab.agentChangesAdded).Style(style.FontSize(11.5), style.TextColor(p.Green))
			ui.Textf("−%d", tab.agentChangesRemoved).Style(style.FontSize(11.5), style.TextColor(p.Red))
			ui.Spacer()
			splitBtn := ui.ButtonBase().Style(style.Height(agentChipH), style.Padding(0, 8), style.Radius(agentChipRadius), style.Background(p.Chip)).Label(t("分屏审阅", "Split diff")).
				Tooltip(t("在右侧并排打开本轮 Diff，边看边改", "Review changes side-by-side next to the chat"))
			splitBtn.Style(style.Hover(style.Background(p.ChipHover)))
			splitBtn.Children(func() {
				label := t("分屏审阅", "Split diff")
				if tab.agentSplitDiffPath != "" {
					label = t("收起分屏", "Close split")
				}
				ui.Text(label).Style(style.FontSize(agentChipFont), style.TextColor(p.Ink))
			})
			splitBtn.OnClick(func() {
				if tab.agentSplitDiffPath != "" {
					a.agentCloseSplitDiff(tab)
				} else {
					first := tab.agentChanges[0]
					a.agentOpenSplitDiff(tab, first.Path, first.Area)
				}
			})
			button := ui.ButtonBase().Style(style.Height(agentChipH), style.Padding(0, 8), style.Radius(agentChipRadius), style.Background(p.Chip)).Label(t("查看", "Review"))
			button.Style(style.Hover(style.Background(p.ChipHover)))
			button.Children(func() {
				ui.Text(t("查看改动", "Review changes")).Style(style.FontSize(agentChipFont), style.TextColor(p.Ink))
			})
			button.PopoverMenuButton(func(m *ui.Menu) {
				for _, f := range tab.agentChanges {
					label := fmt.Sprintf("%s  +%d −%d", f.Path, f.Added, f.Removed)
					m.Item(label).OnClick(func() {
						a.agentOpenChange(tab, f.Path, f.Area)
					})
				}
			})
		})
	})
}

// agentActivityBar lists the background jobs and subagents the session
// started, with their lifecycle status, so long work stays visible even when
// its tool line is folded into a collapsed process block.
func (a *App) agentActivityBar(tab *Tab) {
	if len(tab.agentJobs) == 0 && len(tab.agentAgents) == 0 {
		return
	}
	p := a.palette
	ui.Column().Style(style.Width(style.Fill), style.Padding(0, 16), style.Align(style.Center)).Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.MaxWidth(agentColumnWidth), style.Padding(6, 10), style.Gap(5), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.Hairline), style.Radius(agentCardRadius)).Children(func() {
			for _, job := range tab.agentJobs {
				agentActivityRow(p, "terminal", job)
			}
			for _, agent := range tab.agentAgents {
				agentActivityRow(p, "sparkles", agent)
			}
		})
	})
}

// agentLiveRow is the "still working" line at the timeline tail: a spinning
// frame, what the turn is doing now, and elapsed seconds — so a silent model
// wait still looks alive instead of a frozen page.
func (a *App) agentLiveRow(tab *Tab) {
	p := a.palette
	ui.Row().Style(style.Width(style.Fill), style.Gap(7), style.Align(style.Center)).Children(func() {
		ui.Text(agentSpinnerFrame()).Style(style.Font(homeMonoFont), style.FontSize(12), style.TextColor(p.Brand))
		label := t("正在处理…", "Working…")
		if settingsBool(a.settingsValues, false, "ui", "expandChatTools") {
			label = agentLiveLabel(tab)
		}
		ui.Text(label).Style(style.FontSize(11.5), style.TextColor(p.Brand), style.Grow(1), style.MinWidth(0), style.MaxLines(1), style.Ellipsis("…"))
		secs := int64(0)
		if tab.agentTurnMs > 0 {
			secs = (time.Now().UnixMilli() - tab.agentTurnMs) / 1000
		}
		ui.Textf(t("用时 %d 秒", "%ds elapsed"), secs).Style(style.FontSize(10.5), style.TextColor(p.Faint), style.NoShrink(true))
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

func agentActivityRow(p Palette, icon string, act acpservice.Activity) {
	ui.Row().Style(style.Gap(7), style.Align(style.Center)).Children(func() {
		if svg := Chrome(icon); svg != nil {
			ui.Icon(svg).Style(style.Width(12), style.Height(12), style.TextColor(p.Muted))
		}
		label := act.Label
		if label == "" {
			label = act.ID
		}
		ui.Text(label).Style(style.FontSize(11.5), style.TextColor(p.Muted), style.Grow(1), style.MaxLines(1), style.Ellipsis("…")).Tooltip(label)
		color := activityColor(p, act.Status)
		if act.Status == "running" || act.Status == "stopping" {
			ui.Text(agentSpinnerFrame()).Style(style.Font(homeMonoFont), style.FontSize(10.5), style.TextColor(color))
		} else {
			ui.Box().Style(style.Width(5), style.Height(5), style.Radius(2.5), style.Background(color))
		}
		ui.Text(activityStatusLabel(act.Status)).Style(style.FontSize(10.5), style.TextColor(p.Faint))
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

func activityColor(p Palette, status string) style.Color {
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

// agentOpenChange opens one changed file's diff inside the Agent tab's right-side
// Inspector so the conversation stays visible; promoting to Git opens a full
// Git diff tab via agentOpenGitDiffTab.
func (a *App) agentOpenChange(tab *Tab, path, area string) {
	a.agentOpenSplitDiff(tab, path, area)
}

// agentOpenGitDiffTab opens one changed file's diff in the Git group's tab
// strip after resolving its repository-relative path and live git status.
func (a *App) agentOpenGitDiffTab(tab *Tab, path, area string) {
	project, ok := a.project(tab.ProjectID)
	if !ok {
		return
	}
	path = strings.TrimPrefix(path, "file://")
	fallback := protocol.GitFileChange{Path: path, Kind: protocol.GitChangeModified, Area: protocol.GitAreaUnstaged}
	switch area {
	case "staged":
		fallback.Area = protocol.GitAreaStaged
	case "untracked":
		fallback.Area = protocol.GitAreaUntracked
		fallback.Kind = protocol.GitChangeAdded
	case "conflicted":
		fallback.Area = protocol.GitAreaConflicted
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		gateway := a.gitForProject(project)
		root, rootErr := gateway.RepositoryRoot(ctx, project.Path)
		repoOK := rootErr == nil && root != ""
		if !repoOK {
			root = project.Path
		}
		rel, external := agentRepoRelPath(root, path)
		if !repoOK || external {
			if toolPatch := agentToolPatchFor(tab, path); toolPatch != nil {
				a.post(func() { a.openInlineDiff(project, path, toolPatch) })
				return
			}
		}
		change := protocol.GitFileChange{Path: rel, Kind: fallback.Kind, Area: fallback.Area}
		if status, e := gateway.ReadStatus(ctx, project.Path); e == nil {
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

func planColor(p Palette, status string) style.Color {
	switch status {
	case "completed":
		return p.Green
	case "in_progress":
		return p.Brand
	}
	return p.Faint
}

func toolColor(p Palette, status string) style.Color {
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
	switch strings.ToLower(kind) {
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
	case "other":
		return t("其他", "other")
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
