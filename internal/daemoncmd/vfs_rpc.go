package daemoncmd

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/hostrouter"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/rpc"
	"github.com/codebay-labs/codebay-go/internal/vfsapi"
)

// hostrouterVFS adapts the host router's SSH transport to the narrow view the
// VFS service needs. Remote scripts reuse the shared SSH master and askpass
// broker, so VFS never opens its own SSH stack.
type hostrouterVFS struct{ router *hostrouter.Router }

func (s hostrouterVFS) Run(ctx context.Context, host, script string) (string, error) {
	return s.router.RunSSH(ctx, host, script)
}

func (s hostrouterVFS) ReverseForward(ctx context.Context, host, remoteSocket, localAddr string) (vfsapi.Forward, error) {
	fwd, err := s.router.ReverseForward(ctx, host, remoteSocket, localAddr)
	if err != nil {
		return nil, err
	}
	return fwd, nil
}

func (s hostrouterVFS) EnsureVFSBinary(ctx context.Context, host string) (string, error) {
	bin, _, err := s.router.EnsureRemoteDaemon(ctx, host)
	return bin, err
}

func decodeVFSParams(raw json.RawMessage, out any) error {
	if len(raw) == 0 || strings.TrimSpace(string(raw)) == "null" {
		return protocol.Errorf(protocol.CodeInvalidParams, "params are required")
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
	}
	return nil
}

// registerVFSRPCs wires the daemon-managed shared-directory lifecycle. Mounts
// are local administration (they open a local SFTP listener and a reverse SSH
// tunnel), so every vfs.* method is LocalOnly.
func (h *handler) registerVFSRPCs() {
	if h.hosts == nil || h.hosts.router == nil {
		return
	}
	svc := vfsapi.New(vfsapi.Options{
		SSH:       hostrouterVFS{router: h.hosts.router},
		Broadcast: h.broadcast,
	})
	h.onShutdown(svc.Close)
	h.rpc.RegisterWithMeta(protocol.MethodVFSMount, rpc.LocalOnlyMeta(true, true), func(ctx context.Context, raw json.RawMessage) (any, error) {
		var p protocol.VFSMountParams
		if err := decodeVFSParams(raw, &p); err != nil {
			return nil, err
		}
		return svc.Mount(ctx, p)
	})
	h.rpc.RegisterWithMeta(protocol.MethodVFSUnmount, rpc.LocalOnlyMeta(true, true), func(ctx context.Context, raw json.RawMessage) (any, error) {
		var p protocol.VFSUnmountParams
		if err := decodeVFSParams(raw, &p); err != nil {
			return nil, err
		}
		if err := svc.Unmount(ctx, p); err != nil {
			return nil, err
		}
		return map[string]any{"unmounted": true}, nil
	})
	h.rpc.RegisterWithMeta(protocol.MethodVFSRemount, rpc.LocalOnlyMeta(true, true), func(ctx context.Context, raw json.RawMessage) (any, error) {
		var p protocol.VFSMountParams
		if err := decodeVFSParams(raw, &p); err != nil {
			return nil, err
		}
		return svc.Remount(ctx, p)
	})
	h.rpc.RegisterWithMeta(protocol.MethodVFSList, rpc.LocalOnlyMeta(false, true), func(ctx context.Context, _ json.RawMessage) (any, error) {
		return svc.List(ctx)
	})
	h.rpc.RegisterWithMeta(protocol.MethodVFSStatus, rpc.LocalOnlyMeta(false, true), func(ctx context.Context, raw json.RawMessage) (any, error) {
		var p protocol.VFSStatusParams
		if err := decodeVFSParams(raw, &p); err != nil {
			return nil, err
		}
		return svc.Status(ctx, p)
	})
}
