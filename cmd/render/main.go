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
	if !state.ExpandForRender("CodeBay") {
		log.Println("render: no project named CodeBay here; the window will be empty")
	}
	time.Sleep(4 * time.Second)
	state.Reload()

	write("/tmp/codebay-go-empty.png", ui.Render(state.View, 1280, 820, 2))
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
	}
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
	state.OpenSettingsPageForRender(1)
	time.Sleep(500 * time.Millisecond)
	write("/tmp/codebay-go-agents.png", ui.Render(state.View, 1280, 820, 2))
	state.OpenSettingsForRender()
	time.Sleep(700 * time.Millisecond)
	write("/tmp/codebay-go-settings.png", ui.Render(state.View, 1280, 820, 2))
	floatingFrames(state)
	// The same screens in English, which is how the translation is checked.
	state.CloseSettingsForRender()
	state.ForceLanguageForRender("en")
	time.Sleep(300 * time.Millisecond)
	write("/tmp/codebay-go-en.png", ui.Render(state.View, 1280, 820, 2))
	state.OpenSettingsForRender()
	time.Sleep(500 * time.Millisecond)
	write("/tmp/codebay-go-en-settings.png", ui.Render(state.View, 1280, 820, 2))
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

	capsuleWidth := app.FloatingCapsuleWidthForRender(tabs[0])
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
