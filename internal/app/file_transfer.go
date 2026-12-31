package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func (a *App) inspectFile(ctx context.Context, host, path string, contents bool) (protocol.FileFacts, error) {
	var out protocol.FileFacts
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	err := a.daemonCall(ctx, protocol.MethodFilesInspect, map[string]any{"host": host, "path": path, "contents": contents}, &out)
	var pe *protocol.Error
	if errors.As(err, &pe) && pe.Code == protocol.CodeNotFound {
		return out, os.ErrNotExist
	}
	return out, err
}
func (a *App) localInfo(path string) (protocol.FileFacts, error) {
	return a.inspectFile(context.Background(), "", path, false)
}

// streamFile keeps both IPC hops bounded and rejects a source changed mid-copy.
func (a *App) streamFile(ctx context.Context, host, path string, consume func([]byte, bool) error) error {
	var size, stamp int64
	for offset := int64(0); ; {
		var part protocol.FileChunk
		err := a.daemonCall(ctx, protocol.MethodFilesChunk, map[string]any{"host": host, "path": path, "offset": offset}, &part)
		if err != nil {
			return err
		}
		if offset == 0 {
			size, stamp = part.Size, part.Modified
		}
		offset += int64(len(part.Data))
		if part.Size != size || part.Modified != stamp || offset > size || len(part.Data) == 0 && offset < size {
			return protocol.Errorf(protocol.CodeConflict, "source changed during transfer")
		}
		if err := consume(part.Data, offset == size); err != nil {
			return err
		}
		if offset == size {
			return nil
		}
	}
}
func (a *App) readBytes(ctx context.Context, host, path string, limit int) ([]byte, error) {
	var data []byte
	err := a.streamFile(ctx, host, path, func(chunk []byte, _ bool) error {
		if len(data)+len(chunk) > limit {
			return protocol.Errorf(protocol.CodePayloadTooLarge, "file exceeds %d bytes", limit)
		}
		data = append(data, chunk...)
		return nil
	})
	return data, err
}
func (a *App) putFile(ctx context.Context, host, path string, produce func(func([]byte, bool) error) error) error {
	var token string
	var offset int64
	err := produce(func(chunk []byte, last bool) error {
		var next string
		if err := a.daemonCall(ctx, protocol.MethodFilesPutChunk, map[string]any{"host": host, "path": path, "token": token, "offset": offset, "data": chunk, "final": last}, &next); err != nil {
			return err
		}
		offset += int64(len(chunk))
		token = next
		return nil
	})
	if token != "" {
		abort, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = a.daemonCall(abort, protocol.MethodFilesPutChunk, map[string]any{"host": host, "path": path, "token": token, "abort": true}, nil)
	}
	return err
}
func (a *App) writeBytes(ctx context.Context, host, path string, data []byte) error {
	return a.putFile(ctx, host, path, func(send func([]byte, bool) error) error {
		for len(data) > protocol.FileChunkSize {
			if err := send(data[:protocol.FileChunkSize], false); err != nil {
				return err
			}
			data = data[protocol.FileChunkSize:]
		}
		return send(data, true)
	})
}
func (a *App) transferFile(ctx context.Context, srcHost, src, dstHost, dst string) error {
	if !filepath.IsAbs(src) || !filepath.IsAbs(dst) {
		return fmt.Errorf("absolute paths required")
	}
	return a.putFile(ctx, dstHost, dst, func(send func([]byte, bool) error) error { return a.streamFile(ctx, srcHost, src, send) })
}
