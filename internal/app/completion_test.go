package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/codebay-labs/codebay-go/internal/ai"
	"github.com/codebay-labs/codebay-go/internal/completion"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// TestCompletionListDropsThePrediction keeps the two offers from fighting:
// the explicit list takes Tab, so showing it puts the prediction away.
func TestCompletionListDropsThePrediction(t *testing.T) {
	app := &App{}
	state := &editor.State{Buffer: editor.NewBuffer("abc")}
	tab := &readerTab{state: state, path: "main.go", external: true}
	app.readerActive = tab
	app.bindCompletion(state, tab)
	c := app.completionState(tab)
	c.pending = &pendingEdit{start: 0, end: 0, text: "Z", version: state.Buffer.Version()}

	app.dropCompletion(tab, state)
	state.ShowCompletions(-1, []editor.Completion{{Label: "abc"}})
	if c.pending != nil {
		t.Fatal("the prediction outlived the list offer")
	}
	if state.OnInput(editor.InputEvent{Kind: editor.InputKeyDown, Key: ui.KeyTab}) {
		t.Fatal("Tab went to the app while the list was up")
	}
	if state.Buffer.String() != "abc" {
		t.Fatalf("document = %q, want abc", state.Buffer.String())
	}

	state.ShowCompletions(-1, nil)
	c.pending = &pendingEdit{start: 0, end: 0, text: "Z", version: state.Buffer.Version()}
	if !state.OnInput(editor.InputEvent{Kind: editor.InputKeyDown, Key: ui.KeyTab}) {
		t.Fatal("Tab did not apply the prediction")
	}
	if got := state.Buffer.String(); got != "Zabc" {
		t.Fatalf("document = %q, want Zabc", got)
	}
}

// TestManualTriggerAsksForAPrediction keeps the explicit key working without a
// keystroke: it puts the waiting offer away, and a plain backslash stays text.
func TestManualTriggerAsksForAPrediction(t *testing.T) {
	app := &App{}
	state := &editor.State{Buffer: editor.NewBuffer("abc")}
	tab := &readerTab{state: state, path: "main.go"}
	app.readerActive = tab
	app.bindCompletion(state, tab)
	c := app.completionState(tab)
	c.pending = &pendingEdit{start: 0, end: 0, text: "Z", version: state.Buffer.Version()}

	if !state.OnInput(editor.InputEvent{Kind: editor.InputKeyDown, Key: ui.KeyBackslash, Mods: ui.Ctrl}) {
		t.Fatal("the explicit key was not taken")
	}
	if c.pending != nil {
		t.Fatal("the old offer stayed up")
	}
	if state.OnInput(editor.InputEvent{Kind: editor.InputKeyDown, Key: ui.KeyBackslash}) {
		t.Fatal("a plain backslash was taken from the editor")
	}
}

// TestAutoModeContinuesOnlyAtLineEnd keeps auto mode from asking mid-line,
// where the answer comes back as a rewrite of text already written; an
// explicit FIM mode keeps asking wherever the caret is.
func TestAutoModeContinuesOnlyAtLineEnd(t *testing.T) {
	auto := completion.DefaultConfig()
	if auto.ResolvedMode() != completion.ModeAuto {
		t.Fatalf("default mode = %v, want auto", auto.ResolvedMode())
	}
	if autoContinuationAllowed(auto, "value := foo", len("value := fo")) {
		t.Fatal("auto mode asked for a continuation inside an identifier")
	}
	if !autoContinuationAllowed(auto, "value := foo", len("value := foo")) {
		t.Fatal("auto mode refused a continuation at the end of a line")
	}
	explicit := completion.DefaultConfig()
	explicit.Mode = string(completion.ModeFIM)
	if !autoContinuationAllowed(explicit, "value := foo", len("value := fo")) {
		t.Fatal("FIM mode refused a continuation inside an identifier")
	}
}

