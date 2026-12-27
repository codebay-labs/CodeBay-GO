package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"sort"

	"github.com/codebay-labs/codebay-go/internal/daemon"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/paths"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "spawn":
		cmdSpawn(os.Args[2:])
	case "list":
		cmdList(os.Args[2:])
	case "attach":
		cmdAttach(os.Args[2:])
	case "kill":
		cmdKill(os.Args[2:])
	case "rpc":
		cmdRPC(os.Args[2:])
	case "channel":
		cmdChannel(os.Args[2:])
	case "cron":
		cmdCron(os.Args[2:])
	default:
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `usage: codebayctl <command> [flags]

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

// spawnSpec is the spawn body the daemon decodes; the client sends what it knows.
type spawnSpec struct {
	Argv []string `json:"argv"`
	Env  []string `json:"env"`
	Cwd  string   `json:"cwd"`
	Rows uint16   `json:"rows"`
	Cols uint16   `json:"cols"`
	// Agent is empty for a plain shell; the daemon needs it to judge attention.
	Agent string `json:"agent"`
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
	body, err := json.Marshal(spawnSpec{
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
	c := dial(endpoint(*sock))
	defer c.Close()
	out, err := c.Call(ipc.Frame{Type: ipc.TypeSpawn, Payload: body}, doneOn(ipc.TypeSpawn, ipc.TypeError))
	if err != nil {
		fail("spawn: %v", err)
	}
	var res struct {
		ID  string `json:"id"`
		Pid int    `json:"pid"`
	}
	last := out[len(out)-1]
	if last.Type == ipc.TypeError {
		fail("spawn: %s", last.Payload)
	}
	if err := json.Unmarshal(last.Payload, &res); err != nil {
		fail("spawn: %v", err)
	}
	fmt.Fprintln(os.Stderr, "pid", res.Pid)
	fmt.Println(res.ID)
}

func cmdList(args []string) {
	fs := flag.NewFlagSet("list", flag.ExitOnError)
	sock := fs.String("socket", "", "socket path (default: the daemon's)")
	_ = fs.Parse(args)
	c := dial(endpoint(*sock))
	defer c.Close()
	out, err := c.Call(ipc.Frame{Type: ipc.TypeList}, doneOn(ipc.TypeList, ipc.TypeError))
	if err != nil {
		fail("list: %v", err)
	}
	last := out[len(out)-1]
	if last.Type == ipc.TypeError {
		fail("list: %s", last.Payload)
	}
	var list []struct {
		ID             string `json:"id"`
		Pid            int    `json:"pid"`
		Title          string `json:"title"`
		Cwd            string `json:"cwd"`
		RunningSeconds int    `json:"running_seconds"`
	}
	if err := json.Unmarshal(last.Payload, &list); err != nil {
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
	c := dial(endpoint(*sock))
	defer c.Close()
	out, err := c.Call(ipc.Frame{Type: ipc.TypeKill, Payload: []byte(id)}, doneOn(ipc.TypeKill, ipc.TypeError))
	if err != nil {
		fail("kill: %v", err)
	}
	if last := out[len(out)-1]; last.Type == ipc.TypeError {
		fail("kill: %s", last.Payload)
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
	req := fmt.Sprintf(`{"id":"cli","method":%q,"params":%s}`, fs.Arg(0), params)
	c := dial(endpoint(*sock))
	defer c.Close()
	out, err := c.Call(ipc.Frame{Type: ipc.TypeRPC, Payload: []byte(req)}, doneOn(ipc.TypeRPC, ipc.TypeError))
	if err != nil {
		fail("rpc: %v", err)
	}
	last := out[len(out)-1]
	if last.Type == ipc.TypeError {
		fail("rpc: %s", last.Payload)
	}
	fmt.Println(string(last.Payload))
}

// follow renders the snapshot, then streams the session's frames.
func follow(sock, id string, cols, rows int, reader bool) {
	c := dial(sock)
	defer c.Close()
	attach := map[string]any{"id": id, "cols": cols, "rows": rows}
	if reader {
		attach["role"] = "reader"
	}
	body, _ := json.Marshal(attach)
	if err := c.Send(ipc.Frame{Type: ipc.TypeAttach, Payload: body}); err != nil {
		fail("attach: %v", err)
	}
	for {
		f, err := c.Read()
		if err != nil {
			fail("attach: %v", err)
		}
		switch f.Type {
		case ipc.TypeSnapshot:
			var snap struct {
				VT string `json:"vt"`
			}
			if err := json.Unmarshal(f.Payload, &snap); err != nil {
				fail("attach: %v", err)
			}
			fmt.Fprint(os.Stdout, snap.VT)
		case ipc.TypeOutput:
			_, _, raw, ok := daemon.DecodeOutput(f.Payload)
			if !ok {
				continue
			}
			if _, err := os.Stdout.Write(raw); err != nil {
				return
			}
			if reader {
				continue
			}
			ack, _ := json.Marshal(map[string]any{"id": id, "bytes": len(raw)})
			if err := c.Send(ipc.Frame{Type: ipc.TypeAck, Payload: ack}); err != nil {
				return
			}
		case ipc.TypeTitle, ipc.TypeAttention:
			fmt.Fprintf(os.Stderr, "\n[%s] %s\n", typeName(f.Type), f.Payload)
		case ipc.TypeExit:
			fmt.Fprintln(os.Stderr, "\n[session exited]", string(f.Payload))
			return
		case ipc.TypeError:
			fail("attach: %s", f.Payload)
		}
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

func doneOn(types ...ipc.Type) func(ipc.Type) bool {
	return func(t ipc.Type) bool {
		for _, want := range types {
			if t == want {
				return true
			}
		}
		return false
	}
}

func dial(sock string) *ipc.Client {
	c, err := ipc.Dial(sock)
	if err != nil {
		fail("cannot reach the daemon at %s: %v", sock, err)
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
