package acpservice

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

var (
	npxLockMu sync.Mutex
	npxLocks  = map[string]*sync.Mutex{}

	// Matches npm ENOENT paths pointing at <cache>/_npx/<hash>/package.json.
	npxPathRe = regexp.MustCompile(`(?i)([A-Za-z]:)?([^\s'"` + "`" + `]*?[/\\]_npx[/\\]([0-9a-fA-F_-]+)[/\\]package\.json)`)
)

func isNPXArgv(argv []string) bool {
	if len(argv) == 0 {
		return false
	}
	base := strings.ToLower(filepath.Base(argv[0]))
	return base == "npx" || base == "npx.cmd" || base == "npx.exe"
}

// npxLockKey derives a serialization key from the package argument so two
// concurrent sessions never populate the same _npx/<hash> directory at once.
func npxLockKey(argv []string) string {
	for i := 1; i < len(argv); i++ {
		arg := strings.TrimSpace(argv[i])
		if arg == "" || strings.HasPrefix(arg, "-") {
			continue
		}
		return arg
	}
	return "__default__"
}

func acquireNPXInitLock(argv []string) func() {
	key := npxLockKey(argv)
	npxLockMu.Lock()
	mu := npxLocks[key]
	if mu == nil {
		mu = &sync.Mutex{}
		npxLocks[key] = mu
	}
	npxLockMu.Unlock()
	mu.Lock()
	return mu.Unlock
}

func lookupEnv(env []string, name string) string {
	prefix := name + "="
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			return strings.TrimPrefix(entry, prefix)
		}
	}
	return ""
}

func npxCacheRoot(env []string) string {
	source := env
	if len(source) == 0 {
		source = os.Environ()
	}
	for _, key := range []string{"npm_config_cache", "NPM_CONFIG_CACHE"} {
		if v := strings.TrimSpace(lookupEnv(source, key)); v != "" {
			return filepath.Join(v, "_npx")
		}
	}
	home := strings.TrimSpace(lookupEnv(source, "HOME"))
	if home == "" {
		if h, err := os.UserHomeDir(); err == nil {
			home = h
		}
	}
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".npm", "_npx")
}

// isSafeNPXHashDir validates that dir is strictly <parent>/_npx/<hash> with no
// traversal segments.
func isSafeNPXHashDir(dir string) bool {
	if dir == "" || strings.Contains(dir, "..") {
		return false
	}
	norm := strings.ReplaceAll(dir, `\`, "/")
	norm = strings.TrimRight(norm, "/")
	idx := strings.LastIndex(norm, "/")
	if idx <= 0 {
		return false
	}
	hashName := norm[idx+1:]
	if hashName == "" || hashName == "." || hashName == ".." {
		return false
	}
	for i := 0; i < len(hashName); i++ {
		c := hashName[i]
		ok := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F') || c == '_' || c == '-'
		if !ok {
			return false
		}
	}
	rest := norm[:idx]
	pIdx := strings.LastIndex(rest, "/")
	var parent string
	if pIdx >= 0 {
		parent = rest[pIdx+1:]
	} else {
		parent = rest
	}
	return parent == "_npx"
}

// cleanBrokenNPXDirs removes incomplete _npx/<hash> directories left behind by
// an interrupted npx install (missing package.json). Caller must hold the npx
// init lock so an in-flight install is never disturbed.
func cleanBrokenNPXDirs(env []string) int {
	root := npxCacheRoot(env)
	if root == "" {
		return 0
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return 0
	}
	removed := 0
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(root, entry.Name())
		if !isSafeNPXHashDir(dir) {
			continue
		}
		pkg := filepath.Join(dir, "package.json")
		_, pkgErr := os.Stat(pkg)
		_, lockErr := os.Stat(filepath.Join(dir, "concurrency.lock"))
		_, binErr := os.Stat(filepath.Join(dir, "node_modules", ".bin"))
		incompleteLocked := lockErr == nil && os.IsNotExist(binErr)
		if os.IsNotExist(pkgErr) || incompleteLocked {
			if os.RemoveAll(dir) == nil {
				removed++
			}
		}
	}
	return removed
}

// extractBrokenNPXDir returns the corrupted _npx/<hash> directory reported by
// npm ENOENT stderr, or "" if stderr does not match or fails safety checks.
func extractBrokenNPXDir(stderr string) string {
	lower := strings.ToLower(stderr)
	if !strings.Contains(lower, "enoent") || !strings.Contains(lower, "_npx") {
		return ""
	}
	for _, match := range npxPathRe.FindAllStringSubmatch(stderr, -1) {
		full := match[1] + match[2]
		sepIdx := strings.LastIndexAny(full, `/\`)
		if sepIdx <= 0 {
			continue
		}
		dir := full[:sepIdx]
		if isSafeNPXHashDir(dir) {
			return dir
		}
	}
	return ""
}
