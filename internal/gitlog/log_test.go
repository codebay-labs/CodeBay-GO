package gitlog

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/gitx"
)

// gitOrSkip returns a Reader for the git on this machine, skipping tests when
// no git is installed.
func gitOrSkip(t *testing.T) *Reader {
	t.Helper()
	reader, err := New()
	if err != nil {
		t.Skipf("git is not installed: %v", err)
	}
	return reader
}

// repository is a throwaway repository plus the helpers that write it.
type repository struct {
	t      *testing.T
	root   string
	reader *Reader
}

func newRepository(t *testing.T) *repository {
	t.Helper()
	reader := gitOrSkip(t)
	repo := &repository{t: t, root: t.TempDir(), reader: reader}
	repo.git(nil, "init", "-b", "main")
	repo.git(nil, "config", "user.name", "CodeBay Tests")
	repo.git(nil, "config", "user.email", "tests@example.com")
	// A developer's global config may sign commits; a fixture never should.
	repo.git(nil, "config", "commit.gpgsign", "false")
	repo.git(nil, "config", "tag.gpgSign", "false")
	return repo
}

// git runs one command with extra environment, failing the test on a refusal.
func (r *repository) git(env []string, args ...string) gitx.Output {
	r.t.Helper()
	output := r.output(env, args...)
	if output.Status != 0 {
		r.t.Fatalf("git %s: %s", strings.Join(args, " "), output.FailureText())
	}
	return output
}

// output is git as-is: a non-zero status is the caller's to read.
func (r *repository) output(env []string, args ...string) gitx.Output {
	r.t.Helper()
	runner := r.reader.Runner
	if len(env) > 0 {
		runner.Env = append(os.Environ(), env...)
	}
	output, err := runner.Query(context.Background(), r.root, gitx.TierRead, args...)
	if err != nil {
		r.t.Fatalf("git %s: %v", strings.Join(args, " "), err)
	}
	return output
}

