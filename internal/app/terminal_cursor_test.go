package app

import (
	"image"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

// testConn is a terminal's connection the test writes the other way: the screen
// is fed directly, as a program would, and what the terminal sends back (keys)
// is kept for the test to read.
type testConn struct {
	once sync.Once
	done chan struct{}
	mu   sync.Mutex
	sent []byte
}

func newTestConn() *testConn { return &testConn{done: make(chan struct{})} }

func (c *testConn) Read([]byte) (int, error) {
	<-c.done
	return 0, io.EOF
}

func (c *testConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	c.sent = append(c.sent, p...)
	c.mu.Unlock()
	return len(p), nil
}

func (c *testConn) Close() error {
	c.once.Do(func() { close(c.done) })
	return nil
}

// written returns what the terminal sent, waiting up to d for it to arrive.
func (c *testConn) written(d time.Duration) string {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		sent := string(c.sent)
		c.mu.Unlock()
		if sent != "" {
			return sent
		}
		time.Sleep(10 * time.Millisecond)
	}
	return ""
}

// TestTerminalCursorStyle maps every cursor name settings.json may hold onto
// the shape and blink the plugin takes. The plain names draw a cursor that
// holds still; the "blink" ones blink; an absent or unknown name is the app's
// default, a blinking block.
func TestTerminalCursorStyle(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cursor terminal.CursorStyle
		blink  bool
	}{
		{"blinkBlock", terminal.CursorBlock, true},
		{"block", terminal.CursorBlock, false},
		{"blinkBar", terminal.CursorBar, true},
		{"bar", terminal.CursorBar, false},
		{"blinkUnderline", terminal.CursorUnderline, true},
		{"underline", terminal.CursorUnderline, false},
		{"", terminal.CursorBlock, true},
		{"nonsense", terminal.CursorBlock, true},
	} {
		cursor, blink := terminalCursorStyle(tc.name)
		if cursor != tc.cursor || blink != tc.blink {
			t.Errorf("%q: cursor %v blink %v, want %v %v", tc.name, cursor, blink, tc.cursor, tc.blink)
		}
	}
}

// cursorPixels counts the pixels of the cursor's own colour, which shows its
// shape: a block fills a cell, a bar is a few pixels wide.
func cursorPixels(img *image.RGBA, cursor ui.Color) int {
	n := 0
	for i := 0; i+3 < len(img.Pix); i += 4 {
		if img.Pix[i] == cursor.R && img.Pix[i+1] == cursor.G && img.Pix[i+2] == cursor.B && img.Pix[i+3] == cursor.A {
			n++
		}
	}
	return n
}

// TestApplyTerminalCursor checks the settings page's live cursor: the choice
// is handed to a terminal already open, whose cursor changes shape at once.
func TestApplyTerminalCursor(t *testing.T) {
	if err := terminal.Load(); err != nil {
		t.Skipf("terminal library: %v", err)
	}
	conn := newTestConn()
	defer conn.Close()
	theme := terminal.LightTheme()
	term, err := terminal.New(terminal.Options{
		Conn: conn, Theme: theme, Cursor: terminal.CursorBlock, NoBlink: true,
		Font: terminal.Font{Size: 20},
	})
	if err != nil {
		t.Skipf("terminal: %v", err)
	}
	defer term.Close()
	term.Feed([]byte("hi"))

	state := New()
	state.settingsValues = map[string]any{"terminal": map[string]any{"cursorStyle": "bar"}}
	state.runs.tabs = append(state.runs.tabs, &Tab{ID: "tab-1", Surface: "main", term: term})
	state.applyTerminalCursor()

	tt := ui.NewTester(func(c *ui.Context) {
		terminal.View(c, term).Fill()
	}, 400, 160)
	tt.ClickAt(200, 80)
	tt.Frame()
	img := tt.Image()

	// A block fills a whole cell, which is dozens of pixels at this size; the
	// bar the settings asked for is a sliver of one.
	if n := cursorPixels(img, theme.Cursor); n > 80 {
		t.Errorf("the cursor painted %d pixels; want a thin bar, not a filled block", n)
	}
}

