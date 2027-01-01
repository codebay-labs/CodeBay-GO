package snapshot

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	auditFiles         = 4096
	auditFileBytes     = 256 << 10
	auditBaselineBytes = 8 << 20
	auditResultBytes   = 2 << 20
	auditSessions      = 8
)

type AuditChange struct {
	Path, Operation, BeforeBlob, AfterBlob, PatchBlob string
	Added, Removed                                    int
	BeforeSize, AfterSize                             int64
	BeforeDigest, AfterDigest, OmissionReason         string
}
type AuditResult struct {
	Changes                       []AuditChange
	Blobs                         map[string][]byte
	Coverage                      string
	Ambiguous                     bool
	NestedObserved, NestedOmitted int
}
type auditFile struct {
	data []byte
	hash string
	mode fs.FileMode
}
type auditMeta struct {
	size     int64
	mod      time.Time
	mode     fs.FileMode
	digest   string
	omission string
}
type auditTree struct {
	meta                map[string]auditMeta
	files               map[string]auditFile
	unavailable         map[string]bool
	partial, incomplete bool
	nested              bool
	repos               map[string]*auditSession
	nestedCount         int
}
type auditSession struct {
	tree                 string
	identity             fs.FileInfo
	dir                  string
	before               auditTree
	started              time.Time
	ambiguous, finishing bool
}

// Auditor retains only bounded local, short-lived baselines. The final reply
// contains changed files only, never the whole baseline or unrelated workspace.
type Auditor struct {
	mu       sync.Mutex
	sessions map[string]*auditSession
}

var DefaultAuditor = NewAuditor()