// TestCompletionEndpointsFollowTheAiServer keeps both requests pointed at the
// server the ai page configures, with the path each protocol needs.
func TestCompletionEndpointsFollowTheAiServer(t *testing.T) {
	cases := []struct{ base, chat, fim string }{
		{"https://api.deepseek.com", "https://api.deepseek.com/v1/chat/completions", "https://api.deepseek.com/beta/completions"},
		{"https://api.openai.com/v1/", "https://api.openai.com/v1/chat/completions", "https://api.openai.com/v1/completions"},
		{"http://localhost:11434/v1", "http://localhost:11434/v1/chat/completions", "http://localhost:11434/v1/completions"},
	}
	for _, c := range cases {
		chat, fim := completionEndpoints(completion.DefaultConfig(), ai.Settings{BaseURL: c.base})
		if chat != c.chat || fim != c.fim {
			t.Errorf("base %q gave %q and %q, want %q and %q", c.base, chat, fim, c.chat, c.fim)
		}
	}

	config := completion.DefaultConfig()
	config.ChatURL = "http://127.0.0.1:9/c"
	config.FIMURL = "http://127.0.0.1:9/f"
	chat, fim := completionEndpoints(config, ai.Settings{BaseURL: "https://api.deepseek.com"})
	if chat != config.ChatURL || fim != config.FIMURL {
		t.Errorf("overrides lost: got %q and %q", chat, fim)
	}
}

// TestNESPredictionEditsTheRegionInPlace keeps a next-edit answer to the lines
// it changes: the bytes around them are the user's, and must come back intact.
func TestNESPredictionEditsTheRegionInPlace(t *testing.T) {
	// The editor keeps a buffer as LF (it writes a file back with the line
	// ending it had), so the glue sees LF text even in a CRLF file.
	const plain = "package main\n\nfunc main() {\n\tx := 1\n\tprintln(x)\n}\n"
	const cjk = "// 中文\n变量 := 1\n结果 := 变量\n"
	for _, tc := range []struct {
		name    string
		text    string
		line    int
		old     string
		changed string
	}{
		{name: "plain lines", text: plain, line: 4, old: "\tx := 1", changed: "\tx := 2"},
		{name: "cjk text", text: cjk, line: 2, old: "变量 := 1", changed: "变量 := 42"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := completion.DefaultConfig()
			cursor := completion.LineStart(tc.text, tc.line)
			region := completion.NextEditRegion(tc.text, cursor, config.NES)
			request := completionRequest{
				version: 7, cursor: cursor, text: tc.text, path: "main.go",
				mode: completion.ModeNES, config: config, region: region,
			}
			predicted := strings.Replace(region.Text, tc.old, tc.changed, 1)
			if predicted == region.Text {
				t.Fatalf("region %q does not contain %q", region.Text, tc.old)
			}
			outcome := (&App{}).predictCompletion(request, completionAnswer{
				mode: completion.ModeNES,
				text: "<edit>\n" + predicted + "\n</edit>",
			})
			if outcome.err != nil {
				t.Fatalf("prediction failed: %v", outcome.err)
			}
			if outcome.pending == nil {
				t.Fatalf("no edit offered for %q", predicted)
			}
			wantLine := completion.LineOf(tc.text, strings.Index(tc.text, tc.old))
			if outcome.pending.first != wantLine || outcome.pending.last != wantLine {
				t.Fatalf("highlight covers lines %d-%d, want %d", outcome.pending.first, outcome.pending.last, wantLine)
			}

			state := &editor.State{Buffer: editor.NewBuffer(tc.text)}
			state.Buffer.Edit(editor.Edit{
				Start: outcome.pending.start,
				End:   outcome.pending.end,
				Text:  outcome.pending.text,
			})
			want := strings.Replace(tc.text, tc.old, tc.changed, 1)
			if got := state.Buffer.String(); got != want {
				t.Fatalf("document = %q, want %q", got, want)
			}
		})
	}
}

