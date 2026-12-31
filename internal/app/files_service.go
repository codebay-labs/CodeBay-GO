package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// folderRows turns a daemon directory listing into footer-card rows: folders
// first, each half sorted by name, capped at folderRowLimit. It lives beside
// the RPC adapter so the app keeps its legacy internal/files import budget.
func folderRows(entries []files.Entry) []folderEntry {
	dirs := make([]folderEntry, 0, len(entries))
	plain := make([]folderEntry, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name
		if name == ".git" || name == ".DS_Store" {
			continue
		}
		if len(dirs)+len(plain) >= folderRowLimit {
			break
		}
		if entry.Dir {
			dirs = append(dirs, folderEntry{name: name, dir: true})
			continue
		}
		plain = append(plain, folderEntry{name: name})
	}
	sort.Slice(dirs, func(i, j int) bool { return dirs[i].name < dirs[j].name })
	sort.Slice(plain, func(i, j int) bool { return plain[i].name < plain[j].name })
	return append(dirs, plain...)
}

// fileService is the project browser's surface. Every implementation talks to
// a daemon over files.* RPC; the desktop never reads or writes project files
// directly.
type fileService interface {
	List(ctx context.Context, directory string) (files.Tree, error)
	ListDir(ctx context.Context, directory, path string) ([]files.Entry, error)
	Search(ctx context.Context, directory, query string, paths []string) (files.Matches, error)
	Read(ctx context.Context, directory, path string) (files.Text, error)
	ReadBase64(ctx context.Context, directory, path string) (string, error)
	Write(ctx context.Context, directory, path, text string) error
	Stat(ctx context.Context, directory, path string) (files.Info, error)
	Remove(ctx context.Context, directory, path string) error
	Rename(ctx context.Context, directory, from, to string) error
	Mkdir(ctx context.Context, directory, path string) error
	Copy(ctx context.Context, directory, from, to string) error
}

// daemonFiles routes file operations through the daemon RPC boundary. host is
// empty for this machine and names the remote machine for a remote project;
// the daemon's host router forwards non-empty hosts and strips the field before
// dispatching locally. directory is always an execution-side absolute path.
type daemonFiles struct {
	a    *App
	host string
}

// unavailableFiles fails every operation closed. It stands in for a project
// that is not loaded instead of falling back to this machine's disk.
type unavailableFiles struct{ err error }

func (f unavailableFiles) failure() error {
	if f.err != nil {
		return f.err
	}
	return errors.New("the project is not available")
}

func (f unavailableFiles) List(context.Context, string) (files.Tree, error) {
	return files.Tree{}, f.failure()
}

func (f unavailableFiles) ListDir(context.Context, string, string) ([]files.Entry, error) {
	return nil, f.failure()
}

func (f unavailableFiles) Search(context.Context, string, string, []string) (files.Matches, error) {
	return files.Matches{}, f.failure()
}

func (f unavailableFiles) Read(context.Context, string, string) (files.Text, error) {
	return files.Text{}, f.failure()
}

func (f unavailableFiles) ReadBase64(context.Context, string, string) (string, error) {
	return "", f.failure()
}

func (f unavailableFiles) Write(context.Context, string, string, string) error {
	return f.failure()
}

func (f unavailableFiles) Stat(context.Context, string, string) (files.Info, error) {
	return files.Info{}, f.failure()
}

func (f unavailableFiles) Remove(context.Context, string, string) error {
	return f.failure()
}

func (f unavailableFiles) Rename(context.Context, string, string, string) error {
	return f.failure()
}

func (f unavailableFiles) Mkdir(context.Context, string, string) error {
	return f.failure()
}

func (f unavailableFiles) Copy(context.Context, string, string, string) error {
	return f.failure()
}

// mapFilesError keeps the daemon's not_found distinguishable for callers that
// probe for free names, while every other failure crosses the wire unchanged.
func mapFilesError(err error) error {
	if err == nil {
		return nil
	}
	var pe *protocol.Error
	if errors.As(err, &pe) && pe.Code == protocol.CodeNotFound {
		return files.ErrNotFound
	}
	return err
}

// filesParams adds the host routing field to a files.* request. A local
// project sends an empty host so the daemon handles the call locally.
func (f daemonFiles) params(directory string, extra map[string]any) map[string]any {
	params := map[string]any{"host": f.host, "directory": directory}
	for k, v := range extra {
		params[k] = v
	}
	return params
}

func (f daemonFiles) call(ctx context.Context, method string, params map[string]any, out any) error {
	if err := f.a.daemonCall(ctx, method, params, out); err != nil {
		return mapFilesError(err)
	}
	return nil
}

func (f daemonFiles) List(ctx context.Context, directory string) (files.Tree, error) {
	var out files.Tree
	err := f.call(ctx, protocol.MethodFilesList, f.params(directory, nil), &out)
	return out, err
}

func (f daemonFiles) ListDir(ctx context.Context, directory, path string) ([]files.Entry, error) {
	var out []files.Entry
	err := f.call(ctx, protocol.MethodFilesListDir, f.params(directory, map[string]any{"path": path}), &out)
	return out, err
}

func (f daemonFiles) Search(ctx context.Context, directory, query string, paths []string) (files.Matches, error) {
	var out files.Matches
	err := f.call(ctx, protocol.MethodFilesSearch, f.params(directory, map[string]any{"query": query, "paths": paths}), &out)
	return out, err
}

func (f daemonFiles) Read(ctx context.Context, directory, path string) (files.Text, error) {
	var out files.Text
	err := f.call(ctx, protocol.MethodFilesRead, f.params(directory, map[string]any{"path": path}), &out)
	if isPayloadTooLarge(err) && filepath.IsLocal(path) {
		data, e := f.a.readBytes(ctx, f.host, filepath.Join(directory, path), 64<<20)
		if e != nil {
			return files.Text{}, e
		}
		return externalTextFromData(path, data), nil
	}
	return out, err
}

