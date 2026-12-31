package files

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"path"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/pkg/sftp"
)

// RemoteService reads from one SFTP subsystem channel. The owner must lease
// the channel exclusively to a request and close it on cancellation; no SFTP
// operation invokes remote daemon startup or writes to the remote filesystem.
type RemoteService struct{ client *sftp.Client }

func NewRemote(client *sftp.Client) *RemoteService { return &RemoteService{client: client} }

// IsSFTPRead is deliberately a closed list. Recursive search/list and all
// mutations continue to use the existing daemon coordination path.
func IsSFTPRead(method string) bool {
	switch method {
	case protocol.MethodFilesListDir, protocol.MethodFilesStat, protocol.MethodFilesRead, protocol.MethodFilesPreview:
		return true
	default:
		return false
	}
}

// ReadRPC implements the same typed file response as filesapi.
func (s *RemoteService) ReadRPC(ctx context.Context, method string, raw json.RawMessage) (result any, err error) {
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	// pkg/sftp v1.13 does not accept context values on all operations. Closing
	// only this request's leased channel interrupts a blocked SFTP packet.
	stop := context.AfterFunc(ctx, func() { _ = s.client.Close() })
	defer stop()
	defer func() {
		if ctx.Err() != nil {
			result, err = nil, ctx.Err()
		}
		err = remoteFileError(err)
	}()
	if !IsSFTPRead(method) {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "unsupported SFTP read method")
	}
	if len(raw) == 0 || string(raw) == "null" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "params are required")
	}
	if method == protocol.MethodFilesPreview {
		var p PreviewRequest
		if err = json.Unmarshal(raw, &p); err != nil {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
		}
		return s.preview(ctx, p)
	}
	var p struct {
		Directory string `json:"directory"`
		Path      string `json:"path"`
		Base64    bool   `json:"base64,omitempty"`
	}
	if err = json.Unmarshal(raw, &p); err != nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
	}
	if p.Directory == "" || (p.Path == "" && method != protocol.MethodFilesListDir) {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "directory and path are required")
	}
	root, err := s.root(ctx, p.Directory)
	if err != nil {
		return nil, err
	}
	target := root
	if p.Path != "" {
		if err := validateRemotePath(p.Path, false); err != nil {
			return nil, err
		}
		target, err = s.resolve(ctx, root, path.Join(root, p.Path))
		if err != nil {
			return nil, err
		}
	}
	switch method {
	case protocol.MethodFilesListDir:
		return s.listDir(ctx, root, target)
	case protocol.MethodFilesStat:
		info, err := s.client.Stat(target)
		if err != nil {
			return nil, err
		}
		return Info{Name: path.Base(p.Path), Dir: info.IsDir(), Size: info.Size(), ModTime: info.ModTime().UnixMilli()}, nil
	case protocol.MethodFilesRead:
		return s.read(ctx, target, p.Path, p.Base64)
	default:
		panic("unreachable read method")
	}
}

func remoteFileError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrOutsideRoot), errors.Is(err, ErrNotADirectory), errors.Is(err, ErrNotAFile), errors.Is(err, ErrInvalid):
		return protocol.Errorf(protocol.CodeInvalidParams, "%v", err)
	case errors.Is(err, ErrNotFound), errors.Is(err, fs.ErrNotExist):
		return protocol.Errorf(protocol.CodeNotFound, "%v", err)
	default:
		return err
	}
}

// SFTP paths are POSIX paths even if the control daemon runs on Windows.
// Do not let lexical cleaning hide traversal or local drive-letter syntax.
func validateRemotePath(p string, absoluteOK bool) error {
	if p == "" || len(p) > previewMaxPathBytes || !utf8.ValidString(p) || strings.IndexFunc(p, unicode.IsControl) >= 0 || strings.Contains(p, "\\") {
		return ErrInvalid
	}
	if !absoluteOK && path.IsAbs(p) {
		return ErrOutsideRoot
	}
	if path.Clean(p) == "." || (!absoluteOK && path.Clean(p) == "/") {
		return ErrOutsideRoot
	}
	for _, component := range strings.Split(p, "/") {
		if component == ".." {
			return ErrOutsideRoot
		}
	}
	return nil
}

func remoteWithin(root, target string) bool {
	return target == root || strings.HasPrefix(target, strings.TrimSuffix(root, "/")+"/")
}

