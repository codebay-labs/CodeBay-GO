package daemoncmd

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/hostrouter"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/pkg/sftp"
)

func TestSSHDataRPCAuthAndDaemonIndependence(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "note.txt"), []byte("remote fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	var opens, daemonDials atomic.Int32
	previous := newHostRouter
	newHostRouter = func(opts hostrouter.Options) *hostrouter.Router {
		opts.PulseInterval = -1
		opts.DialHost = func(context.Context, string) (func() (*ipc.Client, error), func(), error) {
			daemonDials.Add(1)
			return nil, nil, fmt.Errorf("fixture daemon missing")
		}
		opts.OpenDataSFTP = func(ctx context.Context, host string) (*sftp.Client, func(), error) {
			opens.Add(1)
			clientConn, serverConn := net.Pipe()
			done := make(chan struct{})
			go func() {
				defer close(done)
				defer serverConn.Close()
				server, e := sftp.NewServer(serverConn, sftp.ReadOnly())
				if e == nil {
					_ = server.Serve()
					_ = server.Close()
				}
			}()
			c, e := sftp.NewClientPipe(clientConn, clientConn)
			if e != nil {
				clientConn.Close()
				<-done
				return nil, nil, e
			}
			return c, func() { _ = clientConn.Close(); _ = c.Close(); <-done }, nil
		}
		return previous(opts)
	}
	t.Cleanup(func() { newHostRouter = previous })
	h := newMetaTestHandler(t)
	t.Cleanup(h.runShutdownHooks)
	e := &hostsE2EEnv{h: h}
	e.setMachineHosts(t, "fixture")
	deviceID, _ := setupPairedHandler(t, h)
	device, err := h.pairing.setDeviceScopes(deviceID, []string{protocol.ScopeRuntimeRead})
	if err != nil {
		t.Fatal(err)
	}
	params := map[string]any{"host": "fixture", "directory": root, "path": "note.txt"}
	denied := callTestRPC(t, h, pairedRPCContext(deviceID, device.ScopeRev, protocol.ScopeRuntimeRead), protocol.MethodFilesRead, params)
	wantProtocolError(t, denied, protocol.CodeForbiddenScope)
	if opens.Load() != 0 {
		t.Fatal("unauthorized caller opened a data channel")
	}
	device, err = h.pairing.setDeviceScopes(deviceID, []string{protocol.ScopeFilesRead})
	if err != nil {
		t.Fatal(err)
	}
	var v files.Text
	mustCallTestRPC(t, h, pairedRPCContext(deviceID, device.ScopeRev, protocol.ScopeFilesRead), protocol.MethodFilesRead, params, &v)
	if v.Text != "remote fixture" || opens.Load() != 1 || daemonDials.Load() != 0 {
		t.Fatalf("read=%q channels=%d daemon=%d", v.Text, opens.Load(), daemonDials.Load())
	}
	unknown := callTestRPC(t, h, localRPCContext(), protocol.MethodFilesRead, map[string]any{"host": "deleted", "directory": root, "path": "note.txt"})
	wantProtocolError(t, unknown, protocol.CodeHostUnavailable)
	mustCallTestRPC(t, h, localRPCContext(), protocol.MethodSettingsPatch, map[string]any{"patch": map[string]any{hostrouter.SettingDisabledMachineHosts: []string{"fixture"}}}, nil)
	denied = callTestRPC(t, h, localRPCContext(), protocol.MethodFilesRead, params)
	wantProtocolError(t, denied, protocol.CodeHostUnavailable)
	if opens.Load() != 1 || daemonDials.Load() != 0 {
		t.Fatal("disabled/unknown host reached transport")
	}
}