func NewAuditor() *Auditor { return &Auditor{sessions: map[string]*auditSession{}} }
func auditOverlap(a, b string) bool {
	if a == b {
		return true
	}
	a, b = filepath.Clean(a), filepath.Clean(b)
	return strings.HasPrefix(a, b+string(filepath.Separator)) || strings.HasPrefix(b, a+string(filepath.Separator))
}
func (a *Auditor) Begin(ctx context.Context, dir string) (string, error) {
	return a.BeginTree(ctx, dir, "")
}
func (a *Auditor) BeginTree(ctx context.Context, dir, tree string) (string, error) {
	if !filepath.IsAbs(dir) {
		return "", fmt.Errorf("audit directory must be absolute")
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	resolved = filepath.Clean(resolved)
	home, _ := os.UserHomeDir()
	if auditExcluded(resolved) || filepath.Dir(resolved) == resolved || (home != "" && auditOverlap(resolved, home) && (resolved == home || strings.HasPrefix(home, resolved+string(filepath.Separator)))) {
		return "", fmt.Errorf("audit scope too broad")
	}
	var b [16]byte
	if _, err = rand.Read(b[:]); err != nil {
		return "", err
	}
	id := hex.EncodeToString(b[:])
	identity, err := os.Stat(resolved)
	if err != nil || !identity.IsDir() {
		return "", fmt.Errorf("audit directory unavailable")
	}
	if tree != "" && validateTreeHash(tree) != nil {
		return "", fmt.Errorf("invalid audit tree")
	}
	s := &auditSession{dir: resolved, identity: identity, tree: tree, started: time.Now()}
	a.mu.Lock()
	for k, v := range a.sessions {
		if time.Since(v.started) > time.Hour {
			delete(a.sessions, k)
		}
	}
	if len(a.sessions) >= auditSessions {
		a.mu.Unlock()
		return "", fmt.Errorf("audit capacity reached")
	}
	for _, v := range a.sessions {
		if auditOverlap(v.dir, resolved) {
			s.ambiguous = true
			v.ambiguous = true
		}
	}
	a.sessions[id] = s
	a.mu.Unlock()
	var before auditTree
	if tree == "" {
		before = auditRead(ctx, resolved, identity)
	}
	a.mu.Lock()
	s.before = before
	a.mu.Unlock()
	time.AfterFunc(time.Hour, func() { a.Discard(id) })
	return id, nil
}
func (a *Auditor) Finish(ctx context.Context, id string) AuditResult {
	return a.FinishTree(ctx, id, "")
}
func (a *Auditor) FinishTree(ctx context.Context, id, tree string) AuditResult {
	a.mu.Lock()
	s := a.sessions[id]
	if s == nil || s.finishing {
		a.mu.Unlock()
		return AuditResult{Coverage: "baseline_unavailable", Ambiguous: true}
	}
	s.finishing = true
	before := s.before
	a.mu.Unlock()
	var res AuditResult
	if s.tree != "" {
		res = auditGitDiff(ctx, s, tree)
	} else {
		after := auditRead(ctx, s.dir, s.identity)
		res = auditCompare(before, after)
		mergeNestedAudit(ctx, &res, before, after)
	}
	a.mu.Lock()
	ambiguous := s.ambiguous
	delete(a.sessions, id)
	a.mu.Unlock()
	res.Ambiguous = ambiguous
	return res
}
func (a *Auditor) Discard(id string) { a.mu.Lock(); delete(a.sessions, id); a.mu.Unlock() }

func auditExcluded(rel string) bool {
	for _, part := range strings.Split(strings.ToLower(filepath.ToSlash(rel)), "/") {
		switch part {
		case ".git", ".ssh", ".aws", ".gnupg", ".config", ".codex", ".claude", ".agent", ".codebay", ".codebay-worktrees", "node_modules", "vendor", ".venv", "venv", "__pycache__", "build", "dist", "target", "coverage", ".cache", ".idea", ".gradle", ".next", "secrets", "credentials", "kubeconfig", "id_rsa", "id_ed25519", ".netrc", ".npmrc", ".pypirc", "auth.json", "credentials.json", "service-account.json":
			return true
		}
		if strings.HasPrefix(part, ".env") || strings.Contains(part, "secret") || strings.Contains(part, "credential") || strings.HasSuffix(part, ".pem") || strings.HasSuffix(part, ".key") || strings.HasSuffix(part, ".p12") || strings.HasSuffix(part, ".pfx") || strings.HasSuffix(part, ".sqlite") || strings.HasSuffix(part, ".db") || strings.HasSuffix(part, ".log") {
			return true
		}
	}
	return false
}

var auditSecret = regexp.MustCompile(`(?im)(-----BEGIN [A-Z ]*PRIVATE KEY-----|(?:Bearer|Basic)\s+[A-Za-z0-9_+/=.-]{12,}|https?://[^\s/:]+:[^\s/@]+@|\b(?:sk-[A-Za-z0-9_-]{16,}|gh[pousr]_[A-Za-z0-9_]{20,}|AKIA[A-Z0-9]{16}|github_pat_[A-Za-z0-9_]{20,}|xox[baprs]-[A-Za-z0-9-]{12,}|eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+)\b|(?:password|passwd|api[_-]?key|access[_-]?token|client[_-]?secret|authorization|cookie|token|secret|credential)\s*["']?\s*[:=]\s*["']?[^\s"'$,{}]{6,})`)

func auditHash(b []byte) string { x := sha256.Sum256(b); return hex.EncodeToString(x[:]) }
func auditRead(ctx context.Context, dir string, identity fs.FileInfo) auditTree {
	ctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	t := auditTree{files: map[string]auditFile{}, unavailable: map[string]bool{}, meta: map[string]auditMeta{}, repos: map[string]*auditSession{}}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.partial = true
		t.incomplete = true
		return t
	}
	defer root.Close()
	current, e := root.Stat(".")
	if e != nil || !os.SameFile(identity, current) {
		t.partial = true
		t.incomplete = true
		return t
	}
	// Git ignore semantics are applied only to this directory, not its entire repository.
	var allowed map[string]bool
	if _, err := gitTopLevel(ctx, dir); err == nil {
		cmd := exec.CommandContext(ctx, "git", "-c", "core.quotepath=false", "ls-files", "-z", "--cached", "--others", "--exclude-standard", "--", ".")
		cmd.Dir = dir
		stdout, e := cmd.StdoutPipe()
		if e != nil || cmd.Start() != nil {
			t.partial = true
			t.incomplete = true
			return t
		}
		raw, e := io.ReadAll(io.LimitReader(stdout, 1<<20+1))
		if len(raw) > 1<<20 {
			_ = cmd.Process.Kill()
		}
		w := cmd.Wait()
		if e != nil || w != nil || len(raw) > 1<<20 {
			t.partial = true
			t.incomplete = true
			return t
		}
		allowed = map[string]bool{}
		for _, p := range strings.Split(string(raw), "\x00") {
			if p != "" {
				allowed[filepath.ToSlash(p)] = true
			}
		}
	} else if auditHasGitMarker(dir) || ctx.Err() != nil {
		t.partial = true
		t.incomplete = true
		return t
	}

	n, total := 0, 0
	err = auditWalk(root, ".", func(rel string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			t.partial = true
			t.incomplete = true
			return nil
		}
		if rel == "." {
			return nil
		}
		n++
		if n > auditFiles {
			return fmt.Errorf("audit path limit")
		}
		if strings.Count(rel, "/") > 32 {
			t.partial = true
			t.unavailable[filepath.ToSlash(rel)] = true
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if len(rel) > 512 || strings.ContainsAny(rel, "\\\x00\n\r") || auditExcluded(rel) {
			t.unavailable[filepath.ToSlash(rel)] = true
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if _, err := root.Lstat(filepath.Join(rel, ".git")); err == nil {
				t.partial = true
				t.nested = true
				t.nestedCount++
				// A small bounded subset of nested repositories may use the same
				// existing temp-index checkpoint path; never scan an entire monorepo farm.
				if allowed == nil && t.nestedCount <= 4 && ctx.Err() == nil {
					nestedDir := filepath.Join(dir, filepath.FromSlash(rel))
					identity, e := root.Stat(rel)
					if e == nil {
						tree, e := Capture(ctx, nestedDir)
						if e == nil && tree != "" {
							t.repos[rel] = &auditSession{dir: nestedDir, identity: identity, tree: tree}
						}
					}
				}
				t.unavailable[filepath.ToSlash(rel)] = true
				return fs.SkipDir
			}
			return nil
		}
		if allowed != nil && !allowed[filepath.ToSlash(rel)] {
			t.unavailable[filepath.ToSlash(rel)] = true
			return nil
		}
		original, e := root.Lstat(rel)
		if e != nil {
			t.partial = true
			t.unavailable[filepath.ToSlash(rel)] = true
			return nil
		}
		if !original.Mode().IsRegular() {
			t.unavailable[filepath.ToSlash(rel)] = true
			return nil
		}
		if original.Size() > auditFileBytes || total+int(original.Size()) > auditBaselineBytes {
			t.meta[filepath.ToSlash(rel)] = auditMeta{size: original.Size(), mod: original.ModTime(), mode: original.Mode().Perm(), omission: "capture_limit"}
			t.partial = true
			t.unavailable[filepath.ToSlash(rel)] = true
			return nil
		}
		f, e := openAuditFile(root, rel)
		if e != nil {
			t.partial = true
			t.unavailable[filepath.ToSlash(rel)] = true
			return nil
		}
		defer f.Close()
		st, e := f.Stat()
		if e != nil || !os.SameFile(original, st) || !st.Mode().IsRegular() {
			t.partial = true
			t.unavailable[filepath.ToSlash(rel)] = true
			return nil
		}
		data, e := io.ReadAll(io.LimitReader(f, auditFileBytes+1))
		now, e2 := root.Lstat(rel)
		if e != nil || e2 != nil || !os.SameFile(st, now) || now.Size() != int64(len(data)) || !now.ModTime().Equal(st.ModTime()) || len(data) > auditFileBytes || total+len(data) > auditBaselineBytes {
			t.partial = true
			t.unavailable[filepath.ToSlash(rel)] = true
			return nil
		}
		total += len(data)
		if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 || auditSecret.Match(data) {
			t.partial = true
			t.unavailable[filepath.ToSlash(rel)] = true
			return nil
		}
		t.files[filepath.ToSlash(rel)] = auditFile{data: data, hash: auditHash(data), mode: st.Mode().Perm()}
		return nil
	})
	if err != nil {
		t.partial = true
		t.incomplete = true
	}
	return t
}

