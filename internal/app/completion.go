package app

import (
	"context"
	"crypto/sha256"
	hexenc "encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/codebay-labs/codebay-go/internal/ai"
	"github.com/codebay-labs/codebay-go/internal/completion"
)

const (
	// editMergeWindow is how long typing folds into one history entry:
	// keystrokes closer than this describe one edit, not one per character.
	editMergeWindow = 1500 * time.Millisecond
	// acceptWindow is how long after Tab the next request still counts as
	// following an accepted completion, which points it at the next edit.
	acceptWindow = 8 * time.Second
	// historyCap bounds what one project remembers of its cross-file edits.
	historyCap = 64
)

// completionTab is one reader tab's completion state: the timer and request in
// flight, the edit burst being typed, the suggestion waiting for Tab, and how
// healthy the server looked lately.
type completionTab struct {
	timer    *time.Timer
	cancel   context.CancelFunc
	request  int
	inflight int

	version uint64
	cursor  int
	focused bool
	text    string
	seen    bool

	burstStart string
	burstAt    time.Time

	inlineText   string
	inlineOffset int
	inlineVer    uint64

	pending    *pendingEdit
	highlight  [2]int
	accepted   time.Time
	failures   int
	pauseUntil time.Time
	hint       string
	cache      map[string]string
	cacheOrder []string
}

// pendingEdit is a prediction waiting for Tab: the bytes it replaces, the text
// that takes their place, and the lines it covers so the reader can point at it.
type pendingEdit struct {
	start, end  int
	text        string
	version     uint64
	first, last int
	jumped      bool
}

// completionRequest is everything one request needs, taken on the main thread
// so the goroutine that asks the server touches no shared state.
type completionRequest struct {
	version uint64
	cursor  int
	text    string
	path    string
	mode    completion.Mode
	config  completion.Config

	chatURL string
	fimURL  string
	model   string
	apiKey  string

	cacheKey string
	prefix   string
	suffix   string
	single   bool
	maxToken int
	stop     []string

	fimPrompt string
	region    completion.Region
	nesUser   string
}

// completionAnswer is what the server said, and which endpoint it came from:
// a next-edit request that finds nothing falls back to a continuation.
type completionAnswer struct {
	text string
	mode completion.Mode
	err  error
}

// completionOutcome is an answer after the document saw it: the text to show,
// the edit to apply, or the failure to report.
type completionOutcome struct {
	version  uint64
	cursor   int
	inline   string
	pending  *pendingEdit
	err      error
	cacheKey string
	cache    string
}

// completionConfig reads the completion settings from the settings file,
// under the defaults, so a file written before a key existed still works.
func (a *App) completionConfig() completion.Config {
	config := completion.DefaultConfig()
	raw, ok := a.settingsValues["completion"]
	if !ok || raw == nil {
		return config
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return config
	}
	if err := json.Unmarshal(encoded, &config); err != nil {
		return completion.DefaultConfig()
	}
	return config
}

// completionState is the tab's completion state, created on first use.
func (a *App) completionState(tab *readerTab) *completionTab {
	if tab.completion == nil {
		tab.completion = &completionTab{highlight: [2]int{-1, -1}}
	}
	return tab.completion
}

// bindCompletion routes the keys a waiting prediction needs, ahead of the
// editor: Tab applies it, Cmd+Right accepts one word, Escape drops it, and any
// other key leaves it to the editor's own meaning.
func (a *App) bindCompletion(state *editor.State, tab *readerTab) {
	if state == nil {
		return
	}
	if tab == nil {
		state.OnInput = nil
		return
	}
	state.OnInput = func(ev editor.InputEvent) bool {
		if ev.Kind != editor.InputKeyDown {
			return false
		}
		c := tab.completion
		if ev.Key == ui.KeyBackslash && ev.Mods == ui.Ctrl {
			// The explicit ask: a prediction without waiting for typing to
			// stop, for when the next line is already in mind.
			a.manualCompletion(tab, state)
			return true
		}
		if c == nil {
			return false
		}
		hasInline := c.inlineText != "" && c.inlineVer == state.Buffer.Version() && c.inlineOffset == state.Cursor()
		if c.pending == nil && !hasInline {
			return false
		}
		switch {
		case ev.Key == ui.KeyEscape:
			a.dropCompletion(tab, state)
			return false
		case ev.Key == ui.KeyRight && ev.Mods == ui.Cmd:
			return a.acceptCompletionWord(tab, state)
		case ev.Key == ui.KeyTab && ev.Mods == 0:
			if c.pending != nil {
				return a.acceptCompletion(tab, state)
			}
			// Inline ghost text is applied by the editor itself on Tab, but
			// we clear our tracking mirror so it does not linger.
			c.inlineText = ""
			c.accepted = time.Now()
			return false
		}
		return false
	}
}