func (r *repository) write(name, contents string) {
	r.t.Helper()
	path := filepath.Join(r.root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

// testStart is a fixed date, so no test depends on when it runs.
var testStart = time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

// commit stages everything and commits message at when. author carries
// GIT_AUTHOR_* overrides, so a commit can differ from the configured committer.
func (r *repository) commit(when time.Time, author []string, message string) string {
	r.t.Helper()
	r.git(nil, "add", "-A")
	messagePath := filepath.Join(r.t.TempDir(), "message")
	if err := os.WriteFile(messagePath, []byte(message), 0o644); err != nil {
		r.t.Fatal(err)
	}
	date := when.Format(time.RFC3339)
	env := append([]string{
		"GIT_AUTHOR_DATE=" + date,
		"GIT_COMMITTER_DATE=" + date,
	}, author...)
	r.git(env, "commit", "-q", "-F", messagePath)
	return r.head()
}

func (r *repository) head() string {
	r.t.Helper()
	return strings.TrimSpace(r.git(nil, "rev-parse", "HEAD").Stdout)
}

func (r *repository) log(opt Options) Page {
	r.t.Helper()
	page, err := r.reader.Log(context.Background(), r.root, opt)
	if err != nil {
		r.t.Fatalf("log: %v", err)
	}
	return page
}

func commitHashes(commits []Commit) []string {
	hashes := make([]string, len(commits))
	for index, commit := range commits {
		hashes[index] = commit.Hash
	}
	return hashes
}

func hashSet(commits []Commit) map[string]bool {
	set := make(map[string]bool, len(commits))
	for _, commit := range commits {
		set[commit.Hash] = true
	}
	return set
}

func hasRef(commit Commit, ref string) bool {
	for _, have := range commit.Refs {
		if have == ref {
			return true
		}
	}
	return false
}

func TestLogReadsCommitFields(t *testing.T) {
	repo := newRepository(t)
	repo.write("first.txt", "one\n")
	first := repo.commit(testStart, nil, "first")

	secondAt := time.Date(2026, 2, 3, 12, 30, 0, 0, time.FixedZone("CST", 8*60*60))
	author := []string{
		"GIT_AUTHOR_NAME=Üser Author",
		"GIT_AUTHOR_EMAIL=author@example.com",
	}
	repo.write("second.txt", "two\n")
	second := repo.commit(secondAt, author, "second ünicode\n\nbody line one\nbody line two")

	page := repo.log(Options{Limit: 10})
	if len(page.Commits) != 2 {
		t.Fatalf("commits = %d, want 2", len(page.Commits))
	}
	if page.HasMore || page.Truncated {
		t.Errorf("page = %+v, want neither more nor truncated", page)
	}
	newest := page.Commits[0]
	if newest.Hash != second {
		t.Errorf("hash = %q, want %q", newest.Hash, second)
	}
	if newest.Subject != "second ünicode" {
		t.Errorf("subject = %q", newest.Subject)
	}
	if newest.Body != "body line one\nbody line two" {
		t.Errorf("body = %q", newest.Body)
	}
	if len(newest.Parents) != 1 || newest.Parents[0] != first {
		t.Errorf("parents = %v, want %q", newest.Parents, first)
	}
	if newest.AuthorName != "Üser Author" || newest.AuthorEmail != "author@example.com" {
		t.Errorf("author = %q <%q>", newest.AuthorName, newest.AuthorEmail)
	}
	if newest.CommitterName != "CodeBay Tests" || newest.CommitterEmail != "tests@example.com" {
		t.Errorf("committer = %q <%q>", newest.CommitterName, newest.CommitterEmail)
	}
	if !newest.AuthoredAt.Equal(secondAt) || !newest.CommittedAt.Equal(secondAt) {
		t.Errorf("dates = %v, %v, want %v", newest.AuthoredAt, newest.CommittedAt, secondAt)
	}
	if !hasRef(newest, "main") {
		t.Errorf("refs = %v, want main", newest.Refs)
	}
	for _, ref := range newest.Refs {
		if strings.HasPrefix(ref, "HEAD ->") {
			t.Errorf("ref %q kept its decoration prefix", ref)
		}
	}

	root := page.Commits[1]
	if len(root.Parents) != 0 {
		t.Errorf("root parents = %v, want none", root.Parents)
	}
	if !root.AuthoredAt.Equal(testStart) {
		t.Errorf("root authored = %v, want %v", root.AuthoredAt, testStart)
	}
}

func TestLogReadsRefsWithPrefixesStripped(t *testing.T) {
	repo := newRepository(t)
	repo.write("a.txt", "a\n")
	first := repo.commit(testStart, nil, "first")
	repo.write("b.txt", "b\n")
	second := repo.commit(testStart.Add(time.Hour), nil, "second")
	repo.git(nil, "branch", "feature", first)
	repo.git(nil, "tag", "v1", first)
	repo.git(nil, "tag", "-a", "annotated", "-m", "release", second)

	page := repo.log(Options{Limit: 10})
	if len(page.Commits) != 2 {
		t.Fatalf("commits = %d, want 2", len(page.Commits))
	}
	newest, oldest := page.Commits[0], page.Commits[1]
	if !hasRef(newest, "main") || !hasRef(newest, "annotated") {
		t.Errorf("newest refs = %v, want main and annotated", newest.Refs)
	}
	if !hasRef(oldest, "feature") || !hasRef(oldest, "v1") {
		t.Errorf("oldest refs = %v, want feature and v1", oldest.Refs)
	}
	for _, ref := range append(newest.Refs, oldest.Refs...) {
		if strings.Contains(ref, "tag:") {
			t.Errorf("ref %q kept its tag prefix", ref)
		}
	}
}

func TestLogPaginates(t *testing.T) {
	repo := newRepository(t)
	var all []string
	for index := 0; index < 5; index++ {
		repo.write("history.txt", fmt.Sprintf("line %d\n", index))
		hash := repo.commit(testStart.Add(time.Duration(index)*time.Hour), nil,
			fmt.Sprintf("commit %d", index))
		all = append([]string{hash}, all...)
	}

	firstPage := repo.log(Options{Limit: 2})
	if got := commitHashes(firstPage.Commits); !equalStrings(got, all[:2]) {
		t.Errorf("page 1 = %v, want %v", got, all[:2])
	}
	if !firstPage.HasMore {
		t.Error("page 1 HasMore = false, want true")
	}

	secondPage := repo.log(Options{Limit: 2, Skip: 2})
	if got := commitHashes(secondPage.Commits); !equalStrings(got, all[2:4]) {
		t.Errorf("page 2 = %v, want %v", got, all[2:4])
	}
	if !secondPage.HasMore {
		t.Error("page 2 HasMore = false, want true")
	}

	thirdPage := repo.log(Options{Limit: 2, Skip: 4})
	if got := commitHashes(thirdPage.Commits); !equalStrings(got, all[4:]) {
		t.Errorf("page 3 = %v, want %v", got, all[4:])
	}
	if thirdPage.HasMore {
		t.Error("page 3 HasMore = true, want false")
	}

	past := repo.log(Options{Limit: 2, Skip: 6})
	if len(past.Commits) != 0 || past.HasMore {
		t.Errorf("page past the end = %d commits, HasMore %t", len(past.Commits), past.HasMore)
	}
}

func TestLogFilters(t *testing.T) {
	repo := newRepository(t)
	repo.write("notes.md", "one\n")
	first := repo.commit(testStart, nil, "initial")
	repo.write("文档/说明.md", "two\n")
	chinese := repo.commit(testStart.Add(time.Hour), []string{
		"GIT_AUTHOR_NAME=Alice",
		"GIT_AUTHOR_EMAIL=alice@example.com",
	}, "add feature ÜNICODE")
	repo.write("notes.md", "one\nfix\n")
	bug := repo.commit(testStart.Add(2*time.Hour), []string{
		"GIT_AUTHOR_NAME=Bob",
		"GIT_AUTHOR_EMAIL=bob@example.com",
	}, "fix bug (x)")
	repo.git(nil, "checkout", "-q", "-b", "feat")
	repo.write("feat.txt", "feature\n")
	feature := repo.commit(testStart.Add(3*time.Hour), nil, "feat work")
	repo.git(nil, "checkout", "-q", "main")
	mergeDate := testStart.Add(4 * time.Hour).Format(time.RFC3339)
	repo.git([]string{"GIT_AUTHOR_DATE=" + mergeDate, "GIT_COMMITTER_DATE=" + mergeDate},
		"merge", "-q", "--no-ff", "feat", "-m", "merge feat")
	merge := repo.head()
	repo.write("a[1].txt", "bracket\n")
	bracket := repo.commit(testStart.Add(5*time.Hour), nil, "add bracket")
	repo.write("a1.txt", "plain\n")
	plain := repo.commit(testStart.Add(6*time.Hour), nil, "add plain")

	if page := repo.log(Options{Author: "Alice"}); !equalStrings(commitHashes(page.Commits), []string{chinese}) {
		t.Errorf("author Alice = %v, want %q", commitHashes(page.Commits), chinese)
	}
	if page := repo.log(Options{Grep: "ÜNICODE"}); !equalStrings(commitHashes(page.Commits), []string{chinese}) {
		t.Errorf("grep fixed = %v, want %q", commitHashes(page.Commits), chinese)
	}
	if page := repo.log(Options{Grep: "ünicode"}); len(page.Commits) != 0 {
		t.Errorf("grep is case sensitive, got %v", commitHashes(page.Commits))
	}
	if page := repo.log(Options{Grep: "ünicode", IgnoreCase: true}); !equalStrings(commitHashes(page.Commits), []string{chinese}) {
		t.Errorf("grep ignore case = %v, want %q", commitHashes(page.Commits), chinese)
	}
	if page := repo.log(Options{Grep: "^add feature", Regex: true}); !equalStrings(commitHashes(page.Commits), []string{chinese}) {
		t.Errorf("grep regex = %v, want %q", commitHashes(page.Commits), chinese)
	}
	if page := repo.log(Options{Grep: "^add feature"}); len(page.Commits) != 0 {
		t.Errorf("grep default is literal, got %v", commitHashes(page.Commits))
	}
	if page := repo.log(Options{Grep: "bug (x)"}); !equalStrings(commitHashes(page.Commits), []string{bug}) {
		t.Errorf("grep fixed with parens = %v, want %q", commitHashes(page.Commits), bug)
	}

	if page := repo.log(Options{Paths: []string{"notes.md"}}); !equalSet(hashSet(page.Commits), map[string]bool{first: true, bug: true}) {
		t.Errorf("paths notes.md = %v, want first and bug", commitHashes(page.Commits))
	}
	if page := repo.log(Options{Paths: []string{"文档/说明.md"}}); !equalStrings(commitHashes(page.Commits), []string{chinese}) {
		t.Errorf("paths non-ASCII = %v, want %q", commitHashes(page.Commits), chinese)
	}
	bracketPage := repo.log(Options{Paths: []string{"a[1].txt"}})
	if set := hashSet(bracketPage.Commits); len(set) != 1 || !set[bracket] || set[plain] {
		t.Errorf("paths literal = %v, want only %q", commitHashes(bracketPage.Commits), bracket)
	}

	if page := repo.log(Options{Revision: "feat"}); !equalSet(hashSet(page.Commits),
		map[string]bool{first: true, chinese: true, bug: true, feature: true}) {
		t.Errorf("revision feat = %v, want first, chinese, bug, feature", commitHashes(page.Commits))
	}
	if page := repo.log(Options{Revision: "--all"}); len(page.Commits) != 7 {
		t.Errorf("revision --all = %d commits, want 7", len(page.Commits))
	}
	if page := repo.log(Options{}); len(page.Commits) != 7 {
		t.Fatalf("unfiltered = %d commits, want 7", len(page.Commits))
	}

	noMerges := repo.log(Options{NoMerges: true})
	if set := hashSet(noMerges.Commits); set[merge] || len(noMerges.Commits) != 6 {
		t.Errorf("no merges = %v, want six commits without %q", commitHashes(noMerges.Commits), merge)
	}

	since := repo.log(Options{Since: testStart.Add(90 * time.Minute)})
	if got := hashSet(since.Commits); got[first] || got[chinese] || len(since.Commits) != 5 {
		t.Errorf("since = %v, want the five commits from bug on", commitHashes(since.Commits))
	}
	until := repo.log(Options{Until: testStart.Add(90 * time.Minute)})
	if got := hashSet(until.Commits); !got[first] || !got[chinese] || len(until.Commits) != 2 {
		t.Errorf("until = %v, want first and chinese", commitHashes(until.Commits))
	}
}

func TestLogTopoOrderKeepsParentsBelowChildren(t *testing.T) {
	repo := newRepository(t)
	repo.write("a.txt", "a\n")
	first := repo.commit(testStart, nil, "first")
	repo.git(nil, "checkout", "-q", "-b", "side")
	repo.write("b.txt", "b\n")
	side := repo.commit(testStart.Add(3*time.Hour), nil, "side")
	repo.git(nil, "checkout", "-q", "main")
	repo.write("c.txt", "c\n")
	main := repo.commit(testStart.Add(time.Hour), nil, "main")
	mergeDate := testStart.Add(2 * time.Hour).Format(time.RFC3339)
	repo.git([]string{"GIT_AUTHOR_DATE=" + mergeDate, "GIT_COMMITTER_DATE=" + mergeDate},
		"merge", "-q", "--no-ff", "side", "-m", "merge side")
	merge := repo.head()

	page := repo.log(Options{Topo: true, Limit: 100})
	if len(page.Commits) != 4 {
		t.Fatalf("topo commits = %d, want 4", len(page.Commits))
	}
	if set := hashSet(page.Commits); !set[merge] || !set[main] || !set[side] || !set[first] {
		t.Fatalf("topo commits = %v, want all four", commitHashes(page.Commits))
	}
	positions := make(map[string]int, len(page.Commits))
	for index, commit := range page.Commits {
		positions[commit.Hash] = index
	}
	for _, commit := range page.Commits {
		for _, parent := range commit.Parents {
			if position, ok := positions[parent]; ok && position < positions[commit.Hash] {
				t.Errorf("parent %s of %s is above it", parent, commit.Hash)
			}
		}
	}
}

func TestLogOutsideRepository(t *testing.T) {
	reader := gitOrSkip(t)
	page, err := reader.Log(context.Background(), t.TempDir(), Options{})
	if err == nil {
		t.Fatalf("log outside a repository = %+v, want an error", page)
	}
}

func TestLogRootCommit(t *testing.T) {
	repo := newRepository(t)
	repo.write("root.txt", "root\n")
	hash := repo.commit(testStart, nil, "first")
	page := repo.log(Options{})
	if len(page.Commits) != 1 {
		t.Fatalf("commits = %d, want 1", len(page.Commits))
	}
	if page.Commits[0].Hash != hash || len(page.Commits[0].Parents) != 0 {
		t.Errorf("root = %+v", page.Commits[0])
	}
}

func TestLogEmptyRepository(t *testing.T) {
	repo := newRepository(t)
	ctx := context.Background()

	page := repo.log(Options{})
	if len(page.Commits) != 0 || page.HasMore || page.Truncated {
		t.Errorf("empty page = %+v", page)
	}
	if page := repo.log(Options{Revision: "--all"}); len(page.Commits) != 0 {
		t.Errorf("--all page = %+v", page)
	}
	if page := repo.log(Options{Paths: []string{"a.txt"}}); len(page.Commits) != 0 {
		t.Errorf("paths page = %+v", page)
	}
	history, err := repo.reader.FileHistory(ctx, repo.root, "a.txt", 10)
	if err != nil || len(history) != 0 {
		t.Errorf("file history = %v, %v, want none and no error", history, err)
	}
	if _, err := repo.reader.Show(ctx, repo.root, strings.Repeat("0", 40)); err == nil {
		t.Error("show on empty repository returned no error")
	}
}

func TestShow(t *testing.T) {
	repo := newRepository(t)
	repo.write("a.txt", "a\n")
	first := repo.commit(testStart, nil, "first\n\nbody of the first")
	repo.write("b.txt", "b\n")
	second := repo.commit(testStart.Add(time.Hour), nil, "second")
	ctx := context.Background()

	got, err := repo.reader.Show(ctx, repo.root, first[:8])
	if err != nil {
		t.Fatalf("show: %v", err)
	}
	if got.Hash != first || got.Subject != "first" || got.Body != "body of the first" {
		t.Errorf("show = %+v", got)
	}
	if len(got.Parents) != 0 {
		t.Errorf("show parents = %v, want none", got.Parents)
	}

	if _, err := repo.reader.Show(ctx, repo.root, second[:8]); err != nil {
		t.Fatalf("show second: %v", err)
	}
	if _, err := repo.reader.Show(ctx, repo.root, "-n1"); err == nil {
		t.Error("show accepted an option-like hash")
	}
	if _, err := repo.reader.Show(ctx, repo.root, "deadbeef"); err == nil {
		t.Error("show accepted an unknown hash")
	}
}

func TestFileHistoryFollowsRenames(t *testing.T) {
	repo := newRepository(t)
	repo.write("文档/说明.md", "one\n")
	first := repo.commit(testStart, nil, "add notes")
	repo.write("文档/说明.md", "one\ntwo\n")
	second := repo.commit(testStart.Add(time.Hour), nil, "extend notes")
	repo.git(nil, "mv", "文档/说明.md", "文档/说明书.md")
	third := repo.commit(testStart.Add(2*time.Hour), nil, "rename notes")
	ctx := context.Background()

	history, err := repo.reader.FileHistory(ctx, repo.root, "文档/说明书.md", 10)
	if err != nil {
		t.Fatalf("file history: %v", err)
	}
	if got, want := commitHashes(history), []string{third, second, first}; !equalStrings(got, want) {
		t.Errorf("history = %v, want %v", got, want)
	}
	if history[0].Subject != "rename notes" {
		t.Errorf("newest subject = %q", history[0].Subject)
	}

	limited, err := repo.reader.FileHistory(ctx, repo.root, "文档/说明书.md", 2)
	if err != nil {
		t.Fatalf("limited file history: %v", err)
	}
	if got, want := commitHashes(limited), []string{third, second}; !equalStrings(got, want) {
		t.Errorf("limited history = %v, want %v", got, want)
	}

	missing, err := repo.reader.FileHistory(ctx, repo.root, "missing.txt", 10)
	if err != nil || len(missing) != 0 {
		t.Errorf("missing file = %v, %v", missing, err)
	}
}

func TestFileHistoryUsesLiteralPath(t *testing.T) {
	repo := newRepository(t)
	repo.write("a[1].txt", "bracket\n")
	bracket := repo.commit(testStart, nil, "add bracket")
	repo.write("a1.txt", "plain\n")
	repo.commit(testStart.Add(time.Hour), nil, "add plain")

	history, err := repo.reader.FileHistory(context.Background(), repo.root, "a[1].txt", 10)
	if err != nil {
		t.Fatalf("file history: %v", err)
	}
	if got := commitHashes(history); !equalStrings(got, []string{bracket}) {
		t.Errorf("history = %v, want %q", got, bracket)
	}
}

func TestUnpushedCommits(t *testing.T) {
	repo := newRepository(t)
	repo.write("a.txt", "1\n")
	first := repo.commit(testStart, nil, "first")
	repo.write("a.txt", "2\n")
	second := repo.commit(testStart.Add(time.Hour), nil, "second")

	// With no upstream/remote, Unpushed lists local commits not on any remote.
	list, err := repo.reader.Unpushed(context.Background(), repo.root, "", 50)
	if err != nil {
		t.Fatalf("unpushed (no upstream): %v", err)
	}
	if got := commitHashes(list); !equalStrings(got, []string{second, first}) {
		t.Errorf("unpushed (no upstream) = %v, want [%s %s]", got, second, first)
	}

	// With an explicit upstream ref pointing at first, only second is unpushed.
	list, err = repo.reader.Unpushed(context.Background(), repo.root, first, 50)
	if err != nil {
		t.Fatalf("unpushed (upstream): %v", err)
	}
	if got := commitHashes(list); !equalStrings(got, []string{second}) {
		t.Errorf("unpushed (upstream) = %v, want [%s]", got, second)
	}
}

// equalSet reports whether two sets hold the same members.
func equalSet(got, want map[string]bool) bool {
	if len(got) != len(want) {
		return false
	}
	for member := range want {
		if !got[member] {
			return false
		}
	}
	return true
}

// equalStrings compares two string slices in order.
func equalStrings(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for index := range want {
		if got[index] != want[index] {
			return false
		}
	}
	return true
}