// TestNESPredictionRejectsARewrite keeps a prediction from replacing a region it
// was only asked to touch: a whole-file answer is a rewrite, not a next edit.
func TestNESPredictionRejectsARewrite(t *testing.T) {
	text := "package main\n\nfunc main() {\n\tx := 1\n\tprintln(x)\n}\n"
	config := completion.DefaultConfig()
	cursor := completion.LineStart(text, 4)
	request := completionRequest{
		version: 1, cursor: cursor, text: text, path: "main.go",
		mode: completion.ModeNES, config: config,
		region: completion.NextEditRegion(text, cursor, config.NES),
	}
	outcome := (&App{}).predictCompletion(request, completionAnswer{
		mode: completion.ModeNES,
		text: "<edit>\n// rewritten\n</edit>",
	})
	if outcome.pending != nil || outcome.inline != "" {
		t.Fatalf("a whole-region rewrite was offered: %+v", outcome)
	}
}

// TestFIMPredictionBecomesGhostText keeps a continuation at the caret: it is
// shown, not applied, until Tab takes it.
func TestFIMPredictionBecomesGhostText(t *testing.T) {
	text := "package main\nfunc f() {\n\t"
	config := completion.DefaultConfig()
	cursor := len(text)
	prefix, suffix := completion.Around(text, cursor, config.FIM)
	request := completionRequest{
		version: 1, cursor: cursor, text: text, path: "main.go",
		mode: completion.ModeFIM, config: config,
		prefix: prefix, suffix: suffix,
		single: completion.SingleLine(text, cursor),
	}
	outcome := (&App{}).predictCompletion(request, completionAnswer{
		mode: completion.ModeFIM,
		text: "return nil\n",
	})
	if outcome.err != nil {
		t.Fatalf("prediction failed: %v", outcome.err)
	}
	if outcome.pending != nil || outcome.inline != "return nil\n" {
		t.Fatalf("outcome = %+v, want ghost text only", outcome)
	}
}

// TestAcceptCompletionAppliesTheWaitingEdit is what Tab does: it writes the
// prediction, points the caret past it, and remembers it as the last edit.
func TestAcceptCompletionAppliesTheWaitingEdit(t *testing.T) {
	app := &App{}
	state := &editor.State{Buffer: editor.NewBuffer("abc")}
	tab := &readerTab{state: state, path: "main.go", external: true}
	completionTab := app.completionState(tab)
	completionTab.pending = &pendingEdit{
		start: 1, end: 1, text: "XY", version: state.Buffer.Version(),
		first: -1, last: -1,
	}
	if !app.acceptCompletion(tab, state) {
		t.Fatal("Tab did not apply the waiting edit")
	}
	if got := state.Buffer.String(); got != "aXYbc" {
		t.Fatalf("document = %q, want %q", got, "aXYbc")
	}
	if got := state.Cursor(); got != 3 {
		t.Fatalf("caret = %d, want 3", got)
	}
	if completionTab.pending != nil || completionTab.accepted.IsZero() {
		t.Fatalf("waiting edit = %+v, accepted = %v", completionTab.pending, completionTab.accepted)
	}
	history := app.completionHistory[tab.projectID]
	if len(history) != 1 {
		t.Fatalf("history = %d entries, want 1", len(history))
	}
	if got := history[0].New; len(got) != 1 || got[0] != "aXYbc" {
		t.Fatalf("recorded edit = %+v", history[0])
	}

	// A prediction the document outgrew is dropped, never written over it.
	completionTab.pending = &pendingEdit{
		start: 0, end: 0, text: "stale",
		version: state.Buffer.Version() - 1, first: -1, last: -1,
	}
	if app.acceptCompletion(tab, state) {
		t.Fatal("a stale edit was applied")
	}
	if completionTab.pending != nil {
		t.Fatal("a stale edit stayed waiting")
	}
}

// TestCompletionConfigReadsTheSettings keeps the file in charge of the defaults.
func TestCompletionConfigReadsTheSettings(t *testing.T) {
	app := &App{}
	if got := app.completionConfig().ResolvedMode(); got != completion.ModeAuto {
		t.Fatalf("default mode = %q, want auto", got)
	}
	app.settingsValues = map[string]any{
		"completion": map[string]any{
			"mode":    "nes",
			"fim":     map[string]any{"prefixLines": 3.0},
			"privacy": map[string]any{"maxFileBytes": 1000.0},
		},
	}
	config := app.completionConfig()
	if config.Mode != "nes" || config.FIM.PrefixLines != 3 {
		t.Fatalf("config = %+v", config)
	}
	if config.NES.RegionUp != 10 {
		t.Fatalf("untouched default lost: regionUp = %d, want 10", config.NES.RegionUp)
	}
	if config.Privacy.MaxFileBytes != 1000 {
		t.Fatalf("maxFileBytes = %d, want 1000", config.Privacy.MaxFileBytes)
	}
}

