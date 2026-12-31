package channelsapi

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// A nested list may name a versioned cache once, then list files relative
// to it. Only use a unique inline reference in the stored message.
func messageCacheDirectory(body, child string) string {
	if !filepath.IsLocal(child) || strings.ContainsAny(child, "\\`\r\n") || filepath.ToSlash(filepath.Clean(child)) != child {
		return ""
	}
	token := "`" + child + "`"
	if strings.Count(body, token) != 1 {
		return ""
	}
	before, _, _ := strings.Cut(body, token)
	lines := strings.Split(before, "\n")
	indent := func(line string) int { return len(line) - len(strings.TrimLeft(line, " \t")) }
	depth := indent(lines[len(lines)-1])
	for i := len(lines) - 2; i >= 0; i-- {
		line := lines[i]
		if strings.TrimSpace(line) == "" || indent(line) >= depth {
			continue
		}
		// Stop at the nearest parent. Never borrow another section's directory.
		spans := strings.Split(line, "`")
		if len(spans) != 3 {
			return ""
		}
		dir, ok := strings.CutPrefix(spans[1], "~/")
		dir = strings.TrimSuffix(dir, "/")
		if !ok || !strings.Contains(dir, "/plugins/cache/") || strings.ContainsAny(dir, "\\:") || !filepath.IsLocal(dir) || filepath.ToSlash(filepath.Clean(dir)) != dir {
			return ""
		}
		return dir
	}
	return ""
}

// Expand only the final directory component. Never glob or search recursively.
func resolveMessageCache(dir string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	root, err := os.OpenRoot(home)
	if err != nil {
		return "", err
	}
	defer root.Close()
	parent, name := filepath.Split(filepath.FromSlash(dir))
	prefix, abbr := strings.CutSuffix(name, "…")
	if !abbr {
		prefix, abbr = strings.CutSuffix(name, "...")
	}
	if abbr {
		if prefix == "" {
			return "", files.ErrInvalid
		}
		folder, err := root.Open(parent)
		if err != nil {
			return "", files.ErrNotFound
		}
		defer folder.Close()
		const maxEntries = 256
		entries, err := folder.ReadDir(maxEntries + 1)
		if err != nil || len(entries) > maxEntries {
			return "", files.ErrInvalid
		}
		name = ""
		for _, entry := range entries {
			if !entry.IsDir() || !strings.HasPrefix(entry.Name(), prefix) {
				continue
			}
			if name != "" {
				return "", protocol.Errorf(protocol.CodeConflict, "multiple directories match the abbreviated path")
			}
			name = entry.Name()
		}
		if name == "" {
			return "", files.ErrNotFound
		}
	}
	candidate := filepath.Join(home, parent, name)
	real, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", files.ErrNotFound
	}
	realHome, err := filepath.EvalSymlinks(home)
	if err != nil || real != filepath.Join(realHome, parent, name) {
		return "", files.ErrOutsideRoot
	}
	return real, nil
}