// TestSessionTakesTheKeyboard checks that the focus follows the session, as the
// Swift client's terminal does: the terminal the window shows has the keyboard
// without a click, so a keystroke reaches the program and the cursor blinks.
func TestSessionTakesTheKeyboard(t *testing.T) {
	if err := terminal.Load(); err != nil {
		t.Skipf("terminal library: %v", err)
	}
	conn := newTestConn()
	defer conn.Close()
	term, err := terminal.New(terminal.Options{Conn: conn, Cursor: terminal.CursorBar})
	if err != nil {
		t.Skipf("terminal: %v", err)
	}
	defer term.Close()

	state := New()
	state.settingsValues = map[string]any{"terminal": map[string]any{"cursorStyle": "blinkBar"}}
	state.runs.tabs = append(state.runs.tabs, &Tab{ID: "tab-1", Surface: "main", term: term})
	state.activeTab = "tab-1"

	tt := ui.NewTester(state.View, 1280, 820)
	tt.Frame()
	tt.TypeKey(0, ui.KeyA, "a")
	if sent := conn.written(2 * time.Second); sent != "a" {
		t.Errorf("typing went to the program as %q; want a, from a terminal that took the keyboard by itself", sent)
	}
}

// TestFloatingCardTakesTheKeyboard checks the Agent card focuses its session
// too: the card is a second place to work, and a terminal there that needs a
// click first is the one thing it must not be (the Swift panel focuses its
// terminal when the session is live).
func TestFloatingCardTakesTheKeyboard(t *testing.T) {
	if err := terminal.Load(); err != nil {
		t.Skipf("terminal library: %v", err)
	}
	conn := newTestConn()
	defer conn.Close()
	term, err := terminal.New(terminal.Options{Conn: conn, Cursor: terminal.CursorBar})
	if err != nil {
		t.Skipf("terminal: %v", err)
	}
	defer term.Close()

	state := New()
	state.settingsValues = map[string]any{"terminal": map[string]any{"cursorStyle": "blinkBar"}}
	tab := &Tab{ID: "tab-1", Surface: "floating", AgentKind: "pi", term: term}
	state.runs.tabs = append(state.runs.tabs, tab)
	width, height := FloatingSizeForRender()
	tt := ui.NewTester(state.FloatingForRender("expanded", []*Tab{tab}), width, height)
	tt.Frame()
	tt.TypeKey(0, ui.KeyA, "a")
	if sent := conn.written(2 * time.Second); sent != "a" {
		t.Errorf("typing in the card went to the program as %q; want a, from a transcript that took the keyboard by itself", sent)
	}
}

// TestPaletteCloseReturnsTheKeyboard checks the keyboard comes back to the
// session after a surface that took it goes away: closing the command palette
// must not leave typing pointed at a field that is no longer there.
func TestPaletteCloseReturnsTheKeyboard(t *testing.T) {
	if err := terminal.Load(); err != nil {
		t.Skipf("terminal library: %v", err)
	}
	conn := newTestConn()
	defer conn.Close()
	term, err := terminal.New(terminal.Options{Conn: conn, Cursor: terminal.CursorBar})
	if err != nil {
		t.Skipf("terminal: %v", err)
	}
	defer term.Close()

	state := New()
	state.settingsValues = map[string]any{"terminal": map[string]any{"cursorStyle": "blinkBar"}}
	state.runs.tabs = append(state.runs.tabs, &Tab{ID: "tab-1", Surface: "main", term: term})
	state.activeTab = "tab-1"

	tt := ui.NewTester(state.View, 1280, 820)
	tt.Frame()
	state.paletteOpen = true
	tt.Frame()
	state.closePalette()
	tt.Frame()
	tt.Frame()
	tt.TypeKey(0, ui.KeyA, "a")
	if sent := conn.written(2 * time.Second); sent != "a" {
		t.Errorf("typing after the palette closed went to the program as %q; want a, from a terminal that took the keyboard back", sent)
	}
}
