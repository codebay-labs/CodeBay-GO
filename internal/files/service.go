// Package files serves the project browser's facts: the file tree, a bounded
// search, and one file's text. Nothing here renders; a client draws what these
// answer.
package files

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/codebay-labs/codebay-go/internal/gitx"
)

// Limits are the ceilings a per-keystroke call cannot exceed. They are exported
// so a client can say "truncated" rather than guessing why the list ended.
const (
	// MaxEntries bounds a file tree; far past what a sidebar draws, but finite.
	MaxEntries = 20_000
	// MaxBytesPerFile is how much of a file a content search reads.
	MaxBytesPerFile = 1024 * 1024
	// MaxFilesRead bounds how many files one content search opens.
	MaxFilesRead = 3_000
	// MaxContentMatches bounds the content half of one search.
	MaxContentMatches = 200
	// MaxTextBytes bounds a preview read; past it the client shows the head and
	// says so.
	MaxTextBytes = 4 * 1024 * 1024
	// MaxAttachmentBytes bounds a whole-file read a client carries as payload,
	// such as an ACP image block; past it the file rides as a link instead.
	MaxAttachmentBytes = 8 << 20
)

var (
	// ErrNotADirectory means the path is missing or is a file.
	ErrNotADirectory = errors.New("files: not a directory")
	// ErrOutsideRoot rejects a path that escapes the tree it was asked about.
	ErrOutsideRoot = errors.New("files: path escapes the root")
	// ErrNotAFile means the path names a directory, which has no text to write.
	ErrNotAFile = errors.New("files: not a file")
	// ErrNotFound means the path does not exist in the tree.
	ErrNotFound = errors.New("files: not found")
	// ErrExists means the destination is already taken.
	ErrExists = errors.New("files: already exists")
)

// Tree is one directory's files, relative and "/"-separated.
type Tree struct {
	Root      string   `json:"root"`
	Paths     []string `json:"paths"`
	Truncated bool     `json:"truncated"`
}

// Matches is one search's answer: path matches first, then content-only ones.
type Matches struct {
	Name    []string `json:"name"`
	Content []string `json:"content"`
	// Truncated reports that a ceiling cut the answer, not that the files ended.
	Truncated bool `json:"truncated"`
}

// Text is one file's head as text, with the facts a reader needs to label it.
type Text struct {
	Path      string `json:"path"`
	Text      string `json:"text"`
	Binary    bool   `json:"binary"`
	Truncated bool   `json:"truncated"`
	Bytes     int    `json:"bytes"`
	// Lines is the number of lines kept, so a client can show "20,000 of …".
	Lines int `json:"lines"`
	// Data is the whole file base64-encoded, answered only to a base64 read.
	Data string `json:"data,omitempty"`
	// ModTime is the file's mtime in unix milliseconds: a reader compares it
	// to spot a disk change under an open buffer. Zero means "not reported".
	ModTime int64 `json:"modTime,omitempty"`
}

// Info is one entry's facts: what a client needs to name, place and date it.
type Info struct {
	Name    string `json:"name"`
	Dir     bool   `json:"dir"`
	Size    int64  `json:"size"`
	ModTime int64  `json:"modTime"`
}

// Service answers files.* methods. It is stateless: every call reads the disk,
// because a cache here would be wrong the moment an agent writes a file.
type Service struct {
	git *gitx.Runner
}

// New returns a service, or one without git (which falls back to walking).
func New() *Service {
	service := &Service{}
	if runner, err := gitx.NewRunner(); err == nil {
		service.git = runner
	}
	return service
}

// List returns every file under directory. Git is preferred when it can answer,
// because it is the only source that respects .gitignore; an empty git answer is
// a real answer and does not fall through to the filesystem.
func (s *Service) List(ctx context.Context, directory string) (Tree, error) {
	root, err := directoryRoot(directory)
	if err != nil {
		return Tree{}, err
	}
	paths, truncated := s.listWithGit(ctx, root)
	if paths == nil {
		paths, truncated = walk(root, MaxEntries)
	}
	unique := dedupeSort(paths)
	if len(unique) > MaxEntries {
		unique = unique[:MaxEntries]
		truncated = true
	}
	return Tree{Root: root, Paths: unique, Truncated: truncated}, nil
}

