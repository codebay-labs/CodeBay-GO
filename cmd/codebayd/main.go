// Command codebayd is the daemon half alone: no window, no editor, no language
// servers. It is what ships to a remote server, so the package stays small.
package main

import (
	"fmt"
	"os"

	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/contextengine"
	"github.com/codebay-labs/codebay-go/internal/daemoncmd"
	"github.com/codebay-labs/codebay-go/internal/hostrouter"
	"github.com/codebay-labs/codebay-go/internal/vfsagent"
)

func main() {
	// ssh askpass: ssh execs this binary with no tty to read one password.
	// Branch before argument dispatch so remote hosts need no window binary.
	if sock := os.Getenv("CODEBAY_SSH_ASKPASS_SOCK"); sock != "" {
		hostrouter.RunAskpass(sock)
		return
	}
	if len(os.Args) == 4 && os.Args[1] == "--vfs-agent" {
		if err := vfsagent.Run(os.Args[2], os.Args[3]); err != nil {
			fmt.Fprintln(os.Stderr, "cbvfsagent:", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "--context-mcp" {
		contextengine.ServeMCP(os.Args[2], os.Stdin, os.Stdout)
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "--channel-mcp" {
		channelmcp.Serve(os.Args[2], os.Stdin, os.Stdout)
		return
	}
	args := os.Args[1:]
	socket := ""
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "--socket" {
			socket = args[i+1]
		}
	}
	if len(args) > 0 && args[0] == "--daemon" {
		args = args[1:]
	}
	switch {
	case len(args) > 0 && args[0] == "--daemon-stdio":
		daemoncmd.RunStdio(socket, os.Stdin, os.Stdout)
	case len(args) > 2 && args[0] == "--daemon-exec":
		daemoncmd.RunExec(socket, args[1], args[2])
	default:
		daemoncmd.Run(socket)
	}
}