// manualCompletion asks for a prediction on the explicit key: the debounce is
// skipped and the offer on screen makes way for the answer.
func (a *App) manualCompletion(tab *readerTab, state *editor.State) {
	c := a.completionState(tab)
	a.cancelCompletion(c)
	c.pending, c.highlight = nil, [2]int{-1, -1}
	c.inlineText = ""
	state.SetSuggestion(0, "")
	a.startCompletion(tab, true)
}

// completionFrame runs once a frame for the reader: it notices edits and caret
// moves, keeps the history a next-edit prompt reads, and draws what waits.
func (a *App) completionFrame(state *editor.State) {
	tab := a.readerActive
	if tab == nil || tab.state != state {
		return
	}
	a.completionTick(tab, state)
	a.showCompletion(tab, state)
}

// completionTick schedules a request when the document changed, and keeps a
// waiting suggestion through a caret move when Tab jumped to it.
func (a *App) completionTick(tab *readerTab, state *editor.State) {
	c := a.completionState(tab)
	version := state.Buffer.Version()
	cursor := state.Cursor()
	focused := state.Focused()
	edited := c.seen && version != c.version
	moved := cursor != c.cursor || focused != c.focused
	if !edited && !moved {
		return
	}
	text := state.Buffer.String()
	if edited {
		a.recordCompletionEdit(c, tab, c.text, text)
	}
	c.version, c.cursor, c.focused, c.text, c.seen = version, cursor, focused, text, true
	if !focused {
		c.pending, c.highlight = nil, [2]int{-1, -1}
		c.inlineText = ""
		state.SetSuggestion(0, "")
		a.cancelCompletion(c)
		return
	}
	if edited {
		// The document the suggestion described is gone; a new prediction
		// starts from this one.
		c.pending, c.highlight = nil, [2]int{-1, -1}
		c.inlineText = ""
		a.cancelCompletion(c)
		a.scheduleCompletion(tab)
		return
	}
	if moved && (c.pending != nil || c.inlineText != "" || c.timer != nil || c.cancel != nil) {
		// Keep a pending edit right after Tab Jump landed on its line.
		if c.pending != nil && c.pending.jumped && cursor == c.pending.start {
			return
		}
		c.pending, c.highlight = nil, [2]int{-1, -1}
		c.inlineText = ""
		state.SetSuggestion(0, "")
		a.cancelCompletion(c)
	}
}

// cancelCompletion stops the pending timer and the request in flight.
func (a *App) cancelCompletion(c *completionTab) {
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
	if c.cancel != nil {
		c.cancel()
		c.cancel = nil
	}
}

// scheduleCompletion arms the debounce for this tab, which fires a request.
func (a *App) scheduleCompletion(tab *readerTab) {
	c := a.completionState(tab)
	config := a.completionConfig()
	if !config.Enabled || tab.external || tab.state == nil {
		return
	}
	if time.Now().Before(c.pauseUntil) || c.pending != nil || c.timer != nil {
		return
	}
	delay := config.FIMDelay()
	if config.ResolvedMode() == completion.ModeNES {
		delay = config.NESDelay()
	}
	c.timer = time.AfterFunc(delay, func() {
		a.post(func() {
			a.completionState(tab).timer = nil
			a.startCompletion(tab, false)
		})
	})
}

// completionEndpoints resolves the two request URLs: a completion-group
// override wins, otherwise the ai group's server supplies them, with the path
// each protocol needs appended.
func completionEndpoints(config completion.Config, settings ai.Settings) (chat, fim string) {
	chat, fim = config.ChatURL, config.FIMURL
	if chat == "" {
		// The ai group holds a base URL; Next-Edit posts to the chat endpoint.
		chat, _ = settings.ChatCompletionsURL()
	}
	if fim == "" {
		fim = completion.FIMEndpointFor(settings.BaseURL)
	}
	return chat, fim
}

