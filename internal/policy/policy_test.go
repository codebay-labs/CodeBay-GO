package policy

import (
	"encoding/json"
	"strings"
	"testing"
)

// A shared VM can compile — that is the point. The rule must forbid it anyway,
// and an agent denied a build must not read the denial as a missing toolchain.
func TestBuildIsForbiddenEvenThoughItIsPossible(t *testing.T) {
	rules := []Rule{{
		Remote: "vm121", Deny: CapBuild,
		Why: "共享 VM，磁盘上限曾写满", Reroute: "Mac",
	}}
	caps, text := Classify("go build ./...", "execute", json.RawMessage(`{"command":"go build ./..."}`))
	if got := Check(rules, "vm121", caps, text); got == nil {
		t.Fatal("a build on the forbidden host was allowed")
	}
	if Check(rules, "", caps, text) != nil {
		t.Fatal("the local machine must not inherit the VM's rule")
	}
	note := rules[0].Note()
	for _, want := range []string{"vm121", "共享 VM", "@Mac", "不要安装工具链"} {
		if !strings.Contains(note, want) {
			t.Fatalf("denial note missing %q: %s", want, note)
		}
	}
}

// Installing a toolchain is the usual way around a build ban, so it is its own
// class and a build rule alone must not be the only defence offered.
func TestInstallIsItsOwnClass(t *testing.T) {
	caps, text := Classify("brew install go", "execute", nil)
	if !has(caps, CapInstall) {
		t.Fatalf("install not classified: %v", caps)
	}
	build := []Rule{{Remote: "", Deny: CapBuild}}
	if Check(build, "", caps, text) != nil {
		t.Fatal("a build rule should not claim an install")
	}
	install := []Rule{{Remote: "", Deny: CapInstall}}
	if Check(install, "", caps, text) == nil {
		t.Fatal("install rule did not match")
	}
}

// A read-only member is one rule, not a list of every command it might run.
func TestExecForbidsEverything(t *testing.T) {
	rules := []Rule{{Remote: "", Deny: CapExec, Why: "只读成员"}}
	for _, cmd := range []string{"ls", "cat README.md", "git log", "go build", "brew install go"} {
		caps, text := Classify(cmd, "execute", nil)
		if Check(rules, "", caps, text) == nil {
			t.Fatalf("read-only rule allowed %q", cmd)
		}
	}
}

// Match narrows a rule to one target, which is how a single production data host
// is banned without banning every query.
func TestMatchNarrowsToOneTarget(t *testing.T) {
	rules := []Rule{{Remote: "", Deny: CapExec, Match: "galaxy-tx.example.com", Why: "生产库"}}
	caps, prod := Classify("curl galaxy-tx.example.com/api", "execute", nil)
	if Check(rules, "", caps, prod) == nil {
		t.Fatal("the production host was not caught")
	}
	caps, dev := Classify("curl 10.248.35.101/api", "execute", nil)
	if Check(rules, "", caps, dev) != nil {
		t.Fatal("the test host must stay allowed")
	}
}

// An unfamiliar rawInput shape must still be classified: agents nest commands
// under their own keys.
func TestClassifyWalksNestedInput(t *testing.T) {
	caps, _ := Classify("run", "execute", json.RawMessage(`{"opts":{"argv":["sh","-c","make all"]}}`))
	if !has(caps, CapBuild) {
		t.Fatalf("nested command not classified: %v", caps)
	}
}

// Notes only speaks for the machine the member runs on.
func TestNotesAreScopedToHost(t *testing.T) {
	rules := []Rule{
		{Remote: "vm121", Deny: CapBuild, Why: "共享"},
		{Remote: "", Deny: CapInstall, Why: "本机保持干净"},
	}
	if got := Notes(rules, "vm121"); !strings.Contains(got, "共享") || strings.Contains(got, "本机保持干净") {
		t.Fatalf("vm notes leaked another host's rule: %s", got)
	}
	if Notes(rules, "other") != "" {
		t.Fatal("an unrelated host must get no block")
	}
}

func has(caps []Capability, want Capability) bool {
	for _, c := range caps {
		if c == want {
			return true
		}
	}
	return false
}

func TestClassifyToolAndAllowPaths(t *testing.T) {
	for _, kind := range []string{"read", "search", "fetch", "think"} {
		if caps, _ := ClassifyTool("inspect", kind, nil, []string{"main.go"}); len(caps) != 0 {
			t.Fatalf("kind %q should not be restricted, got %v", kind, caps)
		}
	}
	caps, text := ClassifyTool("edit file", "edit", nil, []string{"docs/spec.md"})
	if !has(caps, CapWrite) {
		t.Fatalf("edit must classify as CapWrite, got %v", caps)
	}
	designRule := []Rule{{
		Remote:     "",
		Deny:       CapWrite,
		AllowPaths: []string{"*.md", "docs/**", "*.svg"},
	}}
	if CheckPaths(designRule, "", caps, text, []string{"docs/spec.md", "README.md"}) != nil {
		t.Fatal("design write to docs/markdown should be allowed")
	}
	if CheckPaths(designRule, "", caps, text, []string{"docs/spec.md", "internal/app/main.go"}) == nil {
		t.Fatal("mixed write touching main.go must be denied")
	}
	if CheckPaths(designRule, "", caps, text, nil) == nil {
		t.Fatal("write with unknown paths must be denied when CapWrite is restricted")
	}
}

func TestToolPolicyCommandBoundaries(t *testing.T) {
	for _, tc := range []struct{ title, raw string }{
		{"bash", `{"command":"git status --porcelain=v1","description":"Confirm master gap and branch naming conventions"}`},
		{"bash", `{"command":"grep 'makeMessage' task.go","description":"check go build prerequisites"}`},
		{"mcp__codebay-channel__workspace_note", `{"text":"makeRmdMessage, go build and rm test"}`},
		{"grep makeRmdMessage sender.go", ""},
	} {
		caps, _ := Classify(tc.title, "other", []byte(tc.raw))
		if len(caps) != 1 || caps[0] != CapExec {
			t.Errorf("%s %s: %v", tc.title, tc.raw, caps)
		}
	}
	for cmd, want := range map[string]Capability{"git status; /bin/rm -f x": CapWrite, "cat > plan.json": CapWrite, "make all": CapBuild, "go test ./...": CapBuild, "sed -i.bak s/a/b/ f": CapWrite, "npm i pkg": CapInstall} {
		caps, _ := Classify(cmd, "execute", nil)
		if !has(caps, want) {
			t.Errorf("%s: %v", cmd, caps)
		}
	}
}
