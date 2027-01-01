package files

import (
	"bytes"
	"context"
	"io/fs"
	"path"
	"time"
)

type capturedFileInfo struct {
	name string
	size int64
	at   time.Time
}

func (f capturedFileInfo) Name() string       { return f.name }
func (f capturedFileInfo) Size() int64        { return f.size }
func (f capturedFileInfo) Mode() fs.FileMode  { return 0400 }
func (f capturedFileInfo) ModTime() time.Time { return f.at }
func (f capturedFileInfo) IsDir() bool        { return false }
func (f capturedFileInfo) Sys() any           { return nil }

// PreviewCaptured uses the same bounded render path as local/SFTP preview but
// only reads digest-verified bytes already scoped by the deliverables store.
func PreviewCaptured(ctx context.Context, req PreviewRequest, relative string, data []byte, at int64) (Preview, error) {
	return renderPreview(ctx, req, bytes.NewReader(data), capturedFileInfo{path.Base(relative), int64(len(data)), time.UnixMilli(at)}, relative)
}