// Entry is one name inside a directory: the unit a lazy browser transfers, so
// opening a folder ships that level only, never its whole subtree.
type Entry struct {
	Name string `json:"name"`
	Dir  bool   `json:"dir"`
}

// skipDirEntry skips VCS internals and OS metadata that add noise to a project
// browser while keeping dotfiles and dot-directories (.config, .env, .idea…).
func skipDirEntry(name string) bool {
	return name == ".git" || name == ".DS_Store"
}

// skipWalkEntry additionally skips node_modules during full-tree fallback walks
// so a single frontend checkout cannot exhaust MaxEntries and hide siblings.
func skipWalkEntry(name string, isDir bool) bool {
	return skipDirEntry(name) || (isDir && name == "node_modules")
}

// ListDir returns one directory level, skipping only .git and .DS_Store. path
// is relative to directory, empty for the root level.
func (s *Service) ListDir(ctx context.Context, directory, path string) ([]Entry, error) {
	root, err := directoryRoot(directory)
	if err != nil {
		return nil, err
	}
	if path != "" {
		if root, err = resolveInside(root, path); err != nil {
			return nil, err
		}
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	out := make([]Entry, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if skipDirEntry(name) {
			continue
		}
		isDir := entry.IsDir()
		if entry.Type()&fs.ModeSymlink != 0 {
			if info, statErr := os.Stat(filepath.Join(root, name)); statErr == nil {
				isDir = info.IsDir()
			}
		}
		out = append(out, Entry{Name: name, Dir: isDir})
	}
	return out, nil
}

// listWithGit returns nil when git cannot answer at all: no git, not a
// repository, or a refusal. That is distinct from an empty list, which is a
// repository whose every file is ignored.
func (s *Service) listWithGit(ctx context.Context, root string) ([]string, bool) {
	if s.git == nil {
		return nil, false
	}
	output, err := s.git.Query(ctx, root, gitx.TierRead,
		"ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil || output.Status != 0 {
		return nil, false
	}
	var paths []string
	truncated := output.Truncated
	for _, record := range strings.Split(output.Stdout, string(rune(0))) {
		if record == "" {
			continue
		}
		relative := normalize(record)
		if relative == "" {
			continue
		}
		// git lists the index, including a tracked file deleted from the worktree;
		// the browser must draw only what is there.
		if info, statErr := os.Stat(filepath.Join(root, filepath.FromSlash(relative))); statErr == nil && !info.IsDir() {
			paths = append(paths, relative)
		}
		if len(paths) > MaxEntries*2 {
			truncated = true
			break
		}
	}
	return paths, truncated
}

// walk is the filesystem fallback: VCS internals, OS metadata, and
// node_modules are skipped while hidden configuration files remain searchable.
// Breadth-first, so the ceiling cuts the deepest leaves: a depth-first walk let
// one huge early-alphabet repository swallow every top-level sibling after it,
// and the sidebar drew only half the workspace.
func walk(root string, limit int) ([]string, bool) {
	var paths []string
	truncated := false
	queue := []string{root}
	for len(queue) > 0 && !truncated {
		dir := queue[0]
		queue = queue[1:]
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if skipWalkEntry(entry.Name(), entry.IsDir()) {
				continue
			}
			full := filepath.Join(dir, entry.Name())
			if entry.IsDir() {
				queue = append(queue, full)
				continue
			}
			relative, relErr := filepath.Rel(root, full)
			if relErr != nil {
				continue
			}
			paths = append(paths, filepath.ToSlash(relative))
			if len(paths) >= limit*2 {
				truncated = true
				break
			}
		}
	}
	return paths, truncated
}

