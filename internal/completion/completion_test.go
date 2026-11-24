package completion

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestLinesAndOffsets(t *testing.T) {
	text := "package main" + "\n" + "func main() {" + "\n" + "	println(1)" + "\n" + "}" + "\n"
	lines := Lines(text)
	if len(lines) != 5 || lines[0] != "package main" || lines[2] != "	println(1)" || lines[4] != "" {
		t.Fatalf("Lines = %q", lines)
	}
	if got := LineOf(text, 0); got != 0 {
		t.Fatalf("LineOf(0) = %d", got)
	}
	if got := LineOf(text, len("package main")); got != 0 {
		t.Fatalf("LineOf at the newline byte = %d", got)
	}
	if got := LineOf(text, len("package main")+1); got != 1 {
		t.Fatalf("LineOf after the newline = %d", got)
	}
	if got := LineStart(text, 2); got != len("package main"+"\n"+"func main() {"+"\n") {
		t.Fatalf("LineStart(2) = %d", got)
	}
	if got := LineStart(text, 99); got != len(text) {
		t.Fatalf("LineStart past the end = %d", got)
	}
	if got := LineStart(text, -1); got != 0 {
		t.Fatalf("LineStart(-1) = %d", got)
	}
	crlf := "a" + "\r" + "\n" + "b"
	if lines := Lines(crlf); lines[0] != "a"+"\r" || lines[1] != "b" {
		t.Fatalf("CRLF Lines = %q", lines)
	}
}

func TestAroundTakesWholeLines(t *testing.T) {
	text := "a" + "\n" + "b" + "\n" + "c" + "\n" + "d" + "\n" + "e" + "\n"
	cursor := LineStart(text, 2)
	cfg := FIMConfig{PrefixLines: 2, PrefixChars: 100, SuffixLines: 2, SuffixChars: 100}
	prefix, suffix := Around(text, cursor, cfg)
	if prefix != "b"+"\n" {
		t.Fatalf("prefix = %q", prefix)
	}
	if suffix != "c"+"\n"+"d"+"\n" {
		t.Fatalf("suffix = %q", suffix)
	}
}

func TestAroundCutsAtLineStarts(t *testing.T) {
	line := "0123456789"
	text := strings.Repeat(line+"\n", 10)
	cursor := LineStart(text, 5)
	cfg := FIMConfig{PrefixLines: 10, PrefixChars: 25, SuffixLines: 10, SuffixChars: 25}
	prefix, suffix := Around(text, cursor, cfg)
	if len(prefix) == 0 || len(prefix) > 35 {
		t.Fatalf("prefix length = %d", len(prefix))
	}
	if !strings.HasSuffix(prefix, "\n") {
		t.Fatalf("prefix does not end at a line start: %q", prefix)
	}
	tail := suffix
	if next := strings.IndexByte(tail, '\n'); next >= 0 {
		tail = tail[:next]
	}
	if tail != line {
		t.Fatalf("suffix does not start at a line start: %q", suffix)
	}
}

func TestSingleLine(t *testing.T) {
	cases := []struct {
		name   string
		text   string
		cursor int
		want   bool
	}{
		{"end of a statement", "x := 1" + "\n" + "y := 2", len("x := 1"), true},
		{"text after the caret", "value := foo", len("value :="), true},
		{"after an opening brace", "if err != nil {" + "\n" + "	", len("if err != nil {" + "\n" + "	"), false},
		{"inside a block", "if err != nil {" + "\n" + "	foo", len("if err != nil {" + "\n" + "	foo"), true},
		{"blank line inside a block", "func f() {" + "\n" + "", len("func f() {" + "\n"), false},
		{"blank line at the top", "", 0, true},
		{"blank line after a statement", "x := 1" + "\n" + "", len("x := 1" + "\n"), true},
		{"after a case label", "switch x {" + "\n" + "case 1:", len("switch x {" + "\n" + "case 1:"), false},
	}
	for _, test := range cases {
		if got := SingleLine(test.text, test.cursor); got != test.want {
			t.Errorf("%s: SingleLine = %v, want %v", test.name, got, test.want)
		}
	}
}

