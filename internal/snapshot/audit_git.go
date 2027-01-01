package snapshot

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

func auditGitOutput(ctx context.Context, dir string, max int64, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(io.LimitReader(out, max+1))
	if int64(len(raw)) > max {
		_ = cmd.Process.Kill()
	}
	wait := cmd.Wait()
	if err != nil || wait != nil || int64(len(raw)) > max {
		return nil, fmt.Errorf("audit git read unavailable or exceeds limit")
	}
	return raw, nil
}

// Capture only changed, bounded safe blobs from the existing immutable Git
// trees. Git stores canonical blob bytes (clean filters may differ from raw
// worktree bytes); never consult current files to fabricate historical data.
func auditGitDiff(ctx context.Context, s *auditSession, after string) AuditResult {
	ctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	r := AuditResult{Coverage: "partial", Blobs: map[string][]byte{}}
	current, err := os.Stat(s.dir)
	if err != nil || !os.SameFile(s.identity, current) {
		return r
	}
	if after == "" {
		after, err = Capture(ctx, s.dir)
		if err != nil {
			return r
		}
	}
	if validateTreeHash(after) != nil {
		return r
	}
	raw, err := auditGitOutput(ctx, s.dir, 1<<20, "diff-tree", "--raw", "-r", "-z", "--no-abbrev", "--no-renames", "--relative", s.tree, after, "--", ".")
	if err != nil {
		return r
	}
	before, afterTree := auditTree{files: map[string]auditFile{}, unavailable: map[string]bool{}, meta: map[string]auditMeta{}}, auditTree{files: map[string]auditFile{}, unavailable: map[string]bool{}, meta: map[string]auditMeta{}}
	parts := bytes.Split(raw, []byte{0})
	total := 0
	for i := 0; i+1 < len(parts); i += 2 {
		fields := strings.Fields(string(parts[i]))
		p := string(parts[i+1])
		if len(fields) != 5 || !strings.HasPrefix(fields[0], ":") {
			before.incomplete = true
			before.partial = true
			break
		}
		if len(p) > 512 || strings.ContainsAny(p, "\\\x00\n\r") || auditExcluded(p) {
			continue
		}
		oldMode, newMode := strings.TrimPrefix(fields[0], ":"), fields[1]
		if oldMode == "160000" || newMode == "160000" {
			before.partial = true
			before.nested = true
			continue
		}
		if i/2 >= 512 || ctx.Err() != nil || total >= auditResultBytes {
			before.partial = true
			before.incomplete = true
			break
		}
		read := func(mode, hash string) (auditFile, auditMeta, bool) {
			if mode == "000000" {
				return auditFile{}, auditMeta{}, true
			}
			if mode != "100644" && mode != "100755" || validateTreeHash(hash) != nil {
				return auditFile{}, auditMeta{}, false
			}
			v, e := auditGitOutput(ctx, s.dir, auditFileBytes, "cat-file", "blob", hash)
			if e != nil {
				raw, e2 := auditGitOutput(ctx, s.dir, 64, "cat-file", "-s", hash)
				size, e3 := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
				if e2 == nil && e3 == nil && size > auditFileBytes {
					digest := "git-sha1:" + hash
					if len(hash) == 64 {
						digest = "git-sha256:" + hash
					}
					return auditFile{}, auditMeta{size: size, digest: digest, omission: "capture_limit"}, true
				}
				return auditFile{}, auditMeta{}, false
			}
			if !utf8.Valid(v) || bytes.IndexByte(v, 0) >= 0 || auditSecret.Match(v) {
				return auditFile{}, auditMeta{}, false
			}
			m, _ := strconv.ParseUint(mode, 8, 32)
			return auditFile{data: v, hash: auditHash(v), mode: os.FileMode(m & 0777)}, auditMeta{}, true
		}
		b, bmeta, bok := read(oldMode, fields[2])
		a, ameta, aok := read(newMode, fields[3])
		if !bok || !aok {
			before.partial = true
			continue
		}
		if oldMode != "000000" {
			if bmeta.omission != "" {
				before.meta[p] = bmeta
				before.partial = true
			} else {
				before.files[p] = b
				total += len(b.data)
			}
		}
		if newMode != "000000" {
			if ameta.omission != "" {
				afterTree.meta[p] = ameta
				afterTree.partial = true
			} else {
				afterTree.files[p] = a
				total += len(a.data)
			}
		}
	}
	r = auditCompare(before, afterTree)
	if r.Coverage == "complete" {
		r.Coverage = "complete_git_tree"
	}
	return r
}
