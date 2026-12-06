package main

import (
	"image"
	"image/png"
	"log"
	"os"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/app"
)

func main() {
	state := app.New()
	state.Reload()

	// Give the dock's async reads a moment so the first frame is not "读取中".
	if !state.ExpandForRender("CodeBay-GO") && !state.ExpandForRender("CopyGlass") {
		log.Println("render: no CodeBay-GO or CopyGlass project here; the window will be empty")
	}
	time.Sleep(4 * time.Second)
	state.Reload()

	write("/tmp/codebay-go-empty.png", ui.Render(state.View, 1280, 820, 2))
	// The rail's lease hint: two conversations marked as written by another DSH
	// process, which is what the sweep publishes in the running app.
	if state.MarkLeasesForRender(2) > 0 {
		time.Sleep(300 * time.Millisecond)
		write("/tmp/codebay-go-rail-inuse.png", ui.Render(state.View, 1280, 820, 2))
	}
	state.ClearLeasesForRender()
	state.SeedAttachmentsForRender("/Users/wu/VibeCodeProjects/CodeBay/README.md", "/tmp/libghostty-vt.dylib")
	time.Sleep(200 * time.Millisecond)
	write("/tmp/codebay-go-attachments.png", ui.Render(state.View, 1280, 820, 2))
	state.ClearAttachmentsForRender()

	state.OpenAgentForRender("/tmp")
	time.Sleep(400 * time.Millisecond)
	write("/tmp/codebay-go-agent.png", ui.Render(state.View, 1280, 820, 2))
	state.ForceDarkForRender()
	time.Sleep(200 * time.Millisecond)
	write("/tmp/codebay-go-agent-dark.png", ui.Render(state.View, 1280, 820, 2))
	state.ForceLightForRender()

	state.OpenShellForRender("/tmp")
	time.Sleep(600 * time.Millisecond)
	write("/tmp/codebay-go-tab.png", ui.Render(state.View, 1280, 820, 2))
	state.ForceDarkForRender()
	time.Sleep(200 * time.Millisecond)
	write("/tmp/codebay-go-tab-dark.png", ui.Render(state.View, 1280, 820, 2))
	state.ForceLightForRender()

	state.OpenFileForRender("logo.png")
	time.Sleep(700 * time.Millisecond)
	write("/tmp/codebay-go-image.png", ui.Render(state.View, 1280, 820, 2))
	state.OpenFindForRender("line")
	time.Sleep(400 * time.Millisecond)
	write("/tmp/codebay-go-find.png", ui.Render(state.View, 1280, 820, 2))
	if state.OpenFirstFileForRender() {
		time.Sleep(900 * time.Millisecond)
		write("/tmp/codebay-go-preview.png", ui.Render(state.View, 1280, 820, 2))
		// The same note as source, at the reader's default typography, then with
		// the font size and line spacing turned up: the two frames are what the
		// editor settings page changes.
		state.ShowReaderSourceForRender()
		time.Sleep(200 * time.Millisecond)
		write("/tmp/codebay-go-preview-source.png", ui.Render(state.View, 1280, 820, 2))
		state.SetEditorSettingsForRender(map[string]any{"fontSize": 16.0, "lineHeight": 1.8})
		time.Sleep(300 * time.Millisecond)
		write("/tmp/codebay-go-preview-large.png", ui.Render(state.View, 1280, 820, 2))
		// Back to the settings.json defaults and the note's page for the frames
		// that follow.
		state.SetEditorSettingsForRender(map[string]any{"fontSize": 13.0, "lineHeight": 1.5})
		state.OpenFirstFileForRender()
		time.Sleep(200 * time.Millisecond)
	}
	// The missing-server consent card, over the file it would fix.
	state.OpenLSPInstallForRender()
	time.Sleep(200 * time.Millisecond)
	write("/tmp/codebay-go-lsp-install.png", ui.Render(state.View, 1280, 820, 2))
	state.CloseLSPInstallForRender()
	// The dialog when the server has no unattended installer: it explains and
	// copies the instructions instead of running anything.
	state.OpenLSPManualInstallForRender()
	time.Sleep(200 * time.Millisecond)
	write("/tmp/codebay-go-lsp-manual.png", ui.Render(state.View, 1280, 820, 2))
	state.CloseLSPInstallForRender()
	// A Go file in the editor: the strip under the text is where the language
	// and the server's state now live.
	state.OpenFileForRender("internal/lsp/position.go")
	time.Sleep(900 * time.Millisecond)
	write("/tmp/codebay-go-editor-status.png", ui.Render(state.View, 1280, 820, 2))
	// The Quick Documentation card: the server answers in Markdown, and the
	// frame is what the card makes of it.
	state.ShowHoverForRender(sampleHover)
	time.Sleep(300 * time.Millisecond)
	write("/tmp/codebay-go-hover.png", ui.Render(state.View, 1280, 820, 2))
	state.ForceDarkForRender()
	time.Sleep(300 * time.Millisecond)
	write("/tmp/codebay-go-hover-dark.png", ui.Render(state.View, 1280, 820, 2))
	state.ForceLightForRender()
	// A hover longer than the window scrolls in the card, with its scroll
	// bar, rather than running off the window.
	state.ShowHoverForRender(sampleLongHover)
	time.Sleep(300 * time.Millisecond)
	write("/tmp/codebay-go-hover-long.png", ui.Render(state.View, 1280, 820, 2))
	state.CloseHoverForRender()
	// The usage popup: IntelliJ's Find Usages card, over the file it lists
	// usages of, by the caret's line. The frame is what the card makes of a Go
	// symbol used across the adapters.
	state.OpenFileForRender("internal/agentadapters/adapter.go")
	// The file's editor exists once a frame has built it, and the caret can
	// only move in one, so a frame is spent before the card opens.
	_ = ui.Render(state.View, 1280, 820, 2)
	time.Sleep(400 * time.Millisecond)
	state.ShowUsagesForRender("watchList", []app.UsageForRender{
		{Path: "internal/agentadapters/adapter.go", Line: 130},
		{Path: "internal/agentadapters/codex.go", Line: 83},
		{Path: "internal/agentadapters/opencode.go", Line: 100},
		{Path: "internal/agentadapters/pi.go", Line: 27},
		{Path: "internal/agentadapters/registry.go", Line: 136},
		{Path: "internal/agentadapters/claude.go", Line: 90},
	})
	// The caret the popup opens by is revealed a frame later, so the frame
	// that follows the move is spent before the one written.
	_ = ui.Render(state.View, 1280, 820, 2)
	time.Sleep(300 * time.Millisecond)
	write("/tmp/codebay-go-usages.png", ui.Render(state.View, 1280, 820, 2))
	state.ForceDarkForRender()
	time.Sleep(300 * time.Millisecond)
	write("/tmp/codebay-go-usages-dark.png", ui.Render(state.View, 1280, 820, 2))
	state.ForceLightForRender()
	state.CloseUsagesForRender()
	// Git blame: the last commit of every line, in a column left of the
	// numbers, and the card a press on a line number opens.
	state.OpenFileForRender("internal/agentadapters/adapter.go")
	_ = ui.Render(state.View, 1280, 820, 2)
	if state.ShowBlameForRender() {
		time.Sleep(300 * time.Millisecond)
		write("/tmp/codebay-go-blame.png", ui.Render(state.View, 1280, 820, 2))
		state.ForceDarkForRender()
		time.Sleep(200 * time.Millisecond)
		write("/tmp/codebay-go-blame-dark.png", ui.Render(state.View, 1280, 820, 2))
		state.ForceLightForRender()
		if state.OpenGutterMenuForRender(130) {
			// The card hangs off an anchor placed by the frame before it.
			_ = ui.Render(state.View, 1280, 820, 2)
			time.Sleep(200 * time.Millisecond)
			write("/tmp/codebay-go-gutter-menu.png", ui.Render(state.View, 1280, 820, 2))
			state.CloseGutterMenuForRender()
		}
		state.HideBlameForRender()
	}
	// A footer folder as a card: folders first, then the files, the way the
	// breadcrumb opens them.
	if state.OpenFolderCardForRender("internal/agentadapters") {
		_ = ui.Render(state.View, 1280, 820, 2)
		time.Sleep(200 * time.Millisecond)
		write("/tmp/codebay-go-folder-card.png", ui.Render(state.View, 1280, 820, 2))
		state.CloseFolderPanelForRender()
	}
	// The project tree keeps a folder's folders as rows of their own, so
	// opening internal shows the folders inside it rather than its whole
	// subtree as one flat list of files.
	state.ExpandTreeFolderForRender("internal")
	state.ExpandTreeFolderForRender("internal/app")
	time.Sleep(300 * time.Millisecond)
	write("/tmp/codebay-go-file-tree.png", ui.Render(state.View, 1280, 820, 2))
	// A footer card can walk into a folder the open file's own path never
	// reaches; it keeps its place instead of vanishing.
	if state.OpenFolderCardForRender("internal/lsp") {
		_ = ui.Render(state.View, 1280, 820, 2)
		time.Sleep(200 * time.Millisecond)
		write("/tmp/codebay-go-folder-card-away.png", ui.Render(state.View, 1280, 820, 2))
		state.CloseFolderPanelForRender()
	}
	// The reader's open files, which wear the session tab's pill over the page.
	state.OpenFileForRender("internal/agentadapters/adapter.go")
	state.OpenFileForRender("CLAUDE.md")
	state.OpenFileForRender("AGENTS.md")
	time.Sleep(400 * time.Millisecond)
	write("/tmp/codebay-go-reader-tabs.png", ui.Render(state.View, 1280, 820, 2))
	state.ForceDarkForRender()
	time.Sleep(200 * time.Millisecond)
	write("/tmp/codebay-go-reader-tabs-dark.png", ui.Render(state.View, 1280, 820, 2))
	state.ForceLightForRender()
	// More files than the strip holds: the one just chosen stays on screen.
	for _, f := range []string{
		"internal/app/agent_guides.go",
		"internal/app/agent_picker_hover_test.go",
		"internal/app/attention_notify_test.go",
		"internal/app/branches_cache.go",
		"internal/app/reader_tabs.go",
		"internal/app/settings_state.go",
		"internal/app/preview.go",
		"internal/app/dock.go",
		"internal/app/app.go",
		"internal/app/lsp.go",
	} {
		state.OpenFileForRender(f)
	}
	time.Sleep(500 * time.Millisecond)
	write("/tmp/codebay-go-reader-tab-scroll.png", ui.Render(state.View, 1280, 820, 2))
	// The blank page an editor keeps after its last tab closes.
	state.CloseLastReaderTabForRender()
	time.Sleep(300 * time.Millisecond)
	write("/tmp/codebay-go-reader-empty.png", ui.Render(state.View, 1280, 820, 2))
	state.CloseReaderTabsForRender()
	// A name marked with Cmd, as the pointer would: link color and a hairline.
	state.OpenFileForRender("internal/agentadapters/adapter.go")
	_ = ui.Render(state.View, 1280, 820, 2)
	state.MarkReaderLinkForRender("agentadapters")
	time.Sleep(300 * time.Millisecond)
	write("/tmp/codebay-go-link.png", ui.Render(state.View, 1280, 820, 2))
	state.CloseReaderTabsForRender()
	state.OpenFirstFileForRender()
	// The code workspace: project files on the left, the file in the middle,
	// the shell in the dock.
	state.SetModeForRender(1)
	time.Sleep(600 * time.Millisecond)
	write("/tmp/codebay-go-mode-code.png", ui.Render(state.View, 1280, 820, 2))
	if state.OpenFirstDiffForRender() {
		time.Sleep(900 * time.Millisecond)
		write("/tmp/codebay-go-diff.png", ui.Render(state.View, 1280, 820, 2))
	}
	// The Git workspace: changes on the left with the commit form at its foot,
	// the log beside them, the patch in the wide pane, branches in the dock.
	state.SetModeForRender(2)
	time.Sleep(1800 * time.Millisecond)
	write("/tmp/codebay-go-git.png", ui.Render(state.View, 1280, 820, 2))
	state.SetGitPaneForRender(1)
	time.Sleep(1500 * time.Millisecond)
	write("/tmp/codebay-go-git-history.png", ui.Render(state.View, 1280, 820, 2))
	state.SetGitPaneForRender(2)
	// The branch page starts its read on its first frame; draw one before the
	// sleep so the screenshot shows the loaded graph.
	_ = ui.Render(state.View, 1280, 820, 2)
	time.Sleep(2500 * time.Millisecond)
	write("/tmp/codebay-go-git-branches.png", ui.Render(state.View, 1280, 820, 2))
	state.SetGitPaneForRender(0)
	state.SetModeForRender(0)
	state.SetDockFaceForRender(0)
	state.OpenBranchesForRender()
	time.Sleep(600 * time.Millisecond)
	write("/tmp/codebay-go-branches.png", ui.Render(state.View, 1280, 820, 2))
	state.CloseBranchesForRender()
	state.SetDockFaceForRender(0)
	state.OpenPaletteForRender()
	time.Sleep(700 * time.Millisecond)
	write("/tmp/codebay-go-palette.png", ui.Render(state.View, 1280, 820, 2))
	// The dock's grouped worktrees, on a project that has a group.
	if state.SelectProjectForRender("keban") {
		state.ClosePaletteForRender()
		state.SetDockFaceForRender(0)
		time.Sleep(2500 * time.Millisecond)
		write("/tmp/codebay-go-groups.png", ui.Render(state.View, 1280, 820, 2))
		if state.OpenWorktreeGroupForRender() {
			time.Sleep(200 * time.Millisecond)
			write("/tmp/codebay-go-worktree-group.png", ui.Render(state.View, 1280, 820, 2))
			state.CloseWorktreeGroupForRender()
		}
	}
	state.ForceDarkForRender()
	time.Sleep(400 * time.Millisecond)
	write("/tmp/codebay-go-dark.png", ui.Render(state.View, 1280, 820, 2))
	state.ClosePaletteForRender()
	state.ForceLightForRender()
	// The workbench frame comes last: it switches to the Git workspace and
	// leaves the harness there, so the frames above keep the mode they set.
	state.CloseReadingForRender()
	state.OpenWorkbenchForRender()
	time.Sleep(2500 * time.Millisecond)
	write("/tmp/codebay-go-workbench.png", ui.Render(state.View, 1280, 820, 2))
	// The settings window is its own surface, so its pages are rendered from its
	// own content rather than from the main window: the window is never shown in
	// the headless harness.
	state.OpenSettingsPageByKeyForRender("agents")
	time.Sleep(500 * time.Millisecond)
	write("/tmp/codebay-go-agents.png", settingsFrame(state))
	// The DSH agent's own page: the only one whose sessions have an embedded
	// view, so the only one that carries that switch.
	state.OpenAgentDetailForRender("deepSeek")
	time.Sleep(300 * time.Millisecond)
	write("/tmp/codebay-go-agent-deepseek.png", settingsFrame(state))
	state.CloseAgentDetailForRender()
	state.OpenSettingsPageByKeyForRender("terminal")
	time.Sleep(300 * time.Millisecond)
	write("/tmp/codebay-go-terminal-settings.png", settingsFrame(state))
	state.OpenSettingsPageByKeyForRender("editor")
	time.Sleep(300 * time.Millisecond)
	write("/tmp/codebay-go-editor-settings.png", settingsFrame(state))
	state.OpenSettingsPageByKeyForRender("lsp")
	time.Sleep(300 * time.Millisecond)
	write("/tmp/codebay-go-lsp-settings.png", settingsFrame(state))
	state.OpenLSPServerEditorForRender()
	time.Sleep(300 * time.Millisecond)
	write("/tmp/codebay-go-lsp-custom.png", settingsFrame(state))
	state.OpenLSPLanguageEditorForRender("typescript")
	time.Sleep(300 * time.Millisecond)
	write("/tmp/codebay-go-lsp-language.png", settingsFrame(state))
	state.OpenSettingsPageByKeyForRender("ai")
	time.Sleep(300 * time.Millisecond)
	write("/tmp/codebay-go-ai-settings.png", settingsFrame(state))
	state.OpenSettingsPageByKeyForRender("general")
	time.Sleep(300 * time.Millisecond)
	write("/tmp/codebay-go-settings.png", settingsFrame(state))
	state.OpenSettingsPageByKeyForRender("projects")
	time.Sleep(300 * time.Millisecond)
	write("/tmp/codebay-go-projects-settings.png", settingsFrame(state))
	// A directory that holds several projects has one server each: the card the
	// footer chip opens lists them with the project they serve.
	state.CloseSettingsForRender()
	state.OpenFileForRender("internal/app/lsp_servers.go")
	_ = ui.Render(state.View, 1280, 820, 2)
	time.Sleep(1500 * time.Millisecond)
	if state.ShowLSPServersForRender(
		"/Users/wu/VibeCodeProjects/base",
		"/Users/wu/VibeCodeProjects/zhike",
		"/Users/wu/VibeCodeProjects/keban-pro",
	) {
		// The chip that carries the card is built with the frame after it.
		_ = ui.Render(state.View, 1280, 820, 2)
		time.Sleep(300 * time.Millisecond)
		write("/tmp/codebay-go-lsp-servers.png", ui.Render(state.View, 1280, 820, 2))
		state.ForceDarkForRender()
		time.Sleep(200 * time.Millisecond)
		write("/tmp/codebay-go-lsp-servers-dark.png", ui.Render(state.View, 1280, 820, 2))
		state.ForceLightForRender()
		state.CloseLSPServersForRender()
	}
	state.CloseReaderTabsForRender()
	floatingFrames(state)
	quitFrames(state)
	// The same screens in English, which is how the translation is checked.
	state.CloseSettingsForRender()
	state.ForceLanguageForRender("en")
	time.Sleep(300 * time.Millisecond)
	write("/tmp/codebay-go-en.png", ui.Render(state.View, 1280, 820, 2))
	state.OpenSettingsPageByKeyForRender("general")
	time.Sleep(300 * time.Millisecond)
	write("/tmp/codebay-go-en-settings.png", settingsFrame(state))
	state.OpenSettingsPageByKeyForRender("editor")
	time.Sleep(300 * time.Millisecond)
	write("/tmp/codebay-go-en-editor-settings.png", settingsFrame(state))
	state.OpenSettingsPageByKeyForRender("lsp")
	time.Sleep(300 * time.Millisecond)
	write("/tmp/codebay-go-en-lsp-settings.png", settingsFrame(state))
	state.OpenSettingsPageByKeyForRender("ai")
	time.Sleep(300 * time.Millisecond)
	write("/tmp/codebay-go-en-ai-settings.png", settingsFrame(state))
	// The quit confirmation in English, where its sentence is longer: the card
	// has to hold it.
	quitWidth, quitHeight := app.QuitDialogSizeForRender()
	enQuit := quitFrame(state.QuitDialogForRender(1, true, false), ui.RGB(0xEC, 0xEC, 0xEE))
	write("/tmp/codebay-go-en-quit-dialog.png", ui.Render(enQuit, quitWidth, quitHeight, 2))
}

