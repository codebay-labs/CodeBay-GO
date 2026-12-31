package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui/editor"

	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/lsp"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/workspace"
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
	if a.lspInstallOpen || !tab.lspMissing || !strings.Contains(tab.lspHint, "boom") {
		t.Fatalf("failure state = open:%v missing:%v hint:%q", a.lspInstallOpen, tab.lspMissing, tab.lspHint)
	}

	a.finishLSPInstall(tab, spec, nil)
	if a.lspInstallOpen || tab.lspMissing || tab.lspHint != "" {
		t.Fatalf("success state = open:%v missing:%v hint:%q", a.lspInstallOpen, tab.lspMissing, tab.lspHint)
	}
}

// TestInstallLSPRunsInTheBackground proves the consent dialog closes as soon as
// the install starts: downloading a server must not hold the window hostage.
func TestInstallLSPRunsInTheBackground(t *testing.T) {
	spec := &lsp.ServerSpec{ID: "background", Name: "background-server"}
	a := &App{
		lspInstallOpen:    true,
		lspInstallSpec:    spec,
		lspInstallCommand: []string{"/usr/bin/true"},
	}
	a.installLSP()
	if a.lspInstallOpen {
		t.Fatal("the dialog stayed up while the install ran")
	}
	if !a.lspInstallBusy {
		t.Fatal("the install is not marked as running")
	}
	if !strings.Contains(a.status, "后台") || !strings.Contains(a.status, spec.Name) {
		t.Fatalf("status = %q, want the background install notice", a.status)
	}
}

func TestLSPInstallPromptOncePerServer(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	spec := &lsp.ServerSpec{ID: "prompt-test", Install: "install it", InstallCommand: []string{exe}}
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
	a.maybePromptLSPInstall(tab, &lsp.ServerSpec{ID: "inactive", Install: "install it", InstallCommand: []string{exe}})
	if a.lspInstallOpen {
		t.Fatal("a background tab opened the install prompt")
	}
}

