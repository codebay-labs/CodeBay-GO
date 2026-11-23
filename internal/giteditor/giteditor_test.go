package giteditor

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSequenceEditorCopiesThePreparedTodo(t *testing.T) {
	dir := t.TempDir()
	prepared := filepath.Join(dir, "prepared")
	target := filepath.Join(dir, "todo")
	writeFile(t, prepared, "pick abc1234 one\n")
	writeFile(t, target, "# git's own todo\n")

	code := Run([]string{SequenceEditor, target}, []string{TODOEnv + "=" + prepared})
	if code != 0 {
		t.Fatalf("code = %d, want 0", code)
	}
	if contents := readFile(t, target); contents != "pick abc1234 one\n" {
		t.Errorf("todo = %q, want the prepared list", contents)
	}
}

func TestSequenceEditorWithoutTheTodoFails(t *testing.T) {
	target := filepath.Join(t.TempDir(), "todo")
	writeFile(t, target, "keep\n")
	if code := Run([]string{SequenceEditor, target}, nil); code == 0 {
		t.Fatal("an unset CODEBAY_GIT_TODO was accepted")
	}
	if contents := readFile(t, target); contents != "keep\n" {
		t.Error("the target was touched without a todo to install")
	}
}

func TestMessageEditorWritesQueuedMessagesInOrder(t *testing.T) {
	dir := t.TempDir()
	messages := filepath.Join(dir, "messages")
	if err := os.MkdirAll(messages, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(messages, "0"), "first message")
	writeFile(t, filepath.Join(messages, "1"), "second message")
	writeFile(t, filepath.Join(messages, "index"), "0")
	env := []string{MessagesEnv + "=" + messages}

	for _, want := range []string{"first message", "second message"} {
		target := filepath.Join(dir, "committed")
		writeFile(t, target, "git's text\n")
		if code := Run([]string{MessageEditor, target}, env); code != 0 {
			t.Fatalf("code = %d, want 0", code)
		}
		if contents := readFile(t, target); contents != want {
			t.Errorf("message = %q, want %q", contents, want)
		}
	}
	if index := readFile(t, filepath.Join(messages, "index")); index != "2" {
		t.Errorf("index = %q, want 2", index)
	}
}

func TestMessageEditorKeepsGitTextWithoutAMessage(t *testing.T) {
	// A squash with nothing queued keeps the text git prepared; the index still
	// advances so the next request is not answered with this commit's message.
	dir := t.TempDir()
	messages := filepath.Join(dir, "messages")
	if err := os.MkdirAll(messages, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(messages, "index"), "0")
	target := filepath.Join(dir, "committed")
	writeFile(t, target, "git's text\n")

	code := Run([]string{MessageEditor, target}, []string{MessagesEnv + "=" + messages})
	if code != 0 {
		t.Fatalf("code = %d, want 0", code)
	}
	if contents := readFile(t, target); contents != "git's text\n" {
		t.Errorf("message = %q, git's text was overwritten", contents)
	}
	if index := readFile(t, filepath.Join(messages, "index")); index != "1" {
		t.Errorf("index = %q, want 1", index)
	}
}

func TestRunRejectsAnUnknownMode(t *testing.T) {
	if code := Run([]string{"--git-unknown", filepath.Join(t.TempDir(), "x")}, nil); code == 0 {
		t.Fatal("an unknown mode was accepted")
	}
	if code := Run(nil, nil); code == 0 {
		t.Fatal("no arguments were accepted")
	}
}

func TestLookupEnvTakesTheLastEntry(t *testing.T) {
	if got := lookupEnv([]string{"A=one", "A=two"}, "A"); got != "two" {
		t.Errorf("value = %q, want the caller's layer", got)
	}
	if got := lookupEnv([]string{"A=one"}, "B"); got != "" {
		t.Errorf("missing value = %q, want empty", got)
	}
}

func writeFile(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(contents)
}
