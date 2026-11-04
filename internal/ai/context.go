package ai

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/gitx"
)

// RecentCommitLimit is how much of the project's own style is quoted: past a
// handful the lines say nothing new and cost tokens on every request.
const RecentCommitLimit = 5

// InstructionFileNames are the files whose presence is reported, in preference
// order. AGENTS.md comes first because it is addressed to an agent.
var InstructionFileNames = []string{"AGENTS.md", "CLAUDE.md", ".cursorrules", "README.md"}

// Context is what a model is told about the project beyond the thing it was asked
// to describe. Deliberately small: the diff already spends the budget.
type Context struct {
	// ProjectPath is the absolute directory the request is about.
	ProjectPath string
	// Branch is empty on a detached HEAD or outside a repository.
	Branch string
	// RecentCommitSubjects is newest first, empty for a repository with no commits.
	RecentCommitSubjects []string
	// InstructionFiles names the files that exist, never their contents.
	InstructionFiles []string
}

// IsEmpty reports whether there is anything to say.
func (c Context) IsEmpty() bool {
	return len(c.Lines()) == 0
}

// Lines renders the context as labelled facts, which a model quotes back
// correctly where a sentence about the same fact gets paraphrased.
func (c Context) Lines() []string {
	var lines []string
	if c.ProjectPath != "" {
		lines = append(lines, "Project path: "+c.ProjectPath)
	}
	if c.Branch != "" {
		lines = append(lines, "Branch: "+c.Branch)
	}
	if len(c.RecentCommitSubjects) > 0 {
		lines = append(lines, "", "Recent commit messages, as this project's own style:")
		for _, subject := range c.RecentCommitSubjects {
			lines = append(lines, "  "+subject)
		}
	}
	if len(c.InstructionFiles) > 0 {
		lines = append(lines, "", "Instruction files in this project (contents not read):")
		for _, name := range c.InstructionFiles {
			lines = append(lines, "  "+name)
		}
	}
	return lines
}

// ReadContext gathers the project's facts. Every failure degrades to a smaller
// context: not a repository, no git and a broken log are "nothing to say".
func ReadContext(ctx context.Context, directory string) Context {
	result := Context{}
	if strings.TrimSpace(directory) == "" {
		return result
	}
	result.ProjectPath = directory
	if absolute, err := filepath.Abs(directory); err == nil {
		result.ProjectPath = absolute
	}
	result.InstructionFiles = instructionFiles(directory)

	// Not a repository, or no git at all: the branch name is still one file away,
	// and the log has nothing to add.
	reader, err := gitread.New()
	if err != nil {
		result.Branch, _ = gitread.CurrentBranch(directory)
		return result
	}
	root, err := reader.RepositoryRoot(ctx, directory)
	if err != nil {
		result.Branch, _ = gitread.CurrentBranch(directory)
		return result
	}
	result.Branch, _ = gitread.CurrentBranch(root)
	// The log is read through the reader's own git, so the branch and the log share
	// one failure mode.
	output, err := reader.Runner.Query(ctx, root, gitx.TierRead,
		"log", "-n", strconv.Itoa(RecentCommitLimit), "--format=%s")
	if err != nil || output.Status != 0 {
		return result
	}
	for _, line := range strings.Split(output.Stdout, "\n") {
		if subject := strings.TrimSpace(line); subject != "" {
			result.RecentCommitSubjects = append(result.RecentCommitSubjects, subject)
		}
		if len(result.RecentCommitSubjects) == RecentCommitLimit {
			break
		}
	}
	return result
}

// instructionFiles reports which of the known files exist. Their contents are not
// read: the request only needs to say where the project's rules live.
func instructionFiles(directory string) []string {
	var found []string
	for _, name := range InstructionFileNames {
		info, err := os.Stat(filepath.Join(directory, name))
		if err != nil || info.IsDir() {
			continue
		}
		found = append(found, name)
	}
	return found
}