func TestNextEditRegion(t *testing.T) {
	text := "l0" + "\n" + "l1" + "\n" + "l2" + "\n" + "l3" + "\n"
	cursor := LineStart(text, 2) + 1
	cfg := NESConfig{RegionUp: 1, RegionDown: 1, ContextBefore: 2, ContextAfter: 2}
	region := NextEditRegion(text, cursor, cfg)
	if region.StartLine != 1 || region.EndLine != 3 {
		t.Fatalf("region lines = %d..%d", region.StartLine, region.EndLine)
	}
	if region.Text != "l1"+"\n"+"l2"+"\n"+"l3" {
		t.Fatalf("region text = %q", region.Text)
	}
	if region.Cursor != 4 {
		t.Fatalf("region cursor = %d", region.Cursor)
	}
	if region.Before != "l0" {
		t.Fatalf("region before = %q", region.Before)
	}
	if region.After != "" {
		t.Fatalf("region after = %q", region.After)
	}

	// A region ending at the file's last newline stops at its last real line,
	// so the model cannot rewrite the newline itself.
	atEnd := NextEditRegion("a"+"\n"+"b"+"\n", len("a"+"\n"+"b"+"\n"), NESConfig{RegionUp: 10, RegionDown: 10})
	if atEnd.Text != "a"+"\n"+"b" || atEnd.Cursor != 4 {
		t.Fatalf("end region = %q cursor %d", atEnd.Text, atEnd.Cursor)
	}
}

func TestCleanFIM(t *testing.T) {
	cases := []struct {
		name   string
		out    string
		prefix string
		suffix string
		single bool
		want   string
	}{
		{"fence", "```go" + "\n" + "if x {" + "\n" + "}" + "\n" + "```", "", "", false, "if x {" + "\n" + "}"},
		{"marker", "a<|cursor|>b", "", "", false, "ab"},
		{"one line", "bar" + "\n" + "baz", "", "", true, "bar"},
		{"suffix overlap", "x}", "", "}", false, "x"},
		{"prefix duplicate", "foo", "foo", "", false, ""},
		// A chat model continuing a file tends to write the line's start again.
		{"line echo", "func sortSessions(x int) {", "// path: demo.go" + string([]byte{10}) + "func ", "", true, "sortSessions(x int) {"},
		{"return echo", "return nil", "	return ", "", false, "nil"},
		{"dot echo", ".Foo()", "x.", "", false, "Foo()"},
		{"letter is no echo", "n)", "return n", "", false, "n)"},
		{"mid word is no echo", "oo()", "foo", "", false, "oo()"},
		{"blank", "  " + "\n", "", "", false, ""},
	}
	for _, test := range cases {
		if got := CleanFIM(test.out, test.prefix, test.suffix, test.single); got != test.want {
			t.Errorf("%s: CleanFIM = %q, want %q", test.name, got, test.want)
		}
	}
}

func TestCleanNES(t *testing.T) {
	cases := []struct {
		name string
		out  string
		want string
	}{
		{"tags", "<edit>" + "\n" + "A" + "\n" + "B" + "\n" + "</edit>", "A" + "\n" + "B" + "\n"},
		{"fence", "```" + "\n" + "<edit>x</edit>" + "\n" + "```", "x"},
		{"marker", "<edit>a<|cursor|>b</edit>", "ab"},
		{"keeps spaces", "  x  ", "  x  "},
		{"nothing", "", ""},
	}
	for _, test := range cases {
		if got := CleanNES(test.out); got != test.want {
			t.Errorf("%s: CleanNES = %q, want %q", test.name, got, test.want)
		}
	}
}

