package app

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/settings"
	"github.com/codebay-labs/codebay-go/internal/tabs"
)

// quitDialogTest seeds the confirmation and returns it with the tester that
// draws it, at the window's own size.
func quitDialogTest(t *testing.T, live int, keep bool) (*App, *ui.Tester) {
	t.Helper()
	state := New()
	state.appearance = "light"
	state.palette = Light()
	w, h := quitDialogSize()
	tt := ui.NewTester(state.QuitDialogForRender(live, keep, false), float32(w), float32(h))
	for range 2 {
		tt.Frame()
	}
	return state, tt
}

// Closing a tab and quitting before the next tick must not leave the closed
// tab in the files the next launch restores: the quit writes the set once.
func TestQuitPersistsClosedTabs(t *testing.T) {
	dir := t.TempDir()
	oldFile := agentTabsFile
	agentTabsFile = func() string { return filepath.Join(dir, "agent-tabs.json") }
	defer func() { agentTabsFile = oldFile }()
	root, project := dockTestRepo(t)
	state := dockTestApp(t, project, root)
	state.tabsStore = tabs.Open(filepath.Join(dir, "terminal-tabs.json"))
	tab := state.runs.AdoptAgent("tab-9", project.ID, root, "openCode", "OpenCode", "")
	tab.agentSession = "ses_quit_test"
	state.persistTabsIfChanged() // the last tick while the tab was still open
	state.closeTab(tab.ID)
	state.quitApp = func() {}
	state.requestAppQuit()
	data, err := os.ReadFile(agentTabsFile())
	var recs []agentTabRecord
	if err != nil || json.Unmarshal(data, &recs) != nil || len(recs) != 1 || !recs[0].Closed || recs[0].Resume != "ses_quit_test" {
		t.Fatalf("agent-tabs.json after quit = %q, %v; want one closed tombstone", data, err)
	}
	if strips, err := state.tabsStore.Load(); err != nil || len(strips) != 0 {
		t.Fatalf("terminal-tabs after quit = %v, %v; want empty", strips, err)
	}
	// A later launch reads the tombstone and leaves the conversation closed.
	next := dockTestApp(t, project, root)
	next.restorePersistedAgentTabs()
	if next.err != "" || len(next.runs.List()) != 0 {
		t.Fatalf("restore reopened a closed conversation: err=%q tabs=%d", next.err, len(next.runs.List()))
	}
}

// The card says what is running, what leaving costs, and the three answers,
// with the key hints the design puts on the two that have them.
func TestQuitDialogRendersItsParts(t *testing.T) {
	state, tt := quitDialogTest(t, 1, true)
	for _, want := range []string{
		"1 个会话仍在运行",
		"直接退出会终止该会话",
		"记住我的选择，下次不再询问",
		"退出",
		"取消",
		"后台运行",
		"esc",
		"⏎",
	} {
		if !tt.HasText(want) {
			t.Errorf("the card does not show %q; texts: %v", want, tt.Texts())
		}
	}
	w, h := quitDialogSize()
	// The dialog now owns a dimmed modal layer inside the main window.
	tt.ClickAt(ui.Point{X: 2, Y: 2})
	tt.Frame()
	if state.quit.open || state.readyToQuit {
		t.Fatal("backdrop did not cancel the quit prompt")
	}
	renderPanel(t, "/tmp/codebay-go-quit-dialog-test.png", state.QuitDialogForRender(1, true, false), w, h)
	dark := state.QuitDialogDarkForRender(state.QuitDialogForRender(1, true, false))
	renderPanel(t, "/tmp/codebay-go-quit-dialog-test-dark.png", dark, w, h)
}