// Search answers a query in two halves: a path matches by name when the query
// appears anywhere in it, and everything else is read (bounded) and matched
// case-insensitively. Binary and non-UTF-8 files are skipped rather than guessed.
func (s *Service) Search(ctx context.Context, directory, query string, paths []string) (Matches, error) {
	root, err := directoryRoot(directory)
	if err != nil {
		return Matches{}, err
	}
	needle := strings.TrimSpace(query)
	if needle == "" {
		return Matches{}, nil
	}
	if len(paths) == 0 {
		tree, listErr := s.List(ctx, root)
		if listErr != nil {
			return Matches{}, listErr
		}
		paths = tree.Paths
	}
	lowered := strings.ToLower(needle)
	var matches Matches
	var candidates []string
	for _, path := range paths {
		if strings.Contains(strings.ToLower(path), lowered) {
			matches.Name = append(matches.Name, path)
		} else {
			candidates = append(candidates, path)
		}
	}
	read := 0
	for _, path := range candidates {
		if err := ctx.Err(); err != nil {
			return matches, err
		}
		if len(matches.Content) >= MaxContentMatches || read >= MaxFilesRead {
			matches.Truncated = true
			break
		}
		read++
		data, readErr := readHead(filepath.Join(root, filepath.FromSlash(path)), MaxBytesPerFile)
		if readErr != nil || len(data) == 0 || bytes.IndexByte(data[:min(len(data), 8*1024)], 0) >= 0 {
			continue
		}
		if !utf8.Valid(data) {
			continue
		}
		if strings.Contains(strings.ToLower(string(data)), lowered) {
			matches.Content = append(matches.Content, path)
		}
	}
	return matches, nil
}

// Write replaces one file's text, inside the tree it was asked about. The file
// keeps its mode when it exists, and a new one is created with the directory's
// own: an editor saving a note must not leave it unreadable.
func (s *Service) Write(ctx context.Context, directory, path, text string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	root, err := directoryRoot(directory)
	if err != nil {
		return err
	}
	full, err := resolveInside(root, path)
	if err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	if info, err := os.Stat(full); err == nil {
		if info.IsDir() {
			return fmt.Errorf("%w: %s", ErrNotAFile, path)
		}
		mode = info.Mode().Perm()
	}
	// One write, through a temporary file beside it: a crash midway leaves the
	// old text rather than half of the new one.
	temp, err := os.CreateTemp(filepath.Dir(full), "."+filepath.Base(full)+".*")
	if err != nil {
		return err
	}
	name := temp.Name()
	defer func() { _ = os.Remove(name) }()
	if _, err := temp.WriteString(text); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(name, mode); err != nil {
		return err
	}
	return os.Rename(name, full)
}

// Read returns one file's head as text. A NUL in the head is the binary signal
// the preview uses: it separates text from binary without guessing encodings.
func (s *Service) Read(ctx context.Context, directory, path string) (Text, error) {
	root, err := directoryRoot(directory)
	if err != nil {
		return Text{}, err
	}
	full, err := resolveInside(root, path)
	if err != nil {
		return Text{}, err
	}
	data, err := readHead(full, MaxTextBytes)
	if err != nil {
		return Text{}, err
	}
	text := Text{Path: path, Bytes: len(data)}
	if info, serr := os.Stat(full); serr == nil {
		text.ModTime = info.ModTime().UnixMilli()
	}
	if bytes.IndexByte(data[:min(len(data), 8*1024)], 0) >= 0 {
		text.Binary = true
		return text, nil
	}
	if len(data) >= MaxTextBytes {
		text.Truncated = true
	}
	text.Text = string(data)
	text.Lines = strings.Count(text.Text, "\n") + 1
	return text, nil
}

// ReadBase64 returns one whole file base64-encoded: a payload the client must
// carry itself (an ACP image block) cannot ride on the preview's text head.
func (s *Service) ReadBase64(ctx context.Context, directory, path string) (string, error) {
	root, err := directoryRoot(directory)
	if err != nil {
		return "", err
	}
	full, err := resolveInside(root, path)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return "", err
	}
	if len(data) > MaxAttachmentBytes {
		return "", fmt.Errorf("files: %s is over %d bytes", path, MaxAttachmentBytes)
	}
	return base64.StdEncoding.EncodeToString(data), nil
}

// Stat answers one entry's facts; a missing path is ErrNotFound so a client
// can tell "gone" from "unreadable" across the wire.
func (s *Service) Stat(ctx context.Context, directory, path string) (Info, error) {
	if err := ctx.Err(); err != nil {
		return Info{}, err
	}
	root, err := directoryRoot(directory)
	if err != nil {
		return Info{}, err
	}
	full, err := resolveInside(root, path)
	if err != nil {
		return Info{}, err
	}
	info, err := os.Stat(full)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Info{}, fmt.Errorf("%w: %s", ErrNotFound, path)
		}
		return Info{}, err
	}
	return Info{Name: info.Name(), Dir: info.IsDir(), Size: info.Size(), ModTime: info.ModTime().UnixMilli()}, nil
}

