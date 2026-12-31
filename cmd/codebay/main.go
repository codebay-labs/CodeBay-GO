package main

import (
	"log"
	"os"
	"strings"

	"github.com/egoist/mygo"
	_ "github.com/egoist/mygo/locales/zh-Hans"
	"github.com/egoist/mygo/plugins/updater"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/app"
	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/contextengine"
	"github.com/codebay-labs/codebay-go/internal/daemoncmd"
	"github.com/codebay-labs/codebay-go/internal/giteditor"
	"github.com/codebay-labs/codebay-go/internal/hostrouter"
	"github.com/codebay-labs/codebay-go/internal/lock"
	"github.com/codebay-labs/codebay-go/internal/paths"
	"github.com/codebay-labs/codebay-go/internal/shellenv"
)

// daemonRequested honours the flag only in first position, so a file name or an
// argument the OS injects can never turn a window into the daemon.
func daemonRequested(args []string) bool {
	return len(args) > 0 && args[0] == "--daemon"
}

// daemonSocketArg reads --socket <path> after --daemon; empty serves the
// default socket.
func daemonSocketArg(args []string) string {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "--socket" {
			return args[i+1]
		}
	}
	return ""
}

func main() {
	if len(os.Args) == 3 && os.Args[1] == "--context-mcp" {
		contextengine.ServeMCP(os.Args[2], os.Stdin, os.Stdout)
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "--channel-mcp" {
		channelmcp.Serve(os.Args[2], os.Stdin, os.Stdout)
		return
	}
	// ssh askpass: ssh execs this binary with no tty to read one password.
	// Branch before any window, lock or platform setup.
	if sock := os.Getenv("CODEBAY_SSH_ASKPASS_SOCK"); sock != "" {
		hostrouter.RunAskpass(sock)
		return
	}

	// git runs this binary as its editor during an interactive rebase. That is
	// a short-lived helper with no window, so it branches before the lock.
	if len(os.Args) > 1 && strings.HasPrefix(os.Args[1], "--git-") {
		os.Exit(giteditor.Run(os.Args[1:], os.Environ()))
	}

	// stdio proxy: an SSH exec channel speaks the daemon's frames directly,
	// for tunnels that forward exec but not ports.
	if len(os.Args) > 1 && os.Args[1] == "--daemon-stdio" {
		daemoncmd.RunStdio(daemonSocketArg(os.Args[1:]), os.Stdin, os.Stdout)
		return
	}
	// exec exchange: request in argv, answer on stdout, for bridges that
	// corrupt stdin.
	if len(os.Args) > 3 && os.Args[1] == "--daemon-exec" {
		daemoncmd.RunExec(daemonSocketArg(os.Args[1:]), os.Args[2], os.Args[3])
		return
	}

	// The daemon is this binary in a process of its own: branch before any
	// window lock, state or platform setup exists.
	if daemonRequested(os.Args[1:]) {
		daemoncmd.RunLocal(daemonSocketArg(os.Args[1:]))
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
