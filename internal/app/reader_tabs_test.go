package app

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui/editor"

	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/lsp"
)

// TestReaderTabsKeepTheirEdits proves switching tabs restores each editor,
// rather than one buffer standing in for every open file.
func TestFinishLSPInstallRetriesOnceInstalled(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX executable")
	}
	dir := t.TempDir()
	name := "codebay-fake-lsp"
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	spec := &lsp.ServerSpec{ID: "fake", Name: name, Command: name}
	tab := &readerTab{path: "a.go", lspMissing: true, lspHint: "missing"}
	a := &App{
		readerTabs:       []*readerTab{tab},
		readerActive:     tab,
		lspInstallOpen:   true,
		lspInstallSpec:   spec,
		lspInstallTab:    tab,
		lspInstallBusy:   true,
		lspInstallStatus: "installing",
	}

	a.finishLSPInstall(tab, spec, errors.New("boom"))
	if !a.lspInstallOpen || !tab.lspMissing || !strings.Contains(tab.lspHint, "boom") {
		t.Fatalf("failure state = open:%v missing:%v hint:%q", a.lspInstallOpen, tab.lspMissing, tab.lspHint)
	}

	a.finishLSPInstall(tab, spec, nil)
	if a.lspInstallOpen || tab.lspMissing || tab.lspHint != "" {
		t.Fatalf("success state = open:%v missing:%v hint:%q", a.lspInstallOpen, tab.lspMissing, tab.lspHint)
	}
}

func TestLSPInstallPromptOncePerServer(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	spec := &lsp.ServerSpec{ID: "prompt-test", InstallCommand: []string{exe}}
	tab := &readerTab{}
	a := &App{readerActive: tab}

	a.maybePromptLSPInstall(tab, spec)
	if !a.lspInstallOpen || a.lspInstallTab != tab || len(a.lspInstallCommand) == 0 {
		t.Fatalf("first prompt did not open: %+v", a.lspInstallSpec)
	}
	a.lspInstallOpen = false
	a.maybePromptLSPInstall(tab, spec)
	if a.lspInstallOpen {
		t.Fatal("a dismissed prompt came back")
	}

	active := &readerTab{}
	a.readerActive = active
	a.maybePromptLSPInstall(tab, &lsp.ServerSpec{ID: "inactive", InstallCommand: []string{exe}})
	if a.lspInstallOpen {
		t.Fatal("a background tab opened the install prompt")
	}
}

func TestReaderTabsKeepTheirEdits(t *testing.T) {
	first := &readerTab{path: "a.go", text: files.Text{Text: "package a"}, loaded: true}
	second := &readerTab{path: "b.go", text: files.Text{Text: "package b"}, loaded: true}
	a := &App{readerTabs: []*readerTab{first, second}}

	a.activateReaderTab(first)
	state := a.previewEditor()
	state.Buffer.Set("package a // edited")
	if !a.readerTabDirty(first) {
		t.Fatal("an edited tab is not dirty")
	}

	a.activateReaderTab(second)
	secondState := a.previewEditor()
	if secondState == state {
		t.Fatal("the second tab reused the first tab's editor")
	}
	a.activateReaderTab(first)
	if a.reader != state {
		t.Fatal("returning to a tab lost its editor")
	}
	if got := a.reader.Buffer.String(); got != "package a // edited" {
		t.Fatalf("returning to a tab lost its text: %q", got)
	}
}

// TestReaderTabHintFollowsTheActiveTab keeps a startup failure on its own file:
// switching to a healthy file must not keep showing the other one's message.
func TestReaderTabHintFollowsTheActiveTab(t *testing.T) {
	broken := &readerTab{path: "a.go", lspHint: "gopls missing", loaded: true}
	healthy := &readerTab{path: "b.go", loaded: true}
	a := &App{readerTabs: []*readerTab{broken, healthy}}
	a.activateReaderTab(broken)
	a.activateReaderTab(healthy)
	if a.lspHint != "" {
		t.Fatalf("stale LSP hint %q on a healthy tab", a.lspHint)
	}
}

// TestExternalTextMatchesTheReaderCeiling proves a definition's target outside
// the project is read with the same binary, truncation and line rules.
func TestExternalTextMatchesTheReaderCeiling(t *testing.T) {
	text := externalText("/tmp/x.go", []byte("package x\n\nfunc f() {}\n"))
	if text.Binary || text.Truncated || text.Lines != 4 {
		t.Fatalf("external text = %+v", text)
	}
	if text := externalText("/tmp/x.bin", []byte{0, 1, 2}); !text.Binary {
		t.Fatal("a NUL byte did not mark the file binary")
	}
	long := []byte(strings.Repeat("x", files.MaxTextBytes+1))
	if text := externalText("/tmp/long.txt", long); !text.Truncated || len(text.Text) != files.MaxTextBytes {
		t.Fatalf("long external file was not cut at %d bytes", files.MaxTextBytes)
	}
}

// TestDiagnosticsFollowTheirVersion proves a problem is drawn on the text the
// server analysed: offsets are UTF-16 from the published version, and an older
// publish is dropped rather than landing on newer text.
func TestDiagnosticsFollowTheirVersion(t *testing.T) {
	text := "package x\n"
	state := &editor.State{Buffer: editor.NewBuffer(text)}
	version := state.Buffer.Version()
	tab := &readerTab{
		path: "a.go", state: state, lspOpen: true, lspURI: "file:///tmp/a.go",
		lspVersion: version, lspText: text,
	}
	a := &App{readerTabs: []*readerTab{tab}}
	published := int(version)
	a.onLSPDiagnostics(lsp.PublishDiagnosticsParams{
		URI:     tab.lspURI,
		Version: &published,
		Diagnostics: []lsp.Diagnostic{{
			Range:    lsp.Range{Start: lsp.Position{Line: 0, Character: 8}, End: lsp.Position{Line: 0, Character: 9}},
			Severity: 1,
			Message:  "unknown",
			Source:   "gopls",
		}},
	})
	diagnostics := state.Diagnostics()
	if len(diagnostics) != 1 {
		t.Fatalf("diagnostics = %d, want 1", len(diagnostics))
	}
	if got := diagnostics[0]; got.Start != 8 || got.End != 9 || got.Severity != editor.SeverityError {
		t.Fatalf("diagnostic = %+v, want bytes 8-9 as an error", got)
	}
	stale := published - 1
	a.onLSPDiagnostics(lsp.PublishDiagnosticsParams{
		URI: tab.lspURI, Version: &stale,
		Diagnostics: []lsp.Diagnostic{{Range: lsp.Range{Start: lsp.Position{}, End: lsp.Position{Line: 5}}}},
	})
	if len(state.Diagnostics()) != 1 {
		t.Fatal("a publish for an older document version was applied")
	}
}