func TestMiddleDiffAndApply(t *testing.T) {
	text := "a" + "\n" + "b" + "\n" + "c" + "\n"
	oldLines := Lines("a" + "\n" + "b" + "\n" + "c")
	newLines := Lines("a" + "\n" + "B" + "\n" + "c")
	middle := MiddleDiff(oldLines, newLines)
	if middle.OldStart != 1 || middle.OldEnd != 2 || middle.NewStart != 1 || middle.NewEnd != 2 {
		t.Fatalf("middle = %+v", middle)
	}
	start, end, replacement, ok := Apply(text, 0, oldLines, newLines)
	if !ok {
		t.Fatal("Apply refused a middle edit")
	}
	if got := text[:start] + replacement + text[end:]; got != "a"+"\n"+"B"+"\n"+"c"+"\n" {
		t.Fatalf("applied = %q", got)
	}
	if _, _, _, ok := Apply(text, 0, oldLines, oldLines); ok {
		t.Fatal("Apply accepted an unchanged prediction")
	}
	if _, _, _, ok := Apply(text, 9, oldLines, newLines); ok {
		t.Fatal("Apply accepted a region past the text")
	}
}

func TestRewriteGuardAndChange(t *testing.T) {
	big := Middle{OldStart: 0, OldEnd: 16, NewStart: 0, NewEnd: 16}
	if !big.Rewrite(15, 20) {
		t.Fatal("16 changed lines passed the 15-line guard")
	}
	wide := Middle{OldStart: 0, OldEnd: 10, NewStart: 0, NewEnd: 10}
	if !wide.Rewrite(15, 15) {
		t.Fatal("10 of 15 region lines (66%) passed the share guard")
	}
	small := Middle{OldStart: 2, OldEnd: 3, NewStart: 2, NewEnd: 3}
	if small.Rewrite(15, 20) {
		t.Fatal("one changed line of 20 was called a rewrite")
	}

	insert, ok := Change("a"+"\n"+"b"+"\n", "a"+"\n"+"b"+"\n"+"c"+"\n")
	if !ok || insert.StartLine != 2 || len(insert.Old) != 0 || len(insert.New) != 1 || insert.New[0] != "c" {
		t.Fatalf("insert change = %+v ok=%v", insert, ok)
	}
	remove, ok := Change("a"+"\n"+"b"+"\n"+"c"+"\n", "a"+"\n"+"c"+"\n")
	if !ok || remove.StartLine != 1 || len(remove.Old) != 1 || remove.Old[0] != "b" || len(remove.New) != 0 {
		t.Fatalf("remove change = %+v ok=%v", remove, ok)
	}
	if _, ok := Change("x", "x"); ok {
		t.Fatal("Change reported an edit for equal texts")
	}
	if _, ok := Change("  ", ""); ok {
		t.Fatal("Change kept whitespace-only noise")
	}
}

func TestDecide(t *testing.T) {
	now := time.Now()
	recent := now.Add(-2 * time.Second)
	old := now.Add(-30 * time.Second)
	cases := []struct {
		name   string
		mode   Mode
		signal Signal
		want   Mode
	}{
		{"no history", ModeAuto, Signal{Now: now, CursorLine: 9}, ModeFIM},
		{"recent replacement", ModeAuto, Signal{Now: now, HasEdit: true, LastEdit: Edit{At: recent, StartLine: 4, Old: []string{"x"}}, CursorLine: 4}, ModeNES},
		{"recent edit elsewhere", ModeAuto, Signal{Now: now, HasEdit: true, LastEdit: Edit{At: recent, StartLine: 4, New: []string{"y"}}, CursorLine: 7}, ModeNES},
		{"old edit", ModeAuto, Signal{Now: now, HasEdit: true, LastEdit: Edit{At: old, StartLine: 4, Old: []string{"x"}}, CursorLine: 7}, ModeFIM},
		{"just accepted", ModeAuto, Signal{Now: now, JustAccepted: true}, ModeNES},
		{"invoked", ModeAuto, Signal{Now: now, Invoked: true, PreferNESInvoked: true}, ModeNES},
		{"blank line after an edit", ModeAuto, Signal{Now: now, HasEdit: true, LastEdit: Edit{At: recent, StartLine: 4, New: []string{"y"}}, CursorLine: 5, CursorText: "   "}, ModeNES},
		{"forced fim", ModeFIM, Signal{Now: now, JustAccepted: true}, ModeFIM},
		{"forced nes", ModeNES, Signal{Now: now}, ModeNES},
	}
	for _, test := range cases {
		if got := Decide(test.mode, test.signal); got != test.want {
			t.Errorf("%s: Decide = %v, want %v", test.name, got, test.want)
		}
	}
}