// sampleHover is what a Go language server answers for a type: the
// declaration, its documentation, more declarations, and the link the
// server adds to the package's page.
const sampleHover = "```go\ntype AgentKind string\n```\n\n" +
	"AgentKind is the kind of coding agent a session runs.\n\n" +
	"```go\nconst (\n\tAgentKindClaude AgentKind = \"claude\"\n\tAgentKindCodex  AgentKind = \"codex\"\n)\n```\n\n" +
	"---\n\n" +
	"[`agentsession.AgentKind` on pkg.go.dev](https://pkg.go.dev/github.com/codebay-labs/codebay-go/internal/agentsession#AgentKind)\n"

// sampleLongHover is what a Go language server answers for a standard
// library type: a comment far longer than the card can show at once, which
// scrolls in it.
var sampleLongHover = "```go\ntype Context interface { ... }\n```\n\n" +
	strings.Repeat("A Context carries a deadline, a cancellation signal, and other values\n"+
		"across API boundaries. Context's methods may be called by multiple\n"+
		"goroutines simultaneously.\n\n"+
		"Do not pass a nil Context, even if a function permits it: pass\n"+
		"context.TODO if you are unsure about which Context to use. Do not store\n"+
		"Contexts inside a struct type; pass one explicitly instead.\n\n", 6) +
	"```go\nfunc Background() Context\nfunc TODO() Context\nfunc WithCancel(parent Context) (ctx Context, cancel CancelFunc)\nfunc WithDeadline(parent Context, d time.Time) (Context, CancelFunc)\n```\n\n" +
	"---\n\n" +
	"[context.Context on pkg.go.dev](https://pkg.go.dev/context#Context)\n"

