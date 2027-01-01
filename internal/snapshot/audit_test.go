package snapshot

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func auditWrite(t *testing.T, dir, path, text string) {
	t.Helper()
	p := filepath.Join(dir, path)
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}
func auditChanges(r AuditResult) map[string]AuditChange {
	out := map[string]AuditChange{}
	for _, c := range r.Changes {
		out[c.Path] = c
	}
	return out
}
func TestAuditNonGitChangesAndExclusions(t *testing.T) {
	dir := t.TempDir()
	auditWrite(t, dir, "src/main.go", "old\n")
	auditWrite(t, dir, "gone.txt", "gone\n")
	auditWrite(t, dir, "secret.txt", "credential-before")
	auditWrite(t, dir, "node_modules/dep.js", "old")
	auditWrite(t, dir, "settings.json", `{"api_key":"example-private-123456"}`)
	auditWrite(t, dir, "binary", "\x00x")
	auditWrite(t, dir, "untouched.txt", "unchanged")
	outside := t.TempDir()
	auditWrite(t, outside, "private.txt", "external-file")
	if err := os.Symlink(filepath.Join(outside, "private.txt"), filepath.Join(dir, "link.txt")); err != nil {
		t.Logf("symlink unavailable: %v", err)
	}
	a := NewAuditor()
	id, err := a.Begin(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	auditWrite(t, dir, "src/main.go", "new\n")
	auditWrite(t, dir, "new.txt", "new file\n")
	if err := os.Remove(filepath.Join(dir, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	auditWrite(t, dir, "settings.json", `{"api_key":"example-private-654321"}`)
	auditWrite(t, dir, "secret.txt", "credential-after")
	auditWrite(t, dir, "node_modules/dep.js", "new")
	r := a.Finish(context.Background(), id)
	c := auditChanges(r)
	if len(c) != 3 || c["src/main.go"].Operation != "modify" || c["new.txt"].Operation != "add" || c["gone.txt"].Operation != "delete" {
		t.Fatalf("unexpected changes: %+v (coverage %s)", r.Changes, r.Coverage)
	}
	m := c["src/main.go"]
	if string(r.Blobs[m.BeforeBlob]) != "old\n" || string(r.Blobs[m.AfterBlob]) != "new\n" || !strings.Contains(string(r.Blobs[m.PatchBlob]), "-old\n+new\n") {
		t.Fatal("bad immutable content")
	}
	for _, v := range r.Blobs {
		if strings.Contains(string(v), "private") || strings.Contains(string(v), "credential") || strings.Contains(string(v), "unchanged") {
			t.Fatal("excluded content captured")
		}
	}
	if r.Coverage != "partial" {
		t.Fatalf("coverage=%s", r.Coverage)
	}
	if again := a.Finish(context.Background(), id); again.Coverage != "baseline_unavailable" {
		t.Fatal("token reused")
	}
}
func TestAuditGitScopedAndIgnored(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git missing")
	}
	dir := t.TempDir()
	if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("init: %v %s", err, out)
	}
	auditWrite(t, dir, ".gitignore", "ignored.txt\n")
	auditWrite(t, dir, "sub/a.go", "a\n")
	auditWrite(t, dir, "sub/ignored.txt", "ignore\n")
	auditWrite(t, dir, "other.txt", "outside\n")
	auditWrite(t, dir, "sub/nested/.git", "gitdir: .git-location")
	auditWrite(t, dir, "sub/nested/b.go", "nested\n")
	a := NewAuditor()
	id, err := a.Begin(context.Background(), filepath.Join(dir, "sub"))
	if err != nil {
		t.Fatal(err)
	}
	auditWrite(t, dir, "sub/a.go", "b\n")
	auditWrite(t, dir, "sub/ignored.txt", "ignore change\n")
	auditWrite(t, dir, "other.txt", "outside change\n")
	auditWrite(t, dir, "sub/nested/b.go", "nested change\n")
	r := a.Finish(context.Background(), id)
	if len(r.Changes) != 1 || r.Changes[0].Path != "a.go" {
		t.Fatalf("out of scope: %+v", r.Changes)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git/index")); !os.IsNotExist(err) {
		t.Fatal("audit unexpectedly wrote Git index")
	}
}
func TestAuditOverlapAndUnavailable(t *testing.T) {
	dir := t.TempDir()
	auditWrite(t, dir, "sub/a.txt", "one\n")
	a := NewAuditor()
	id, err := a.Begin(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	other, err := a.Begin(context.Background(), filepath.Join(dir, "sub"))
	if err != nil {
		t.Fatal(err)
	}
	auditWrite(t, dir, "sub/a.txt", "two\n")
	for _, token := range []string{id, other} {
		r := a.Finish(context.Background(), token)
		if !r.Ambiguous || len(r.Changes) != 1 {
			t.Fatalf("ambiguous result: %+v", r)
		}
	}
	id, err = a.Begin(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(filepath.Join(dir, "sub"), filepath.Join(dir, "subold")); err != nil {
		t.Fatal(err)
	}
	a.Discard(id)
	if r := a.Finish(context.Background(), id); r.Coverage != "baseline_unavailable" {
		t.Fatal("discard ineffective")
	}
}
func TestAuditUnavailableContentNotDeletion(t *testing.T) {
	dir := t.TempDir()
	auditWrite(t, dir, "config.txt", "safe\n")
	a := NewAuditor()
	id, err := a.Begin(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	auditWrite(t, dir, "config.txt", "password=example-private-123456\n")
	r := a.Finish(context.Background(), id)
	if len(r.Changes) != 0 || r.Coverage != "partial" {
		t.Fatalf("false deletion or leaked secret: %+v", r)
	}
}

func TestAuditGitTreesLargeRepoExactChanges(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git missing")
	}
	dir := t.TempDir()
	if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("init: %v %s", err, out)
	}
	auditWrite(t, dir, "sub/a.go", "old\n")
	auditWrite(t, dir, "sub/gone.go", "gone\n")
	auditWrite(t, dir, "outside.go", "outside\n")
	for i := 0; i < 10; i++ {
		auditWrite(t, dir, fmt.Sprintf("big-%d.txt", i), strings.Repeat("x", 1<<20))
	}
	before, err := Capture(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	a := NewAuditor()
	id, err := a.BeginTree(context.Background(), filepath.Join(dir, "sub"), before)
	if err != nil {
		t.Fatal(err)
	}
	auditWrite(t, dir, "sub/a.go", "new\n")
	auditWrite(t, dir, "sub/new.go", "added\n")
	auditWrite(t, dir, "sub/.env", "credential\n")
	auditWrite(t, dir, "outside.go", "outside changed\n")
	if err = os.Remove(filepath.Join(dir, "sub/gone.go")); err != nil {
		t.Fatal(err)
	}
	after, err := Capture(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	auditWrite(t, dir, "sub/a.go", "later mutation\n")
	r := a.FinishTree(context.Background(), id, after)
	c := auditChanges(r)
	if len(c) != 3 || r.Coverage != "complete_git_tree" || string(r.Blobs[c["a.go"].AfterBlob]) != "new\n" {
		t.Fatalf("Git tree diff incorrect: %+v coverage=%s", r.Changes, r.Coverage)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git/index")); !os.IsNotExist(err) {
		t.Fatal("audit touched real index")
	}
}

func TestAuditBoundedNestedRepositories(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git missing")
	}
	dir := t.TempDir()
	for i := 0; i < 6; i++ {
		sub := filepath.Join(dir, fmt.Sprintf("repo-%d", i))
		if err := os.Mkdir(sub, 0700); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("git", "-C", sub, "init", "-q").CombinedOutput(); err != nil {
			t.Fatalf("init: %v %s", err, out)
		}
		auditWrite(t, sub, "a.txt", "old\n")
	}
	a := NewAuditor()
	id, err := a.Begin(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		auditWrite(t, dir, fmt.Sprintf("repo-%d/a.txt", i), "new\n")
	}
	r := a.Finish(context.Background(), id)
	if r.NestedObserved == 0 || r.NestedObserved > 4 || r.NestedObserved+r.NestedOmitted != 6 || r.Coverage != "partial_nested_repositories" {
		t.Fatalf("nested observed=%d omitted=%d coverage=%s", r.NestedObserved, r.NestedOmitted, r.Coverage)
	}
	for _, c := range r.Changes {
		if !strings.Contains(string(r.Blobs[c.PatchBlob]), "a/"+c.Path) {
			t.Fatalf("patch not rooted: %s", c.Path)
		}
	}
}
func TestAuditLargeChangedGitFileMetadataOnly(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git missing")
	}
	dir := t.TempDir()
	if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("init: %v %s", err, out)
	}
	auditWrite(t, dir, "big.txt", strings.Repeat("a", auditFileBytes+1))
	before, err := Capture(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	a := NewAuditor()
	id, err := a.BeginTree(context.Background(), dir, before)
	if err != nil {
		t.Fatal(err)
	}
	auditWrite(t, dir, "big.txt", strings.Repeat("b", auditFileBytes+2))
	after, err := Capture(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	r := a.FinishTree(context.Background(), id, after)
	if len(r.Changes) != 1 || r.Changes[0].OmissionReason == "" || r.Changes[0].BeforeSize != auditFileBytes+1 || r.Changes[0].AfterSize != auditFileBytes+2 || r.Changes[0].BeforeDigest == r.Changes[0].AfterDigest || len(r.Blobs) != 0 {
		t.Fatalf("metadata evidence missing: %+v", r.Changes)
	}
}
