package filesapi

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/rpc"
	"github.com/codebay-labs/codebay-go/internal/sessionlock"
)

// RegisterDesktop keeps absolute-path operations and configured formatters off
// paired transports. A host-routed call is authorized before it crosses SSH.
func RegisterDesktop(r *rpc.Registry) {
	r.RegisterWithMeta(protocol.MethodSessionLocked, rpc.LocalOnlyMeta(false, true), func(_ context.Context, raw json.RawMessage) (any, error) {
		var p struct{ Directory string }
		if err := decode(raw, &p); err != nil {
			return nil, err
		}
		return sessionlock.Locked(p.Directory)
	})
	r.RegisterWithMeta(protocol.MethodAgentVersion, rpc.LocalOnlyMeta(false, true).HostRouted(), func(ctx context.Context, raw json.RawMessage) (any, error) {
		var p struct{ Path string }
		if err := decode(raw, &p); err != nil {
			return nil, err
		}
		return launch.Version(ctx, p.Path)
	})
	r.RegisterWithMeta(protocol.MethodFilesInspect, rpc.LocalOnlyMeta(false, true).HostRouted(), inspect)
	r.RegisterWithMeta(protocol.MethodFilesCopyLocal, rpc.LocalOnlyMeta(true, false), copyLocal)
	r.RegisterWithMeta(protocol.MethodFilesChunk, rpc.LocalOnlyMeta(false, true).HostRouted(), readChunk)
	tr := &transfers{uploads: make(map[string]*upload)}
	r.RegisterWithMeta(protocol.MethodFilesPutChunk, rpc.LocalOnlyMeta(true, false).HostRouted(), tr.put)
	r.RegisterWithMeta(protocol.MethodLSPFormatCommand, rpc.LocalOnlyMeta(true, false).HostRouted(), formatCommand)
	r.RegisterWithMeta(protocol.MethodHostsAliases, rpc.LocalOnlyMeta(false, true), func(context.Context, json.RawMessage) (any, error) { return readSSHConfigHosts(), nil })
}
func inspect(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		Path     string
		Contents bool
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	st, err := os.Stat(p.Path)
	if err != nil {
		return nil, fileError(err)
	}
	info := protocol.FileFacts{Dir: st.IsDir(), Size: st.Size(), Modified: st.ModTime().UnixNano()}
	if info.Dir && p.Contents {
		f, err := os.Open(p.Path)
		if err != nil {
			return nil, fileError(err)
		}
		defer f.Close()
		_, err = f.Readdirnames(1)
		info.Empty = err == io.EOF
		if err != nil && !info.Empty {
			return nil, fileError(err)
		}
	}
	return info, nil
}
func copyLocal(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct{ From, To string }
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if !filepath.IsAbs(p.From) || !filepath.IsAbs(p.To) {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "absolute paths required")
	}
	src, err := os.Open(p.From)
	if err != nil {
		return nil, fileError(err)
	}
	defer src.Close()
	st, err := src.Stat()
	if err != nil {
		return nil, err
	}
	if st.IsDir() {
		rel, err := filepath.Rel(p.From, p.To)
		if err == nil && filepath.IsLocal(rel) {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "destination inside source")
		}
		return struct{}{}, os.CopyFS(p.To, os.DirFS(p.From))
	}
	if !st.Mode().IsRegular() {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "not a file")
	}
	tmp, err := os.CreateTemp(filepath.Dir(p.To), ".copy-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if _, err = io.Copy(tmp, src); err != nil {
		return nil, err
	}
	if err = tmp.Chmod(st.Mode().Perm()); err != nil {
		return nil, err
	}
	if err = tmp.Close(); err != nil {
		return nil, err
	}
	return struct{}{}, os.Rename(tmp.Name(), p.To)
}
func readChunk(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.FileTransfer
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if !filepath.IsAbs(p.Path) || p.Offset < 0 {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "invalid file offset or path")
	}
	f, err := os.Open(p.Path)
	if err != nil {
		return nil, fileError(err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || p.Offset > st.Size() {
		return nil, protocol.Errorf(protocol.CodeConflict, "file changed")
	}
	buf := make([]byte, min(int64(protocol.FileChunkSize), st.Size()-p.Offset))
	if _, err = f.ReadAt(buf, p.Offset); err != nil {
		return nil, err
	}
	return protocol.FileChunk{Size: st.Size(), Modified: st.ModTime().UnixNano(), Data: buf}, ctx.Err()
}

type upload struct {
	path   string
	temp   *os.File
	offset int64
	expiry *time.Timer
}
type transfers struct {
	mu      sync.Mutex
	uploads map[string]*upload
}

func (t *transfers) drop(token string) {
	if u := t.uploads[token]; u != nil {
		delete(t.uploads, token)
		u.expiry.Stop()
		u.temp.Close()
		os.Remove(u.temp.Name())
	}
}
func (t *transfers) put(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.FileTransfer
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if !filepath.IsAbs(p.Path) || len(p.Data) > protocol.FileChunkSize || p.Offset < 0 {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "invalid upload")
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if p.Abort {
		t.drop(p.Token)
		return "", nil
	}
	u := t.uploads[p.Token]
	if p.Token == "" && p.Offset == 0 {
		if len(t.uploads) >= 32 {
			return nil, protocol.Errorf(protocol.CodeBusy, "upload limit")
		}
		if err := os.MkdirAll(filepath.Dir(p.Path), 0755); err != nil {
			return nil, err
		}
		f, err := os.CreateTemp(filepath.Dir(p.Path), ".transfer-*")
		if err != nil {
			return nil, err
		}
		p.Token = rand.Text()
		u = &upload{path: p.Path, temp: f}
		u.expiry = time.AfterFunc(2*time.Minute, func() { t.mu.Lock(); defer t.mu.Unlock(); t.drop(p.Token) })
		t.uploads[p.Token] = u
	}
	if u == nil || p.Path != u.path || p.Offset != u.offset {
		return nil, protocol.Errorf(protocol.CodeConflict, "stale transfer")
	}
	u.expiry.Reset(2 * time.Minute)
	if _, err := u.temp.Write(p.Data); err != nil {
		t.drop(p.Token)
		return nil, err
	}
	u.offset += int64(len(p.Data))
	if !p.Final {
		return p.Token, nil
	}
	defer t.drop(p.Token)
	if err := u.temp.Close(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if st, err := os.Stat(u.path); err == nil {
		if err := os.Chmod(u.temp.Name(), st.Mode().Perm()); err != nil {
			return nil, err
		}
	}
	return "", os.Rename(u.temp.Name(), u.path)
}
func formatCommand(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		Args       []string
		Text, File string
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if len(p.Args) == 0 {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "formatter required")
	}
	for i, v := range p.Args {
		p.Args[i] = strings.ReplaceAll(v, "{file}", p.File)
	}
	cmd := exec.CommandContext(ctx, p.Args[0], p.Args[1:]...)
	cmd.Stdin = strings.NewReader(p.Text)
	out, err := cmd.Output()
	if err != nil {
		var ex *exec.ExitError
		if errors.As(err, &ex) {
			return nil, fmt.Errorf("%w: %s", err, strings.TrimSpace(string(ex.Stderr)))
		}
		return nil, err
	}
	if len(out) > protocol.MaxResponseBytes {
		return nil, protocol.Errorf(protocol.CodePayloadTooLarge, "formatter output too large")
	}
	if len(strings.TrimSpace(string(out))) == 0 && strings.TrimSpace(p.Text) != "" {
		return nil, errors.New("formatter returned no text")
	}
	return string(out), nil
}