// quitFrames writes the quit confirmation, light and dark: the card the design
// draws, the session that runs beside it, and the answers. The window is
// transparent, so the stills put a desk behind it: without one the PNG would be
// a floating card on nothing.
func quitFrames(state *app.App) {
	width, height := app.QuitDialogSizeForRender()
	light := quitFrame(state.QuitDialogForRender(1, true, false), ui.RGB(0xEC, 0xEC, 0xEE))
	write("/tmp/codebay-go-quit-dialog.png", ui.Render(light, width, height, 2))
	dark := quitFrame(state.QuitDialogDarkForRender(state.QuitDialogForRender(1, true, false)), ui.RGB(0x1B, 0x1B, 0x1D))
	write("/tmp/codebay-go-quit-dialog-dark.png", ui.Render(dark, width, height, 2))
}

// quitFrame is the confirmation over a desk colour, as its transparent window
// shows the desktop behind it.
func quitFrame(view func(c *ui.Context), back ui.Color) func(c *ui.Context) {
	return func(c *ui.Context) {
		ui.Box(c).Fill().Background(back).Children(func() {
			view(c)
		})
	}
}

// settingsFrame renders the settings window's content at the window's own size:
// it is a separate surface the headless harness never shows.
func settingsFrame(state *app.App) *image.RGBA {
	return ui.Render(state.SettingsViewForRender(), 720, 640, 2)
}

