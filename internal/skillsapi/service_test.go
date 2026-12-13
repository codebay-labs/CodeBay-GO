package skillsapi

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func writeSkill(t *testing.T, dir, name, body string) {
	t.Helper()
	d := filepath.Join(dir, name)
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, "SKILL.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func list(t *testing.T, p Params) Result {
	t.Helper()
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	out, err := New().List(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	return out.(Result)
}

// The description is the point: it is the "use when…" line another member needs
// to decide whether to hand work here. A name alone does not say that.
func TestReadsNameAndDescription(t *testing.T) {
	home := t.TempDir()
	writeSkill(t, filepath.Join(home, ".claude", "skills"), "redash-prod",
		"---\nname: redash-prod\ndescription: Use when 要查正式环境日志\n---\n\n# 正文\n")
	got := list(t, Params{Agent: "claudeCode", Home: home})
	if len(got.Skills) != 1 {
		t.Fatalf("skills = %+v", got.Skills)
	}
	sk := got.Skills[0]
	if sk.Name != "redash-prod" || sk.Description != "Use when 要查正式环境日志" {
		t.Fatalf("skill = %+v", sk)
	}
	if sk.Scope != "user" {
		t.Fatalf("scope = %q", sk.Scope)
	}
}

// Each agent keeps its skills in its own place; a folder must not be invented
// for an agent that has no convention.
func TestPerAgentDirectories(t *testing.T) {
	home := t.TempDir()
	writeSkill(t, filepath.Join(home, ".codex", "skills"), "only-codex", "---\nname: only-codex\n---\n")
	if got := list(t, Params{Agent: "codex", Home: home}); len(got.Skills) != 1 {
		t.Fatalf("codex skills = %+v", got.Skills)
	}
	if got := list(t, Params{Agent: "claudeCode", Home: home}); len(got.Skills) != 0 {
		t.Fatalf("claude must not read codex's folder: %+v", got.Skills)
	}
	// An agent with no known convention reports nothing rather than a guess.
	unknown := list(t, Params{Agent: "someNewAgent", Home: home})
	if len(unknown.Skills) != 0 || len(unknown.Dirs) != 0 {
		t.Fatalf("an unmapped agent must report none, not a guess: %+v", unknown)
	}
}

// A checkout's skills travel with the work and outrank the user's of the same name.
func TestProjectSkillsOverrideUserOnes(t *testing.T) {
	home, work := t.TempDir(), t.TempDir()
	writeSkill(t, filepath.Join(home, ".claude", "skills"), "deploy", "---\nname: deploy\ndescription: user version\n---\n")
	writeSkill(t, filepath.Join(work, ".claude", "skills"), "deploy", "---\nname: deploy\ndescription: project version\n---\n")
	writeSkill(t, filepath.Join(work, ".claude", "skills"), "local-only", "---\nname: local-only\n---\n")
	got := list(t, Params{Agent: "claudeCode", Home: home, WorkDir: work})
	if len(got.Skills) != 2 {
		t.Fatalf("skills = %+v", got.Skills)
	}
	byName := map[string]Skill{}
	for _, sk := range got.Skills {
		byName[sk.Name] = sk
	}
	if byName["deploy"].Scope != "project" || byName["deploy"].Description != "project version" {
		t.Fatalf("the checkout's skill must win: %+v", byName["deploy"])
	}
	if byName["local-only"].Scope != "project" {
		t.Fatalf("project scope lost: %+v", byName["local-only"])
	}
}

// A folder without frontmatter still names a skill: the directory name is the
// handle the agent invokes.
func TestFallsBackToDirectoryName(t *testing.T) {
	home := t.TempDir()
	writeSkill(t, filepath.Join(home, ".claude", "skills"), "plain", "# 没有 frontmatter\n")
	got := list(t, Params{Agent: "claudeCode", Home: home})
	if len(got.Skills) != 1 || got.Skills[0].Name != "plain" {
		t.Fatalf("skills = %+v", got.Skills)
	}
}

// A machine without the folder is an empty answer, not a failure.
func TestMissingFolderIsNotAnError(t *testing.T) {
	got := list(t, Params{Agent: "claudeCode", Home: t.TempDir()})
	if len(got.Skills) != 0 {
		t.Fatalf("skills = %+v", got.Skills)
	}
}

// Skills are commonly symlinked in from a shared folder — over half of one real
// machine's Claude skills are. Missing them would grade half the roster wrong.
func TestFollowsSymlinkedSkills(t *testing.T) {
	home, shared := t.TempDir(), t.TempDir()
	writeSkill(t, shared, "linked", "---\nname: linked\ndescription: from the shared folder\n---\n")
	if err := os.MkdirAll(filepath.Join(home, ".claude", "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(shared, "linked"), filepath.Join(home, ".claude", "skills", "linked")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	got := list(t, Params{Agent: "claudeCode", Home: home})
	if len(got.Skills) != 1 || got.Skills[0].Name != "linked" {
		t.Fatalf("a symlinked skill was dropped: %+v", got.Skills)
	}
}

// The conventions verified on a real machine, one per agent.
func TestEveryMappedAgentHasItsOwnFolder(t *testing.T) {
	for agent, rel := range map[string]string{
		"antigravity": ".gemini/antigravity-cli/skills",
		"omp":         ".omp/agent/skills",
		"deepSeek":    ".dsh/skills",
	} {
		home := t.TempDir()
		writeSkill(t, filepath.Join(home, rel), "own", "---\nname: own\n---\n")
		got := list(t, Params{Agent: agent, Home: home})
		if len(got.Skills) != 1 || got.Skills[0].Name != "own" {
			t.Fatalf("%s: skills = %+v", agent, got.Skills)
		}
	}
}