func (s *RemoteService) root(ctx context.Context, directory string) (string, error) {
	if err := validateRemotePath(directory, true); err != nil {
		return "", err
	}
	canonical, err := s.client.RealPath(directory)
	if err != nil {
		return "", err
	}
	// Some SFTP servers only absolutize REALPATH. Explicit LSTAT/READLINK
	// prevents accepting an unsafe link merely because of that behavior.
	canonical, err = s.resolve(ctx, "/", canonical)
	if err != nil {
		return "", err
	}
	info, err := s.client.Stat(canonical)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", ErrNotADirectory
	}
	return canonical, nil
}

// resolve follows symlinks explicitly, confining every link target to root.
// SFTP has no openat/no-follow handle relative to a jail; canonical paths and
// pre-open verification prevent static link escapes, not a malicious host or
// concurrent rename of a checked ancestor. No security guarantee against the
// remote account itself is implied.
func (s *RemoteService) resolve(ctx context.Context, root, absolute string) (string, error) {
	if !path.IsAbs(absolute) || !remoteWithin(root, path.Clean(absolute)) {
		return "", ErrOutsideRoot
	}
	pending := path.Clean(absolute)
	links := 0
	visited := make(map[string]bool)
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if pending == root {
			return root, nil
		}
		if visited[pending] {
			return "", ErrInvalid
		}
		visited[pending] = true
		relative := strings.TrimPrefix(strings.TrimPrefix(pending, root), "/")
		parts := strings.Split(relative, "/")
		current := root
		restart := false
		for i, component := range parts {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			current = path.Join(current, component)
			info, err := s.client.Lstat(current)
			if err != nil {
				return "", err
			}
			if info.Mode()&fs.ModeSymlink == 0 {
				if i < len(parts)-1 && !info.IsDir() {
					return "", ErrNotADirectory
				}
				continue
			}
			links++
			if links > 40 {
				return "", ErrInvalid
			}
			link, err := s.client.ReadLink(current)
			if err != nil {
				return "", err
			}
			if !path.IsAbs(link) {
				link = path.Join(path.Dir(current), link)
			}
			link = path.Clean(link)
			if !remoteWithin(root, link) {
				return "", ErrOutsideRoot
			}
			pending = path.Join(link, strings.Join(parts[i+1:], "/"))
			restart = true
			break
		}
		if restart {
			continue
		}
		canonical, err := s.client.RealPath(current)
		if err != nil {
			return "", err
		}
		if !path.IsAbs(canonical) || path.Clean(canonical) != current {
			// An ancestor changed while we were resolving the path, or the
			// remote server returned an inconsistent canonical path.
			return "", ErrOutsideRoot
		}
		return current, nil
	}
}

func (s *RemoteService) listDir(ctx context.Context, root, target string) ([]Entry, error) {
	entries, err := s.client.ReadDir(target)
	if err != nil {
		return nil, err
	}
	if len(entries) > MaxEntries {
		return nil, protocol.Errorf(protocol.CodePayloadTooLarge, "directory has more than %d entries", MaxEntries)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	out := make([]Entry, 0, len(entries))
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		name := e.Name()
		if skipDirEntry(name) {
			continue
		}
		dir := e.IsDir()
		if e.Mode()&fs.ModeSymlink != 0 {
			if resolved, err := s.resolve(ctx, root, path.Join(target, name)); err == nil {
				if st, err := s.client.Stat(resolved); err == nil {
					dir = st.IsDir()
				}
			}
		}
		out = append(out, Entry{Name: name, Dir: dir})
	}
	return out, nil
}

func (s *RemoteService) openRegular(target string) (*sftp.File, fs.FileInfo, error) {
	info, err := s.client.Lstat(target)
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, ErrNotAFile
	}
	f, err := s.client.Open(target)
	if err != nil {
		return nil, nil, err
	}
	info, err = f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		if err == nil {
			err = ErrNotAFile
		}
		return nil, nil, err
	}
	return f, info, nil
}