// floatingFrames writes the Agent window's three states, in both appearances:
// the card as it opens, the capsule as it snaps, and the capsule as it waits
// for an answer.
func floatingFrames(state *app.App) {
	tabs := state.FloatingTabsForRender()
	if len(tabs) == 0 {
		log.Println("render: no sessions to show in the agent window")
		return
	}
	width, height := app.FloatingSizeForRender()
	write("/tmp/codebay-go-floating.png", ui.Render(state.FloatingForRender("expanded", tabs), width, height, 2))
	write("/tmp/codebay-go-floating-dark.png", ui.Render(state.FloatingDarkForRender(state.FloatingForRender("expanded", tabs)), width, height, 2))

	capsuleWidth := app.FloatingCapsuleWidthForRender()
	capsuleHeight := app.FloatingCapsuleHeightForRender()
	write("/tmp/codebay-go-floating-capsule.png", ui.Render(state.FloatingForRender("collapsed", tabs), capsuleWidth, capsuleHeight, 2))
	write("/tmp/codebay-go-floating-capsule-dark.png", ui.Render(state.FloatingDarkForRender(state.FloatingForRender("collapsed", tabs)), capsuleWidth, capsuleHeight, 2))
}

func write(path string, img interface{ Bounds() image.Rectangle }) {
	f, err := os.Create(path)
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img.(*image.RGBA)); err != nil {
		log.Fatal(err)
	}
}