func TestFIMAllowed(t *testing.T) {
	text := "x := 1" + "\n" + "y := 2"
	if !FIMAllowed(text, len("x := 1")) {
		t.Fatal("caret at the end of a line should allow FIM")
	}
	if !FIMAllowed("value := foo", len("value := fo")) {
		t.Fatal("caret inside an identifier should allow FIM")
	}
	if FIMAllowed("()", 1) {
		t.Fatal("caret between parentheses should not allow FIM")
	}
}

func TestAtLineEnd(t *testing.T) {
	cases := []struct {
		name   string
		text   string
		cursor int
		want   bool
	}{
		{"end of text", "x := 1", len("x := 1"), true},
		{"trailing spaces", "x := 1   ", len("x := 1   "), true},
		{"before a newline", "x := 1" + string([]byte{10}) + "y := 2", len("x := 1"), true},
		{"blank line", "a" + string([]byte{10}) + string([]byte{10}) + "b", 2, true},
		{"mid line", "x := 1", 3, false},
		{"inside an identifier", "value := foo", len("value := fo"), false},
	}
	for _, test := range cases {
		if got := AtLineEnd(test.text, test.cursor); got != test.want {
			t.Errorf("%s: AtLineEnd = %v, want %v", test.name, got, test.want)
		}
	}
}

func TestRenderHistory(t *testing.T) {
	edits := []Edit{
		{At: time.Now().Add(-time.Minute), Path: "a.go", StartLine: 2, Old: []string{"a"}, New: []string{"b"}},
		{At: time.Now(), Path: "a.go", StartLine: 8, Old: []string{"c"}, New: []string{"d"}},
	}
	text := RenderHistory(edits, 1, 4000)
	if strings.Contains(text, "line 2 @") {
		t.Fatalf("maxEdits kept the oldest edit: %q", text)
	}
	if !strings.Contains(text, "--- a.go @@ line 9 @@") || !strings.Contains(text, "-c") || !strings.Contains(text, "+d") {
		t.Fatalf("history format = %q", text)
	}
	if got := RenderHistory(edits, 6, 20); got == "" {
		t.Fatal("history budget dropped every edit")
	}
}

func TestConfigDefaultsAndExcluded(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.ResolvedMode() != ModeAuto || cfg.FIMDelay() != 75*time.Millisecond || cfg.NESTimeout() != 6*time.Second {
		t.Fatalf("defaults = %+v", cfg)
	}
	if !cfg.Excluded("/p/.env.local", 10) {
		t.Fatal(".env.local was not excluded")
	}
	if !cfg.Excluded("/p/id_rsa", 10) {
		t.Fatal("id_rsa was not excluded")
	}
	if cfg.Excluded("/p/main.go", 10) {
		t.Fatal("main.go was excluded")
	}
	if !cfg.Excluded("/p/main.go", cfg.Privacy.MaxFileBytes+1) {
		t.Fatal("an oversized file was not excluded")
	}

	var decoded Config
	if err := json.Unmarshal([]byte("{\"mode\":\"nes\",\"fim\":{\"prefixLines\":7}}"), &decoded); err != nil {
		t.Fatalf("decode = %v", err)
	}
	if decoded.Mode != string(ModeNES) || decoded.FIM.PrefixLines != 7 || decoded.NES.RegionUp != 10 {
		t.Fatalf("decoded config lost defaults: %+v", decoded)
	}
}

