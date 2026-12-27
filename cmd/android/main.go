// Command android is the CodeBay group-chat client for Android phones.
// It talks to the desktop chatbridge only over a Tailscale address, using
// the fixed /v1 JSON contract and an in-memory bearer token.
package main

import (
	"log"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func main() {
	mygo.App.SetLanguages("zh-Hans", "en")
	a := NewApp(Options{})
	mygo.App.WhenReady(func() {
		win := mygo.NewWindow(mygo.WindowOptions{
			Title:   "CodeBay Chat",
			Hidden:  true,
			Content: ui.View(a.View),
		})
		a.SetWindow(win)
		// Polling stops in the background, the camera is released, and polling
		// resumes with a catch-up fetch when the app returns to the foreground.
		mygo.Power.OnSuspend(func() { a.PostSuspend() })
		mygo.Power.OnResume(func() { a.PostResume() })
		mygo.App.OnActivate(func(visible bool) {
			if visible {
				a.PostResume()
			} else {
				a.PostSuspend()
			}
		})
		win.Show()
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
