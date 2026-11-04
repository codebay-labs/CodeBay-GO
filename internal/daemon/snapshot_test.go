package daemon

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/vt"
)

func TestSnapshotRestoresScreen(t *testing.T) {
	src := vt.NewSafeEmulator(80, 24)
	src.SetScrollbackSize(0)
	src.Write([]byte("\x1b[?1049h\x1b[2J\x1b[H\x1b[1;33mhello\x1b[0m\r\nworld"))

	got := vt.NewSafeEmulator(80, 24)
	got.SetScrollbackSize(0)
	got.Write([]byte(Serialize(src)))

	if src.Render() != got.Render() {
		t.Fatalf("screen differs\nwant %q\ngot  %q", src.Render(), got.Render())
	}
	if !got.IsAltScreen() {
		t.Fatal("alt screen lost: following bytes would be parsed as the main screen")
	}
	if src.CursorPosition() != got.CursorPosition() {
		t.Fatalf("cursor %v != %v", src.CursorPosition(), got.CursorPosition())
	}
}

func TestSnapshotCarriesNoBareLF(t *testing.T) {
	e := vt.NewSafeEmulator(40, 10)
	e.SetScrollbackSize(0)
	e.Write([]byte("a\r\nb\r\nc"))
	snap := Serialize(e)
	if strings.Contains(strings.ReplaceAll(snap, "\r\n", ""), "\n") {
		t.Fatal("bare LF in snapshot: replay would stair-step")
	}
}

func TestSnapshotOfPlainScreenLeavesAltScreenAlone(t *testing.T) {
	src := vt.NewSafeEmulator(20, 5)
	src.SetScrollbackSize(0)
	src.Write([]byte("plain"))
	got := vt.NewSafeEmulator(20, 5)
	got.SetScrollbackSize(0)
	got.Write([]byte(Serialize(src)))
	if got.IsAltScreen() {
		t.Fatal("snapshot switched a main-screen session into the alternate screen")
	}
	if src.Render() != got.Render() {
		t.Fatalf("screen differs\nwant %q\ngot  %q", src.Render(), got.Render())
	}
}