// TestCompletionBreakerPausesAfterFailures keeps a broken server from costing a
// request per keystroke.
func TestCompletionBreakerPausesAfterFailures(t *testing.T) {
	app := &App{}
	tab := &readerTab{path: "main.go"}
	completionTab := app.completionState(tab)
	for i := 0; i < 3; i++ {
		app.completionFailed(completionTab, errors.New("server said no"))
	}
	if completionTab.pauseUntil.IsZero() || !completionTab.pauseUntil.After(time.Now()) {
		t.Fatalf("pauseUntil = %v, want a pause in the future", completionTab.pauseUntil)
	}
	if completionTab.hint == "" || completionTab.failures != 0 {
		t.Fatalf("hint = %q, failures = %d", completionTab.hint, completionTab.failures)
	}
}

// TestCompletionHistoryFoldsABurst keeps typing as one edit: the prompt should
// say what changed, not list every keystroke.
func TestCompletionHistoryFoldsABurst(t *testing.T) {
	app := &App{}
	tab := &readerTab{path: "main.go"}
	completionTab := app.completionState(tab)
	app.recordCompletionEdit(completionTab, tab, "a\n", "a\nb\n")
	app.recordCompletionEdit(completionTab, tab, "a\nb\n", "a\nb\nc\n")
	if len(app.completionHistory[tab.projectID]) != 0 {
		t.Fatalf("typing was recorded one keystroke at a time: %+v", app.completionHistory[tab.projectID])
	}
	app.commitCompletionBurst(completionTab, tab, "a\nb\nc\n")
	history := app.completionHistory[tab.projectID]
	if len(history) != 1 {
		t.Fatalf("burst became %d entries, want 1", len(history))
	}
	edit := history[0]
	if edit.StartLine != 1 || len(edit.New) != 2 || edit.New[0] != "b" || edit.New[1] != "c" {
		t.Fatalf("burst edit = %+v", edit)
	}
}

// TestCompletionContinuesOverChatOnAServerWithoutFIM covers a gateway that
// serves chat alone, the opencode one among them: its completions route is a
// 404, so continuation goes over chat, and stays there for the run.
func TestCompletionContinuesOverChatOnAServerWithoutFIM(t *testing.T) {
	fimHits, chatHits := 0, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			fimHits++
			http.NotFound(w, r)
			return
		}
		chatHits++
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if messages, _ := body["messages"].([]any); len(messages) != 2 {
			t.Errorf("chat request carried %d messages", len(messages))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": "  return nil"}}},
		})
	}))
	t.Cleanup(server.Close)

	app := &App{}
	daemon := isolateDaemonData(t)
	wireTestRPC(t, app)
	if err := daemon.call(context.Background(), protocol.MethodAIKeySet, map[string]any{"key": "k"}, nil); err != nil {
		t.Fatalf("seed AI key: %v", err)
	}
	request := completionRequest{
		version: 1, cursor: 5, text: "a\nb\nc\n", path: "main.go",
		mode: completion.ModeFIM, config: completion.DefaultConfig(),
		chatURL: server.URL + "/chat/completions",
		fimURL:  server.URL + "/completions",
		model:   "m", timeout: 5 * time.Second,
		fimPrompt: "// main.go\na\nb\n", suffix: "c\n",
		maxToken: 64, stop: []string{"\n"},
	}
	answer := app.requestCompletion(context.Background(), request)
	if answer.err != nil {
		t.Fatalf("request failed: %v", answer.err)
	}
	if answer.mode != completion.ModeFIM || answer.text != "  return nil" {
		t.Fatalf("answer = %+v, want the chat continuation", answer)
	}
	if fimHits != 1 || chatHits != 1 {
		t.Fatalf("hits = %d completions, %d chat; want one each", fimHits, chatHits)
	}

	// The remembered server needs no second request to the route that 404s.
	if second := app.requestCompletion(context.Background(), request); second.text != "  return nil" {
		t.Fatalf("second answer = %+v", second)
	}
	if fimHits != 1 || chatHits != 2 {
		t.Fatalf("hits = %d completions, %d chat; want the chat route alone", fimHits, chatHits)
	}
}