func (s *RemoteService) read(ctx context.Context, target, relative string, b64 bool) (Text, error) {
	file, info, err := s.openRegular(target)
	if err != nil {
		return Text{}, err
	}
	defer file.Close()
	if b64 {
		limit := min(MaxAttachmentBytes, (protocol.MaxResponseBytes-2048)/4*3)
		if info.Size() > int64(limit) {
			return Text{}, protocol.Errorf(protocol.CodePayloadTooLarge, "file exceeds base64 response limit")
		}
		data, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
		if err != nil {
			return Text{}, err
		}
		if len(data) > limit {
			return Text{}, protocol.Errorf(protocol.CodePayloadTooLarge, "file exceeds base64 response limit")
		}
		return Text{Path: relative, Binary: true, Data: base64.StdEncoding.EncodeToString(data)}, ctx.Err()
	}
	data, err := io.ReadAll(io.LimitReader(file, MaxTextBytes))
	if err != nil {
		return Text{}, err
	}
	text := Text{Path: relative, Bytes: len(data), ModTime: info.ModTime().UnixMilli()}
	if bytes.IndexByte(data[:min(len(data), 8*1024)], 0) >= 0 {
		text.Binary = true
		return text, ctx.Err()
	}
	text.Truncated = len(data) >= MaxTextBytes
	text.Text = string(data)
	text.Lines = strings.Count(text.Text, "\n") + 1
	return text, ctx.Err()
}

func (s *RemoteService) preview(ctx context.Context, req PreviewRequest) (Preview, error) {
	if len(req.Roots) == 0 || len(req.Roots) > 128 || req.Line < 0 || req.EndLine < 0 || req.Offset < 0 || req.Line > previewMaxLine || req.EndLine > previewMaxLine || req.Offset > previewMaxLine {
		return Preview{}, ErrInvalid
	}
	if err := validateRemotePath(req.Path, true); err != nil {
		return Preview{}, err
	}
	raw := path.Clean(req.Path)
	if raw == "/" {
		return Preview{}, ErrNotAFile
	}
	var lastErr, notFound, outside error
	for _, directory := range req.Roots {
		root, err := s.root(ctx, directory)
		if err != nil {
			lastErr = err
			continue
		}
		candidate := path.Join(root, raw)
		if path.IsAbs(raw) {
			if remoteWithin(root, raw) {
				candidate = raw
			} else if path.IsAbs(directory) && remoteWithin(path.Clean(directory), raw) {
				// Translate an absolute path expressed under a configured
				// root alias to its verified canonical root.
				rel := strings.TrimPrefix(strings.TrimPrefix(raw, path.Clean(directory)), "/")
				candidate = path.Join(root, rel)
			} else {
				outside = ErrOutsideRoot
				continue
			}
		}
		target, err := s.resolve(ctx, root, candidate)
		if err != nil {
			if errors.Is(err, ErrOutsideRoot) {
				return Preview{}, err
			}
			if errors.Is(err, fs.ErrNotExist) {
				notFound = ErrNotFound
			} else {
				lastErr = err
			}
			continue
		}
		file, info, err := s.openRegular(target)
		if err != nil {
			return Preview{}, err
		}
		defer file.Close()
		relative := strings.TrimPrefix(strings.TrimPrefix(target, root), "/")
		return renderPreview(ctx, req, file, info, relative)
	}
	if notFound != nil {
		return Preview{}, notFound
	}
	if outside != nil {
		return Preview{}, outside
	}
	if lastErr != nil {
		return Preview{}, lastErr
	}
	return Preview{}, ErrNotFound
}

// ReadDir and Stat provide the filesystem facts required by Git's read-only
// adapter. Paths originate from validated typed Git queries, not a raw shell.
func (s *RemoteService) ReadDir(ctx context.Context, p string) ([]fs.DirEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = s.client.Close() })
	defer stop()
	info, err := s.client.ReadDir(p)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, err
	}
	if len(info) > MaxEntries {
		return nil, protocol.Errorf(protocol.CodePayloadTooLarge, "directory has more than %d entries", MaxEntries)
	}
	sort.Slice(info, func(i, j int) bool { return info[i].Name() < info[j].Name() })
	out := make([]fs.DirEntry, len(info))
	for i, entry := range info {
		out[i] = fs.FileInfoToDirEntry(entry)
	}
	return out, ctx.Err()
}

func (s *RemoteService) Stat(ctx context.Context, p string) (fs.FileInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = s.client.Close() })
	defer stop()
	info, err := s.client.Stat(p)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return info, err
}
