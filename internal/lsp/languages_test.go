package lsp

import (
	"reflect"
	"testing"
)

// byID is the shipped server with that id.
func byID(id string) *ServerSpec {
	for _, spec := range serverSpecs {
		for current := spec; current != nil; current = current.Fallback {
			if current.ID == id {
				return current
			}
		}
	}
	return nil
}

// TestGroupsHoldEveryLanguageAndItsFallbacks proves the settings page can name
// each language once, with the servers that may serve it.
func TestGroupsHoldEveryLanguageAndItsFallbacks(t *testing.T) {
	byKey := map[string]LanguageGroup{}
	for _, group := range Groups() {
		byKey[group.Key] = group
	}
	python, ok := byKey["python"]
	if !ok {
		t.Fatalf("no python group: %v", byKey)
	}
	if got := len(python.Candidates); got != 2 {
		t.Fatalf("python candidates = %d, want the server and its fallback", got)
	}
	if python.Name != "Python" {
		t.Errorf("python name = %q", python.Name)
	}
	goGroup := byKey["go"]
	if goGroup.Name != "Go" || len(goGroup.Extensions) != 1 || goGroup.Extensions[0] != ".go" {
		t.Errorf("go group = %+v", goGroup)
	}
	found := false
	for _, ext := range byKey["typescript"].Extensions {
		if ext == ".tsx" {
			found = true
		}
	}
	if !found {
		t.Errorf("typescript extensions = %v, want .tsx among them", byKey["typescript"].Extensions)
	}
}

// TestLanguageSettingsPickTheServer proves a language own choice wins over
// what its extension would pick, including the choice of no server at all.
func TestLanguageSettingsPickTheServer(t *testing.T) {
	t.Cleanup(func() { SetLanguages(nil) })
	SetLanguages(map[string]LanguageSettings{"python": {Server: "pylsp"}})
	spec := SpecForPath("/tmp/script.py")
	if spec == nil || spec.ID != "pylsp" {
		t.Fatalf("SpecForPath(.py) = %+v, want the chosen pylsp", spec)
	}
	if got := LanguageKeyForPath("/tmp/script.py"); got != "python" {
		t.Fatalf("language key = %q, want python", got)
	}
	SetLanguages(map[string]LanguageSettings{"python": {Server: "none"}})
	if spec := SpecForPath("/tmp/script.py"); spec != nil {
		t.Fatalf("no server was chosen, yet %+v answered", spec)
	}
	if _, ok := Find(byID("pyright")); ok {
		t.Fatalf("an installed server must not start when the language says none")
	}
	if spec := SpecForPath("/tmp/main.go"); spec == nil || spec.ID != "gopls" {
		t.Fatalf("another language is unaffected: %+v", spec)
	}
}

// TestLanguageSettingsStartTheServerTheyName proves the executable, arguments
// and environment reach the command line that starts the server.
func TestLanguageSettingsStartTheServerTheyName(t *testing.T) {
	t.Cleanup(func() { SetLanguages(nil) })
	SetLanguages(map[string]LanguageSettings{"go": {
		Command: "/opt/sdk/go/bin/gopls",
		Args:    []string{"-remote=auto"},
		Env:     []string{"GOROOT=/opt/sdk/go", "PATH=/usr/bin"},
	}})
	executable, ok := Find(byID("gopls"))
	if !ok {
		t.Fatalf("the named executable was not taken")
	}
	if executable.Command != "/opt/sdk/go/bin/gopls" {
		t.Errorf("command = %q", executable.Command)
	}
	if got, want := executable.Args, []string{"-remote=auto"}; !reflect.DeepEqual(got, want) {
		t.Errorf("args = %v, want %v", got, want)
	}
	if got, want := executable.Env, []string{"GOROOT=/opt/sdk/go", "PATH=/usr/bin"}; !reflect.DeepEqual(got, want) {
		t.Errorf("env = %v, want %v", got, want)
	}
}

// TestMergeEnvReplacesTheSameName proves a configured variable wins over the
// process own, and the rest of the environment stays.
func TestMergeEnvReplacesTheSameName(t *testing.T) {
	got := mergeEnv([]string{"A=1", "B=2"}, []string{"B=3", "C=4"})
	want := []string{"A=1", "B=3", "C=4"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("mergeEnv = %v, want %v", got, want)
	}
}