// TestRequestCompletionFallsBackToFIM keeps a next-edit request from costing a
// keypress: when the region comes back unchanged, the caret still gets a
// continuation.
func TestRequestCompletionFallsBackToFIM(t *testing.T) {
	const text = "a\nb\nc\n"
	config := completion.DefaultConfig()
	cursor := len("a" + string([]byte{10}) + "b") // the line end next-edit would continue from
	region := completion.NextEditRegion(text, cursor, config.NES)

	serve := func(t *testing.T, at int, predicted string) (*App, completionRequest, *int, *int) {
		t.Helper()
		daemon := isolateDaemonData(t)
		app := &App{}
		wireTestRPC(t, app)
		if err := daemon.call(context.Background(), protocol.MethodAIKeySet, map[string]any{"key": "k"}, nil); err != nil {
			t.Fatalf("seed AI key: %v", err)
		}
		nesHits, fimHits := 0, 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/chat/completions":
				nesHits++
				_ = json.NewEncoder(w).Encode(map[string]any{
					"choices": []any{map[string]any{
						"message": map[string]any{"content": "<edit>\n" + predicted + "\n</edit>"},
					}},
				})
			case "/beta/completions":
				fimHits++
				_ = json.NewEncoder(w).Encode(map[string]any{
					"choices": []any{map[string]any{"text": "\tprintln(x)\n"}},
				})
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(server.Close)
		request := completionRequest{
			version: 1, cursor: at, text: text, path: "main.go",
			mode: completion.ModeNES, config: config, region: region,
			chatURL: server.URL + "/chat/completions",
			fimURL:  server.URL + "/beta/completions",
			model:   "m", timeout: 5 * time.Second,
			fimPrompt: "// main.go\n" + region.Text,
			maxToken:  32, stop: []string{"\n\n\n"},
		}
		return app, request, &nesHits, &fimHits
	}

	t.Run("unchanged region falls back to a continuation", func(t *testing.T) {
		app, request, nesHits, fimHits := serve(t, cursor, region.Text)
		answer := app.requestCompletion(context.Background(), request)
		if answer.err != nil {
			t.Fatalf("request failed: %v", answer.err)
		}
		if answer.mode != completion.ModeFIM || answer.text != "\tprintln(x)\n" {
			t.Fatalf("answer = %+v, want the continuation", answer)
		}
		if *nesHits != 1 || *fimHits != 1 {
			t.Fatalf("hits = %d next-edit, %d continuation; want one each", *nesHits, *fimHits)
		}
	})

	t.Run("a mid-line caret gets no continuation in auto mode", func(t *testing.T) {
		// Mid-line, a continuation comes back as a rewrite of text already
		// written: auto mode asks for none, so the caret waits for the next
		// edit instead.
		app, request, nesHits, fimHits := serve(t, completion.LineStart(text, 1), region.Text)
		answer := app.requestCompletion(context.Background(), request)
		if answer.err != nil {
			t.Fatalf("request failed: %v", answer.err)
		}
		if answer.text != "" {
			t.Fatalf("answer = %+v, want none", answer)
		}
		if *nesHits != 1 || *fimHits != 0 {
			t.Fatalf("hits = %d next-edit, %d continuation; want one and none", *nesHits, *fimHits)
		}
	})

	t.Run("a usable region needs no continuation", func(t *testing.T) {
		app, request, nesHits, fimHits := serve(t, cursor, strings.Replace(region.Text, "b", "B", 1))
		answer := app.requestCompletion(context.Background(), request)
		if answer.err != nil {
			t.Fatalf("request failed: %v", answer.err)
		}
		if answer.mode != completion.ModeNES {
			t.Fatalf("answer came from %q, want the next-edit endpoint", answer.mode)
		}
		if *nesHits != 1 || *fimHits != 0 {
			t.Fatalf("hits = %d next-edit, %d continuation; want one and none", *nesHits, *fimHits)
		}
	})
}