// Stream directory entries in bounded batches instead of letting WalkDir load a
// directory containing millions of entries before checking the audit budget.
func auditWalk(root *os.Root, dir string, visit fs.WalkDirFunc) error {
	f, err := openAuditFile(root, dir)
	if err != nil {
		return visit(dir, nil, err)
	}
	defer f.Close()
	for {
		entries, readErr := f.ReadDir(64)
		for _, d := range entries {
			p := filepath.ToSlash(filepath.Join(dir, d.Name()))
			e := visit(p, d, nil)
			if e == fs.SkipDir {
				continue
			}
			if e != nil {
				return e
			}
			if d.IsDir() {
				if e = auditWalk(root, p, visit); e != nil {
					return e
				}
			}
		}
		if readErr == io.EOF {
			return nil
		}
		if readErr != nil {
			return visit(dir, nil, readErr)
		}
	}
}
func auditHasGitMarker(dir string) bool {
	for p := dir; ; p = filepath.Dir(p) {
		if _, err := os.Lstat(filepath.Join(p, ".git")); err == nil {
			return true
		} else if !os.IsNotExist(err) {
			return true
		}
		if filepath.Dir(p) == p {
			return false
		}
	}
}
func (t auditTree) unknown(p string) bool {
	if t.incomplete {
		return true
	}
	for q := p; q != "."; q = filepath.ToSlash(filepath.Dir(q)) {
		if t.unavailable[q] {
			return true
		}
	}
	return false
}
func auditCompare(before, after auditTree) AuditResult {
	r := AuditResult{Blobs: map[string][]byte{}, Coverage: "complete"}
	if before.partial || after.partial || before.files == nil || after.files == nil {
		r.Coverage = "partial"
	}
	if before.nested || after.nested {
		r.Coverage = "partial_nested_repositories"
	}
	keys := map[string]bool{}
	for p := range before.files {
		keys[p] = true
	}
	for p := range after.files {
		keys[p] = true
	}
	for p := range before.meta {
		keys[p] = true
	}
	for p := range after.meta {
		keys[p] = true
	}
	paths := make([]string, 0, len(keys))
	for p := range keys {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	total := 0
	for _, p := range paths {
		b, bok := before.files[p]
		a, aok := after.files[p]
		bm, bmok := before.meta[p]
		am, amok := after.meta[p]
		if bmok || amok {
			if bok {
				bm = auditMeta{size: int64(len(b.data)), digest: "sha256:" + b.hash, mode: b.mode}
				bmok = true
			}
			if aok {
				am = auditMeta{size: int64(len(a.data)), digest: "sha256:" + a.hash, mode: a.mode}
				amok = true
			}
			if (!bmok && before.unknown(p)) || (!amok && after.unknown(p)) {
				continue
			}
			if bmok && amok && bm.size == am.size && bm.mode == am.mode && bm.mod.Equal(am.mod) && bm.digest == am.digest {
				continue
			}
			if len(r.Changes) >= 64 {
				r.Coverage = "partial"
				break
			}
			op := "modify"
			if !bmok {
				op = "add"
			}
			if !amok {
				op = "delete"
			}
			r.Changes = append(r.Changes, AuditChange{Path: p, Operation: op, BeforeSize: bm.size, AfterSize: am.size, BeforeDigest: bm.digest, AfterDigest: am.digest, OmissionReason: "capture_limit"})
			r.Coverage = "partial"
			continue
		}
		if bok && aok && b.hash == a.hash && b.mode == a.mode {
			continue
		}
		// A missing entry in an incomplete scan might be excluded or unreadable,
		// not deleted. Do not expose the previously safe counterpart as a change.
		if (!bok && before.unknown(p)) || (!aok && after.unknown(p)) || before.files == nil || after.files == nil {
			continue
		}
		op := "modify"
		if !bok {
			op = "add"
		}
		if !aok {
			op = "delete"
		}
		patch, added, removed := auditPatch(p, b, a, bok, aok)
		if len(r.Changes) >= 64 || total+len(b.data)+len(a.data)+len(patch) > auditResultBytes {
			r.Coverage = "partial"
			break
		}
		ch := AuditChange{Path: p, Operation: op, Added: added, Removed: removed, BeforeSize: int64(len(b.data)), AfterSize: int64(len(a.data))}
		if bok {
			ch.BeforeDigest = "sha256:" + b.hash
		}
		if aok {
			ch.AfterDigest = "sha256:" + a.hash
		}
		for _, x := range []struct {
			data    []byte
			dst     *string
			present bool
		}{{b.data, &ch.BeforeBlob, bok}, {a.data, &ch.AfterBlob, aok}, {patch, &ch.PatchBlob, len(patch) > 0}} {
			if !x.present {
				continue
			}
			*x.dst = auditHash(x.data)
			if _, ok := r.Blobs[*x.dst]; !ok {
				r.Blobs[*x.dst] = x.data
				total += len(x.data)
			}
		}
		r.Changes = append(r.Changes, ch)
	}
	return r
}
func auditPatch(path string, b, a auditFile, bok, aok bool) ([]byte, int, int) {
	old, newp := "a/"+path, "b/"+path
	var out bytes.Buffer
	fmt.Fprintf(&out, "diff --git %q %q\n", old, newp)
	mode := func(m fs.FileMode) int {
		if m&0111 != 0 {
			return 0100755
		}
		return 0100644
	}
	if !bok {
		fmt.Fprintf(&out, "new file mode %06o\n", mode(a.mode))
		old = "/dev/null"
	} else if !aok {
		fmt.Fprintf(&out, "deleted file mode %06o\n", mode(b.mode))
		newp = "/dev/null"
	} else if mode(b.mode) != mode(a.mode) {
		fmt.Fprintf(&out, "old mode %06o\nnew mode %06o\n", mode(b.mode), mode(a.mode))
	}
	lines := func(data []byte) []string {
		if len(data) == 0 {
			return nil
		}
		out := strings.SplitAfter(string(data), "\n")
		if out[len(out)-1] == "" {
			out = out[:len(out)-1]
		}
		return out
	}
	bl, al := lines(b.data), lines(a.data)
	if bytes.Equal(b.data, a.data) {
		return out.Bytes(), 0, 0
	}
	first := 0
	for first < len(bl) && first < len(al) && bl[first] == al[first] {
		first++
	}
	suffix := 0
	for suffix < len(bl)-first && suffix < len(al)-first && bl[len(bl)-1-suffix] == al[len(al)-1-suffix] {
		suffix++
	}
	lastB, lastA := len(bl)-suffix, len(al)-suffix
	contextBefore, contextAfter := min(3, first), min(3, suffix)
	offset := first - contextBefore
	bc, ac := lastB-first+contextBefore+contextAfter, lastA-first+contextBefore+contextAfter
	start := func(n int) int {
		if n == 0 {
			return offset
		}
		return offset + 1
	}
	fmt.Fprintf(&out, "--- %q\n+++ %q\n@@ -%d,%d +%d,%d @@\n", old, newp, start(bc), bc, start(ac), ac)
	for _, group := range []struct {
		prefix byte
		lines  []string
	}{{' ', bl[offset:first]}, {'-', bl[first:lastB]}, {'+', al[first:lastA]}, {' ', bl[lastB : lastB+contextAfter]}} {
		for _, line := range group.lines {
			out.WriteByte(group.prefix)
			out.WriteString(line)
			if !strings.HasSuffix(line, "\n") {
				out.WriteString("\n\\ No newline at end of file\n")
			}
		}
	}
	return out.Bytes(), lastA - first, lastB - first
}

// SafeAuditSummary rejects known credential patterns before truncating a report.
func SafeAuditSummary(text string) bool {
	return len(text) <= 32<<10 && utf8.ValidString(text) && !auditSecret.MatchString(text)
}

func mergeNestedAudit(ctx context.Context, r *AuditResult, before, after auditTree) {
	if !before.nested && !after.nested {
		return
	}
	r.NestedOmitted = max(before.nestedCount, after.nestedCount)
	r.Coverage = "partial_nested_repositories"
	total := 0
	for _, v := range r.Blobs {
		total += len(v)
	}
	paths := make([]string, 0, len(before.repos))
	for p := range before.repos {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		old := before.repos[p]
		next := after.repos[p]
		if next == nil || !os.SameFile(old.identity, next.identity) || ctx.Err() != nil {
			continue
		}
		sub := auditGitDiff(ctx, old, next.tree)
		if sub.Coverage != "complete_git_tree" {
			continue
		}
		// Re-root patch headers only; never rewrite matching source content.
		for i := range sub.Changes {
			c := &sub.Changes[i]
			if c.PatchBlob == "" {
				continue
			}
			data := string(sub.Blobs[c.PatchBlob])
			header, body, found := strings.Cut(data, "\n@@")
			for _, prefix := range []string{"a/", "b/"} {
				header = strings.ReplaceAll(header, fmt.Sprintf("%q", prefix+c.Path), fmt.Sprintf("%q", prefix+p+"/"+c.Path))
			}
			if found {
				header += "\n@@" + body
			}
			delete(sub.Blobs, c.PatchBlob)
			c.PatchBlob = auditHash([]byte(header))
			sub.Blobs[c.PatchBlob] = []byte(header)
		}
		size := 0
		for k, v := range sub.Blobs {
			if _, ok := r.Blobs[k]; !ok {
				size += len(v)
			}
		}
		if total+size > auditResultBytes || len(r.Changes)+len(sub.Changes) > 64 {
			continue
		}
		for _, c := range sub.Changes {
			c.Path = p + "/" + c.Path
			r.Changes = append(r.Changes, c)
		}
		for k, v := range sub.Blobs {
			r.Blobs[k] = v
		}
		total += size
		r.NestedObserved++
		r.NestedOmitted--
	}
	if r.NestedOmitted < 0 {
		r.NestedOmitted = 0
	}
}