// TestLSPInstallPromptWithoutCommand proves a server that only documents a
// manual install still tells the user once, instead of failing silently.
func TestLSPInstallPromptWithoutCommand(t *testing.T) {
	spec := &lsp.ServerSpec{ID: "manual-only", Install: "install it by hand"}
	tab := &readerTab{}
	a := &App{readerActive: tab}

	a.maybePromptLSPInstall(tab, spec)
	if !a.lspInstallOpen || a.lspInstallSpec != spec {
		t.Fatalf("the manual-only prompt did not open")
	}
	if len(a.lspInstallCommand) != 0 {
		t.Fatalf("argv = %v, want none for a manual install", a.lspInstallCommand)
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

// TestCloseFrontTabClosesWhatIsInFront proves ⌘W closes the file or the patch
// the window is showing, never the session tab hidden behind the reader.
func TestCloseFrontTabClosesWhatIsInFront(t *testing.T) {
	first := &readerTab{path: "a.txt", loaded: true}
	second := &readerTab{path: "b.txt", loaded: true}
	a := &App{
		runs:       NewSessions(func(f func()) { f() }, func() terminal.Options { return terminal.Options{} }),
		readerTabs: []*readerTab{first, second},
		activeMode: workspace.Code,
	}
	session := a.runs.AddBlank("p", "/tmp", "shell")
	a.setActiveRun(session.ID)

	a.activateReaderTab(first)
	a.closeFrontTab()
	if len(a.readerTabs) != 1 || a.readerTabs[0] != second || a.readerActive != second {
		t.Fatalf("after ⌘W: tabs=%d active=%v", len(a.readerTabs), a.readerActive)
	}
	if a.previewPath != "b.txt" {
		t.Fatalf("previewPath = %q", a.previewPath)
	}

	a.closeFrontTab()
	if len(a.readerTabs) != 0 || a.readerActive != nil || a.previewPath != "" {
		t.Fatalf("last file left tabs=%d active=%v path=%q", len(a.readerTabs), a.readerActive, a.previewPath)
	}
	// Closing the last file in Code mode shows Code's empty page and never
	// kills a background Agent session in the Agent group.
	if a.frontKind() != "" {
		t.Fatalf("Code mode with no files: front = %q, want empty", a.frontKind())
	}
	a.closeFrontTab()
	if a.runs.Get(session.ID) == nil {
		t.Fatal("⌘W in Code mode closed a background Agent session")
	}

	// Switching to Agent mode brings the session tab forward and ⌘W closes it.
	a.activeMode = workspace.Agent
	if a.frontKind() != "run" {
		t.Fatalf("Agent mode: front = %q, want run", a.frontKind())
	}
	a.closeFrontTab()
	if a.runs.Get(session.ID) != nil {
		t.Fatal("⌘W in Agent mode did not close the active session tab")
	}

	// Switching to Git mode closes a diff tab with ⌘W.
	a.activeMode = workspace.Git
	patch := &diffTab{id: "diff-1", projectID: "p", title: "x.txt"}
	a.diffTabs = []*diffTab{patch}
	a.diffActive = patch
	a.front = "diff"
	a.closeFrontTab()
	if len(a.diffTabs) != 0 || a.diffActive != nil {
		t.Fatal("⌘W in Git mode did not close the patch tab")
	}

	// Back in Code mode, opening a file fills the middle again.
	a.activeMode = workspace.Code
	third := &readerTab{path: "c.txt", loaded: true}
	a.readerTabs = append(a.readerTabs, third)
	a.activateReaderTab(third)
	if a.previewPath != "c.txt" || a.frontKind() != "reader" {
		t.Fatalf("opening a file: path=%q front=%q", a.previewPath, a.frontKind())
	}
}

// TestActivateReaderTabAsksForItsChip proves a file chosen in the strip is
// scrolled into view: a strip of many files keeps the one in use on screen.
func TestActivateReaderTabAsksForItsChip(t *testing.T) {
	first := &readerTab{path: "a.txt", loaded: true}
	second := &readerTab{path: "b.txt", loaded: true}
	a := &App{readerTabs: []*readerTab{first, second}}

	a.activateReaderTab(second)
	if a.readerTabReveal != second {
		t.Fatal("the chosen tab was not scrolled into view")
	}
	a.activateReaderTab(first)
	if a.readerTabReveal != first {
		t.Fatal("the tab chosen after it was not scrolled into view")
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
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	a := &App{}
	goPath := write("x.go", []byte("package x\n\nfunc f() {}\n"))
	text, err := a.readExternalText(context.Background(), goPath)
	if err != nil {
		t.Fatal(err)
	}
	if text.Path != goPath || text.Binary || text.Truncated || text.Lines != 4 {
		t.Fatalf("external text = %+v", text)
	}
	if text, err := a.readExternalText(context.Background(), write("x.bin", []byte{0, 1, 2})); err != nil || !text.Binary {
		t.Fatalf("a NUL byte did not mark the file binary: %+v, err=%v", text, err)
	}
	if text, err := a.readExternalText(context.Background(), write("x.raw", []byte{0xff, 0xfe})); err != nil || !text.Binary {
		t.Fatalf("invalid UTF-8 did not mark the file binary: %+v, err=%v", text, err)
	}
	long := bytes.Repeat([]byte("x"), files.MaxTextBytes+1)
	if text, err := a.readExternalText(context.Background(), write("long.txt", long)); err != nil || !text.Truncated || len(text.Text) != files.MaxTextBytes {
		t.Fatalf("long external file was not cut at %d bytes: truncated=%v len=%d err=%v", files.MaxTextBytes, text.Truncated, len(text.Text), err)
	}
}

// TestDiagnosticsFollowTheirVersion proves a problem is drawn on the text the
// server analysed: daemon diagnostics carry byte offsets for the published
// version, and an older publish is dropped rather than landing on newer text.
func TestDiagnosticsFollowTheirVersion(t *testing.T) {
	text := "package x\n"
	state := &editor.State{Buffer: editor.NewBuffer(text)}
	// Bump the buffer past its first edit so an older publish can be
	// distinguished from the current one.
	state.Select(len(text), len(text))
	state.Insert("\n")
	state.Insert("\n")
	version := int(state.Buffer.Version())
	if version < 2 {
		t.Fatalf("buffer version = %d, want at least 2", version)
	}
	root := t.TempDir()
	path := filepath.Join(root, "a.go")
	tab := &readerTab{
		path: path, state: state, lspOpen: true, lspURI: lsp.DocumentURI(path),
		lspVersion: state.Buffer.Version(), lspText: state.Buffer.String(), lspDaemonVersion: version,
	}
	a := &App{readerTabs: []*readerTab{tab}}
	publish := func(daemonVersion int, start, end int, message string) {
		payload, err := json.Marshal(protocol.LSPDiagnosticsEvent{
			Workspace: root, URI: tab.lspURI, Path: path, Version: daemonVersion,
			Diagnostics: []protocol.LSPDiagnostic{{
				Range:    protocol.LSPRange{Start: protocol.LSPPosition{Line: 0, Character: start}, End: protocol.LSPPosition{Line: 0, Character: end}},
				Severity: 1, Message: message, Source: "gopls", StartOffset: start, EndOffset: end,
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if !a.applyLSPEvent(protocol.Event{Type: protocol.EventLSPDiagnostics, Payload: payload}) {
			t.Fatal("diagnostics event was not handled")
		}
	}
	publish(version, 8, 9, "unknown")
	diagnostics := state.Diagnostics()
	if len(diagnostics) != 1 {
		t.Fatalf("diagnostics = %d, want 1", len(diagnostics))
	}
	if got := diagnostics[0]; got.Start != 8 || got.End != 9 || got.Severity != editor.SeverityError || got.Message != "unknown" {
		t.Fatalf("diagnostic = %+v, want bytes 8-9 as an error", got)
	}
	publish(version-1, 1, 2, "stale")
	if len(state.Diagnostics()) != 1 || state.Diagnostics()[0].Message != "unknown" {
		t.Fatal("a publish for an older document version was applied")
	}
}

// TestReaderCrumbsSplitThePath proves the footer shows the file where it sits:
// the project's name, its folders with the folder each browses, and the file,
// while a file outside the project only reads.
func TestReaderCrumbsSplitThePath(t *testing.T) {
	a := &App{
		projectList:   []projects.Project{{ID: "p", Name: "CodeBay", Path: "/tmp/work"}},
		activeProject: "p",
	}
	tab := &readerTab{projectID: "p", path: "internal/app/preview.go"}
	crumbs := a.readerCrumbs(tab)
	want := []readerCrumb{
		{name: "CodeBay", dir: "/tmp/work"},
		{name: "internal", dir: filepath.Join("/tmp/work", "internal")},
		{name: "app", dir: filepath.Join("/tmp/work", "internal", "app")},
		{name: "preview.go"},
	}
	if len(crumbs) != len(want) {
		t.Fatalf("crumbs = %+v, want %+v", crumbs, want)
	}
	for i := range want {
		if crumbs[i] != want[i] {
			t.Fatalf("crumb %d = %+v, want %+v", i, crumbs[i], want[i])
		}
	}

	// A deep path folds its middle, as IntelliJ's breadcrumb does.
	deep := &readerTab{projectID: "p", path: "a/b/c/d/e/f.go"}
	names := make([]string, 0, readerCrumbLimit)
	for _, crumb := range a.readerCrumbs(deep) {
		names = append(names, crumb.name)
	}
	if got := strings.Join(names, "/"); got != "CodeBay/a/…/d/e/f.go" {
		t.Fatalf("folded crumbs = %q", got)
	}

	// A file outside the open project shows its path but opens nothing.
	a.activeProject = "other"
	for _, crumb := range a.readerCrumbs(tab) {
		if crumb.dir != "" {
			t.Fatalf("an external crumb opens the palette: %+v", crumb)
		}
	}
}

// TestFolderPanelListsFoldersThenFiles proves a footer folder opens a card of
// its own contents, folders first, and that the card keeps its parent inside
// the project.
func TestFolderPanelListsFoldersThenFiles(t *testing.T) {
	root := t.TempDir()
	inner := filepath.Join(root, "internal")
	if err := os.MkdirAll(filepath.Join(inner, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"internal/app/preview.go": "package app\n",
		"internal/zebra.go":       "package internal\n",
		"README.md":               "# notes\n",
	} {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	a := &App{projectList: []projects.Project{{ID: "p", Path: root}}}
	a.openFolderPanel(inner, root)
	if !a.folderOpen || a.folderDir != inner {
		t.Fatalf("folder card = open:%v dir:%q", a.folderOpen, a.folderDir)
	}
	waitFor(t, func() bool {
		a.stateMu.Lock()
		defer a.stateMu.Unlock()
		return len(a.folderEntries) > 0 || a.folderErr != ""
	}, "folder entries never arrived")
	if len(a.folderEntries) != 2 || !a.folderEntries[0].dir ||
		a.folderEntries[0].name != "app" || a.folderEntries[1].name != "zebra.go" {
		t.Fatalf("entries = %+v err=%q", a.folderEntries, a.folderErr)
	}
	// The parent row goes up, but the card cannot leave the project root.
	a.folderDir = root
	if folderWithin(root, filepath.Dir(root)) {
		t.Fatal("the project root reported a parent inside itself")
	}
	a.closeFolderPanel()
	if a.folderOpen || a.folderEntries != nil {
		t.Fatal("the folder card stayed open")
	}
}

// TestBlameReadsTheLineUnderThePointer proves the annotate view finds the line
// of a hover and describes its commit, and that an untracked line has no diff.
func TestBlameReadsTheLineUnderThePointer(t *testing.T) {
	state := &editor.State{Buffer: editor.NewBuffer("one\ntwo\nthree\n")}
	text := state.Buffer.String()
	tab := &readerTab{projectID: "p", path: "a.go", state: state}
	when := time.Date(2024, 12, 10, 9, 30, 0, 0, time.UTC)
	a := &App{
		projectList: []projects.Project{{ID: "p", Name: "CodeBay", Path: "/tmp/work"}},
		blame: &blameState{tab: tab, rel: "a.go", byLine: map[int]protocol.GitBlameLine{
			2: {Line: 2, Hash: "0123456789abcdef0123456789abcdef01234567",
				Author: "guoxiaozhi", Time: when, Summary: "change the second line"},
		}},
	}
	offset := strings.Index(text, "two") + 1
	if !a.blameHover(tab, state, editor.HoverRequest{Offset: offset}) {
		t.Fatal("a hover on an annotated line did not take the hover")
	}
	if !strings.Contains(blameMarkdown(a.blame.byLine[2]), "change the second line") {
		t.Fatalf("hover text = %q", blameMarkdown(a.blame.byLine[2]))
	}
	if uncommittedBlame(a.blame.byLine[2].Hash) {
		t.Fatal("a committed line was read as uncommitted")
	}
	if !uncommittedBlame(strings.Repeat("0", 40)) {
		t.Fatal("an all-zero hash was not read as uncommitted")
	}
	if a.blameHover(tab, state, editor.HoverRequest{Offset: strings.Index(text, "one") + 1}) {
		t.Fatal("a hover on a line with no entry took the hover")
	}
}

// TestReaderFindStateOnlyForTheEditor proves Cmd+F in the reader reaches the
// file's editor, and is not taken from a page or an image.
func TestReaderFindStateOnlyForTheEditor(t *testing.T) {
	tab := &readerTab{path: "a.go", state: &editor.State{}}
	a := &App{previewPath: "a.go", readerActive: tab, activeMode: workspace.Code}
	if a.readerFindState() != tab.state {
		t.Fatal("Cmd+F in a code file did not reach its editor")
	}
	a.previewMarkdownPreview = true
	a.previewPath = "README.md"
	a.readerActive.path = "README.md"
	if a.readerFindState() != nil {
		t.Fatal("Cmd+F was taken from a rendered page")
	}
	a.previewMarkdownPreview = false
	a.previewPath = "blob.bin"
	a.readerActive.path = "blob.bin"
	a.preview.Binary = true
	if a.readerFindState() != nil {
		t.Fatal("Cmd+F was taken from a binary file")
	}
}