func TestFIMEndpointFor(t *testing.T) {
	cases := map[string]string{
		"https://api.deepseek.com":                     "https://api.deepseek.com/beta/completions",
		"https://api.deepseek.com/v1":                  "https://api.deepseek.com/beta/completions",
		"https://api.deepseek.com/v1/chat/completions": "https://api.deepseek.com/beta/completions",
		"https://api.openai.com/v1":                    "https://api.openai.com/v1/completions",
		"":                                             "",
		"ftp://x":                                      "",
	}
	for base, want := range cases {
		if got := FIMEndpointFor(base); got != want {
			t.Errorf("FIMEndpointFor(%q) = %q, want %q", base, got, want)
		}
	}
}

// TestFIMChatSendsTheFileSplitAtTheCursor covers the continuation a chat-only
// server answers: the prompt and its suffix travel as one file, the cursor
// marked between them.
func TestFIMChatSendsTheFileSplitAtTheCursor(t *testing.T) {
	var user, system string
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&body)
		if messages, ok := body["messages"].([]any); ok && len(messages) == 2 {
			first, _ := messages[0].(map[string]any)
			second, _ := messages[1].(map[string]any)
			system, _ = first["content"].(string)
			user, _ = second["content"].(string)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": "  return nil"}}},
		})
	}))
	t.Cleanup(server.Close)

	const prompt = "func f() int {\n"
	got, err := NewClient().FIMChat(context.Background(), FIMRequest{
		Endpoint:  server.URL + "/v1/chat/completions",
		Model:     "m",
		Key:       "k",
		Prompt:    prompt,
		Suffix:    "\n}\n",
		MaxTokens: 16,
		Stop:      []string{"\n"},
	}, 0)
	if err != nil {
		t.Fatalf("chat continuation: %v", err)
	}
	if got != "  return nil" {
		t.Errorf("reply = %q, want it untrimmed", got)
	}
	if user != prompt+CursorMarker+"\n}\n" {
		t.Errorf("user message = %q", user)
	}
	if !strings.Contains(system, "completion engine") {
		t.Errorf("system message = %q", system)
	}
	if stop, _ := body["stop"].([]any); len(stop) != 1 || stop[0] != "\n" {
		t.Errorf("stop = %v", body["stop"])
	}
	if body["max_tokens"] != float64(16) {
		t.Errorf("max_tokens = %v", body["max_tokens"])
	}
}

func TestNESUserWithinBudget(t *testing.T) {
	region := Region{StartLine: 0, EndLine: 1, Text: "one" + "\n" + "two", Cursor: 3, Before: "BEFORE", After: "AFTER"}
	full := NESUserWithin("a.go", "go", region, "HISTORY", 4000)
	if !strings.Contains(full, "BEFORE") || !strings.Contains(full, "HISTORY") || !strings.Contains(full, CursorMarker) {
		t.Fatalf("full prompt = %q", full)
	}
	tight := NESUserWithin("a.go", "go", region, "HISTORY", 10)
	if strings.Contains(tight, "BEFORE") || strings.Contains(tight, "HISTORY") || strings.Contains(tight, "AFTER") {
		t.Fatalf("budgeted prompt kept context: %q", tight)
	}
	if !strings.Contains(tight, "<editable_region>") || !strings.Contains(tight, CursorMarker) {
		t.Fatalf("budgeted prompt = %q", tight)
	}
	if got := NESMaxTokens(strings.Repeat("x", 3000)); got != 1024 {
		t.Fatalf("NESMaxTokens(long region) = %d", got)
	}
	if got := NESMaxTokens(""); got != 64 {
		t.Fatalf("NESMaxTokens(empty) = %d", got)
	}
}