// autoContinuationAllowed reports whether auto mode may ask for a continuation
// at the caret: only where the line ends, else a continuation would come out
// as a rewrite of text the developer already typed.
func autoContinuationAllowed(config completion.Config, text string, cursor int) bool {
	if config.ResolvedMode() != completion.ModeAuto {
		return true
	}
	return completion.AtLineEnd(text, cursor)
}

// completionDiagnostics maps the tab's raw LSP diagnostics to compact prompt entries.
func completionDiagnostics(tab *readerTab) []completion.Diagnostic {
	if tab == nil || len(tab.lspDiagnostics) == 0 {
		return nil
	}
	out := make([]completion.Diagnostic, 0, len(tab.lspDiagnostics))
	for _, d := range tab.lspDiagnostics {
		sev := "error"
		switch d.Severity {
		case 2:
			sev = "warning"
		case 3:
			sev = "info"
		case 4:
			sev = "hint"
		}
		out = append(out, completion.Diagnostic{
			Line:     d.Range.Start.Line,
			Severity: sev,
			Source:   d.Source,
			Message:  d.Message,
		})
	}
	return out
}

// completionNeighbors collects other open code tabs in the same project for
// zero-vector Jaccard snippet retrieval.
func (a *App) completionNeighbors(tab *readerTab) []completion.NeighborFile {
	if tab == nil {
		return nil
	}
	var out []completion.NeighborFile
	for _, other := range a.readerTabs {
		if other == nil || other == tab || other.state == nil || other.text.Binary {
			continue
		}
		if other.projectID != tab.projectID {
			continue
		}
		text := other.state.Buffer.String()
		if len(text) == 0 || len(text) > 256*1024 {
			continue
		}
		out = append(out, completion.NeighborFile{Path: other.path, Text: text})
		if len(out) >= 8 {
			break
		}
	}
	return out
}

