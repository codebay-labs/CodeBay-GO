package daemoncmd

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/daemon"
	"github.com/codebay-labs/codebay-go/internal/ipc"
)

// Exercise the actual bridge probe against the daemon's version negotiation.
func TestBridgeHelloNegotiatesWithDaemon(t *testing.T) {
	h := &handler{reg: &daemon.Registry{}}
	a, b := net.Pipe()
	probe, server := ipc.NewClient(a), ipc.NewClient(b)
	defer probe.Close()
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		defer server.Close()
		f, err := server.Read()
		if err != nil {
			done <- err
			return
		}
		replies, err := h.Handle("test", f)
		if err != nil {
			done <- err
			return
		}
		for _, reply := range replies {
			if err := server.Send(reply); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	err := probe.ProbeHello(ctx)
	probe.Close()
	if serverErr := <-done; serverErr != nil {
		t.Fatal(serverErr)
	}
	if err != nil {
		t.Fatal(err)
	}
}
