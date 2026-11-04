package main

import (
	"log"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/app"
)

func main() {
	state := app.New()
	mygo.App.WhenReady(func() {
		win := mygo.NewWindow(mygo.WindowOptions{
			Title:   "CodeBay",
			Width:   1280,
			Height:  820,
			Content: ui.View(state.View),
		})
		state.Attach(win)
		win.OnClosed(func() {
			state.Quit()
		})
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