// startCompletion takes a snapshot of the document and asks the server, on a
// goroutine, for the completion the router picked. invoked is true when the
// explicit key asked rather than typing.
func (a *App) startCompletion(tab *readerTab, invoked bool) {
	state := tab.state
	if state == nil || !state.Focused() {
		return
	}
	c := a.completionState(tab)
	config := a.completionConfig()
	if !config.Enabled || tab.external {
		return
	}
	if c.inflight >= max(config.Sched.MaxConcurrent, 1) {
		return
	}
	text := state.Buffer.String()
	if config.Excluded(a.readerTabAbsPath(tab), int64(len(text))) {
		return
	}
	settings := a.aiSettings()
	model := config.Model
	if model == "" {
		model = settings.Model
	}
	apiKey := ai.NewKeyStore().Load()
	if model == "" || apiKey == "" {
		// Nothing can answer, but a keypress that looks ignored is worse than
		// a note saying why: the AI page holds what is missing.
		c.hint = t("代码补全未配置：在设置 → AI 里填上服务器、模型与密钥",
			"Completion is not configured: set the server, model and key in Settings → AI")
		return
	}
	cursor := state.Cursor()
	line := completion.LineOf(text, cursor)
	lines := completion.Lines(text)
	languageName, comment := "", "//"
	if language := state.Buffer.Language(); language != nil {
		languageName = language.Name
		if language.LineComment != "" {
			comment = language.LineComment
		}
	}
	chatURL, fimURL := completionEndpoints(config, settings)
	edits := a.completionEdits(c, tab, text)
	justAccepted := !c.accepted.IsZero() && time.Since(c.accepted) < acceptWindow
	signal := completion.Signal{
		Now:          time.Now(),
		CursorLine:   line,
		CursorText:   lines[line],
		JustAccepted: justAccepted,
	}
	if len(edits) > 0 {
		signal.HasEdit, signal.LastEdit = true, edits[len(edits)-1]
	}
	mode := completion.Decide(config.ResolvedMode(), signal)
	if mode == completion.ModeFIM && !invoked && !autoContinuationAllowed(config, text, cursor) {
		// Auto mode continues only where the line can go on: mid-line the
		// model would rewrite what the developer already wrote. The explicit
		// key and an explicit mode ask wherever the caret is.
		return
	}
	path := tab.path
	request := completionRequest{
		version: state.Buffer.Version(),
		cursor:  cursor,
		text:    text,
		path:    path,
		mode:    mode,
		config:  config,
		chatURL: chatURL,
		fimURL:  fimURL,
		model:   model,
		apiKey:  apiKey,
	}
	request.prefix, request.suffix = completion.Around(text, cursor, config.FIM)
	request.single = completion.SingleLine(text, cursor)
	if request.single {
		request.maxToken, request.stop = config.FIM.MaxTokensSingle, []string{"\n"}
	} else {
		request.maxToken, request.stop = config.FIM.MaxTokensMulti, []string{"\n\n\n"}
	}
	neighbors := a.completionNeighbors(tab)
	queryCtx := request.prefix
	if len(queryCtx) > 2000 {
		queryCtx = queryCtx[len(queryCtx)-2000:]
	}
	related := completion.SelectRelatedSnippets(queryCtx, neighbors, 3, 2200)
	relatedComments := completion.FormatRelatedComments(comment, related, 1400)
	request.fimPrompt = relatedComments + completion.FIMPrompt(comment, path, request.prefix)
	if request.mode == completion.ModeNES {
		request.region = completion.NextEditRegion(text, cursor, config.NES)
		nesCtx := completion.NESContext{
			History:     completion.RenderHistory(edits, config.NES.HistoryMaxEdits, config.NES.HistoryMaxChars),
			Diagnostics: completion.RenderDiagnostics(completionDiagnostics(tab), line, 8, 1200),
			Related:     completion.RenderRelatedSnippets(related),
		}
		request.nesUser = completion.NESUserWithinContext(path, languageName, request.region, nesCtx, config.NES.InputBudgetTokens)
	}
	request.cacheKey = completionCacheKey(request)
	if cleaned, ok := c.cache[request.cacheKey]; ok && cleaned != "" {
		answer := completionAnswer{mode: request.mode, text: cleaned}
		a.applyCompletion(tab, state, request, a.predictCompletion(request, answer))
		return
	}
	timeout := config.FIMTimeout()
	if request.mode == completion.ModeNES {
		timeout = config.NESTimeout()
		if config.ResolvedMode() == completion.ModeAuto && !justAccepted && timeout > 3500*time.Millisecond {
			timeout = 3500 * time.Millisecond
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	c.request++
	id := c.request
	c.cancel = cancel
	c.inflight++
	go func() {
		answer := a.requestCompletion(ctx, request)
		outcome := a.predictCompletion(request, answer)
		a.post(func() {
			a.finishCompletion(tab, state, request, outcome, id, cancel)
		})
	}()
}

// finishCompletion lands one answer on the main thread, unless the tab or the
// document moved on while it was away.
func (a *App) finishCompletion(tab *readerTab, state *editor.State, request completionRequest, outcome completionOutcome, id int, cancel context.CancelFunc) {
	c := a.completionState(tab)
	if c.request == id {
		c.cancel = nil
	}
	if c.inflight > 0 {
		c.inflight--
	}
	cancel()
	a.applyCompletion(tab, state, request, outcome)
}

// requestCompletion asks for a prediction, and for a continuation when the
// next-edit endpoint came back with nothing usable the caret can take.
func (a *App) requestCompletion(ctx context.Context, request completionRequest) completionAnswer {
	client := completion.NewClient()
	if request.mode == completion.ModeNES {
		answer, err := client.NES(ctx, completion.NESRequest{
			Endpoint:    request.chatURL,
			Model:       request.model,
			Key:         request.apiKey,
			System:      completion.NESSystem,
			User:        request.nesUser,
			MaxTokens:   completion.NESMaxTokens(request.region.Text),
			Temperature: request.config.Temperature,
		}, 0)
		if err == nil {
			if _, ok := nesEditFor(request, completion.CleanNES(answer)); ok {
				return completionAnswer{text: answer, mode: completion.ModeNES}
			}
			// A rewrite of the whole region, or of nothing, is no answer; a
			// continuation at the caret may still be one.
		}
		if ctx.Err() != nil {
			return completionAnswer{err: ctx.Err()}
		}
		if !autoContinuationAllowed(request.config, request.text, request.cursor) ||
			!completion.FIMAllowed(request.text, request.cursor) {
			// Off a line end and off an identifier, a continuation would
			// predict what the next line starts with: not worth a request.
			return completionAnswer{err: err}
		}
	}
	if !a.fimUnavailable.Load() {
		answer, err := client.FIM(ctx, completionFIMRequest(request, request.fimURL), 0)
		if err == nil {
			return completionAnswer{text: answer, mode: completion.ModeFIM}
		}
		if !missingFIMEndpoint(err) {
			return completionAnswer{err: err}
		}
		// A server without a completions endpoint (the opencode gateway among
		// them) answers 404: continue over chat from here on.
		a.fimUnavailable.Store(true)
	}
	answer, err := client.FIMChat(ctx, completionFIMRequest(request, request.chatURL), 0)
	if err != nil {
		return completionAnswer{err: err}
	}
	return completionAnswer{text: answer, mode: completion.ModeFIM}
}

// completionFIMRequest is one continuation against an endpoint: the completions
// endpoint when the server has one, the chat endpoint when it has none.
func completionFIMRequest(request completionRequest, endpoint string) completion.FIMRequest {
	return completion.FIMRequest{
		Endpoint:    endpoint,
		Model:       request.model,
		Key:         request.apiKey,
		Prompt:      request.fimPrompt,
		Suffix:      request.suffix,
		MaxTokens:   request.maxToken,
		Temperature: request.config.Temperature,
		Stop:        request.stop,
	}
}

// missingFIMEndpoint reports a server that cannot continue from a completions
// endpoint: 404, or 405 for a route it names but does not take.
func missingFIMEndpoint(err error) bool {
	var failure *ai.Error
	if !errors.As(err, &failure) || failure.Kind != ai.ErrorHTTPStatus {
		return false
	}
	return failure.Status == http.StatusNotFound || failure.Status == http.StatusMethodNotAllowed
}

// predictCompletion turns a raw answer into the edit to show, or into nothing
// when the answer was not usable as one.
func (a *App) predictCompletion(request completionRequest, answer completionAnswer) completionOutcome {
	out := completionOutcome{version: request.version, cursor: request.cursor, err: answer.err}
	if answer.err != nil {
		return out
	}
	if answer.mode == completion.ModeNES {
		predicted := completion.CleanNES(answer.text)
		edit, ok := nesEditFor(request, predicted)
		if !ok {
			return out
		}
		out.cacheKey, out.cache = request.cacheKey, predicted
		if edit.start == edit.end && edit.start == request.cursor && edit.text != "" {
			out.inline = edit.text
			return out
		}
		out.pending = &pendingEdit{
			start:   edit.start,
			end:     edit.end,
			text:    edit.text,
			version: request.version,
			first:   edit.first,
			last:    edit.last,
		}
		return out
	}
	cleaned := completion.CleanFIM(answer.text, request.prefix, request.suffix, request.single)
	if cleaned != "" {
		out.inline = cleaned
		out.cacheKey, out.cache = request.cacheKey, cleaned
	}
	return out
}

// applyCompletion shows one answer, if the document and the tab are still the
// ones the request saw.
func (a *App) applyCompletion(tab *readerTab, state *editor.State, request completionRequest, outcome completionOutcome) {
	if state == nil || tab.state != state {
		return
	}
	c := a.completionState(tab)
	if errors.Is(outcome.err, context.Canceled) || errors.Is(outcome.err, context.DeadlineExceeded) {
		return
	}
	if outcome.err != nil {
		a.completionFailed(c, outcome.err)
		return
	}
	if state.Buffer.Version() != outcome.version {
		return
	}
	c.failures, c.hint = 0, ""
	if outcome.cacheKey != "" && outcome.cache != "" {
		a.cacheCompletion(c, outcome.cacheKey, outcome.cache)
	}
	if outcome.pending == nil && (outcome.inline == "" || state.Cursor() != outcome.cursor) {
		return
	}
	if outcome.inline != "" {
		c.inlineText = outcome.inline
		c.inlineOffset = outcome.cursor
		c.inlineVer = outcome.version
		state.SetSuggestion(outcome.cursor, outcome.inline)
		return
	}
	c.inlineText = ""
	c.pending = outcome.pending
	c.highlight = [2]int{outcome.pending.first, outcome.pending.last}
}

// showCompletion draws what waits for Tab: inline red highlight over bytes
// about to be replaced, ghost text for the replacement, and a subtle line band
// for multi-line rewrites.
func (a *App) showCompletion(tab *readerTab, state *editor.State) {
	c := tab.completion
	if c == nil || c.pending == nil {
		return
	}
	pending := c.pending
	if pending.end > pending.start {
		state.TextBackgrounds = append(state.TextBackgrounds, editor.TextBackground{
			Start: pending.start,
			End:   pending.end,
			Color: a.palette.Red.Alpha(0.18),
		})
	}
	if pending.text != "" {
		anchor := pending.end
		if pending.end <= pending.start {
			anchor = pending.start
		}
		state.SetSuggestion(anchor, pending.text)
	}
	if c.highlight[0] < 0 {
		return
	}
	state.LineBackgrounds = append(state.LineBackgrounds, editor.LineBackground{
		First: c.highlight[0],
		Last:  c.highlight[1],
		Color: a.palette.Cyan.Alpha(0.10),
	})
}

// dropCompletion forgets the waiting suggestion, and its ghost text.
func (a *App) dropCompletion(tab *readerTab, state *editor.State) {
	c := a.completionState(tab)
	c.pending, c.highlight = nil, [2]int{-1, -1}
	c.inlineText = ""
	state.SetSuggestion(0, "")
}

// acceptCompletionWord accepts the next word-sized prefix of a waiting inline
// suggestion (⌘→) and leaves the remainder as ghost text.
func (a *App) acceptCompletionWord(tab *readerTab, state *editor.State) bool {
	c := a.completionState(tab)
	if tab.state != state {
		return false
	}
	if c.inlineText != "" && c.inlineVer == state.Buffer.Version() && c.inlineOffset == state.Cursor() {
		chunk := completion.NextWordPrefix(c.inlineText)
		if chunk == "" {
			return false
		}
		remain := c.inlineText[len(chunk):]
		pos := state.Cursor()
		state.Buffer.Transact(func() {
			state.Buffer.Edit(editor.Edit{Start: pos, End: pos, Text: chunk})
		})
		nextPos := pos + len(chunk)
		state.Select(nextPos, nextPos)
		c.version = state.Buffer.Version()
		c.cursor = nextPos
		c.text = state.Buffer.String()
		c.seen = true
		if remain == "" {
			c.inlineText = ""
			c.accepted = time.Now()
			state.SetSuggestion(0, "")
			a.scheduleCompletion(tab)
		} else {
			c.inlineText = remain
			c.inlineOffset = nextPos
			c.inlineVer = c.version
			state.SetSuggestion(nextPos, remain)
		}
		return true
	}
	if c.pending != nil && c.pending.start == c.pending.end && c.pending.text != "" && state.Buffer.Version() == c.pending.version {
		chunk := completion.NextWordPrefix(c.pending.text)
		if chunk == "" {
			return false
		}
		remain := c.pending.text[len(chunk):]
		pos := c.pending.start
		state.Buffer.Transact(func() {
			state.Buffer.Edit(editor.Edit{Start: pos, End: pos, Text: chunk})
		})
		nextPos := pos + len(chunk)
		state.Select(nextPos, nextPos)
		c.version = state.Buffer.Version()
		c.cursor = nextPos
		c.text = state.Buffer.String()
		c.seen = true
		if remain == "" {
			c.pending, c.highlight = nil, [2]int{-1, -1}
			c.accepted = time.Now()
			state.SetSuggestion(0, "")
			a.scheduleCompletion(tab)
		} else {
			c.pending.start = nextPos
			c.pending.end = nextPos
			c.pending.text = remain
			c.pending.version = c.version
			state.SetSuggestion(nextPos, remain)
		}
		return true
	}
	return false
}

// acceptCompletion applies the waiting suggestion and asks again from where it
// left the caret, which is what makes Tab chain one edit into the next. When
// the edit sits far from the caret, the first Tab jumps to it so the user sees
// the target before applying.
func (a *App) acceptCompletion(tab *readerTab, state *editor.State) bool {
	c := a.completionState(tab)
	pending := c.pending
	if pending == nil || tab.state != state {
		return false
	}
	if state.Buffer.Version() != pending.version {
		a.dropCompletion(tab, state)
		return false
	}
	curLine := state.CursorPos().Line
	dist := pending.first - curLine
	if dist < 0 {
		dist = -dist
	}
	if dist > 8 && !pending.jumped {
		pending.jumped = true
		state.Select(pending.start, pending.start)
		state.ScrollTo(max(pending.first-5, 0))
		return true
	}
	before := state.Buffer.String()
	a.commitCompletionBurst(c, tab, before)
	state.Buffer.Transact(func() {
		state.Buffer.Edit(editor.Edit{Start: pending.start, End: pending.end, Text: pending.text})
	})
	after := state.Buffer.String()
	cursor := pending.start + len(pending.text)
	state.Select(cursor, cursor)
	if edit, ok := completion.Change(before, after); ok {
		edit.At, edit.Path = time.Now(), tab.path
		a.appendCompletionEdit(tab.projectID, edit)
	}
	c.pending, c.highlight = nil, [2]int{-1, -1}
	c.inlineText = ""
	c.accepted = time.Now()
	c.version, c.cursor, c.text, c.seen = state.Buffer.Version(), cursor, after, true
	c.burstStart, c.burstAt = "", time.Time{}
	state.SetSuggestion(0, "")
	a.scheduleCompletion(tab)
	return true
}

// recordCompletionEdit folds one edit into the history the next-edit prompt
// reads: a burst of typing becomes one entry, and a pause closes it.
func (a *App) recordCompletionEdit(c *completionTab, tab *readerTab, before, after string) {
	now := time.Now()
	if c.burstAt.IsZero() {
		c.burstStart, c.burstAt = before, now
		return
	}
	if now.Sub(c.burstAt) < editMergeWindow {
		c.burstAt = now
		return
	}
	a.commitCompletionBurst(c, tab, before)
	c.burstStart, c.burstAt = before, now
}

// commitCompletionBurst writes the open burst, if any, into the project-wide history.
func (a *App) commitCompletionBurst(c *completionTab, tab *readerTab, text string) {
	if c.burstAt.IsZero() {
		return
	}
	if edit, ok := completion.Change(c.burstStart, text); ok {
		edit.At, edit.Path = c.burstAt, tab.path
		a.appendCompletionEdit(tab.projectID, edit)
	}
	c.burstStart, c.burstAt = "", time.Time{}
}

// appendCompletionEdit keeps the newest cross-file edits for projectID, capped.
func (a *App) appendCompletionEdit(projectID string, edit completion.Edit) {
	if a.completionHistory == nil {
		a.completionHistory = map[string][]completion.Edit{}
	}
	list := append(a.completionHistory[projectID], edit)
	if len(list) > historyCap {
		list = append([]completion.Edit(nil), list[len(list)-historyCap:]...)
	}
	a.completionHistory[projectID] = list
}

// completionEdits is the project-wide history with the current tab's open burst
// appended, which is what the next-edit prompt describes as the latest edits.
func (a *App) completionEdits(c *completionTab, tab *readerTab, text string) []completion.Edit {
	edits := append([]completion.Edit(nil), a.completionHistory[tab.projectID]...)
	if c.burstAt.IsZero() {
		return edits
	}
	if edit, ok := completion.Change(c.burstStart, text); ok {
		edit.At, edit.Path = c.burstAt, tab.path
		edits = append(edits, edit)
	}
	return edits
}

// completionFailed reports a server failure, and benches the feature for a
// while once the failures pile up, so a broken server costs one request per
// keystroke and no more.
func (a *App) completionFailed(c *completionTab, err error) {
	config := a.completionConfig()
	c.failures++
	text := completionErrorText(err)
	if config.Sched.BreakerFailures > 0 && c.failures >= config.Sched.BreakerFailures {
		c.pauseUntil = time.Now().Add(config.BreakerPause())
		c.failures = 0
		c.hint = t("代码补全已暂停：", "Completion paused: ") + text
		return
	}
	c.hint = t("代码补全失败：", "Completion failed: ") + text
}

// completionErrorText is one line for the status bar.
func completionErrorText(err error) string {
	message := err.Error()
	runes := []rune(message)
	if len(runes) > 120 {
		message = string(runes[:120]) + "…"
	}
	return message
}

// cacheCompletion remembers one answer, keeping the cache bounded.
func (a *App) cacheCompletion(c *completionTab, key, value string) {
	limit := a.completionConfig().Sched.CacheSize
	if key == "" || limit <= 0 {
		return
	}
	if c.cache == nil {
		c.cache = map[string]string{}
	}
	if _, ok := c.cache[key]; !ok {
		c.cacheOrder = append(c.cacheOrder, key)
	}
	c.cache[key] = value
	for len(c.cacheOrder) > limit {
		oldest := c.cacheOrder[0]
		c.cacheOrder = c.cacheOrder[1:]
		delete(c.cache, oldest)
	}
}

// completionHint is what the footer says about completion, and whether it is a
// problem rather than a waiting suggestion.
func (a *App) completionHint(tab *readerTab) (string, bool) {
	c := tab.completion
	if c == nil {
		return "", false
	}
	if c.pending != nil {
		if tab.state != nil && !c.pending.jumped {
			curLine := tab.state.CursorPos().Line
			dist := c.pending.first - curLine
			if dist < 0 {
				dist = -dist
			}
			if dist > 8 {
				return fmt.Sprintf(t("Tab 跳转至第 %d 行 · Esc 忽略", "Tab jumps to line %d · Esc dismisses"), c.pending.first+1), false
			}
		}
		if c.highlight[0] >= 0 {
			return fmt.Sprintf(t("Tab 改写第 %d–%d 行 · Esc 忽略", "Tab rewrites lines %d–%d · Esc dismisses"), c.highlight[0]+1, c.highlight[1]+1), false
		}
		return t("Tab 应用建议 · ⌘→ 逐词 · Esc 忽略", "Tab applies · ⌘→ word · Esc dismisses"), false
	}
	if c.inlineText != "" && tab.state != nil && c.inlineVer == tab.state.Buffer.Version() {
		return t("Tab 接受 · ⌘→ 逐词 · Esc 忽略", "Tab accepts · ⌘→ word · Esc dismisses"), false
	}
	if c.hint != "" {
		return c.hint, true
	}
	return "", false
}

// completionCacheKey identifies one request: the same document, settings and prompt
// are the same question, so its answer can come from the cache.
func completionCacheKey(request completionRequest) string {
	h := sha256.New()
	for _, field := range []string{
		string(request.mode), request.chatURL, request.fimURL, request.model,
		request.fimPrompt, request.suffix, request.nesUser,
	} {
		h.Write([]byte(field))
		h.Write([]byte{0})
	}
	return hexenc.EncodeToString(h.Sum(nil))
}

// nesEdit is the part of a region a next-edit prediction rewrote, as an edit
// of the document.
type nesEdit struct {
	start, end  int
	text        string
	first, last int
}

// nesEditFor keeps a prediction that is worth showing: it must change the
// region, and change little enough to be a next edit rather than a rewrite.
func nesEditFor(request completionRequest, predicted string) (nesEdit, bool) {
	if predicted == "" {
		return nesEdit{}, false
	}
	oldLines := completion.Lines(request.region.Text)
	newLines := completion.Lines(predicted)
	if n := len(newLines); n > 0 && newLines[n-1] == "" {
		// A reply that ends with a newline ends at the same place the region
		// does: the phantom last line is not one.
		newLines = newLines[:n-1]
	}
	middle := completion.MiddleDiff(oldLines, newLines)
	if middle.Unchanged() || middle.Rewrite(request.config.NES.MaxChangedLines, len(oldLines)) {
		return nesEdit{}, false
	}
	start, end, text, ok := completion.Apply(request.text, request.region.StartLine, oldLines, newLines)
	if !ok {
		return nesEdit{}, false
	}
	first := request.region.StartLine + middle.OldStart
	last := first + middle.Changed() - 1
	if last < first {
		last = first
	}
	return nesEdit{start: start, end: end, text: text, first: first, last: last}, true
}
