package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"sort"

	"github.com/codebay-labs/codebay-go/internal/client"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/paths"
)

// Run dispatches the command-line client without starting a daemon or window.
func Run(args []string) {
	if len(args) == 0 {
		usage()
		os.Exit(2)
	}
	switch args[0] {
	case "help", "--help", "-h":
		usage()
	case "spawn":
		cmdSpawn(args[1:])
	case "list":
		cmdList(args[1:])
	case "attach":
		cmdAttach(args[1:])
	case "kill":
		cmdKill(args[1:])
	case "rpc":
		cmdRPC(args[1:])
	case "channel":
		cmdChannel(args[1:])
	case "cron":
		cmdCron(args[1:])
	default:
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `usage: codebay <command> [flags]

  spawn --sh 'cmd' [--cwd DIR] [--rows N] [--cols N] [--agent NAME]
                                                       print the new session id
  list                                                 print id, pid, duration, title
  attach [--cols N] [--rows N] [--reader] <id>
                                                       replay output, then follow
  kill <id>                                            SIGTERM, then SIGKILL the group
  rpc <method> [json]                                  send one control-plane request
  channel <list|topics|send|messages|status|cancel|snapshots>
                                                       collaborate with channel agents
  cron <list|add|toggle|run|runs|rm>                   manage scheduled daemon jobs

Common flag: --socket PATH (default: the daemon's socket).
`)
}

func cmdSpawn(args []string) {
	fs := flag.NewFlagSet("spawn", flag.ExitOnError)
	sh := fs.String("sh", "", "shell command to run under /bin/sh -c")
	cwd := fs.String("cwd", "", "working directory (default: current)")
	rows := fs.Int("rows", 24, "initial rows")
	cols := fs.Int("cols", 80, "initial cols")
	agent := fs.String("agent", "", "agent name (default: a plain shell)")
	sock := fs.String("socket", "", "socket path (default: the daemon's)")
	_ = fs.Parse(args)
	if *sh == "" {
		fail("spawn: --sh is required")
	}
	dir := *cwd
	if dir == "" {
		dir, _ = os.Getwd()
	}
	c := dialSession(*sock)
	defer c.Close()
	reply, err := c.SpawnSession(context.Background(), client.SpawnRequest{
		Argv:  []string{"/bin/sh", "-c", *sh},
		Env:   os.Environ(),
		Cwd:   dir,
		Rows:  uint16(*rows),
		Cols:  uint16(*cols),
		Agent: *agent,
	})
	if err != nil {
		fail("spawn: %v", err)
	}
	fmt.Fprintln(os.Stderr, "pid", reply.Pid)
	fmt.Println(reply.ID)
}

func cmdList(args []string) {
	fs := flag.NewFlagSet("list", flag.ExitOnError)
	sock := fs.String("socket", "", "socket path (default: the daemon's)")
	_ = fs.Parse(args)
	c := dialSession(*sock)
	defer c.Close()
	list, err := c.List(context.Background())
	if err != nil {
		fail("list: %v", err)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	if len(list) == 0 {
		fmt.Println("no sessions")
		return
	}
	fmt.Printf("%-14s %-7s %-8s %s\n", "ID", "PID", "UPTIME", "TITLE")
	for _, s := range list {
		title := s.Title
		if title == "" {
			title = "(no title)"
		}
		fmt.Printf("%-14s %-7d %-8s %s\n", s.ID, s.Pid, duration(s.RunningSeconds), title)
	}
}

func cmdAttach(args []string) {
	fs := flag.NewFlagSet("attach", flag.ExitOnError)
	sock := fs.String("socket", "", "socket path (default: the daemon's)")
	cols := fs.Int("cols", 100, "columns to attach at")
	rows := fs.Int("rows", 30, "rows to attach at")
	reader := fs.Bool("reader", false, "subscribe to events without a screen")
	_ = fs.Parse(args)
	if fs.NArg() != 1 {
		fail("attach: need one session id")
	}
	follow(endpoint(*sock), fs.Arg(0), *cols, *rows, *reader)
}

func cmdKill(args []string) {
	fs := flag.NewFlagSet("kill", flag.ExitOnError)
	sock := fs.String("socket", "", "socket path (default: the daemon's)")
	_ = fs.Parse(args)
	if fs.NArg() != 1 {
		fail("kill: need one session id")
	}
	id := fs.Arg(0)
	c := dialSession(*sock)
	defer c.Close()
	if err := c.Kill(context.Background(), id); err != nil {
		fail("kill: %v", err)
	}
	fmt.Println("killed", id)
}

// cmdRPC sends one control-plane request and prints the daemon's response.
func cmdRPC(args []string) {
	fs := flag.NewFlagSet("rpc", flag.ExitOnError)
	sock := fs.String("socket", "", "socket path (default: the daemon's)")
	_ = fs.Parse(args)
	if fs.NArg() < 1 {
		fail("rpc: need a method")
	}
	params := "null"
	if fs.NArg() >= 2 {
		params = fs.Arg(1)
	}
	if !json.Valid([]byte(params)) {
		fail("rpc: params is not JSON")
	}
	c := dialSession(*sock)
	defer c.Close()
	raw, err := c.RPCResponse(context.Background(), fs.Arg(0), json.RawMessage(params), "")
	if err != nil {
		fail("rpc: %v", err)
	}
	fmt.Println(string(raw))
}

// follow renders the snapshot, then streams the session's frames.
func follow(sock, id string, cols, rows int, reader bool) {
	c := dialSessionSocket(sock)
	defer c.Close()
	role := client.RoleWriter
	if reader {
		role = client.RoleReader
	}
	att, err := c.AttachWithSize(context.Background(), id, -1, role, cols, rows, client.Events{
		Snapshot: func(vt []byte, _, _ int) {
			fmt.Fprint(os.Stdout, string(vt))
		},
		Output: func(raw []byte) {
			_, _ = os.Stdout.Write(raw)
		},
		RawFrame: func(typ ipc.Type, payload []byte) {
			switch typ {
			case ipc.TypeTitle, ipc.TypeAttention:
				fmt.Fprintf(os.Stderr, "\n[%s] %s\n", typeName(typ), payload)
			case ipc.TypeExit:
				fmt.Fprintln(os.Stderr, "\n[session exited]", string(payload))
			}
		},
	})
	if err != nil {
		fail("attach: %v", err)
	}
	if err := att.Wait(); err != nil {
		fail("attach: %v", err)
	}
}

func typeName(t ipc.Type) string {
	switch t {
	case ipc.TypeTitle:
		return "title"
	case ipc.TypeAttention:
		return "attention"
	}
	return "frame"
}

// endpoint resolves --socket, falling back to the daemon's socket.
func endpoint(sock string) string {
	if sock != "" {
		return sock
	}
	return paths.DaemonSocket()
}

func dialSession(sock string) *client.SessionClient {
	return dialSessionSocket(endpoint(sock))
}

func dialSessionSocket(socket string) *client.SessionClient {
	c, err := client.DialSession(context.Background(), socket)
	if err != nil {
		fail("cannot reach the daemon at %s: %v", socket, err)
	}
	return c
}

func duration(sec int) string {
	d := sec / 86400
	h := sec % 86400 / 3600
	m := sec % 3600 / 60
	s := sec % 60
	switch {
	case d > 0:
		return fmt.Sprintf("%dd%02dh", d, h)
	case h > 0:
		return fmt.Sprintf("%dh%02dm", h, m)
	case m > 0:
		return fmt.Sprintf("%dm%02ds", m, s)
	}
	return fmt.Sprintf("%ds", s)
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}
