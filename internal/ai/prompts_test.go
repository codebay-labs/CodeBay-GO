package ai

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestPrepareChangesCutsAPatchAtTheBudget(t *testing.T) {
	patch := strings.Repeat("+a line of the diff\n", 600)
	prepared, truncated := PrepareChanges([]StagedChange{{Path: "big.go", Patch: patch}})
	if !truncated {
		t.Fatal("a patch past the budget was not reported as cut")
	}
	got := prepared[0].Patch
	if !strings.HasSuffix(got, TruncationMarker) {
		t.Fatalf("cut patch does not end with the marker")
	}
	if len(got) > DiffBudgetPerFile+len(TruncationMarker)+1 {
		t.Fatalf("cut patch is %d bytes", len(got))
	}
	if !strings.HasPrefix(patch, strings.TrimSuffix(strings.TrimSuffix(got, TruncationMarker), "\n")) {
		t.Error("the cut is not a prefix of the original patch")
	}

	prepared, truncated = PrepareChanges([]StagedChange{{Path: "small.go", Patch: "+one\n"}})
	if truncated || prepared[0].Patch != "+one\n" {
		t.Errorf("a patch inside the budget was cut: %+v", prepared[0])
	}
}

func TestPrepareChangesCutsInCharacters(t *testing.T) {
	// Counted in runes: a byte-wise budget would cut this far short of 8000.
	patch := strings.Repeat("中", DiffBudgetPerFile+100)
	prepared, _ := PrepareChanges([]StagedChange{{Path: "cjk.md", Patch: patch}})
	got := strings.TrimSuffix(prepared[0].Patch, "\n"+TruncationMarker)
	if !utf8.ValidString(got) || utf8.RuneCountInString(got) != DiffBudgetPerFile {
		t.Fatalf("cut to %d runes", utf8.RuneCountInString(got))
	}
}

func TestPrepareChangesStopsDescribingAfterTheFileLimit(t *testing.T) {
	changes := make([]StagedChange, MaxDescribedFiles+2)
	for index := range changes {
		changes[index] = StagedChange{Path: "file.go", Patch: "+line\n"}
	}
	prepared, truncated := PrepareChanges(changes)
	if !truncated || len(prepared) != len(changes) {
		t.Fatalf("prepared %d of %d, truncated = %v", len(prepared), len(changes), truncated)
	}
	if prepared[MaxDescribedFiles-1].Patch == "" || prepared[MaxDescribedFiles].Patch != "" {
		t.Error("the patch cutoff is not at MaxDescribedFiles")
	}

	// A list of paths alone is cheap, so sixty files keep every name.
	paths := make([]StagedChange, MaxDescribedFiles+10)
	for index := range paths {
		paths[index] = StagedChange{Path: "file.go"}
	}
	if prepared, truncated := PrepareChanges(paths); truncated || len(prepared) != len(paths) {
		t.Errorf("a list without patches was cut: %d of %d", len(prepared), len(paths))
	}
}

func TestCommitMessageMessageCarriesTheListBeforeThePatches(t *testing.T) {
	message := CommitMessageMessage([]StagedChange{
		{Path: "a.go", Kind: "modified", Patch: "+a"},
		{Path: "b.go", Kind: "added"},
	}, Context{ProjectPath: "/tmp/demo", Branch: "main"})

	for _, want := range []string{"Staged files: 2", "a.go  [modified]", "--- a.go\n+a", "Branch: main"} {
		if !strings.Contains(message, want) {
			t.Errorf("message is missing %q:\n%s", want, message)
		}
	}
	listAt, patchAt := strings.Index(message, "a.go"), strings.Index(message, "Staged patches:")
	if listAt < 0 || patchAt < 0 || listAt > patchAt {
		t.Errorf("list and patches are in the wrong order:\n%s", message)
	}
	if strings.Index(message, "Branch: main") > strings.Index(message, "Staged files") {
		t.Errorf("the project context follows the file list:\n%s", message)
	}
	if strings.Contains(message, "b.go  [added]\n--- ") || strings.Contains(message, "truncated") {
		t.Errorf("a whole request describes more or less than it has:\n%s", message)
	}
}

func TestCommitMessageMessageSaysWhenItWasCut(t *testing.T) {
	long := strings.Repeat("+line\n", DiffBudgetPerFile)
	message := CommitMessageMessage(
		[]StagedChange{{Path: "a.go", Patch: long}}, Context{})
	if !strings.Contains(strings.ToLower(message), "truncated") ||
		!strings.Contains(message, TruncationMarker) {
		t.Errorf("a cut request does not say so:\n%s", message)
	}
	if message := CommitMessageMessage(nil, Context{}); !strings.Contains(message, "Staged files: 0") ||
		strings.Contains(message, "Staged patches:") {
		t.Errorf("an empty request = %q", message)
	}
}

func TestPluginAuthorMessageCarriesTheLanguage(t *testing.T) {
	message := PluginAuthorMessage("wrap aider", "Chinese", Context{Branch: "main"})
	for _, want := range []string{"Write the reply in: Chinese", "Branch: main"} {
		if !strings.Contains(message, want) {
			t.Errorf("message is missing %q: %q", want, message)
		}
	}
	if !strings.HasSuffix(message, "wrap aider") {
		t.Errorf("the request is not last: %q", message)
	}
	if without := PluginAuthorMessage("wrap aider", "", Context{}); strings.Contains(without, "Write the reply in:") {
		t.Errorf("an absent language was still named: %q", without)
	}
}

func TestInstructionsCarryTheirContracts(t *testing.T) {
	for _, want := range []string{"Conventional Commits", "BREAKING CHANGE"} {
		if !strings.Contains(CommitMessageInstructions, want) {
			t.Errorf("the commit instructions do not carry %q", want)
		}
	}
	for _, want := range []string{"sessionsDirectory", "supplied by the caller"} {
		if !strings.Contains(PluginAuthorInstructions, want) {
			t.Errorf("the plugin instructions do not carry %q", want)
		}
	}
}
