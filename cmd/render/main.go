package main

import (
	"image"
	"image/png"
	"log"
	"os"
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

	state.CollapseRailForRender()
	time.Sleep(300 * time.Millisecond)
	write("/tmp/codebay-go-collapsed.png", ui.Render(state.View, 1280, 820, 2))
	state.ExpandRailForRender()

	state.OpenShellForRender("/tmp")
	time.Sleep(600 * time.Millisecond)
	write("/tmp/codebay-go-tab.png", ui.Render(state.View, 1280, 820, 2))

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
	if state.OpenFirstDiffForRender() {
		time.Sleep(900 * time.Millisecond)
		write("/tmp/codebay-go-diff.png", ui.Render(state.View, 1280, 820, 2))
	}
	state.SetDockFaceForRender(2)
	time.Sleep(700 * time.Millisecond)
	write("/tmp/codebay-go-git.png", ui.Render(state.View, 1280, 820, 2))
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
	// The workbench frame comes last: the headless View holds the state lock
	// for the whole frame, and the terminal's callbacks post into that lock.
	// Drawing the workbench after every other main-window frame keeps the
	// harness from deadlocking on the first terminal frame after a search.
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
	state.OpenSettingsPageByKeyForRender("general")
	time.Sleep(300 * time.Millisecond)
	write("/tmp/codebay-go-settings.png", settingsFrame(state))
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
	// The quit confirmation in English, where its sentence is longer: the card
	// has to hold it.
	quitWidth, quitHeight := app.QuitDialogSizeForRender()
	enQuit := quitFrame(state.QuitDialogForRender(1, true, false), ui.RGB(0xEC, 0xEC, 0xEE))
	write("/tmp/codebay-go-en-quit-dialog.png", ui.Render(enQuit, quitWidth, quitHeight, 2))
}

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
