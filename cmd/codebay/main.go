package main

import (
	"log"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/app"
	"github.com/codebay-labs/codebay-go/internal/lock"
	"github.com/codebay-labs/codebay-go/internal/paths"
)

func main() {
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

	state := app.New()
	mygo.App.SetName(app.Name)
	mygo.App.WhenReady(func() {
		win := mygo.NewWindow(mygo.WindowOptions{
			Title:                app.Name,
			Width:                1280,
			Height:               820,
			MinWidth:             900,
			MinHeight:            600,
			TitleBarStyle:        mygo.TitleBarHidden,
			TrafficLightPosition: &mygo.Point{X: 21, Y: 21},
			TitleBarHeight:       40,
			StateKey:             "main",
			Content:              ui.View(state.View),
		})
		state.AttachWindow(win)
		state.Attach(win)
		state.SetupPlatform()
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
