// Package giteditor answers git's request for an editor: the sequence editor
// installs the todo list the app prepared, and the message editor hands over
// queued commit messages. git starts these as child processes with only an
// environment, so the package depends on nothing else in the app.
package giteditor

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// The hidden modes, as the values the editor environment variables point at.
const (
	// SequenceEditor replaces the todo file git prepared for an interactive rebase.
	SequenceEditor = "--git-sequence-editor"
	// MessageEditor answers a reword or a squash, in git's order.
	MessageEditor = "--git-message-editor"
)

// The environment names the files the app prepared; the mode flags carry no
// path, so a path with a space in it is still one argument.
const (
	// TODOEnv names the file that replaces git's todo.
	TODOEnv = "CODEBAY_GIT_TODO"
	// MessagesEnv names the directory of queued messages: N holds the Nth answer
	// and index counts the answers already given.
	MessagesEnv = "CODEBAY_GIT_MESSAGES"
)

// Run answers one editor request and returns the process exit code. git passes
// the path it wants edited as the last argument. An unknown mode is a failure,
// not a silent success: git would otherwise continue with the wrong todo.
func Run(args []string, env []string) int {
	if len(args) < 2 {
		fmt.Fprintln(os.Stderr, "giteditor: an editor mode and a path are required")
		return 2
	}
	mode, path := args[0], args[len(args)-1]
	var err error
	switch mode {
	case SequenceEditor:
		err = installTodo(path, env)
	case MessageEditor:
		err = installMessage(path, env)
	default:
		fmt.Fprintf(os.Stderr, "giteditor: unknown mode %q\n", mode)
		return 2
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "giteditor: %v\n", err)
		return 1
	}
	return 0
}

// installTodo overwrites the file git just wrote with the prepared todo, in
// place: git keeps reading the path it handed over.
func installTodo(path string, env []string) error {
	source := lookupEnv(env, TODOEnv)
	if source == "" {
		return fmt.Errorf("%s is not set", TODOEnv)
	}
	todo, err := os.ReadFile(source)
	if err != nil {
		return fmt.Errorf("read the todo: %w", err)
	}
	if err := os.WriteFile(path, todo, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

// installMessage answers the Nth message request from the queue. A missing or
// empty message leaves git's text alone — squash opens the editor with the
// combined message, which is often exactly what the user wants — and still
// advances the index, so the next request keeps its place.
func installMessage(path string, env []string) error {
	directory := lookupEnv(env, MessagesEnv)
	if directory == "" {
		return fmt.Errorf("%s is not set", MessagesEnv)
	}
	indexPath := filepath.Join(directory, "index")
	index, err := readIndex(indexPath)
	if err != nil {
		return err
	}
	message, queued, err := readQueuedMessage(filepath.Join(directory, strconv.Itoa(index)))
	if err != nil {
		return err
	}
	if queued && message != "" {
		if err := os.WriteFile(path, []byte(message), 0o600); err != nil {
			return fmt.Errorf("write %s: %w", path, err)
		}
	}
	return os.WriteFile(indexPath, []byte(strconv.Itoa(index+1)), 0o600)
}

func readIndex(path string) (int, error) {
	contents, err := os.ReadFile(path)
	if err != nil {
		return 0, fmt.Errorf("read the message index: %w", err)
	}
	index, err := strconv.Atoi(strings.TrimSpace(string(contents)))
	if err != nil || index < 0 {
		return 0, fmt.Errorf("the message index is not a number: %q", contents)
	}
	return index, nil
}

// readQueuedMessage reports false when the queue has no answer for this request.
func readQueuedMessage(path string) (string, bool, error) {
	contents, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("read the queued message: %w", err)
	}
	return string(contents), true, nil
}

// lookupEnv reads the last entry for key, matching how gitx merges layers: the
// caller's value is the one that wins.
func lookupEnv(env []string, key string) string {
	value := ""
	for _, entry := range env {
		name, text, ok := strings.Cut(entry, "=")
		if ok && name == key {
			value = text
		}
	}
	return value
}
