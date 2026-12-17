// Command codebayd is the daemon half alone: no window, no editor, no language
// servers. It is what ships to a remote server, so the package stays small.
package main

import (
	"os"

	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/daemoncmd"
)

func main() {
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
