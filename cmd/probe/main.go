package main

import (
	"fmt"
	"image/png"
	"log"
	"os"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/app"
	"github.com/codebay-labs/codebay-go/internal/localdaemon"
)

func main() {
	state := app.New()
	daemon := localdaemon.New()
	defer daemon.Close()
	state.SetLocalRPC(daemon.Call)
	state.Reload()
	if err := state.StartClaudeForProbe("/tmp"); err != nil {
		log.Fatalf("launch: %v", err)
	}
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		ui.Render(state.View, 1280, 820, 1)
		text := state.ActiveTermText()
		if len(strings.TrimSpace(text)) > 0 {
			fmt.Println("FIRST OUTPUT:")
			if len(text) > 700 {
				text = text[:700]
			}
			fmt.Println(text)
			fmt.Println("---")
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	img := ui.Render(state.View, 1280, 820, 2)
	f, err := os.Create("/tmp/codebay-go-claude.png")
	if err == nil {
		png.Encode(f, img)
		f.Close()
	}
}
