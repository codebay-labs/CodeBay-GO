package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/codebay-labs/codebay-go/internal/ai"
	"github.com/codebay-labs/codebay-go/internal/completion"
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
	request := completionRequest{
		version: 1, cursor: 5, text: "a\nb\nc\n", path: "main.go",
		mode: completion.ModeFIM, config: completion.DefaultConfig(),
		chatURL: server.URL + "/chat/completions",
		fimURL:  server.URL + "/completions",
		model:   "m", apiKey: "k",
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
	if !app.fimUnavailable.Load() {
		t.Fatal("the run did not remember the missing endpoint")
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

	serve := func(t *testing.T, at int, predicted string) (completionRequest, *int, *int) {
		t.Helper()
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
			model:   "m", apiKey: "k",
			fimPrompt: "// main.go\n" + region.Text,
			maxToken:  32, stop: []string{"\n\n\n"},
		}
		return request, &nesHits, &fimHits
	}

	t.Run("unchanged region falls back to a continuation", func(t *testing.T) {
		request, nesHits, fimHits := serve(t, cursor, region.Text)
		answer := (&App{}).requestCompletion(context.Background(), request)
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
		request, nesHits, fimHits := serve(t, completion.LineStart(text, 1), region.Text)
		answer := (&App{}).requestCompletion(context.Background(), request)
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
		request, nesHits, fimHits := serve(t, cursor, strings.Replace(region.Text, "b", "B", 1))
		answer := (&App{}).requestCompletion(context.Background(), request)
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
