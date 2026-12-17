package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/gitread"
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
func (a *App) agentTabView(c *ui.Context, tab *Tab) {
	a.focusedTerm = nil
	tab.agentUnreadDone = false
	a.agentRefreshBranch(tab)
	// The empty page's language carries into the conversation: the wash stays
	// softly veiled, messages and composer sit flat on it.
	running := tab.agentStatus == acpservice.StatusRunning || tab.agentStatus == acpservice.StatusStarting
	if running || agentActivityActive(tab) {
		c.After(80 * time.Millisecond)
	}
	ui.Column(c).Grow(1).MinHeight(0).MinWidth(0).Children(func() {
		a.agentStatusBanners(c, tab)
		a.agentFindBar(c, tab)
		a.agentStderrDrawer(c, tab)
		a.agentTranscript(c, tab)
		a.agentContextTray(c, tab)
		ui.Column(c).FillWidth().Padding(4, 16, 12, 16).Gap(6).AlignItems(ui.Center).Children(func() {
			a.agentComposerView(c, tab)
		})
	})
	a.agentTurnDiffModal(c, tab)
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
	live := tab.agentStatus == acpservice.StatusRunning || tab.agentStatus == acpservice.StatusStarting
	if live {
		n++ // the live "still working" line pinned to the tail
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
				case live && i == n-1:
					a.agentLiveRow(c, tab)
				default:
					a.agentEmptyState(c, tab)
				}
			})
		})
	}).Grow(1).MinHeight(0).Padding(12, 18, 12, 18).Gap(agentGap)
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
// a semantic summary line (reads, edits, runs, failures) with any edited file
// chips, then one single-line step per entry, each opening a light drawer.
func (a *App) agentProcessGroup(c *ui.Context, tab *Tab, start int, group []acp.Entry, concluded bool) {
	p := a.palette
	open := tab.processOpen(start)
	hasFail := agentGroupHasFailure(group)
	// Auto-collapse once when the conclusion lands, unless a tool step failed
	// so errors are never hidden silently.
	if concluded && !hasFail && !tab.agentProcessCollapsed[start] {
		*open = false
		tab.agentProcessCollapsed[start] = true
	}
	running := tab.agentStatus == acpservice.StatusRunning || tab.agentStatus == acpservice.StatusStarting
	summary := agentGroupSummary(group, running && !concluded)
	diffs := agentGroupDiffs(group)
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
			ink := p.Ink
			if hasFail {
				ink = p.Red
			}
			ui.Text(c, summary).FontSize(12).TextColor(ink).SingleLine().Ellipsis("…")
			if !*open && len(diffs) > 0 {
				for idx, d := range diffs {
					if idx >= 2 {
						ui.Text(c, fmt.Sprintf("+%d", len(diffs)-2)).FontSize(10).TextColor(p.Faint)
						break
					}
					a.agentDiffChip(c, tab, d)
				}
			}
			ui.Spacer(c)
			if span := agentGroupSpan(group); span > 0 {
				dot := p.Green
				if hasFail {
					dot = p.Red
				} else if running && !concluded {
					dot = p.Brand
				}
				ui.Box(c).Width(5).Height(5).Radius(2.5).Background(dot)
				ui.Text(c, agentDuration(span)).Font(homeMonoFont).FontSize(10.5).TextColor(p.Faint)
			}
		})
		if row.Clicked() {
			*open = !*open
		}
		if *open {
			// A subtle vertical guide line visually connects every reasoning
			// and tool call step inside the expanded turn block.
			ui.Row(c).FillWidth().Padding(2, 0, 4, 10).Gap(8).AlignItems(ui.Stretch).Children(func() {
				ui.Box(c).Width(1).Background(p.Hairline)
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					for k, e := range group {
						a.agentEntryView(c, tab, start+k, e)
					}
				})
			})
		}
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
		a.agentErrorCard(c, tab, entry)
	}
}

