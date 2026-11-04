package gitread

import (
	"os"
	"path/filepath"
	"strings"
)

// CurrentBranch reads the checked-out branch from the repository's own metadata.
//
// A file read rather than a git invocation: the branch *name* is one small file
// away, and a process per project is not worth it. Nothing here fails loudly — a
// project directory is frequently not a repository at all.
func CurrentBranch(directory string) (string, bool) {
	headFile, ok := headFile(directory)
	if !ok {
		return "", false
	}
	contents, err := os.ReadFile(headFile)
	if err != nil {
		return "", false
	}
	branch, ok := BranchNameFromHead(string(contents))
	return branch, ok
}

// BranchNameFromHead reads a HEAD file's contents: the short SHA when HEAD is
// detached, or the branch name of a symbolic ref.
func BranchNameFromHead(contents string) (string, bool) {
	trimmed := strings.TrimSpace(contents)
	if trimmed == "" {
		return "", false
	}
	if !strings.HasPrefix(trimmed, "ref:") {
		// Detached HEAD: seven characters is the abbreviation everything else prints.
		runes := []rune(trimmed)
		if len(runes) > 7 {
			runes = runes[:7]
		}
		return string(runes), true
	}
	reference := strings.TrimSpace(strings.TrimPrefix(trimmed, "ref:"))
	if reference == "" {
		return "", false
	}
	// Only local heads carry a branch *name*; anything else (a remote ref, a tag)
	// is shown as the path git itself stores, which is more useful than nothing.
	return strings.TrimPrefix(reference, "refs/heads/"), true
}

// IsRepositoryRoot reports whether path is itself the root of a repository. A
// file check rather than git rev-parse: this runs once per subdirectory while a
// workspace folder is scanned, and .git answers the question with no process.
func IsRepositoryRoot(path string) bool {
	_, err := os.Stat(filepath.Join(path, ".git"))
	return err == nil
}

// headFile follows the "gitdir:" indirection git writes for worktrees and
// submodules, where .git is a small file pointing at the real object directory
// instead of a directory of its own.
func headFile(directory string) (string, bool) {
	dotGit := filepath.Join(directory, ".git")
	info, err := os.Stat(dotGit)
	if err != nil {
		return "", false
	}
	if info.IsDir() {
		return filepath.Join(dotGit, "HEAD"), true
	}

	contents, err := os.ReadFile(dotGit)
	if err != nil {
		return "", false
	}
	var target string
	for _, line := range strings.Split(string(contents), "\n") {
		if value, found := strings.CutPrefix(line, "gitdir:"); found {
			target = strings.TrimSpace(value)
			break
		}
	}
	if target == "" {
		return "", false
	}
	// Usually absolute, but the format allows a relative one, resolved against the
	// directory holding .git.
	if !filepath.IsAbs(target) {
		target = filepath.Join(directory, target)
	}
	return filepath.Join(target, "HEAD"), true
}