func (f daemonFiles) ReadBase64(ctx context.Context, directory, path string) (string, error) {
	var out files.Text
	err := f.call(ctx, protocol.MethodFilesRead, f.params(directory, map[string]any{"path": path, "base64": true}), &out)
	return out.Data, err
}

func (f daemonFiles) Write(ctx context.Context, directory, path, text string) error {
	if len(text) > protocol.MaxFrameBytes/7 && filepath.IsLocal(path) {
		return f.a.writeBytes(ctx, f.host, filepath.Join(directory, path), []byte(text))
	}
	return f.call(ctx, protocol.MethodFilesWrite, f.params(directory, map[string]any{"path": path, "text": text}), nil)
}

func (f daemonFiles) Stat(ctx context.Context, directory, path string) (files.Info, error) {
	var out files.Info
	err := f.call(ctx, protocol.MethodFilesStat, f.params(directory, map[string]any{"path": path}), &out)
	return out, err
}

func (f daemonFiles) Remove(ctx context.Context, directory, path string) error {
	return f.call(ctx, protocol.MethodFilesRemove, f.params(directory, map[string]any{"path": path}), nil)
}

func (f daemonFiles) Rename(ctx context.Context, directory, from, to string) error {
	return f.call(ctx, protocol.MethodFilesRename, f.params(directory, map[string]any{"from": from, "to": to}), nil)
}

func (f daemonFiles) Mkdir(ctx context.Context, directory, path string) error {
	return f.call(ctx, protocol.MethodFilesMkdir, f.params(directory, map[string]any{"path": path}), nil)
}

func (f daemonFiles) Copy(ctx context.Context, directory, from, to string) error {
	return f.call(ctx, protocol.MethodFilesCopy, f.params(directory, map[string]any{"from": from, "to": to}), nil)
}

// errProjectUnavailable is reported when file operations name a project the
// window does not know.
var errProjectUnavailable = errors.New("project is not available")

// externalFileTarget splits a path outside every project into the root
// directory and relative name a files.* call needs.
func externalFileTarget(path string) (string, string, error) {
	if path == "" {
		return "", "", fmt.Errorf("empty file path")
	}
	dir, base := filepath.Dir(path), filepath.Base(path)
	if base == "" || base == "." || base == string(filepath.Separator) {
		return "", "", fmt.Errorf("invalid file path %q", path)
	}
	return dir, base, nil
}

// projectFileTarget resolves an absolute path against a project root. It
// reports the slash-normalized relative path used by files.* RPC and false
// when the path is the root itself or escapes it.
func projectFileTarget(root, path string) (string, bool) {
	if root == "" {
		return "", false
	}
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// readExternalText reads a read-only file outside every project root through
// the local daemon, rooted at its own directory. The payload crosses the wire
// base64-encoded so invalid UTF-8 bytes stay detectable as binary instead of
// being replaced by JSON decoding. Large answers use bounded IPC chunks.
func (a *App) readExternalText(ctx context.Context, path string) (files.Text, error) {
	dir, base, err := externalFileTarget(path)
	if err != nil {
		return files.Text{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	svc := daemonFiles{a: a}
	encoded, baseErr := svc.ReadBase64(ctx, dir, base)
	if baseErr == nil {
		data, decodeErr := base64.StdEncoding.DecodeString(encoded)
		if decodeErr != nil {
			return files.Text{}, decodeErr
		}
		return externalTextFromData(path, data), nil
	}
	text, readErr := svc.Read(ctx, dir, base)
	if readErr == nil {
		text.Path = path
		// JSON replaces invalid UTF-8 bytes with U+FFFD, which changes the string
		// length; a mismatch against the daemon's byte count proves binary input.
		if !text.Binary && (!utf8.ValidString(text.Text) || len(text.Text) != text.Bytes) {
			text.Binary = true
		}
		return text, nil
	}
	if isPayloadTooLarge(baseErr) || isPayloadTooLarge(readErr) {
		// Read large external files over bounded RPC chunks.
		data, osErr := a.readBytes(ctx, "", path, 64<<20)
		if osErr != nil {
			return files.Text{}, osErr
		}
		return externalTextFromData(path, data), nil
	}
	return files.Text{}, readErr
}

// isPayloadTooLarge reports whether the daemon refused an answer that would
// overflow one transport frame.
func isPayloadTooLarge(err error) bool {
	var perr *protocol.Error
	return errors.As(err, &perr) && perr.Code == protocol.CodePayloadTooLarge
}

// externalTextFromData applies the reader's outside-file rules: keep at most
// MaxTextBytes, mark NUL or invalid UTF-8 as binary, and report the full size.
func externalTextFromData(path string, data []byte) files.Text {
	full := len(data)
	truncated := false
	if len(data) > files.MaxTextBytes {
		data = data[:files.MaxTextBytes]
		truncated = true
	}
	binary := bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data)
	return files.Text{
		Path:      path,
		Text:      string(data),
		Binary:    binary,
		Truncated: truncated,
		Bytes:     full,
		Lines:     1 + strings.Count(string(data), "\n"),
	}
}

// readExternalFileBytes reads a picture outside every project root through the
// local daemon, rooted at its own directory.
func (a *App) readExternalFileBytes(ctx context.Context, path string) ([]byte, error) {
	dir, base, err := externalFileTarget(path)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	b64, err := (daemonFiles{a: a}).ReadBase64(ctx, dir, base)
	if err != nil {
		if isPayloadTooLarge(err) {

			return a.readBytes(ctx, "", path, 64<<20)
		}
		return nil, err
	}
	return base64.StdEncoding.DecodeString(b64)
}