// Return leaves the sessions in the background, Escape cancels, and the
// checkbox remembers the answer for the next quit.
func TestQuitDialogKeys(t *testing.T) {
	cases := []struct {
		name     string
		key      ui.Key
		wantQuit bool
		wantKeep bool
	}{
		{"escape cancels", ui.KeyEscape, false, false},
		{"return keeps them in the background", ui.KeyEnter, true, true},
	}
	for _, tc := range cases {
		state := New()
		state.appearance = "light"
		state.palette = Light()
		quits := 0
		state.quitApp = func() { quits++ }
		state.quitAsking = true
		w, h := quitDialogSize()
		tt := ui.NewTester(state.QuitDialogForRender(1, true, false), float32(w), float32(h))
		tt.Frame()
		tt.Key(0, tc.key)
		tt.Frame()
		if got := quits > 0; got != tc.wantQuit {
			t.Errorf("%s: quit asked = %v, want %v", tc.name, got, tc.wantQuit)
		}
		if got := state.readyToQuit; got != tc.wantQuit {
			t.Errorf("%s: readyToQuit = %v, want %v", tc.name, got, tc.wantQuit)
		}
		if tc.wantQuit && state.keepSessions != tc.wantKeep {
			t.Errorf("%s: keepSessions = %v, want %v", tc.name, state.keepSessions, tc.wantKeep)
		}
		if state.quit.open {
			t.Errorf("%s: the dialog stayed open", tc.name)
		}
	}
}

// Tab walks the card's controls and Space answers the one that has the focus:
// the checkbox remembers, and the destructive button ends the sessions. The
// default button is focused when the card opens, so the first Tab leaves it.
func TestQuitDialogTabAndSpace(t *testing.T) {
	state, _ := settingsState(t)
	state.appearance = "light"
	state.palette = Light()
	state.quitApp = func() {}
	state.quitAsking = true
	w, h := quitDialogSize()
	tt := ui.NewTester(state.QuitDialogForRender(1, true, false), float32(w), float32(h))
	tt.Frame()
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	tt.Key(0, ui.KeySpace)
	tt.Frame()
	if !state.quit.remember {
		t.Fatal("Space did not tick the checkbox")
	}
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	tt.Key(0, ui.KeySpace)
	tt.Frame()
	if !state.readyToQuit || state.keepSessions {
		t.Fatalf("the destructive answer was not taken: ready=%v keep=%v", state.readyToQuit, state.keepSessions)
	}
}

// With no daemon to keep them, the confirmation only offers ending the sessions
// or cancelling, and Return ends them: leaving is the only way out, and Return
// has to do what the user asked for.
func TestQuitDialogWithoutADaemon(t *testing.T) {
	state, tt := quitDialogTest(t, 2, false)
	if tt.HasText("后台运行") {
		t.Errorf("the card offers the background with no daemon: %v", tt.Texts())
	}
	if !tt.HasText("2 个会话仍在运行") {
		t.Errorf("the card does not count the sessions: %v", tt.Texts())
	}
	if !tt.HasText("直接退出会终止这些会话，未完成的任务和输出将丢失。") {
		t.Errorf("the card does not say the sessions end: %v", tt.Texts())
	}
	state.quitApp = func() {}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if !state.readyToQuit {
		t.Error("Return did not quit")
	}
	if state.keepSessions {
		t.Error("the sessions were kept with no daemon to keep them")
	}
}

