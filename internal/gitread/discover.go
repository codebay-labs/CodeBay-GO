package gitread

import (
	"os"
	"path/filepath"
	"strings"
)

const (
	// DefaultRepoScanDepth is the default max directory depth used when
	// auto-discovering Git repositories inside a project folder.
	DefaultRepoScanDepth = 2
	// MinRepoScanDepth is the minimum allowed auto-discovery depth.
	MinRepoScanDepth = 1
	// MaxRepoScanDepth is the maximum allowed auto-discovery depth.
	MaxRepoScanDepth = 5
	// MaxDiscoveredRepos caps auto-discovered repositories per project root.
	MaxDiscoveredRepos = 64
)

// DiscoveredRepo describes one Git checkout found under a project root or
// explicitly configured by the user.
type DiscoveredRepo struct {
	Path string `json:"path"`
	Name string `json:"name"`
}

var defaultRepoIgnoreDirs = map[string]bool{
	"node_modules": true,
	"vendor":       true,
	"dist":         true,
	"build":        true,
	"target":       true,
	"__pycache__":  true,
	".venv":        true,
}

// NormalizeRepoScanDepth clamps depth into [MinRepoScanDepth, MaxRepoScanDepth],
// falling back to DefaultRepoScanDepth when depth <= 0.
func NormalizeRepoScanDepth(depth int) int {
	if depth <= 0 {
		return DefaultRepoScanDepth
	}
	if depth < MinRepoScanDepth {
		return MinRepoScanDepth
	}
	if depth > MaxRepoScanDepth {
		return MaxRepoScanDepth
	}
	return depth
}

// ParseCustomRepos splits newline- or comma-separated repository paths,
// trimming whitespace and removing duplicates while preserving order.
func ParseCustomRepos(raw string) []string {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == '\n' || r == '\r' || r == ','
	})
	var out []string
	seen := map[string]bool{}
	for _, f := range fields {
		s := strings.TrimSpace(f)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

func isGitCheckout(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil
}

func repoDisplayName(root, path string) string {
	cleanRoot := filepath.Clean(root)
	cleanPath := filepath.Clean(path)
	if cleanPath == cleanRoot {
		return filepath.Base(cleanPath)
	}
	if rel, err := filepath.Rel(cleanRoot, cleanPath); err == nil && rel != "." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && rel != ".." {
		return filepath.ToSlash(rel)
	}
	return filepath.Base(cleanPath)
}

func buildIgnoreSet(ignoreNames []string) map[string]bool {
	out := make(map[string]bool, len(defaultRepoIgnoreDirs)+len(ignoreNames))
	for k, v := range defaultRepoIgnoreDirs {
		out[k] = v
	}
	for _, raw := range ignoreNames {
		name := strings.TrimSpace(raw)
		if name == "" {
			continue
		}
		out[name] = true
	}
	return out
}

// DiscoverRepos returns the Git repositories for root.
//
// When customRepos is non-empty, only those user-specified paths (relative to
// root or absolute) that exist as Git checkouts are returned, skipping
// automatic directory scanning. Otherwise, root itself is returned if it is a
// checkout; else subdirectories up to maxDepth (default 2) are scanned while
// skipping hidden/ignored directories and stopping recursion inside matched
// repositories.
func DiscoverRepos(root string, maxDepth int, customRepos []string, ignoreNames []string) []DiscoveredRepo {
	cleanRoot := filepath.Clean(root)
	if len(customRepos) > 0 {
		repos := make([]DiscoveredRepo, 0, len(customRepos))
		seen := map[string]bool{}
		for _, raw := range customRepos {
			item := strings.TrimSpace(raw)
			if item == "" {
				continue
			}
			target := item
			if !filepath.IsAbs(target) {
				target = filepath.Join(cleanRoot, target)
			}
			target = filepath.Clean(target)
			if seen[target] {
				continue
			}
			seen[target] = true
			if info, err := os.Stat(target); err != nil || !info.IsDir() || !isGitCheckout(target) {
				continue
			}
			repos = append(repos, DiscoveredRepo{
				Path: target,
				Name: repoDisplayName(cleanRoot, target),
			})
		}
		return repos
	}

	if isGitCheckout(cleanRoot) {
		return []DiscoveredRepo{{Path: cleanRoot, Name: filepath.Base(cleanRoot)}}
	}

	limit := NormalizeRepoScanDepth(maxDepth)
	ignored := buildIgnoreSet(ignoreNames)
	repos := []DiscoveredRepo{}
	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		if depth > limit || len(repos) >= MaxDiscoveredRepos {
			return
		}
		kids, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, k := range kids {
			if len(repos) >= MaxDiscoveredRepos {
				return
			}
			name := k.Name()
			if !k.IsDir() || strings.HasPrefix(name, ".") || ignored[name] {
				continue
			}
			child := filepath.Join(dir, name)
			if isGitCheckout(child) {
				repos = append(repos, DiscoveredRepo{
					Path: child,
					Name: repoDisplayName(cleanRoot, child),
				})
				// Do not descend into subdirectories of a matched Git repository.
				continue
			}
			if depth < limit {
				walk(child, depth+1)
			}
		}
	}
	walk(cleanRoot, 1)
	return repos
}
