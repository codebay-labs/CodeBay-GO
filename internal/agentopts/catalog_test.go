package agentopts

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/codebay-labs/codebay-go/internal/acp"
)

func TestKeysTrimWhitespace(t *testing.T) {
	if got, want := MemberOptionsKey(" devbox ", " claude "), "devbox|claude"; got != want {
		t.Fatalf("MemberOptionsKey = %q, want %q", got, want)
	}
	if got, want := CatalogKey(" devbox ", " claude ", " /work/my-app "), "devbox|claude|/work/my-app"; got != want {
		t.Fatalf("CatalogKey = %q, want %q", got, want)
	}
}

func TestCatalogFreshWindow(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	if (Catalog{}).Fresh(now) {
		t.Fatal("zero catalog must not be fresh")
	}
	if !(Catalog{At: now.Add(-FreshFor + time.Second).Unix()}).Fresh(now) {
		t.Fatal("catalog inside FreshFor must be fresh")
	}
	if (Catalog{At: now.Add(-FreshFor - time.Second).Unix()}).Fresh(now) {
		t.Fatal("catalog older than FreshFor must be stale")
	}
}

func TestCatalogUsable(t *testing.T) {
	if (Catalog{}).Usable() {
		t.Fatal("empty catalog must not be usable")
	}
	if !(Catalog{Modes: []acp.ModeOption{{ID: "ask"}}}).Usable() {
		t.Fatal("modes-only catalog must be usable")
	}
	if !(Catalog{Config: []acp.ConfigOption{{ID: "model"}}}).Usable() {
		t.Fatal("config-only catalog must be usable")
	}
}

func TestMergePreservesPerModelThoughts(t *testing.T) {
	prev := Catalog{
		At:            100,
		Config:        []acp.ConfigOption{{ID: "model", CurrentValue: "opus"}},
		Modes:         []acp.ModeOption{{ID: "ask"}},
		CurrentMode:   "ask",
		ModelThoughts: map[string][]acp.ConfigValue{"opus": {{Value: "high"}}},
	}
	next := Catalog{
		At:       200,
		Config:   []acp.ConfigOption{{ID: "model", CurrentValue: "sonnet"}, {ID: "thought_level", CurrentValue: "low", Options: []acp.ConfigValue{{Value: "low"}, {Value: "medium"}}}},
		Modes:    []acp.ModeOption{{ID: "build"}},
		Commands: []acp.Command{{Name: "review"}},
	}
	got := Merge(prev, next)
	if got.At != 200 {
		t.Fatalf("At = %d, want 200", got.At)
	}
	if len(got.Config) != 2 || got.Modes[0].ID != "build" || got.CurrentMode != "" {
		t.Fatalf("merge did not take next menus: %+v", got)
	}
	if len(got.Commands) != 1 {
		t.Fatalf("commands = %+v, want next commands", got.Commands)
	}
	// The previous model's thought levels survive and the new model's
	// thought levels are recorded under its current value.
	if len(got.ModelThoughts["opus"]) != 1 || got.ModelThoughts["opus"][0].Value != "high" {
		t.Fatalf("previous model thoughts lost: %+v", got.ModelThoughts)
	}
	if len(got.ModelThoughts["sonnet"]) != 2 || got.ModelThoughts["sonnet"][1].Value != "medium" {
		t.Fatalf("new model thoughts not recorded: %+v", got.ModelThoughts)
	}

	// A later update with only a model switch must keep the catalog menus and
	// stored thought levels while updating At.
	switchOnly := Catalog{At: 300, Config: []acp.ConfigOption{{ID: "model", CurrentValue: "opus"}}}
	got = Merge(got, switchOnly)
	if got.At != 300 || len(got.Modes) != 1 || len(got.Config) != 1 || got.Config[0].CurrentValue != "opus" {
		t.Fatalf("model-only merge broke menus: %+v", got)
	}
	if len(got.ModelThoughts["sonnet"]) != 2 {
		t.Fatalf("thoughts dropped on model-only merge: %+v", got.ModelThoughts)
	}

	// A fresh mode config clears legacy modes, matching the historical merge.
	got = Merge(got, Catalog{At: 400, Config: []acp.ConfigOption{{ID: "mode", CurrentValue: "plan", Options: []acp.ConfigValue{{Value: "plan"}}}}})
	if got.Modes != nil || got.CurrentMode != "" {
		t.Fatalf("mode config did not clear legacy modes: %+v", got)
	}
}

