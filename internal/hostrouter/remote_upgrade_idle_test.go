package hostrouter

import (
	"context"
	"encoding/json"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestRemoteUpgradeOnlyVerifiedIdle(t *testing.T) {
	for _, tc := range []struct {
		name, agents, channels, terminals string
		wantErr                           bool
	}{
		{"idle", `{"sessions":[]}`, `{"running_count":0}`, `[]`, false},
		{"agent", `{"sessions":[{}]}`, `{"running_count":0}`, `[]`, true},
		{"unknown-agent", `{}`, `{"running_count":0}`, `[]`, true},
		{"channel", `{"sessions":[]}`, `{"running_count":1}`, `[]`, true},
		{"unknown-channel", `{"sessions":[]}`, `{}`, `[]`, true},
		{"terminal", `{"sessions":[]}`, `{"running_count":0}`, `[{}]`, true},
		{"bad-terminal", `{"sessions":[]}`, `{"running_count":0}`, `{}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b := net.Pipe()
			client, server := ipc.NewClient(a), ipc.NewClient(b)
			defer client.Close()
			defer server.Close()
			go func() {
				defer server.Close()
				for {
					f, e := server.Read()
					if e != nil {
						return
					}
					if f.Type == ipc.TypeList {
						_ = server.Send(ipc.Frame{Type: ipc.TypeList, Payload: []byte(tc.terminals)})
						continue
					}
					var req struct {
						Method string `json:"method"`
					}
					if json.Unmarshal(f.Payload, &req) != nil {
						return
					}
					v := tc.agents
					if req.Method == protocol.MethodChannelsRuntimeSnapshot {
						v = tc.channels
					}
					_ = server.Send(ipc.Frame{Type: ipc.TypeRPC, Payload: []byte(`{"result":` + v + `}`)})
				}
			}()
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			err := verifyRemoteUpgradeIdle(ctx, client)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err=%v wantErr=%t", err, tc.wantErr)
			}
		})
	}
}
func TestRemoteRestartNeverForceKillsOrStopsAmbiguousOwners(t *testing.T) {
	s := remoteRestartScript()
	if strings.Contains(s, "kill -9") || !strings.Contains(s, "BLOCKED_MULTIPLE_OWNERS") || !strings.Contains(s, "BLOCKED_SHUTDOWN_TIMEOUT") || !strings.Contains(s, "/proc/$p/exe") || !strings.Contains(s, "kill -TERM") {
		t.Fatal("remote owner/restart guard regressed")
	}
}

// The actual successful scripts must emit the marker before exiting.
// Fake pgrep ensures the fixture can never stop a real process.
func TestRemoteRestartSuccessMarkerBeforeExit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	d := t.TempDir()
	p := filepath.Join(d, "pgrep")
	if err := os.WriteFile(p, []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "-c", remoteRestartScript())
	cmd.Env = append(os.Environ(), "PATH="+d+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "CURRENT\nCODEBAY_RESTART_DONE") {
		t.Fatalf("restart outcome %q err=%v", out, err)
	}
	if err := os.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	// Simulate a running daemon: not a real process and no start command.
	cmd = exec.Command("sh", "-c", remoteStartScript()+"\necho CODEBAY_SSH_DONE")
	cmd.Env = append(os.Environ(), "PATH="+d+string(os.PathListSeparator)+os.Getenv("PATH"), "HOME="+d)
	out, err = cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "RUNNING\nCODEBAY_SSH_DONE") {
		t.Fatalf("start outcome %q err=%v", out, err)
	}
}