// A checkbox ticked answers the quit and stops the confirmation from asking
// again: the answer is written to settings.json.
func TestQuitDialogRemembersTheAnswer(t *testing.T) {
	state, path := settingsState(t)
	state.appearance = "light"
	state.palette = Light()
	state.quitApp = func() {}
	state.quitAsking = true
	w, h := quitDialogSize()
	tt := ui.NewTester(state.QuitDialogForRender(1, true, false), float32(w), float32(h))
	tt.Frame()
	if err := tt.Click(tr("记住我的选择，下次不再询问", "Remember my choice, and don't ask again")); err != nil {
		t.Fatalf("click the checkbox: %v", err)
	}
	tt.Frame()
	if !state.quit.remember {
		t.Fatal("the checkbox did not tick")
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if !state.readyToQuit || !state.keepSessions {
		t.Fatalf("the answer was not taken: ready=%v keep=%v", state.readyToQuit, state.keepSessions)
	}
	doc, err := settings.Open(path).Load()
	if err != nil {
		t.Fatal(err)
	}
	prefs := quitPrefsFrom(doc.Values)
	if prefs.asks {
		t.Error("the confirmation still asks")
	}
	if prefs.choice != quitChoiceBackground {
		t.Errorf("remembered %v, want the background answer", prefs.choice)
	}
}

// Settings parse what the confirmation remembers: asking by default, and the
// answer to take when it does not.
func TestQuitPrefs(t *testing.T) {
	p := quitPrefsFrom(map[string]any{})
	if !p.asks || p.choice != quitChoiceNone {
		t.Errorf("defaults = %+v, want asking with no answer", p)
	}
	p = quitPrefsFrom(map[string]any{"quit": map[string]any{"asks": false, "choice": "end"}})
	if p.asks || p.choice != quitChoiceEnd {
		t.Errorf("stored = %+v, want no asking and ending", p)
	}
	for _, choice := range []quitChoice{quitChoiceCancel, quitChoiceBackground, quitChoiceEnd} {
		if got := quitChoiceFromString(choice.String()); got != choice {
			t.Errorf("%v round-tripped to %v", choice, got)
		}
	}
	if got := quitChoiceFromString("nonsense"); got != quitChoiceNone {
		t.Errorf("unknown choice = %v, want none", got)
	}
	if got := quitDefaultChoice(true); got != quitChoiceBackground {
		t.Errorf("default with a daemon = %v, want the background", got)
	}
	if got := quitDefaultChoice(false); got != quitChoiceEnd {
		t.Errorf("default without a daemon = %v, want ending", got)
	}
}

// The card's inks reach 4.5:1 on the face they are drawn on, in both
// appearances, and the destructive edge is strong enough to read as a button
// rather than a disabled one.
func TestQuitDialogContrast(t *testing.T) {
	for _, dark := range []bool{false, true} {
		look := PaletteFor("", dark)
		pairs := []struct {
			name string
			fg   s.Color
			bg   s.Color
		}{
			{"title", look.Ink, look.PopoverGround},
			{"body", look.DrawerMuted, look.PopoverGround},
			{"destructive", look.dangerInk(), look.PopoverGround},
			{"primary", look.primaryInk(), look.primaryFill()},
			{"primary keycap", look.primaryInk(), compositeOver(hexaAlpha(hex(0x000000), 0.22), look.primaryFill())},
			{"cancel", look.Ink, look.Surface},
		}
		for _, pair := range pairs {
			if got := contrastRatio(pair.fg, pair.bg); got < 4.5 {
				t.Errorf("dark=%v: %s contrast %.2f, want at least 4.5", dark, pair.name, got)
			}
		}
		edge := compositeOver(look.dangerBorder(), look.PopoverGround)
		if got := contrastRatio(edge, look.PopoverGround); got < 1.6 {
			t.Errorf("dark=%v: the destructive edge is invisible (contrast %.2f)", dark, got)
		}
	}
}

// contrastRatio is WCAG's ratio of two opaque colours.
func contrastRatio(a, b s.Color) float64 {
	la, lb := quitLuminance(a), quitLuminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

// quitLuminance is WCAG's relative luminance of an opaque colour, 0 for black
// and 1 for white: the palette's own luminance is a perceived brightness, not
// this ratio's base.
func quitLuminance(c s.Color) float64 {
	channel := func(v uint8) float64 {
		x := float64(v) / 255
		if x <= 0.03928 {
			return x / 12.92
		}
		return math.Pow((x+0.055)/1.055, 2.4)
	}
	return 0.2126*channel(c.R) + 0.7152*channel(c.G) + 0.0722*channel(c.B)
}

// compositeOver paints a translucent colour over an opaque one.
func compositeOver(fg, bg s.Color) s.Color {
	a := float32(fg.A) / 255
	mix := func(f, b uint8) uint8 {
		return uint8(float32(f)*a + float32(b)*(1-a) + 0.5)
	}
	return s.RGB(mix(fg.R, bg.R), mix(fg.G, bg.G), mix(fg.B, bg.B))
}

// tr names a interface string in either language, as the tests click by text.
func tr(zh, en string) string { return t(zh, en) }

// settingsState is an App whose settings.json is a temp file.
func settingsState(t *testing.T) (*App, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "settings.json")
	state := New()
	state.settingsStore = settings.Open(path)
	return state, path
}

// renderPanel saves one frame of a card so a person can look at it by eye.
func renderPanel(t *testing.T, path string, view func(), w, h int) {
	t.Helper()
	writePNG(t, path, ui.Render(view, w, h, 2))
}