func TestLoadMergedUsesNewerCover(t *testing.T) {
	member := Catalog{At: 100, Config: []acp.ConfigOption{{ID: "model", CurrentValue: "opus"}}}
	oldCover := Catalog{At: 50, Config: []acp.ConfigOption{{ID: "model", CurrentValue: "haiku"}}}
	got, ok := LoadMerged(member, true, oldCover, true)
	if !ok || got.Config[0].CurrentValue != "opus" || got.At != 100 {
		t.Fatalf("older cover must not override member: ok=%v cat=%+v", ok, got)
	}

	newCover := Catalog{At: 200, Config: []acp.ConfigOption{{ID: "model", CurrentValue: "sonnet"}}}
	got, ok = LoadMerged(member, true, newCover, true)
	if !ok || got.Config[0].CurrentValue != "sonnet" || got.At != 200 {
		t.Fatalf("newer cover must override member: ok=%v cat=%+v", ok, got)
	}

	// Cover-only cache is still usable when member options are absent.
	got, ok = LoadMerged(Catalog{}, false, newCover, true)
	if !ok || got.At != 200 {
		t.Fatalf("cover-only merge failed: ok=%v cat=%+v", ok, got)
	}
	// Empty cover never produces a usable catalog.
	if _, ok = LoadMerged(Catalog{}, false, Catalog{At: 999}, true); ok {
		t.Fatal("empty cover must not be reported as cached")
	}
}

func TestModeChoicesAndThoughts(t *testing.T) {
	cat := Catalog{
		Config: []acp.ConfigOption{
			{ID: "model", Category: "model", CurrentValue: "opus", Options: []acp.ConfigValue{{Value: "opus", Name: "Opus"}, {Value: "sonnet"}}},
			{ID: "thought_level", Category: "thought_level", CurrentValue: "high", Options: []acp.ConfigValue{{Value: "low"}, {Value: "high"}}},
		},
		Modes:         []acp.ModeOption{{ID: "ask", Name: "Ask"}},
		CurrentMode:   "ask",
		ModelThoughts: map[string][]acp.ConfigValue{"sonnet": {{Value: "medium"}}},
	}
	models := ChoiceOptionsFromConfig(cat.Config[0].Options)
	if len(models) != 2 || models[0].Name != "Opus" || models[1].Name == "" {
		t.Fatalf("model choices = %+v", models)
	}
	modes, current := ModeChoices(cat.Config, cat.Modes, cat.CurrentMode)
	if len(modes) != 1 || modes[0].Value != "ask" || current != "ask" {
		// The mode config option is absent above, so legacy modes win.
		t.Fatalf("modes = %+v current=%q", modes, current)
	}

	thoughts, all := Thoughts(cat, "sonnet")
	if len(thoughts) != 1 || thoughts[0].Value != "medium" {
		t.Fatalf("selected model thoughts = %+v", thoughts)
	}
	if len(all) != 1 || len(all["sonnet"]) != 1 {
		t.Fatalf("model thoughts map = %+v", all)
	}
	thoughts, _ = Thoughts(cat, "")
	if len(thoughts) != 2 {
		t.Fatalf("fallback thoughts = %+v", thoughts)
	}
}

func TestBuildEngineOptions(t *testing.T) {
	builtins := []EngineSpec{{Kind: "claude", Name: "Claude"}, {Kind: "codex", Name: "Codex"}}
	got := BuildEngineOptions(map[string]string{"codex": "/usr/bin/codex"}, builtins)
	if len(got) != 2 || got[0].Kind != "claude" || got[0].Installed || !got[1].Installed {
		t.Fatalf("engines = %+v", got)
	}
	if empty := BuildEngineOptions(nil, nil); empty == nil || len(empty) != 0 {
		t.Fatalf("empty engines = %#v, want non-nil empty slice", empty)
	}
}

func TestClipText(t *testing.T) {
	if got := ClipText("", 10); got != "" {
		t.Fatalf("ClipText empty = %q", got)
	}
	if got := ClipText("你好", 10); got != "你好" {
		t.Fatalf("ClipText short = %q", got)
	}
	got := ClipText(strings.Repeat("你", 10), 8)
	if !strings.HasSuffix(got, "…") || !utf8.ValidString(got) || len(got) > 8+len("…") {
		t.Fatalf("ClipText long = %q (len=%d)", got, len(got))
	}
}
