package gitread

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// RemoteFS is a host-bound, read-only POSIX filesystem view. Callers must
// retain the host authorization and cancellation boundary for each operation.
type RemoteFS interface {
	ReadDir(context.Context, string) ([]fs.DirEntry, error)
	Stat(context.Context, string) (fs.FileInfo, error)
}

// DiscoverRemoteRepos scans an already authorized host using one directory
// listing per visited directory. It never follows descendant symlink entries
// or performs per-candidate git subprocesses. A finite traversal budget is an
// error, not an apparently complete but silently truncated repository list.
func (r Reader) DiscoverRemoteRepos(ctx context.Context, root string, maxDepth int, customRepos, ignoreNames []string) ([]DiscoveredRepo, error) {
	if r.RemoteFS == nil {
		return nil, protocol.Errorf(protocol.CodeHostUnavailable, "remote repository discovery requires SFTP")
	}
	if !path.IsAbs(root) || strings.ContainsRune(root, 0) {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "remote repository directory must be an absolute POSIX path")
	}
	root = path.Clean(root)
	repos := []DiscoveredRepo{}
	add := func(dir string) {
		name := path.Base(dir)
		if dir != root && strings.HasPrefix(dir, strings.TrimSuffix(root, "/")+"/") {
			name = strings.TrimPrefix(dir, strings.TrimSuffix(root, "/")+"/")
		}
		repos = append(repos, DiscoveredRepo{Path: dir, Name: name})
	}
	isRepo := func(entries []fs.DirEntry) bool {
		for _, ent := range entries {
			if ent.Name() == ".git" && ent.Type()&fs.ModeSymlink == 0 {
				return true
			}
		}
		return false
	}
	const maxDirectories = 512
	visited := 0
	read := func(dir string) ([]fs.DirEntry, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		visited++
		if visited > maxDirectories {
			return nil, fmt.Errorf("remote repository discovery exceeded %d directories; lower the scan depth or configure repositories explicitly", maxDirectories)
		}
		entries, err := r.RemoteFS.ReadDir(ctx, dir)
		if err != nil {
			return nil, err
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		return entries, nil
	}
	if len(customRepos) > 0 {
		if len(customRepos) > MaxDiscoveredRepos {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "too many configured repositories")
		}
		seen := map[string]bool{}
		for _, item := range customRepos {
			dir := strings.TrimSpace(item)
			if dir == "" {
				continue
			}
			if strings.ContainsRune(dir, 0) {
				return nil, protocol.Errorf(protocol.CodeInvalidParams, "invalid repository path")
			}
			if !path.IsAbs(dir) {
				clean := path.Clean(dir)
				if clean == ".." || strings.HasPrefix(clean, "../") {
					return nil, protocol.Errorf(protocol.CodeInvalidParams, "relative repository path escapes the project")
				}
				dir = path.Join(root, clean)
			}
			dir = path.Clean(dir)
			if seen[dir] {
				continue
			}
			seen[dir] = true
			entries, err := read(dir)
			if err != nil {
				if isMissingRemoteDir(err) {
					continue
				}
				return nil, err
			}
			if isRepo(entries) {
				add(dir)
			}
		}
		return repos, nil
	}
	ignored := buildIgnoreSet(ignoreNames)
	depthLimit := NormalizeRepoScanDepth(maxDepth)
	var scan func(string, int) error
	scan = func(dir string, depth int) error {
		if len(repos) >= MaxDiscoveredRepos {
			return nil
		}
		entries, err := read(dir)
		if err != nil {
			return err
		}
		if isRepo(entries) {
			add(dir)
			return nil
		}
		if depth >= depthLimit {
			return nil
		}
		for _, ent := range entries {
			name := ent.Name()
			if !ent.IsDir() || strings.HasPrefix(name, ".") || ignored[name] || name != path.Base(name) || strings.ContainsRune(name, 0) {
				continue
			}
			if len(repos) >= MaxDiscoveredRepos {
				break
			}
			if err := scan(path.Join(dir, name), depth+1); err != nil {
				if isMissingRemoteDir(err) {
					continue
				}
				return err
			}
		}
		return nil
	}
	if err := scan(root, 0); err != nil {
		return nil, err
	}
	return repos, nil
}

func isMissingRemoteDir(err error) bool {
	// Filesystem or protocol-level not-found is normal for stale custom paths.
	// Never suppress host_unavailable, cancellation or transport failures.
	var pe *protocol.Error
	return errors.Is(err, fs.ErrNotExist) || (errors.As(err, &pe) && pe.Code == protocol.CodeNotFound)
}
