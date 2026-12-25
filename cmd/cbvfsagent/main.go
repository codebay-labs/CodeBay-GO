// Command cbvfsagent mounts a Mac share (reached over an ssh -R unix socket
// speaking sftp) as a local FUSE directory. Kept as a thin wrapper; the bundle
// ships the same implementation inside codebay-go --vfs-agent.
package main

import (
	"fmt"
	"os"

	"github.com/codebay-labs/codebay-go/internal/vfsagent"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: cbvfsagent <socket> <mountpoint>")
		os.Exit(2)
	}
	if err := vfsagent.Run(os.Args[1], os.Args[2]); err != nil {
		fmt.Fprintln(os.Stderr, "cbvfsagent:", err)
		os.Exit(1)
	}
}