func (a *App) agentUserCard(c *ui.Context, tab *Tab, index int, entry acp.Entry) {
	p := a.palette
	// Give every turn after the first a subtle top breath so multi-turn
	// conversations read like clean chapters, and reveal copy/edit actions only
	// on hover so the card stays quiet at rest.
	topPad := float32(0)
	if index > 0 {
		topPad = 6
	}
	wrap := ui.Row(c).FillWidth().Padding(topPad, 0, 0, 0).Justify(ui.End).AlignItems(ui.End).Gap(6)
	hovered := wrap.Hovered()
	wrap.Children(func() {
		if hovered && entry.Text != "" {
			ui.Row(c).Gap(2).Padding(0, 0, 4, 0).AlignItems(ui.Center).Children(func() {
				a.agentFooterAction(c, t("复制", "Copy"), t("复制消息", "Copy message"), func() {
					c.WriteClipboard(entry.Text)
					a.agentSetNote(tab, t("已复制消息", "Message copied"))
				})
				a.agentFooterAction(c, t("重发", "Reuse"), t("填入输入框重新编辑发送", "Load into composer to edit and resend"), func() {
					tab.agentDraft = entry.Text
					tab.agentRefocus = true
				})
			})
		}
		ui.Column(c).MaxWidth(580).MinWidth(0).AlignItems(ui.End).Gap(6).Children(func() {
			if len(entry.Images) > 0 {
				ui.Row(c).Justify(ui.End).Children(func() {
					a.agentImageRow(c, tab, index, 0, entry.Images)
				})
			}
			if entry.Text != "" {
				// MaxWidthPercent caps the shrink-to-fit floor: an unbreakable
				// word (a long URL) otherwise widens the card past the column
				// via its min-content width.
				ui.Column(c).MaxWidthPercent(100).Padding(8, 12).Radius(agentCardRadius).
					Background(p.Raised).Border(1, p.Hairline).Children(func() {
					ui.Text(c, entry.Text).MaxWidthPercent(100).FontSize(agentBodyFont).TextColor(p.Ink).Selectable()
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
	})
}

// Keep headings proportional to the short lines of a chat pane.
func conversationMarkdownTheme(p Palette) *markdown.Theme {
	theme := markdown.DefaultTheme(p.Theme())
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

func (a *App) agentMessageView(c *ui.Context, tab *Tab, index int, entry acp.Entry) {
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
		OnLink: func(url string) {
			if rest, ok := strings.CutPrefix(url, "codebay-file://"); ok {
				a.openAgentCodeLink(tab, rest)
				return
			}
			if strings.HasPrefix(url, "http://") || strings.HasPrefix(url, "https://") || strings.HasPrefix(url, "mailto:") {
				a.openPreviewLink(url)
				return
			}
			if url != "" && !strings.HasPrefix(url, "#") {
				a.openAgentCodeLink(tab, strings.TrimPrefix(url, "file://"))
			}
		},
	}

	// The agent's turn is flat markdown on the wash, spanning the reading
	// column. While the last entry is actively streaming, markdown.Stream
	// parses incrementally and smoothly reveals incoming tokens.
	ui.Column(c).AlignSelf(ui.Start).FillWidth().Gap(4).Children(func() {
		if streaming {
			markdown.Stream(c, entry.Text, opts)
		} else {
			markdown.View(c, entry.Text, opts)
		}
		a.agentImageRow(c, tab, index, 0, entry.Images)
		if streaming {
			// A breathing caret says the turn is still writing. The box stays
			// mounted while it breathes so the bottom-pinned timeline never jumps.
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
				if !localFileExistsCached(clean) {
					return "", false
				}
			} else if !knownMatch {
				if root == "" || !localFileExistsCached(filepath.Join(root, filepath.FromSlash(clean))) {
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

func localFileExistsCached(path string) bool {
	now := time.Now()
	localExistsMu.Lock()
	if ent, ok := localExistsCache[path]; ok && now.Sub(ent.at) < 2*time.Second {
		localExistsMu.Unlock()
		return ent.exists
	}
	localExistsMu.Unlock()

	info, err := os.Stat(path)
	ok := err == nil && !info.IsDir()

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
func (a *App) agentTurnFooter(c *ui.Context, tab *Tab, index int, entry acp.Entry) {
	p := a.palette
	userEntry, hasUser := agentTurnUserEntry(tab.agentEntries, index)
	ui.Column(c).FillWidth().Gap(6).Padding(4, 0, 0, 0).Children(func() {
		ui.Divider(c)
		ui.Row(c).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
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
				a.agentSetNote(tab, t("已复制回复", "Reply copied"))
			}
			a.agentFooterAction(c, t("引用", "Quote"), t("引用此回复到输入框", "Quote this reply into the composer"), func() {
				quote := quoteMarkdown(entry.Text)
				if strings.TrimSpace(tab.agentDraft) != "" {
					tab.agentDraft = quote + "\n\n" + tab.agentDraft
				} else {
					tab.agentDraft = quote + "\n\n"
				}
				tab.agentRefocus = true
			})
			if hasUser && strings.TrimSpace(userEntry.Text) != "" {
				a.agentFooterAction(c, t("重试", "Retry"), t("重新发送本轮提问", "Resend this turn's prompt"), func() {
					a.agentRetryPrompt(tab, userEntry.Text)
				})
			}
			if hasUser && userEntry.Checkpoint != "" {
				a.agentFooterAction(c, t("本轮 Diff", "Turn diff"), t("查看自此轮快照以来的全部改动", "Inspect changes since this turn's checkpoint"), func() {
					a.agentOpenTurnDiff(tab, userEntry.Checkpoint, firstLineText(userEntry.Text))
				})
				a.agentFooterAction(c, t("回滚到此轮前", "Revert"), t("将工作区恢复到此轮开始前的快照", "Revert worktree to the snapshot before this turn"), func() {
					a.agentRevertCheckpoint(tab, userEntry.Checkpoint)
				})
			}
			ui.Spacer(c)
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

func (a *App) agentFooterAction(c *ui.Context, label, tip string, onClick func()) {
	p := a.palette
	btn := ui.ButtonBase(c).Height(controlSize).Padding(0, 6).Radius(6).Label(label).Tooltip(tip)
	if btn.Hovered() {
		btn.Background(p.ChipHover)
	}
	btn.Children(func() {
		ui.Text(c, label).FontSize(actionFont).TextColor(p.Muted)
	})
	if btn.Clicked() {
		onClick()
	}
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
			ui.Text(c, agentSpinnerFrame()).Font(homeMonoFont).FontSize(10.5).TextColor(color)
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
				a.agentCopyButton(c, tab, t("复制命令", "Copy command"), tool.Command)
			})
			ui.Row(c).FillWidth().Padding(4, 8).Gap(6).Radius(6).
				Background(p.Raised).Border(1, p.Hairline).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "$").Font(homeMonoFont).FontSize(10.5).TextColor(p.Faint)
				ui.Text(c, tool.Command).Font(homeMonoFont).FontSize(10.5).TextColor(p.Muted).
					Grow(1).MaxLines(2).Ellipsis("…").Tooltip(tool.Command).Selectable()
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
				ui.Row(c).FillWidth().Wrap().Gap(4).Children(func() {
					for _, d := range chipOnly {
						a.agentDiffChip(c, tab, d)
					}
				})
			}
			for _, d := range tool.Diffs {
				if d.Patch != "" {
					a.agentInlineDiffPreview(c, tab, d, 30)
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
			ui.Row(c).FillWidth().Wrap().Gap(4).Children(func() {
				for _, loc := range extraLocs {
					a.agentFileChip(c, tab, shortPath(loc), loc, true)
				}
			})
		}
		a.agentImageRow(c, tab, index, 1<<20, tool.Images)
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
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, fmt.Sprintf(t("输出 (%d 行)", "Output (%d lines)"), len(lines))).FontSize(10).TextColor(p.Faint).Grow(1)
				if truncated {
					more := ui.ButtonBase(c).Height(18).Padding(0, 6).Radius(5).Label(t("展开全部", "Show all"))
					if more.Hovered() {
						more.Background(p.ChipHover)
					}
					more.Children(func() {
						ui.Text(c, t("展开全部", "Show all")).FontSize(10).TextColor(p.Brand)
					})
					if more.Clicked() {
						if tab.agentToolOutputFull == nil {
							tab.agentToolOutputFull = map[int]bool{}
						}
						tab.agentToolOutputFull[index] = true
					}
				}
				a.agentCopyButton(c, tab, t("复制输出", "Copy output"), tool.Output)
			})
			// Render as one selectable monospace block instead of N row widgets
			// so 64KB test outputs stay fast and support drag-to-copy.
			body := strings.Join(shown, "\n")
			if truncated {
				body = fmt.Sprintf("… (%d %s)\n%s", len(lines)-tailLimit, t("行已折叠", "earlier lines hidden"), body)
			}
			ui.Scroll(c).MaxHeight(196).FillWidth().Children(func() {
				ui.Column(c).FillWidth().Padding(4, 8).Radius(6).Background(p.Raised).Children(func() {
					ui.Text(c, body).Font(homeMonoFont).FontSize(10.5).TextColor(p.Muted).Selectable()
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

// agentCopyButton copies text to the clipboard and flashes a note below the composer.
func (a *App) agentCopyButton(c *ui.Context, tab *Tab, label, text string) {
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
		a.agentSetNote(tab, t("已复制", "Copied"))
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

// agentDiffChip is one edited file with its line counts; clicking opens the
// side-by-side split diff right next to the conversation.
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
		a.agentOpenSplitDiffWithPatch(tab, d.Path, "unstaged", d.Patch)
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

func (a *App) agentErrorCard(c *ui.Context, tab *Tab, entry acp.Entry) {
	p := a.palette
	ui.Column(c).FillWidth().Padding(9, 11).Radius(agentCardRadius).Gap(6).
		Background(mixColor(p.Surface, p.Red, 0.06)).Border(1, p.Red).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			if svg := Chrome("alert"); svg != nil {
				ui.Icon(c, svg).Size(13, 13).TextColor(p.Red)
			}
			ui.Text(c, t("出错", "Error")).FontSize(11.5).Bold().TextColor(p.Red).Grow(1)
		})
		ui.Text(c, entry.Text).FontSize(12).TextColor(p.Muted).Selectable()
		ui.Row(c).Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
			if last := agentLastUserPrompt(tab); last != "" {
				if ui.Button(c, t("重试上一轮", "Retry last turn")).FontSize(11).
					Background(p.Brand).TextColor(ui.RGB(255, 255, 255)).Clicked() {
					a.agentRetryPrompt(tab, last)
				}
			}
			if ui.Button(c, t("重启会话", "Restart session")).FontSize(11).Clicked() {
				a.agentRestartSession(tab)
			}
			if ui.Button(c, t("查看日志 stderr", "View stderr")).FontSize(11).Clicked() {
				tab.agentStderrOpen = !tab.agentStderrOpen
			}
		})
	})
}

// agentRequestCard is the approval the agent waits for: what it wants to do,
// a preview of the command or edit diff, and the answers it offered.
func (a *App) agentRequestCard(c *ui.Context, tab *Tab) {
	if tab.agentRequest == nil {
		return
	}
	p := a.palette
	request := tab.agentRequest.Request
	diffs := acp.ExtractDiffs(request.ToolCall.Content)
	// A tinted flat row, not a filled card: attention without breaking the
	// empty page's language.
	ui.Column(c).FillWidth().Padding(11, 13).Radius(agentCardRadius).Gap(8).
		Background(mixColor(p.Surface, p.Amber, 0.08)).Border(1, p.Amber).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			if svg := Chrome("lock"); svg != nil {
				ui.Icon(c, svg).Size(13, 13).TextColor(p.Amber)
			}
			label := t("需要你的确认", "Approval needed")
			if tab.agentRequestPending > 1 {
				label = fmt.Sprintf(t("需要你的确认 (1/%d)", "Approval needed (1/%d)"), tab.agentRequestPending)
			}
			ui.Text(c, label).FontSize(11.5).Bold().TextColor(p.Amber).Grow(1)
			if request.ToolCall.Kind != "" {
				ui.Text(c, toolKindLabel(request.ToolCall.Kind)).FontSize(10).TextColor(p.Faint)
			}
		})
		ui.Text(c, request.ToolCall.Title).FontSize(13).TextColor(p.Ink)
		if cmd := requestCommand(request); cmd != "" {
			ui.Text(c, "$ "+cmd).Font(homeMonoFont).FontSize(11.5).TextColor(p.Muted).
				MaxLines(6).Selectable()
		}
		if len(request.ToolCall.Locations) > 0 && len(diffs) == 0 {
			ui.Row(c).FillWidth().Wrap().Gap(4).Children(func() {
				for _, loc := range request.ToolCall.Locations {
					if loc.Path != "" {
						a.agentFileChip(c, tab, shortPath(loc.Path), loc.Path, true)
					}
				}
			})
		}
		for _, d := range diffs {
			a.agentInlineDiffPreview(c, tab, d, 16)
		}
		ui.Row(c).Wrap().Gap(8).Children(func() {
			rejectShown := false
			for _, option := range request.Options {
				kind := strings.ToLower(strings.TrimSpace(option.Kind))
				primary := strings.HasPrefix(kind, "allow")
				if isRejectPermissionKind(kind) {
					rejectShown = true
				}
				button := ui.Button(c, permissionOptionLabel(option)).FontSize(11)
				if primary {
					button.Background(p.Brand).TextColor(ui.RGB(255, 255, 255))
				}
				if button.Clicked() {
					a.agentApprove(tab, option.OptionID)
				}
			}
			if !rejectShown && ui.Button(c, t("拒绝", "Reject")).FontSize(11).Clicked() {
				a.agentApprove(tab, "")
			}
		})
	})
}

// agentChangesBar summarises what the turn left changed, with both side-by-side
// split review and per-file diff dropdown.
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
			splitBtn := ui.ButtonBase(c).Height(agentChipH).Padding(0, 8).Radius(agentChipRadius).
				Background(p.Chip).Label(t("分屏审阅", "Split diff")).
				Tooltip(t("在右侧并排打开本轮 Diff，边看边改", "Review changes side-by-side next to the chat"))
			if splitBtn.Hovered() {
				splitBtn.Background(p.ChipHover)
			}
			splitBtn.Children(func() {
				label := t("分屏审阅", "Split diff")
				if tab.agentSplitDiffPath != "" {
					label = t("收起分屏", "Close split")
				}
				ui.Text(c, label).FontSize(agentChipFont).TextColor(p.Ink)
			})
			if splitBtn.Clicked() {
				if tab.agentSplitDiffPath != "" {
					a.agentCloseSplitDiff(tab)
				} else {
					first := tab.agentChanges[0]
					a.agentOpenSplitDiff(tab, first.Path, first.Area)
				}
			}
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
	ui.Row(c).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
		ui.Text(c, agentSpinnerFrame()).Font(homeMonoFont).FontSize(12).TextColor(p.Brand)
		// The phase names a whole command: let it take the room left over and
		// cut it short, so the seconds beside it stay on one line.
		ui.Text(c, agentLiveLabel(tab)).FontSize(11.5).TextColor(p.Brand).
			Grow(1).MinWidth(0).MaxLines(1).Ellipsis("…")
		secs := int64(0)
		if tab.agentTurnMs > 0 {
			secs = (time.Now().UnixMilli() - tab.agentTurnMs) / 1000
		}
		ui.Text(c, fmt.Sprintf(t("用时 %d 秒", "%ds elapsed"), secs)).FontSize(10.5).TextColor(p.Faint).Shrink(0)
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
			ui.Text(c, agentSpinnerFrame()).Font(homeMonoFont).FontSize(10.5).TextColor(color)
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
		root, rootErr := reader.RepositoryRoot(ctx, project.Path)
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
