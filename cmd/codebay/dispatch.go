//go:build !codebay_relay

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/cli"
	"github.com/codebay-labs/codebay-go/internal/contextengine"
	"github.com/codebay-labs/codebay-go/internal/daemoncmd"
	"github.com/codebay-labs/codebay-go/internal/giteditor"
	"github.com/codebay-labs/codebay-go/internal/hostrouter"
	"github.com/codebay-labs/codebay-go/internal/vfsagent"
)

// Match only the first argument so native launcher arguments cannot become
// background server commands.
func daemonRequested(args []string) bool {
	return len(args) > 0 && (args[0] == "--daemon" || args[0] == "daemon")
}

func daemonSocketArg(args []string) string {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "--socket" {
			return args[i+1]
		}
	}
	return ""
}

type command struct {
	name string
	args []string
}

func parseCommand(program string, args []string, local bool) command {
	base := strings.TrimSuffix(filepath.Base(program), ".exe")
	if base == "codebayctl" {
		return command{"cli", args}
	}
	if base == "codebay-relay" {
		return command{"relay", args}
	}
	if base == "cbvfsagent" {
		return command{"vfs", args}
	}
	if len(args) == 0 {
		if local {
			return command{"window", nil}
		}
		// Keep historical codebayd no-argument daemon startup.
		return command{"daemon", nil}
	}
	name, rest := args[0], args[1:]
	switch name {
	case "daemon", "--daemon":
		if len(rest) > 0 {
			switch rest[0] {
			case "stdio", "--daemon-stdio":
				return command{"stdio", rest[1:]}
			case "exec", "--daemon-exec":
				return command{"exec", rest[1:]}
			}
		}
		return command{"daemon", rest}
	case "--daemon-stdio":
		return command{"stdio", rest}
	case "--daemon-exec":
		return command{"exec", rest}
	case "--vfs-agent", "vfs-agent":
		return command{"vfs", rest}
	case "--channel-mcp", "channel-mcp":
		return command{"channel-mcp", rest}
	case "--context-mcp", "context-mcp":
		return command{"context-mcp", rest}
	case "relay":
		return command{"relay", rest}
	case "session":
		return command{"session", rest}
	case "spawn", "list", "attach", "kill", "rpc", "channel", "cron":
		return command{"cli", args}
	case "help", "--help", "-h":
		return command{"help", rest}
	case "--git-sequence-editor", "--git-message-editor":
		return command{"git-editor", args}
	}
	if strings.HasPrefix(name, "--git-") {
		return command{"git-editor", args}
	}
	if local {
		return command{"window", args}
	}
	return command{"invalid", args}
}

func usage() {
	fmt.Fprintln(os.Stdout, `usage: codebay [command]

  daemon [--socket PATH]        start the daemon
  daemon stdio [--socket PATH] proxy IPC over stdin/stdout
  session <spawn|list|attach|kill> [flags]
  rpc <method> [json]           call the daemon
  channel <command>             collaborate with channel agents
  cron <command>                manage scheduled jobs
  relay [flags]                 run the phone relay

The desktop build opens a window without a command.`)
}

func invalid(message string) {
	fmt.Fprintln(os.Stderr, message)
	os.Exit(2)
}

// No helper path may reach window initialization or take the desktop lock.
func dispatch(args []string, local bool) bool {
	if sock := os.Getenv("CODEBAY_SSH_ASKPASS_SOCK"); sock != "" {
		hostrouter.RunAskpass(sock)
		return true
	}
	c := parseCommand(os.Args[0], args, local)
	switch c.name {
	case "window":
		return false
	case "help":
		usage()
	case "daemon":
		if len(c.args) > 0 && (c.args[0] == "--help" || c.args[0] == "-h") {
			usage()
			return true
		}
		if len(c.args) != 0 && (len(c.args) != 2 || c.args[0] != "--socket" || c.args[1] == "") {
			invalid("usage: codebay daemon [--socket PATH]")
		}
		if local {
			daemoncmd.RunLocal(daemonSocketArg(c.args))
		} else {
			daemoncmd.Run(daemonSocketArg(c.args))
		}
	case "stdio":
		if len(c.args) != 0 && (len(c.args) != 2 || c.args[0] != "--socket" || c.args[1] == "") {
			invalid("usage: codebay daemon stdio [--socket PATH]")
		}
		daemoncmd.RunStdio(daemonSocketArg(c.args), os.Stdin, os.Stdout)
	case "exec":
		if len(c.args) != 2 && (len(c.args) != 4 || c.args[2] != "--socket" || c.args[3] == "") {
			invalid("usage: codebay daemon exec MODE BASE64_FRAME [--socket PATH]")
		}
		daemoncmd.RunExec(daemonSocketArg(c.args), c.args[0], c.args[1])
	case "vfs":
		if len(c.args) != 2 {
			invalid("usage: codebay vfs-agent <socket> <mountpoint>")
		}
		if err := vfsagent.Run(c.args[0], c.args[1]); err != nil {
			fmt.Fprintln(os.Stderr, "cbvfsagent:", err)
			os.Exit(1)
		}
	case "channel-mcp":
		if len(c.args) != 1 {
			invalid("usage: codebay --channel-mcp PATH")
		}
		channelmcp.Serve(c.args[0], os.Stdin, os.Stdout)
	case "context-mcp":
		if len(c.args) != 1 {
			invalid("usage: codebay --context-mcp PATH")
		}
		contextengine.ServeMCP(c.args[0], os.Stdin, os.Stdout)
	case "git-editor":
		os.Exit(giteditor.Run(c.args, os.Environ()))
	case "relay":
		runRelay(c.args)
	case "session":
		if len(c.args) == 0 {
			invalid("usage: codebay session <spawn|list|attach|kill>")
		}
		switch c.args[0] {
		case "spawn", "list", "attach", "kill":
			cli.Run(c.args)
		default:
			invalid("unknown session command")
		}
	case "cli":
		cli.Run(c.args)
	default:
		invalid("unknown codebay command")
	}
	return true
}