// TestCompletionTimeoutDoesNotTripBreaker keeps a slow daemon answer from
// pausing completion for good: across the RPC boundary a deadline arrives as a
// protocol timeout error rather than context.DeadlineExceeded.
func TestCompletionTimeoutDoesNotTripBreaker(t *testing.T) {
	app := &App{}
	state := &editor.State{Buffer: editor.NewBuffer("abc")}
	tab := &readerTab{state: state, path: "main.go"}
	app.readerActive = tab
	app.bindCompletion(state, tab)
	c := app.completionState(tab)
	outcome := completionOutcome{version: state.Buffer.Version(), err: &protocol.Error{Code: protocol.CodeTimeout, Message: "deadline exceeded"}}
	app.applyCompletion(tab, state, completionRequest{version: state.Buffer.Version()}, outcome)
	if c.failures != 0 || !c.pauseUntil.IsZero() {
		t.Fatalf("timeout fed the breaker: failures=%d pauseUntil=%v", c.failures, c.pauseUntil)
	}
	// A real failure still counts toward the breaker.
	outcome.err = errors.New("server said no")
	app.applyCompletion(tab, state, completionRequest{version: state.Buffer.Version()}, outcome)
	if c.failures != 1 {
		t.Fatalf("failures = %d, want 1 after a real failure", c.failures)
	}
}

// focusedCompletionApp mounts a reader editor in a headless tester so
// startCompletion runs against a focused document, the way the real window
// does, with fn standing in for the daemon link.
func focusedCompletionApp(t *testing.T, fn localRPCFunc) (*App, *readerTab, *editor.State) {
	t.Helper()
	app := &App{
		settingsValues: map[string]any{
			"ai": map[string]any{"baseURL": "http://127.0.0.1:9", "model": "test-model"},
		},
		localRPCFn: fn,
	}
	tab, state := mountFocusedCompletion(t, app, "package main\nfunc f() {\n\t")
	return app, tab, state
}

// mountFocusedCompletion puts text in a reader tab and mounts it focused with
// the caret at the end of the document, ready for a completion request.
func mountFocusedCompletion(t *testing.T, app *App, text string) (*readerTab, *editor.State) {
	t.Helper()
	state := &editor.State{Buffer: editor.NewBuffer(text)}
	state.Select(len(text), len(text))
	tab := &readerTab{state: state, path: "main.go"}
	app.readerActive = tab
	app.bindCompletion(state, tab)
	app.completionState(tab)
	tt := ui.NewTester(func() { editor.View(state).Focus() }, 640, 420)
	tt.Frame()
	t.Cleanup(func() { tt.Frame() })
	if !state.Focused() {
		t.Fatal("editor did not take focus")
	}
	if got := state.Cursor(); got != len(text) {
		t.Fatalf("caret = %d, want %d", got, len(text))
	}
	return tab, state
}

// waitCompletionState polls until the async completion round trip settles on
// wantHint, and returns the breaker counters it left behind.
func waitCompletionState(t *testing.T, app *App, tab *readerTab, wantHint string) (int, time.Time) {
	t.Helper()
	c := app.completionState(tab)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		app.stateMu.Lock()
		hint, failures, pauseUntil, inflight := c.hint, c.failures, c.pauseUntil, c.inflight
		app.stateMu.Unlock()
		if inflight == 0 && hint == wantHint {
			return failures, pauseUntil
		}
		time.Sleep(10 * time.Millisecond)
	}
	app.stateMu.Lock()
	defer app.stateMu.Unlock()
	t.Fatalf("completion did not settle on hint %q: hint=%q failures=%d pauseUntil=%v inflight=%d",
		wantHint, c.hint, c.failures, c.pauseUntil, c.inflight)
	return 0, time.Time{}
}