// Remove deletes one entry and everything under it.
func (s *Service) Remove(ctx context.Context, directory, path string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	root, err := directoryRoot(directory)
	if err != nil {
		return err
	}
	full, err := resolveInside(root, path)
	if err != nil {
		return err
	}
	return os.RemoveAll(full)
}

// Rename moves one entry inside the tree; a taken destination is refused
// because os.Rename would silently replace a file.
func (s *Service) Rename(ctx context.Context, directory, from, to string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	root, err := directoryRoot(directory)
	if err != nil {
		return err
	}
	src, err := resolveInside(root, from)
	if err != nil {
		return err
	}
	dst, err := resolveInside(root, to)
	if err != nil {
		return err
	}
	if _, err := os.Stat(dst); err == nil {
		return fmt.Errorf("%w: %s", ErrExists, to)
	}
	return os.Rename(src, dst)
}

// Mkdir makes a folder and any missing parents.
func (s *Service) Mkdir(ctx context.Context, directory, path string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	root, err := directoryRoot(directory)
	if err != nil {
		return err
	}
	full, err := resolveInside(root, path)
	if err != nil {
		return err
	}
	return os.MkdirAll(full, 0o755)
}

// Copy duplicates one entry inside the tree: a file keeps its mode, a folder
// copies whole.
// shortcut: os.CopyFS has no entry ceiling; a huge folder copies slowly --
// add a MaxEntries cut if that ever hurts.
func (s *Service) Copy(ctx context.Context, directory, from, to string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	root, err := directoryRoot(directory)
	if err != nil {
		return err
	}
	src, err := resolveInside(root, from)
	if err != nil {
		return err
	}
	dst, err := resolveInside(root, to)
	if err != nil {
		return err
	}
	if _, err := os.Stat(dst); err == nil {
		return fmt.Errorf("%w: %s", ErrExists, to)
	}
	info, err := os.Stat(src)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%w: %s", ErrNotFound, from)
		}
		return err
	}
	if info.IsDir() {
		return os.CopyFS(dst, os.DirFS(src))
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, info.Mode().Perm())
}

func directoryRoot(directory string) (string, error) {
	absolute, err := filepath.Abs(directory)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(absolute)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("%w: %s", ErrNotADirectory, directory)
	}
	return absolute, nil
}

// resolveInside refuses a path that would read outside the tree it was asked
// about: a client sending "../" must not become a file read of its choice.
func resolveInside(root, path string) (string, error) {
	cleaned := filepath.Clean(filepath.FromSlash(path))
	if cleaned == "." || filepath.IsAbs(cleaned) || strings.HasPrefix(cleaned, "..") {
		return "", fmt.Errorf("%w: %s", ErrOutsideRoot, path)
	}
	full := filepath.Join(root, cleaned)
	relative, err := filepath.Rel(root, full)
	if err != nil || strings.HasPrefix(relative, "..") {
		return "", fmt.Errorf("%w: %s", ErrOutsideRoot, path)
	}
	return full, nil
}

func readHead(path string, limit int) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	buffer := make([]byte, limit)
	n, err := file.Read(buffer)
	// An empty file answers EOF with nothing read: that is its text, not a
	// failure a reader should show in red.
	if err != nil && n == 0 && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return buffer[:n], nil
}

func normalize(path string) string {
	normalized := strings.ReplaceAll(path, string(rune(92)), "/")
	normalized = strings.TrimPrefix(normalized, "./")
	return normalized
}

// dedupeSort sorts ascending by byte order, not a localized compare: paths are
// machine text, and a list that reorders between machines is one nobody learns.
func dedupeSort(paths []string) []string {
	seen := make(map[string]struct{}, len(paths))
	out := make([]string, 0, len(paths))
	for _, path := range paths {
		if _, ok := seen[path]; ok {
			continue
		}
		seen[path] = struct{}{}
		out = append(out, path)
	}
	sort.Strings(out)
	return out
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
