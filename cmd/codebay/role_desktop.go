//go:build !codebay_headless && !codebay_relay

package main

import (
	"log"

	"github.com/egoist/mygo"
	_ "github.com/egoist/mygo/locales/zh-Hans"
	"github.com/egoist/mygo/plugins/updater"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/app"
	"github.com/codebay-labs/codebay-go/internal/lock"
	"github.com/codebay-labs/codebay-go/internal/paths"
	"github.com/codebay-labs/codebay-go/internal/relaycmd"
	"github.com/codebay-labs/codebay-go/internal/shellenv"
)

func runRole(args []string) {
	if dispatch(args, true) {
		return
	}
	// One instance per user: two would write the same JSON and index files.
	instance, err := lock.AcquireNamed(paths.RuntimeDir(), "codebay-go")
	if err != nil {
		mygo.App.SetName(app.Name)
		mygo.App.WhenReady(func() {
			mygo.Dialog.Message(mygo.MessageOptions{
				Type:    mygo.MessageInfo,
				Message: app.Name + " 已经在运行",
				Detail:  "切换回已打开的窗口，或先退出它再启动。",
			})
			mygo.App.Quit()
		})
		if err := mygo.App.Run(); err != nil {
			log.Fatal(err)
		}
		return
	}
	defer instance.Release()
	// A relaunch into an update starts the new instance from OnQuit's wake:
	// give up the lock here, before that spawn, or the new one finds it held
	// and refuses to start. The deferred Release above is then a harmless no-op.
	mygo.App.OnQuit(func() { instance.Release() })

	// A window started from the Dock gets launchd's minimal PATH; sessions must
	// see the commands the user's terminal does.
	shellenv.Apply()

	// Signed self-updates from GitHub releases (see mygo.json "updates"): it
	// checks in the background and draws its window in native UI, no webview.
	mygo.Use(updater.Plugin)

	// The languages the app is written in, its own first. MyGo matches the
	// chosen language against these: without them it knows only English, and
	// the update window stays English however the app's language is set.
	mygo.App.SetLanguages("zh-Hans", "en")

	state := app.New()
	mygo.App.SetName(app.Name)
	mygo.App.WhenReady(func() {
		state.PrepareBrandStartup()
		win := mygo.NewWindow(mygo.WindowOptions{
			Title:                app.Name,
			Width:                1280,
			Height:               820,
			MinWidth:             900,
			MinHeight:            600,
			TitleBarStyle:        mygo.TitleBarHidden,
			TrafficLightPosition: &mygo.Point{X: app.TrafficLightInset, Y: 14},
			TitleBarHeight:       40,
			StateKey:             "main",
			Content:              ui.View(state.View),
			// Until the first frame paints, and while a frame of the other
			// appearance is still up, the window shows the desk of each theme
			// rather than the system's colour flashing through.

		})
		state.AttachWindow(win)
		state.Attach(win)
		state.SetupPlatform()
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

func runRelay(args []string) { relaycmd.Run(args) }
