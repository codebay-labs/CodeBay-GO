package main

import (
	"flag"
	"image"
	"image/png"
	"log"
	"os"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/app"
	"github.com/codebay-labs/codebay-go/internal/localdaemon"
)

// only names the frames to write (the stem of /tmp/codebay-go-<name>.png);
// empty writes all. Skipped frames cost no sleep, no raster, no disk: the
// full suite is 50+ frames and saturating a laptop with concurrent runs once
// froze the whole desktop (2026-12-07), so routine checks name a few frames.
var only = flag.String("only", "", "comma-separated frame names to render (default: all)")

var onlySet map[string]bool

func want(name string) bool {
	return len(onlySet) == 0 || onlySet[name]
}

// shot sleeps for the scene's async reads, rasters and writes one frame, or
// nothing at all when the frame is not selected.
func shot(name string, wait time.Duration, img func() *image.RGBA) {
	if !want(name) {
		return
	}
	time.Sleep(wait)
	write("/tmp/codebay-go-"+name+".png", img())
}

func main() {
	flag.Parse()
	if *only != "" {
		onlySet = map[string]bool{}
		for _, name := range strings.Split(*only, ",") {
			onlySet[strings.TrimSpace(name)] = true
		}
	}
	state := app.New()
	daemon := localdaemon.New()
	defer daemon.Close()
	state.SetLocalRPC(daemon.Call)
	state.Reload()

	// Give the dock's async reads a moment so the first frame is not "读取中".
	if !state.ExpandForRender("CodeBay-GO") && !state.ExpandForRender("CopyGlass") {
		log.Println("render: no CodeBay-GO or CopyGlass project here; the window will be empty")
	}
	time.Sleep(4 * time.Second)
	state.Reload()

	write("/tmp/codebay-go-empty.png", ui.Render(state.View, 1280, 820, 2))
	if want("editor-welcome") {
		state.SetModeForRender(1)
		shot("editor-welcome", 0, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
		state.SetModeForRender(0)
	}
	if want("editor-composer") || want("editor-picker") {
		state.SetModeForRender(1)
		restore := state.EditorComposerForRender()
		shot("editor-composer", 0, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
		state.OpenCascaderForRender(true)
		shot("editor-picker", 0, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
		restore()
		state.SetModeForRender(0)
	}
	if want("projects") {
		state.SetModeForRender(4)
		shot("projects", 0, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
		state.SetModeForRender(0)
	}
	// The rail's lease hint: two conversations marked as written by another DSH
	// process, which is what the sweep publishes in the running app.
	if state.MarkLeasesForRender(2) > 0 {
		shot("rail-inuse", 300*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
	}
	state.ClearLeasesForRender()
	state.SeedAttachmentsForRender("/tmp/codebay-demo/README.md", "/tmp/libghostty-vt.dylib")
	shot("attachments", 200*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
	state.ClearAttachmentsForRender()

	state.ShowMentionForRender(true)
	shot("mention", 600*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
	state.ShowMentionForRender(false)

	state.OpenAgentForRender("/tmp")
	shot("agent", 400*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
	state.ForceDarkForRender()
	shot("agent-dark", 200*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
	state.ForceLightForRender()
	if want("agent-queue") {
		state.ConfigureAgentQueueForRender()
		shot("agent-queue", 200*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
	}
	if want("agent-split") {
		state.ConfigureAgentSplitForRender()
		shot("agent-split", 200*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
	}

	state.OpenCascaderForRender(true)
	shot("models", 200*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
	state.OpenCascaderForRender(false)

	state.OpenShellForRender("/tmp")
	shot("tab", 600*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
	state.ForceDarkForRender()
	shot("tab-dark", 200*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
	state.ForceLightForRender()

	state.OpenFileForRender("logo.png")
	shot("image", 700*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
	state.OpenFindForRender("line")
	shot("find", 400*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
	if state.OpenFirstFileForRender() {
		shot("preview", 900*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
		// The same note as source, at the reader's default typography, then with
		// the font size and line spacing turned up: the two frames are what the
		// editor settings page changes.
		state.ShowReaderSourceForRender()
		shot("preview-source", 200*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
		state.SetEditorSettingsForRender(map[string]any{"fontSize": 16.0, "lineHeight": 1.8})
		shot("preview-large", 300*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
		// Back to the settings.json defaults and the note's page for the frames
		// that follow.
		state.SetEditorSettingsForRender(map[string]any{"fontSize": 13.0, "lineHeight": 1.5})
		state.OpenFirstFileForRender()
		time.Sleep(200 * time.Millisecond)
	}
	state.OpenDiffForRender("internal/app/dock.go")
	shot("history", 1200*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
	state.OpenCommitForRender()
	shot("commit", 1200*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
	state.OpenBranchForRender("main")
	shot("branch", 1200*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
	// The missing-server consent card, over the file it would fix.
	state.OpenLSPInstallForRender()
	shot("lsp-install", 200*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
	state.CloseLSPInstallForRender()
	// The dialog when the server has no unattended installer: it explains and
	// copies the instructions instead of running anything.
	state.OpenLSPManualInstallForRender()
	shot("lsp-manual", 200*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
	state.CloseLSPInstallForRender()
	// A Go file in the editor: the strip under the text is where the language
	// and the server's state now live.
	state.OpenFileForRender("internal/lsp/position.go")
	shot("editor-status", 900*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
	// The Quick Documentation card: the server answers in Markdown, and the
	// frame is what the card makes of it.
	state.ShowHoverForRender(sampleHover)
	shot("hover", 300*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
	state.ForceDarkForRender()
	shot("hover-dark", 300*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
	state.ForceLightForRender()
	// A hover longer than the window scrolls in the card, with its scroll
	// bar, rather than running off the window.
	state.ShowHoverForRender(sampleLongHover)
	shot("hover-long", 300*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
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
	shot("usages", 300*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
	state.ForceDarkForRender()
	shot("usages-dark", 300*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
	state.ForceLightForRender()
	state.CloseUsagesForRender()
	// Git blame: the last commit of every line, in a column left of the
	// numbers, and the card a press on a line number opens.
	state.OpenFileForRender("internal/agentadapters/adapter.go")
	_ = ui.Render(state.View, 1280, 820, 2)
	if state.ShowBlameForRender() {
		shot("blame", 300*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
		state.ForceDarkForRender()
		shot("blame-dark", 200*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
		state.ForceLightForRender()
		if state.OpenGutterMenuForRender(130) {
			// The card hangs off an anchor placed by the frame before it.
			_ = ui.Render(state.View, 1280, 820, 2)
			shot("gutter-menu", 200*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
			state.CloseGutterMenuForRender()
		}
		state.HideBlameForRender()
	}
	// A footer folder as a card: folders first, then the files, the way the
	// breadcrumb opens them.
	if state.OpenFolderCardForRender("internal/agentadapters") {
		_ = ui.Render(state.View, 1280, 820, 2)
		shot("folder-card", 200*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
		state.CloseFolderPanelForRender()
	}
	// The project tree keeps a folder's folders as rows of their own, so
	// opening internal shows the folders inside it rather than its whole
	// subtree as one flat list of files.
	state.ExpandTreeFolderForRender("internal")
	state.ExpandTreeFolderForRender("internal/app")
	shot("file-tree", 300*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
	// A footer card can walk into a folder the open file's own path never
	// reaches; it keeps its place instead of vanishing.
	if state.OpenFolderCardForRender("internal/lsp") {
		_ = ui.Render(state.View, 1280, 820, 2)
		shot("folder-card-away", 200*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
		state.CloseFolderPanelForRender()
	}
	// The reader's open files, which wear the session tab's pill over the page.
	state.OpenFileForRender("internal/agentadapters/adapter.go")
	state.OpenFileForRender("CLAUDE.md")
	state.OpenFileForRender("AGENTS.md")
	shot("reader-tabs", 400*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
	state.ForceDarkForRender()
	shot("reader-tabs-dark", 200*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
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
	shot("reader-tab-scroll", 500*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
	// The blank page an editor keeps after its last tab closes.
	state.CloseLastReaderTabForRender()
	shot("reader-empty", 300*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
	state.CloseReaderTabsForRender()
	// A name marked with Cmd, as the pointer would: link color and a hairline.
	state.OpenFileForRender("internal/agentadapters/adapter.go")
	_ = ui.Render(state.View, 1280, 820, 2)
	state.CloseReaderTabsForRender()
	state.OpenFirstFileForRender()
	// The code workspace: project files on the left, the file in the middle,
	// the Agent in the dock.
	state.SetModeForRender(1)
	shot("mode-code", 600*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
	if state.OpenFirstDiffForRender() {
		shot("diff", 900*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
	}
	// The Git workspace: changes on the left with the commit form at its foot,
	// the log beside them, the patch in the wide pane, branches in the dock.
	state.SetModeForRender(2)
	shot("git", 1800*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
	state.SetGitPaneForRender(1)
	shot("git-history", 1500*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
	state.SetGitPaneForRender(2)
	// The branch page starts its read on its first frame; draw one before the
	// sleep so the screenshot shows the loaded graph.
	_ = ui.Render(state.View, 1280, 820, 2)
	shot("git-branches", 2500*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
	state.SetGitPaneForRender(0)
	state.SetModeForRender(0)
	state.SetDockFaceForRender(0)
	state.OpenBranchesForRender()
	shot("branches", 600*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
	state.CloseBranchesForRender()
	state.SetDockFaceForRender(0)
	state.OpenPaletteForRender()
	shot("palette", 700*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
	// The dock's grouped worktrees, on a project that has a group.
	if state.SelectProjectForRender("demo-workspace") {
		state.ClosePaletteForRender()
		state.SetDockFaceForRender(0)
		shot("groups", 2500*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
		if state.OpenWorktreeGroupForRender() {
			shot("worktree-group", 200*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
			state.CloseWorktreeGroupForRender()
		}
	}
	state.ForceDarkForRender()
	shot("dark", 400*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
	state.ClosePaletteForRender()
	state.ForceLightForRender()
	// The workbench frame comes last: it switches to the Git workspace and
	// leaves the harness there, so the frames above keep the mode they set.
	state.CloseReadingForRender()
	state.OpenWorkbenchForRender()
	shot("workbench", 2500*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
	// The settings window is its own surface, so its pages are rendered from its
	// own content rather than from the main window: the window is never shown in
	// the headless harness.
	state.OpenSettingsPageByKeyForRender("agents")
	shot("agents", 500*time.Millisecond, func() *image.RGBA { return settingsFrame(state) })
	// The DSH agent's own page: the only one whose sessions have an embedded
	// view, so the only one that carries that switch.
	state.OpenAgentDetailForRender("deepSeek")
	shot("agent-deepseek", 300*time.Millisecond, func() *image.RGBA { return settingsFrame(state) })
	state.CloseAgentDetailForRender()
	state.OpenSettingsPageByKeyForRender("terminal")
	shot("terminal-settings", 300*time.Millisecond, func() *image.RGBA { return settingsFrame(state) })
	state.OpenSettingsPageByKeyForRender("editor")
	shot("editor-settings", 300*time.Millisecond, func() *image.RGBA { return settingsFrame(state) })
	state.OpenSettingsPageByKeyForRender("lsp")
	shot("lsp-settings", 300*time.Millisecond, func() *image.RGBA { return settingsFrame(state) })
	state.OpenLSPServerEditorForRender()
	shot("lsp-custom", 300*time.Millisecond, func() *image.RGBA { return settingsFrame(state) })
	state.OpenLSPLanguageEditorForRender("typescript")
	shot("lsp-language", 300*time.Millisecond, func() *image.RGBA { return settingsFrame(state) })
	state.OpenSettingsPageByKeyForRender("ai")
	shot("ai-settings", 300*time.Millisecond, func() *image.RGBA { return settingsFrame(state) })
	state.OpenSettingsPageByKeyForRender("general")
	shot("settings", 300*time.Millisecond, func() *image.RGBA { return settingsFrame(state) })
	state.OpenSettingsPageByKeyForRender("projects")
	shot("projects-settings", 300*time.Millisecond, func() *image.RGBA { return settingsFrame(state) })
	// A directory that holds several projects has one server each: the card the
	// footer chip opens lists them with the project they serve.
	state.CloseSettingsForRender()
	state.OpenFileForRender("internal/app/lsp_servers.go")
	_ = ui.Render(state.View, 1280, 820, 2)
	time.Sleep(1500 * time.Millisecond)
	if state.ShowLSPServersForRender(
		"/tmp/codebay-demo/api",
		"/tmp/codebay-demo/web",
		"/tmp/codebay-demo/worker",
	) {
		// The chip that carries the card is built with the frame after it.
		_ = ui.Render(state.View, 1280, 820, 2)
		shot("lsp-servers", 300*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
		state.ForceDarkForRender()
		shot("lsp-servers-dark", 200*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
		state.ForceLightForRender()
		state.CloseLSPServersForRender()
	}
	state.CloseReaderTabsForRender()
	quitFrames(state)
	// The same screens in English, which is how the translation is checked.
	state.CloseSettingsForRender()
	state.ForceLanguageForRender("en")
	shot("en", 300*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
	state.OpenSettingsPageByKeyForRender("general")
	shot("en-settings", 300*time.Millisecond, func() *image.RGBA { return settingsFrame(state) })
	state.OpenSettingsPageByKeyForRender("editor")
	shot("en-editor-settings", 300*time.Millisecond, func() *image.RGBA { return settingsFrame(state) })
	state.OpenSettingsPageByKeyForRender("lsp")
	shot("en-lsp-settings", 300*time.Millisecond, func() *image.RGBA { return settingsFrame(state) })
	state.OpenSettingsPageByKeyForRender("ai")
	shot("en-ai-settings", 300*time.Millisecond, func() *image.RGBA { return settingsFrame(state) })
	// The quit confirmation in English, where its sentence is longer: the card
	// has to hold it.
	quitWidth, quitHeight := app.QuitDialogSizeForRender()
	enQuit := quitFrame(state.QuitDialogForRender(1, true, false), s.RGB(0xEC, 0xEC, 0xEE))
	write("/tmp/codebay-go-en-quit-dialog.png", ui.Render(enQuit, quitWidth, quitHeight, 2))

	// ACP session lifecycle states: one frame per status, so the live row, the
	// approval bar, the failure banner and the dormant resume banner can be
	// compared without running an agent.
	state.CloseSettingsForRender()
	state.ClosePaletteForRender()
	for _, status := range []string{
		acpservice.StatusStarting,
		acpservice.StatusRunning,
		acpservice.StatusNeedsInput,
		acpservice.StatusReady,
		acpservice.StatusFailed,
		acpservice.StatusClosed,
		acpservice.StatusDormant,
	} {
		state.ConfigureAgentStateForRender(status)
		name := "acp-" + status
		shot(name, 250*time.Millisecond, func() *image.RGBA { return ui.Render(state.View, 1280, 820, 2) })
	}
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
	light := quitFrame(state.QuitDialogForRender(1, true, false), s.RGB(0xEC, 0xEC, 0xEE))
	write("/tmp/codebay-go-quit-dialog.png", ui.Render(light, width, height, 2))
	dark := quitFrame(state.QuitDialogDarkForRender(state.QuitDialogForRender(1, true, false)), s.RGB(0x1B, 0x1B, 0x1D))
	write("/tmp/codebay-go-quit-dialog-dark.png", ui.Render(dark, width, height, 2))
}

// quitFrame is the confirmation over a desk colour, as its transparent window
// shows the desktop behind it.
func quitFrame(view func(), back s.Color) func() {
	return func() {
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(back)).Children(func() {
			view()
		})
	}
}

// settingsFrame renders the settings window's content at the window's own size:
// it is a separate surface the headless harness never shows.
func settingsFrame(state *app.App) *image.RGBA {
	w, h := state.SettingsWindowSize()
	return ui.Render(state.SettingsViewForRender(), w, h, 2)
}

func write(path string, img interface{ Bounds() image.Rectangle }) {
	name := strings.TrimSuffix(strings.TrimPrefix(path, "/tmp/codebay-go-"), ".png")
	if !want(name) {
		return
	}
	f, err := os.Create(path)
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img.(*image.RGBA)); err != nil {
		log.Fatal(err)
	}
}