// TestStartCompletionNeverChecksKeyOnTheUIThread keeps a keystroke from
// paying a synchronous ai.key.status round trip: the completion request runs
// off the UI thread and missing keys come back as an async unauthorized error.
func TestStartCompletionNeverChecksKeyOnTheUIThread(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()

	app, tab, _ := focusedCompletionApp(t, func(ctx context.Context, method string, params, out any) error {
		mu.Lock()
		calls = append(calls, method)
		mu.Unlock()
		if method != protocol.MethodAICompletion {
			return &protocol.Error{Code: protocol.CodeInternal, Message: "unexpected method " + method}
		}
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
		return &protocol.Error{Code: protocol.CodeUnauthorized, Message: "no AI key on this machine"}
	})

	done := make(chan struct{})
	defer func() {
		unblock()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	}()
	go func() {
		app.startCompletion(tab, false)
		close(done)
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("startCompletion did not ask the daemon for a completion")
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("startCompletion blocked the UI thread on the daemon round trip")
	}

	mu.Lock()
	got := append([]string(nil), calls...)
	mu.Unlock()
	if len(got) != 1 || got[0] != protocol.MethodAICompletion {
		t.Fatalf("RPCs started by startCompletion = %v, want only %s", got, protocol.MethodAICompletion)
	}

	unblock()
	wantHint := tr("代码补全未配置：在设置 → AI 里填上服务器、模型与密钥",
		"Completion is not configured: set the server, model and key in Settings → AI")
	failures, pauseUntil := waitCompletionState(t, app, tab, wantHint)
	if failures != 0 || !pauseUntil.IsZero() {
		t.Fatalf("missing key fed the breaker: failures=%d pauseUntil=%v", failures, pauseUntil)
	}
}

// TestStartCompletionReportsMissingKeyWithoutTrippingBreaker drives the
// missing-key path through the real in-process daemon: ai.completion answers
// unauthorized before any upstream call, and the async handler shows the
// configuration note without counting a failure.
func TestStartCompletionReportsMissingKeyWithoutTrippingBreaker(t *testing.T) {
	isolateDaemonData(t)
	app := &App{}
	wireTestRPC(t, app)
	app.settingsValues = map[string]any{
		"ai": map[string]any{"baseURL": "http://127.0.0.1:9", "model": "test-model"},
	}
	tab, _ := mountFocusedCompletion(t, app, "package main\nfunc f() {\n\t")

	app.startCompletion(tab, false)
	wantHint := tr("代码补全未配置：在设置 → AI 里填上服务器、模型与密钥",
		"Completion is not configured: set the server, model and key in Settings → AI")
	failures, pauseUntil := waitCompletionState(t, app, tab, wantHint)
	if failures != 0 || !pauseUntil.IsZero() {
		t.Fatalf("missing key fed the breaker: failures=%d pauseUntil=%v", failures, pauseUntil)
	}
}

// TestStartCompletionSkipsRPCsWhileDaemonUnavailable keeps an offline daemon
// from starting completion work: no RPC is sent and the last hint and breaker
// state stay untouched.
func TestStartCompletionSkipsRPCsWhileDaemonUnavailable(t *testing.T) {
	called := make(chan string, 1)
	app, tab, _ := focusedCompletionApp(t, func(ctx context.Context, method string, params, out any) error {
		select {
		case called <- method:
		default:
		}
		return nil
	})
	c := app.completionState(tab)
	c.hint = "keep this hint"
	c.failures = 2
	app.daemonUnavailable = true

	app.startCompletion(tab, false)
	select {
	case method := <-called:
		t.Fatalf("startCompletion asked the daemon for %s while it was unavailable", method)
	case <-time.After(150 * time.Millisecond):
	}
	app.stateMu.Lock()
	hint, failures, inflight := c.hint, c.failures, c.inflight
	app.stateMu.Unlock()
	if hint != "keep this hint" || failures != 2 || inflight != 0 {
		t.Fatalf("offline startCompletion changed state: hint=%q failures=%d inflight=%d", hint, failures, inflight)
	}
}
