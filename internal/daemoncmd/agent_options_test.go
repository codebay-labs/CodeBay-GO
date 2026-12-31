package daemoncmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/agentopts"
	"github.com/codebay-labs/codebay-go/internal/agentsapi"
	"github.com/codebay-labs/codebay-go/internal/bilicontext"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/hostrouter"
	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// ---------------------------------------------------------------------------
// Shared test helpers
// ---------------------------------------------------------------------------

func localRPCContext() context.Context {
	return protocol.WithCaller(context.Background(), localCaller())
}

func rawTestRPC(t *testing.T, method string, params any) string {
	t.Helper()
	payload := map[string]any{"id": 1, "method": method}
	if params != nil {
		paramsJSON, err := json.Marshal(params)
		if err != nil {
			t.Fatalf("marshal params for %s: %v", method, err)
		}
		payload["params"] = json.RawMessage(paramsJSON)
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal request for %s: %v", method, err)
	}
	return string(encoded)
}

func callTestRPC(t *testing.T, h *handler, ctx context.Context, method string, params any) handlerRPCResult {
	t.Helper()
	return callHandlerRPC(t, h, ctx, rawTestRPC(t, method, params))
}

func mustCallTestRPC(t *testing.T, h *handler, ctx context.Context, method string, params, out any) {
	t.Helper()
	res := callTestRPC(t, h, ctx, method, params)
	if res.Error != nil {
		t.Fatalf("%s failed: %+v", method, res.Error)
	}
	if out == nil {
		return
	}
	if err := json.Unmarshal(res.Result, out); err != nil {
		t.Fatalf("%s decode result: %v (%s)", method, err, res.Result)
	}
}

func wantProtocolError(t *testing.T, res handlerRPCResult, code string) *protocol.Error {
	t.Helper()
	if res.Error == nil {
		t.Fatalf("expected error %q, got result %s", code, res.Result)
	}
	if res.Error.Code != code {
		t.Fatalf("error code = %q (%v), want %q", res.Error.Code, res.Error, code)
	}
	return res.Error
}

func pairedRPCContext(deviceID string, rev uint64, scopes ...string) context.Context {
	return protocol.WithCaller(context.Background(), &protocol.CallerContext{
		Kind:     protocol.CallerPairedDevice,
		DeviceID: deviceID,
		ScopeRev: rev,
		Scopes:   scopes,
	})
}

// setupPairedHandler installs a fresh pairing session file plus a paired device
// on the handler and returns the device ID and the default mobile scopes.
func setupPairedHandler(t *testing.T, h *handler) (string, []string) {
	t.Helper()
	sessionFile, deviceID := setupPairedTestDevice(t)
	h.pairing = &pairingController{sessionFile: sessionFile, enabled: true, now: time.Now}
	h.pairing.scopeRevoked = h.handleScopeRevoked
	return deviceID, protocol.DefaultMobileScopes()
}

func modelOption(current string, values ...string) acp.ConfigOption {
	options := make([]acp.ConfigValue, 0, len(values))
	for _, value := range values {
		options = append(options, acp.ConfigValue{Value: value, Name: value})
	}
	return acp.ConfigOption{
		ID:           "model",
		Name:         "Model",
		Category:     "model",
		Type:         "select",
		CurrentValue: current,
		Options:      options,
	}
}

func thoughtOption(current string, values ...string) acp.ConfigOption {
	options := make([]acp.ConfigValue, 0, len(values))
	for _, value := range values {
		options = append(options, acp.ConfigValue{Value: value, Name: value})
	}
	return acp.ConfigOption{
		ID:           "thought_level",
		Name:         "Thought level",
		Category:     "thought_level",
		Type:         "select",
		CurrentValue: current,
		Options:      options,
	}
}

func putCatalogCache(t *testing.T, h *handler, table, key string, cat agentopts.Catalog) {
	t.Helper()
	encoded, err := json.Marshal(cat)
	if err != nil {
		t.Fatalf("marshal catalog: %v", err)
	}
	h.remoteCache.Put(table, key, string(encoded))
}

func writeTestExecutable(t *testing.T, dir, name string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir bin dir: %v", err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write executable %s: %v", name, err)
	}
	return path
}

func writeTestSkill(t *testing.T, root, name, description string) {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir skill %s: %v", name, err)
	}
	content := "---\nname: " + name + "\ndescription: " + description + "\n---\n\nTest skill body.\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(content), 0o644); err != nil {
		t.Fatalf("write skill %s: %v", name, err)
	}
}

func engineOption(t *testing.T, engines []agentopts.EngineOption, kind string) agentopts.EngineOption {
	t.Helper()
	for _, engine := range engines {
		if engine.Kind == kind {
			return engine
		}
	}
	t.Fatalf("engine %q missing from %+v", kind, engines)
	return agentopts.EngineOption{}
}

func skillNames(skills []agentopts.SkillOption) []string {
	out := make([]string, 0, len(skills))
	for _, skill := range skills {
		out = append(out, skill.Name)
	}
	return out
}

func callOptionsRPC(t *testing.T, h *handler, ctx context.Context, req agentopts.OptionsRequest) agentopts.OptionsResponse {
	t.Helper()
	var resp agentopts.OptionsResponse
	mustCallTestRPC(t, h, ctx, protocol.MethodAgentOptions, req, &resp)
	return resp
}

func callCatalogGetRPC(t *testing.T, h *handler, ctx context.Context, params agentopts.CatalogGetParams) agentopts.CatalogGetResult {
	t.Helper()
	var res agentopts.CatalogGetResult
	mustCallTestRPC(t, h, ctx, protocol.MethodAgentCatalogGet, params, &res)
	return res
}

func callCatalogSaveRPC(t *testing.T, h *handler, ctx context.Context, params agentopts.CatalogSaveParams) agentopts.CatalogSaveResult {
	t.Helper()
	var res agentopts.CatalogSaveResult
	mustCallTestRPC(t, h, ctx, protocol.MethodAgentCatalogSave, params, &res)
	return res
}

// ---------------------------------------------------------------------------
// agent.catalog.save / agent.catalog.get
// ---------------------------------------------------------------------------

func TestAgentCatalogSaveMergeAndGetFreshness(t *testing.T) {
	t.Run("merge preserves per-model thoughts and modes", func(t *testing.T) {
		h := newMetaTestHandler(t)
		ctx := localRPCContext()
		now := time.Now().Unix()

		first := agentopts.Catalog{
			At: now - 180,
			Config: []acp.ConfigOption{
				modelOption("gpt-5", "gpt-4.1", "gpt-5"),
				thoughtOption("high", "low", "medium", "high"),
			},
			Modes:       []acp.ModeOption{{ID: "plan", Name: "Plan"}, {ID: "code", Name: "Code"}},
			CurrentMode: "plan",
			Commands:    []acp.Command{{Name: "compact", Description: "Compact the thread"}},
		}
		firstRes := callCatalogSaveRPC(t, h, ctx, agentopts.CatalogSaveParams{
			AgentKind: "codex",
			WorkDir:   "/tmp/my-app",
			Catalog:   first,
		})
		if firstRes.Catalog.At != now-180 {
			t.Fatalf("first save At = %d, want %d", firstRes.Catalog.At, now-180)
		}
		if got := len(firstRes.Catalog.ModelThoughts["gpt-5"]); got != 3 {
			t.Fatalf("first save model_thoughts[gpt-5] = %d levels, want 3", got)
		}

		// Second save switches model and thought levels but carries no modes.
		second := agentopts.Catalog{
			At: now - 60,
			Config: []acp.ConfigOption{
				modelOption("gpt-4.1", "gpt-4.1", "gpt-5"),
				thoughtOption("low", "low", "medium"),
			},
		}
		secondRes := callCatalogSaveRPC(t, h, ctx, agentopts.CatalogSaveParams{
			AgentKind: "codex",
			WorkDir:   "/tmp/my-app",
			Catalog:   second,
			SaveCover: false,
		})
		if secondRes.Catalog.At != now-60 {
			t.Fatalf("second save At = %d, want %d", secondRes.Catalog.At, now-60)
		}
		if len(secondRes.Catalog.ModelThoughts) != 2 {
			t.Fatalf("model_thoughts keys = %v, want gpt-5 and gpt-4.1", secondRes.Catalog.ModelThoughts)
		}
		if got := len(secondRes.Catalog.ModelThoughts["gpt-5"]); got != 3 {
			t.Fatalf("preserved model_thoughts[gpt-5] = %d levels, want 3", got)
		}
		if got := len(secondRes.Catalog.ModelThoughts["gpt-4.1"]); got != 2 {
			t.Fatalf("new model_thoughts[gpt-4.1] = %d levels, want 2", got)
		}
		modelCfg, ok := acp.FindConfig(secondRes.Catalog.Config, "model")
		if !ok || modelCfg.CurrentValue != "gpt-4.1" {
			t.Fatalf("merged model config = %+v, want current gpt-4.1", modelCfg)
		}
		if len(secondRes.Catalog.Modes) != 2 || secondRes.Catalog.CurrentMode != "plan" {
			t.Fatalf("modes = %+v current=%q, want previous modes preserved", secondRes.Catalog.Modes, secondRes.Catalog.CurrentMode)
		}
		if _, found := h.remoteCache.Get(agentopts.TableCatalog, agentopts.CatalogKey("", "codex", "/tmp/my-app")); found {
			t.Fatal("save_cover=false must not write the catalog cover table")
		}

		getRes := callCatalogGetRPC(t, h, ctx, agentopts.CatalogGetParams{
			AgentKind: "codex",
			WorkDir:   "/tmp/my-app",
			FreshOnly: true,
		})
		if !getRes.Cached || !getRes.Fresh {
			t.Fatalf("get fresh_only = cached=%v fresh=%v, want both true", getRes.Cached, getRes.Fresh)
		}
		if len(getRes.Catalog.ModelThoughts) != 2 {
			t.Fatalf("fresh get model_thoughts = %v, want two models", getRes.Catalog.ModelThoughts)
		}

		// save_cover=true writes both the member catalog and the cover catalog.
		third := agentopts.Catalog{
			At: now,
			Config: []acp.ConfigOption{
				modelOption("o3", "o3"),
				thoughtOption("max", "low", "max"),
			},
		}
		thirdRes := callCatalogSaveRPC(t, h, ctx, agentopts.CatalogSaveParams{
			AgentKind: "codex",
			WorkDir:   "/tmp/my-app",
			Catalog:   third,
			SaveCover: true,
		})
		if len(thirdRes.Catalog.ModelThoughts) != 3 {
			t.Fatalf("third save model_thoughts keys = %d, want 3", len(thirdRes.Catalog.ModelThoughts))
		}
		if got := len(thirdRes.Catalog.Commands); got != 1 {
			t.Fatalf("commands = %d, want previous command preserved", got)
		}
		coverRaw, found := h.remoteCache.Get(agentopts.TableCatalog, agentopts.CatalogKey("", "codex", "/tmp/my-app"))
		if !found {
			t.Fatal("save_cover=true did not write catalog cover entry")
		}
		var cover agentopts.Catalog
		if err := json.Unmarshal([]byte(coverRaw), &cover); err != nil {
			t.Fatalf("decode cover catalog: %v", err)
		}
		coverModel, ok := acp.FindConfig(cover.Config, "model")
		if !ok || coverModel.CurrentValue != "o3" {
			t.Fatalf("cover model = %+v, want o3", coverModel)
		}
		if cover.At != now {
			t.Fatalf("cover At = %d, want %d", cover.At, now)
		}
	})

	t.Run("cover-only merge and freshness window", func(t *testing.T) {
		h := newMetaTestHandler(t)
		ctx := localRPCContext()
		now := time.Now().Unix()

		member := agentopts.Catalog{
			At: now - 600,
			Config: []acp.ConfigOption{
				modelOption("member-model", "member-model"),
				thoughtOption("low", "low"),
			},
		}
		putCatalogCache(t, h, agentopts.TableMemberOptions, agentopts.MemberOptionsKey("", "openCode"), member)
		cover := agentopts.Catalog{
			At: now - 300,
			Config: []acp.ConfigOption{
				modelOption("cover-model", "cover-model"),
				thoughtOption("high", "low", "high"),
			},
			Modes:       []acp.ModeOption{{ID: "review", Name: "Review"}},
			CurrentMode: "review",
		}
		putCatalogCache(t, h, agentopts.TableCatalog, agentopts.CatalogKey("", "openCode", "/tmp/cover-app"), cover)

		getRes := callCatalogGetRPC(t, h, ctx, agentopts.CatalogGetParams{AgentKind: "openCode", WorkDir: "/tmp/cover-app"})
		if !getRes.Cached || !getRes.Fresh {
			t.Fatalf("cover get = cached=%v fresh=%v, want both true", getRes.Cached, getRes.Fresh)
		}
		modelCfg, _ := acp.FindConfig(getRes.Catalog.Config, "model")
		if modelCfg.CurrentValue != "cover-model" {
			t.Fatalf("merged model = %q, want cover-model (cover.At > member.At)", modelCfg.CurrentValue)
		}
		if len(getRes.Catalog.Modes) != 1 || getRes.Catalog.CurrentMode != "review" {
			t.Fatalf("cover modes = %+v current=%q, want review", getRes.Catalog.Modes, getRes.Catalog.CurrentMode)
		}

		// Without work_dir the cover catalog must not leak into the member view.
		memberOnly := callCatalogGetRPC(t, h, ctx, agentopts.CatalogGetParams{AgentKind: "openCode"})
		memberModel, _ := acp.FindConfig(memberOnly.Catalog.Config, "model")
		if memberModel.CurrentValue != "member-model" {
			t.Fatalf("member-only model = %q, want member-model", memberModel.CurrentValue)
		}
		if len(memberOnly.Catalog.Modes) != 0 {
			t.Fatalf("member-only modes = %+v, want none", memberOnly.Catalog.Modes)
		}

		// An older cover is ignored in favor of the newer member catalog.
		olderCover := agentopts.Catalog{
			At:     now - 900,
			Config: []acp.ConfigOption{modelOption("stale-cover", "stale-cover")},
		}
		putCatalogCache(t, h, agentopts.TableCatalog, agentopts.CatalogKey("", "openCode", "/tmp/cover-app"), olderCover)
		ignored := callCatalogGetRPC(t, h, ctx, agentopts.CatalogGetParams{AgentKind: "openCode", WorkDir: "/tmp/cover-app"})
		ignoredModel, _ := acp.FindConfig(ignored.Catalog.Config, "model")
		if ignoredModel.CurrentValue != "member-model" {
			t.Fatalf("older cover overrode member: model = %q, want member-model", ignoredModel.CurrentValue)
		}

		// Freshness window: a 14 minute old cover is fresh, 16 minutes is stale.
		putCatalogCache(t, h, agentopts.TableMemberOptions, agentopts.MemberOptionsKey("", "antigravity"), agentopts.Catalog{
			At:     now - 20*60,
			Config: []acp.ConfigOption{modelOption("stale-member", "stale-member")},
		})
		putCatalogCache(t, h, agentopts.TableCatalog, agentopts.CatalogKey("", "antigravity", "/tmp/edge-app"), agentopts.Catalog{
			At:     now - 14*60,
			Config: []acp.ConfigOption{modelOption("fresh-cover", "fresh-cover")},
		})
		fresh := callCatalogGetRPC(t, h, ctx, agentopts.CatalogGetParams{AgentKind: "antigravity", WorkDir: "/tmp/edge-app", FreshOnly: true})
		if !fresh.Cached || !fresh.Fresh {
			t.Fatalf("14m cover fresh_only = cached=%v fresh=%v, want both true", fresh.Cached, fresh.Fresh)
		}
		freshModel, _ := acp.FindConfig(fresh.Catalog.Config, "model")
		if freshModel.CurrentValue != "fresh-cover" {
			t.Fatalf("14m cover model = %q, want fresh-cover", freshModel.CurrentValue)
		}

		putCatalogCache(t, h, agentopts.TableCatalog, agentopts.CatalogKey("", "antigravity", "/tmp/edge-app"), agentopts.Catalog{
			At:     now - 16*60,
			Config: []acp.ConfigOption{modelOption("stale-cover", "stale-cover")},
		})
		staleFreshOnly := callCatalogGetRPC(t, h, ctx, agentopts.CatalogGetParams{AgentKind: "antigravity", WorkDir: "/tmp/edge-app", FreshOnly: true})
		if staleFreshOnly.Cached || staleFreshOnly.Fresh || staleFreshOnly.Catalog.Usable() {
			t.Fatalf("16m cover fresh_only = %+v, want empty cached=false fresh=false", staleFreshOnly)
		}
		staleAll := callCatalogGetRPC(t, h, ctx, agentopts.CatalogGetParams{AgentKind: "antigravity", WorkDir: "/tmp/edge-app"})
		if !staleAll.Cached || staleAll.Fresh {
			t.Fatalf("16m cover plain get = cached=%v fresh=%v, want cached true fresh false", staleAll.Cached, staleAll.Fresh)
		}
		staleModel, _ := acp.FindConfig(staleAll.Catalog.Config, "model")
		if staleModel.CurrentValue != "stale-cover" {
			t.Fatalf("stale cover model = %q, want stale-cover (newer than member)", staleModel.CurrentValue)
		}

		// Stale member-only catalog is withheld on fresh_only too.
		putCatalogCache(t, h, agentopts.TableMemberOptions, agentopts.MemberOptionsKey("", "deepSeek"), agentopts.Catalog{
			At:     now - 20*60,
			Config: []acp.ConfigOption{modelOption("old-member", "old-member")},
		})
		oldFreshOnly := callCatalogGetRPC(t, h, ctx, agentopts.CatalogGetParams{AgentKind: "deepSeek", FreshOnly: true})
		if oldFreshOnly.Cached || oldFreshOnly.Fresh || oldFreshOnly.Catalog.Usable() {
			t.Fatalf("stale member fresh_only = %+v, want empty", oldFreshOnly)
		}
		oldAll := callCatalogGetRPC(t, h, ctx, agentopts.CatalogGetParams{AgentKind: "deepSeek"})
		if !oldAll.Cached || oldAll.Fresh || len(oldAll.Catalog.Config) == 0 {
			t.Fatalf("stale member plain get = %+v, want cached catalog with fresh=false", oldAll)
		}
	})

	t.Run("unusable save is a no-op and At defaults", func(t *testing.T) {
		h := newMetaTestHandler(t)
		ctx := localRPCContext()
		now := time.Now().Unix()

		saved := callCatalogSaveRPC(t, h, ctx, agentopts.CatalogSaveParams{
			AgentKind: "omp",
			Catalog:   agentopts.Catalog{At: now - 10, Config: []acp.ConfigOption{modelOption("keep", "keep")}},
		})
		if len(saved.Catalog.Config) == 0 {
			t.Fatal("initial save returned empty catalog")
		}

		// Unusable catalog: no write, still returns the current merged catalog.
		noop := callCatalogSaveRPC(t, h, ctx, agentopts.CatalogSaveParams{
			AgentKind: "omp",
			Catalog:   agentopts.Catalog{},
		})
		modelCfg, _ := acp.FindConfig(noop.Catalog.Config, "model")
		if modelCfg.CurrentValue != "keep" {
			t.Fatalf("unusable save returned model %q, want keep", modelCfg.CurrentValue)
		}
		got := callCatalogGetRPC(t, h, ctx, agentopts.CatalogGetParams{AgentKind: "omp", FreshOnly: true})
		if !got.Cached || !got.Fresh || got.Catalog.At != now-10 {
			t.Fatalf("unusable save mutated cache: %+v", got)
		}

		// At == 0 is normalized to the current time.
		zeroAt := callCatalogSaveRPC(t, h, ctx, agentopts.CatalogSaveParams{
			AgentKind: "claudeCode",
			Catalog:   agentopts.Catalog{Config: []acp.ConfigOption{modelOption("auto", "auto")}},
		})
		if zeroAt.Catalog.At <= 0 {
			t.Fatalf("zero At was not normalized: %+v", zeroAt.Catalog)
		}
	})

	t.Run("invalid params and malformed cache", func(t *testing.T) {
		h := newMetaTestHandler(t)
		ctx := localRPCContext()
		now := time.Now().Unix()

		res := callTestRPC(t, h, ctx, protocol.MethodAgentCatalogSave, map[string]any{
			"catalog": map[string]any{"config": []any{map[string]any{"id": "model"}}},
		})
		errOut := wantProtocolError(t, res, protocol.CodeInvalidParams)
		if !strings.Contains(errOut.Message, "agent_kind") {
			t.Fatalf("missing agent_kind error = %q, want mention of agent_kind", errOut.Message)
		}

		// Malformed member JSON is treated as absent; a valid cover still wins.
		h.remoteCache.Put(agentopts.TableMemberOptions, agentopts.MemberOptionsKey("", "codex"), "{not json")
		putCatalogCache(t, h, agentopts.TableCatalog, agentopts.CatalogKey("", "codex", "/tmp/cover-app"), agentopts.Catalog{
			At:     now,
			Config: []acp.ConfigOption{modelOption("cover", "cover")},
		})
		got := callCatalogGetRPC(t, h, ctx, agentopts.CatalogGetParams{AgentKind: "codex", WorkDir: "/tmp/cover-app"})
		if !got.Cached || !got.Fresh {
			t.Fatalf("malformed member + valid cover = cached=%v fresh=%v, want true", got.Cached, got.Fresh)
		}
		modelCfg, _ := acp.FindConfig(got.Catalog.Config, "model")
		if modelCfg.CurrentValue != "cover" {
			t.Fatalf("malformed member + valid cover model = %q, want cover", modelCfg.CurrentValue)
		}

		if empty := callCatalogGetRPC(t, h, ctx, agentopts.CatalogGetParams{WorkDir: "/tmp/cover-app"}); empty.Cached || empty.Fresh || empty.Catalog.Usable() {
			t.Fatalf("empty agent_kind get = %+v, want empty", empty)
		}
	})
}

func TestAgentCatalogCoverOnlyIsolation(t *testing.T) {
	h := newMetaTestHandler(t)
	ctx := localRPCContext()
	now := time.Now().Unix()

	// Shared member options learned in workspace A, plus A's cover catalog.
	member := agentopts.Catalog{
		At:       now - 120,
		Config:   []acp.ConfigOption{modelOption("member-model", "member-model")},
		Commands: []acp.Command{{Name: "member-cmd", Description: "shared command"}},
	}
	putCatalogCache(t, h, agentopts.TableMemberOptions, agentopts.MemberOptionsKey("", "claudeCode"), member)
	coverA := agentopts.Catalog{
		At:       now - 60,
		Config:   []acp.ConfigOption{modelOption("a-model", "a-model")},
		Commands: []acp.Command{{Name: "a-cmd", Description: "workspace A command"}},
	}
	putCatalogCache(t, h, agentopts.TableCatalog, agentopts.CatalogKey("", "claudeCode", "/work/a"), coverA)

	// Workspace B has no cover: cover-only must miss even though the shared
	// member options are fresh.
	missB := callCatalogGetRPC(t, h, ctx, agentopts.CatalogGetParams{
		AgentKind: "claudeCode", WorkDir: "/work/b", FreshOnly: true, CoverOnly: true,
	})
	if missB.Cached || missB.Fresh || missB.Catalog.Usable() {
		t.Fatalf("cover-only for /work/b = %+v, want miss (must not fall back to member options)", missB)
	}
	missNoDir := callCatalogGetRPC(t, h, ctx, agentopts.CatalogGetParams{
		AgentKind: "claudeCode", FreshOnly: true, CoverOnly: true,
	})
	if missNoDir.Cached || missNoDir.Fresh || missNoDir.Catalog.Usable() {
		t.Fatalf("cover-only without work_dir = %+v, want miss", missNoDir)
	}

	// The merged view still reads shared member options for workspace B.
	mergedB := callCatalogGetRPC(t, h, ctx, agentopts.CatalogGetParams{AgentKind: "claudeCode", WorkDir: "/work/b"})
	if !mergedB.Cached || !mergedB.Fresh {
		t.Fatalf("merged get for /work/b = cached=%v fresh=%v, want both true", mergedB.Cached, mergedB.Fresh)
	}
	if modelB, _ := acp.FindConfig(mergedB.Catalog.Config, "model"); modelB.CurrentValue != "member-model" {
		t.Fatalf("merged /work/b model = %q, want member-model", modelB.CurrentValue)
	}

	// Cover-only for workspace A hits its own cover catalog.
	hitA := callCatalogGetRPC(t, h, ctx, agentopts.CatalogGetParams{
		AgentKind: "claudeCode", WorkDir: "/work/a", FreshOnly: true, CoverOnly: true,
	})
	if !hitA.Cached || !hitA.Fresh {
		t.Fatalf("cover-only for /work/a = cached=%v fresh=%v, want both true", hitA.Cached, hitA.Fresh)
	}
	if modelA, _ := acp.FindConfig(hitA.Catalog.Config, "model"); modelA.CurrentValue != "a-model" {
		t.Fatalf("cover-only /work/a model = %q, want a-model", modelA.CurrentValue)
	}
	if len(hitA.Catalog.Commands) != 1 || hitA.Catalog.Commands[0].Name != "a-cmd" {
		t.Fatalf("cover-only /work/a commands = %+v, want only a-cmd", hitA.Catalog.Commands)
	}

	// A stale cover must miss cover-only even when member options are fresh.
	putCatalogCache(t, h, agentopts.TableCatalog, agentopts.CatalogKey("", "claudeCode", "/work/c"), agentopts.Catalog{
		At:     now - 20*60,
		Config: []acp.ConfigOption{modelOption("stale-c", "stale-c")},
	})
	staleC := callCatalogGetRPC(t, h, ctx, agentopts.CatalogGetParams{
		AgentKind: "claudeCode", WorkDir: "/work/c", FreshOnly: true, CoverOnly: true,
	})
	if staleC.Cached || staleC.Fresh || staleC.Catalog.Usable() {
		t.Fatalf("stale cover-only for /work/c = %+v, want miss", staleC)
	}
}

// ---------------------------------------------------------------------------
// cache.get / cache.put / cache.delete / cache.deletePrefix
// ---------------------------------------------------------------------------

func TestCacheRPCs(t *testing.T) {
	h := newMetaTestHandler(t)
	ctx := localRPCContext()

	var okRes agentopts.CacheOKResult
	mustCallTestRPC(t, h, ctx, protocol.MethodCachePut, agentopts.CachePutParams{Table: "desktop-ui", Key: "k1", Value: "v1"}, &okRes)
	if !okRes.OK {
		t.Fatal("cache.put k1 returned ok=false")
	}
	mustCallTestRPC(t, h, ctx, protocol.MethodCachePut, agentopts.CachePutParams{Table: "desktop-ui", Key: "k2", Value: "v2"}, &okRes)
	mustCallTestRPC(t, h, ctx, protocol.MethodCachePut, agentopts.CachePutParams{Table: "other-tbl", Key: "k1", Value: "other"}, &okRes)

	var getRes agentopts.CacheGetResult
	mustCallTestRPC(t, h, ctx, protocol.MethodCacheGet, agentopts.CacheGetParams{Table: "desktop-ui", Key: "k1"}, &getRes)
	if !getRes.Found || getRes.Value != "v1" {
		t.Fatalf("cache.get k1 = %+v, want found v1", getRes)
	}
	mustCallTestRPC(t, h, ctx, protocol.MethodCacheGet, agentopts.CacheGetParams{Table: "desktop-ui", Key: "missing"}, &getRes)
	if getRes.Found || getRes.Value != "" {
		t.Fatalf("cache.get missing = %+v, want not found", getRes)
	}

	var prefixRes agentopts.CacheDeletePrefixResult
	mustCallTestRPC(t, h, ctx, protocol.MethodCacheDeletePrefix, agentopts.CacheDeletePrefixParams{Table: "desktop-ui", Prefix: "k"}, &prefixRes)
	if prefixRes.Deleted != 2 {
		t.Fatalf("cache.deletePrefix deleted = %d, want 2", prefixRes.Deleted)
	}
	mustCallTestRPC(t, h, ctx, protocol.MethodCacheGet, agentopts.CacheGetParams{Table: "desktop-ui", Key: "k1"}, &getRes)
	if getRes.Found {
		t.Fatal("cache.get k1 still found after deletePrefix")
	}
	mustCallTestRPC(t, h, ctx, protocol.MethodCacheGet, agentopts.CacheGetParams{Table: "other-tbl", Key: "k1"}, &getRes)
	if !getRes.Found || getRes.Value != "other" {
		t.Fatalf("deletePrefix touched another table: %+v", getRes)
	}

	mustCallTestRPC(t, h, ctx, protocol.MethodCachePut, agentopts.CachePutParams{Table: "desktop-ui", Key: "k3", Value: "v3"}, &okRes)
	mustCallTestRPC(t, h, ctx, protocol.MethodCacheDelete, agentopts.CacheDeleteParams{Table: "desktop-ui", Key: "k3"}, &okRes)
	if !okRes.OK {
		t.Fatal("cache.delete returned ok=false")
	}
	mustCallTestRPC(t, h, ctx, protocol.MethodCacheGet, agentopts.CacheGetParams{Table: "desktop-ui", Key: "k3"}, &getRes)
	if getRes.Found {
		t.Fatal("cache.get k3 still found after delete")
	}
}

// TestCacheRPCsPreserveRawKeys pins that cache RPCs validate keys after
// trimming but store and match the original bytes, keeping the daemon keys
// identical to the app's in-memory mirror keys.
func TestCacheRPCsPreserveRawKeys(t *testing.T) {
	h := newMetaTestHandler(t)
	ctx := localRPCContext()

	var okRes agentopts.CacheOKResult
	mustCallTestRPC(t, h, ctx, protocol.MethodCachePut, agentopts.CachePutParams{Table: "desktop-ui", Key: " padded ", Value: "v"}, &okRes)
	if raw, found := h.remoteCache.Get("desktop-ui", " padded "); !found || raw != "v" {
		t.Fatalf("raw key not preserved: found=%v raw=%q", found, raw)
	}
	if _, found := h.remoteCache.Get("desktop-ui", "padded"); found {
		t.Fatal("cache.put rewrote the key with trimmed whitespace")
	}

	var getRes agentopts.CacheGetResult
	mustCallTestRPC(t, h, ctx, protocol.MethodCacheGet, agentopts.CacheGetParams{Table: "desktop-ui", Key: " padded "}, &getRes)
	if !getRes.Found || getRes.Value != "v" {
		t.Fatalf("cache.get raw key = %+v, want found v", getRes)
	}

	h.remoteCache.Put("desktop-ui", " a2", "x")
	h.remoteCache.Put("desktop-ui", "a1", "y")
	var prefixRes agentopts.CacheDeletePrefixResult
	mustCallTestRPC(t, h, ctx, protocol.MethodCacheDeletePrefix, agentopts.CacheDeletePrefixParams{Table: "desktop-ui", Prefix: " a"}, &prefixRes)
	if prefixRes.Deleted != 1 {
		t.Fatalf("raw prefix delete = %d, want 1 (space-prefixed key only)", prefixRes.Deleted)
	}
	if _, found := h.remoteCache.Get("desktop-ui", " a2"); found {
		t.Fatal("deletePrefix with raw prefix did not delete the matching key")
	}
	if _, found := h.remoteCache.Get("desktop-ui", "a1"); !found {
		t.Fatal("deletePrefix with raw prefix deleted an unrelated key")
	}
}

func TestCacheRPCValidationAndAuth(t *testing.T) {
	h := newMetaTestHandler(t)
	ctx := localRPCContext()

	// Seed the reserved quota table; no cache.* call may read or mutate it.
	h.remoteCache.Put(agentopts.TableQuotaSnapshot, "snap", "keep")

	// Missing table/key/prefix.
	invalid := []struct {
		name   string
		method string
		params any
	}{
		{"get empty tbl", protocol.MethodCacheGet, agentopts.CacheGetParams{Table: "", Key: "k"}},
		{"get empty key", protocol.MethodCacheGet, agentopts.CacheGetParams{Table: "desktop-ui", Key: " "}},
		{"put empty tbl", protocol.MethodCachePut, agentopts.CachePutParams{Table: " ", Key: "k", Value: "v"}},
		{"put empty key", protocol.MethodCachePut, agentopts.CachePutParams{Table: "desktop-ui", Key: ""}},
		{"delete empty key", protocol.MethodCacheDelete, agentopts.CacheDeleteParams{Table: "desktop-ui", Key: ""}},
		{"deletePrefix empty prefix", protocol.MethodCacheDeletePrefix, agentopts.CacheDeletePrefixParams{Table: "desktop-ui", Prefix: " "}},
		// The quota table is reserved for quota.*.
		{"get quota table", protocol.MethodCacheGet, agentopts.CacheGetParams{Table: agentopts.TableQuotaSnapshot, Key: "snap"}},
		{"put quota table", protocol.MethodCachePut, agentopts.CachePutParams{Table: agentopts.TableQuotaSnapshot, Key: "snap", Value: "x"}},
		{"delete quota table", protocol.MethodCacheDelete, agentopts.CacheDeleteParams{Table: agentopts.TableQuotaSnapshot, Key: "snap"}},
		{"deletePrefix quota table", protocol.MethodCacheDeletePrefix, agentopts.CacheDeletePrefixParams{Table: agentopts.TableQuotaSnapshot, Prefix: "s"}},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			res := callTestRPC(t, h, ctx, tc.method, tc.params)
			pe := wantProtocolError(t, res, protocol.CodeInvalidParams)
			if strings.Contains(tc.name, "quota") && !strings.Contains(pe.Message, "quota_snap_v4 is managed by quota.*") {
				t.Fatalf("quota error message = %q, want reserved-table guidance", pe.Message)
			}
		})
	}
	if raw, found := h.remoteCache.Get(agentopts.TableQuotaSnapshot, "snap"); !found || raw != "keep" {
		t.Fatalf("quota row changed: found=%v raw=%q", found, raw)
	}

	// Oversized value is rejected by payload_too_large before touching sqlite.
	oversized := strings.Repeat("x", agentopts.MaxCacheValueBytes+1)
	res := callTestRPC(t, h, ctx, protocol.MethodCachePut, agentopts.CachePutParams{
		Table: "desktop-ui",
		Key:   "too-big",
		Value: oversized,
	})
	wantProtocolError(t, res, protocol.CodePayloadTooLarge)
	if _, found := h.remoteCache.Get("desktop-ui", "too-big"); found {
		t.Fatal("oversized value was written to the cache")
	}

	// Missing caller context is unauthorized.
	raw := rawTestRPC(t, protocol.MethodCacheGet, agentopts.CacheGetParams{Table: "desktop-ui", Key: "k"})
	res = callHandlerRPC(t, h, context.Background(), raw)
	wantProtocolError(t, res, protocol.CodeUnauthorized)

	// Cache RPCs are LocalOnly: a paired device never reaches them.
	pairedCtx := pairedRPCContext("dev-1", 1, protocol.DefaultMobileScopes()...)
	for _, tc := range []struct {
		method string
		params any
	}{
		{protocol.MethodCacheGet, agentopts.CacheGetParams{Table: "desktop-ui", Key: "k"}},
		{protocol.MethodCachePut, agentopts.CachePutParams{Table: "desktop-ui", Key: "k", Value: "v"}},
		{protocol.MethodCacheDelete, agentopts.CacheDeleteParams{Table: "desktop-ui", Key: "k"}},
		{protocol.MethodCacheDeletePrefix, agentopts.CacheDeletePrefixParams{Table: "desktop-ui", Prefix: "k"}},
	} {
		res := callTestRPC(t, h, pairedCtx, tc.method, tc.params)
		wantProtocolError(t, res, protocol.CodeLocalOnly)
	}

	// A handler whose shared cache failed to open reports a controlled internal error.
	broken := newMetaTestHandler(t)
	broken.remoteCache = nil
	res = callTestRPC(t, broken, ctx, protocol.MethodCacheGet, agentopts.CacheGetParams{Table: "desktop-ui", Key: "k"})
	pe := wantProtocolError(t, res, protocol.CodeInternal)
	if !strings.Contains(pe.Message, "remote cache is unavailable") {
		t.Fatalf("nil cache error = %q, want remote cache unavailable", pe.Message)
	}
	// catalog.save also degrades to a controlled internal error without a cache.
	saveRes := callTestRPC(t, broken, ctx, protocol.MethodAgentCatalogSave, agentopts.CatalogSaveParams{
		AgentKind: "codex",
		Catalog:   agentopts.Catalog{Config: []acp.ConfigOption{modelOption("m", "m")}},
	})
	pe = wantProtocolError(t, saveRes, protocol.CodeInternal)
	if !strings.Contains(pe.Message, "remote cache is unavailable") {
		t.Fatalf("nil cache catalog.save error = %q, want remote cache unavailable", pe.Message)
	}
}

// ---------------------------------------------------------------------------
// agent.options: local aggregation
// ---------------------------------------------------------------------------

func TestAgentOptionsSettingsMapping(t *testing.T) {
	pairsValues := map[string]any{
		"agents": []any{
			"codex", map[string]any{
				"executablePath": " /opt/tools/codex ",
				"extraArguments": []any{"--profile", "acp"},
			},
			"claudeCode", map[string]any{"isEnabled": true},
		},
	}
	mapped := agentSettingsFromValues(pairsValues)
	if len(mapped) != 1 {
		t.Fatalf("mapped overrides = %+v, want only codex", mapped)
	}
	codex := mapped["codex"]
	if codex.ExecutablePath == nil || *codex.ExecutablePath != "/opt/tools/codex" {
		t.Fatalf("codex executable override = %v, want /opt/tools/codex", codex.ExecutablePath)
	}
	if !reflect.DeepEqual(codex.ExtraArguments, []string{"--profile", "acp"}) {
		t.Fatalf("codex extra args = %v, want --profile acp", codex.ExtraArguments)
	}
	if launchSettings := launchSettingsForKind(pairsValues, "codex"); launchSettings.ExecutablePath != "/opt/tools/codex" ||
		!reflect.DeepEqual(launchSettings.ExtraArguments, []string{"--profile", "acp"}) {
		t.Fatalf("launch settings = %+v, want codex overrides", launchSettings)
	}

	mapValues := map[string]any{
		"agents": map[string]any{
			"codex": map[string]any{
				"executablePath": "/opt/map/codex",
				"extraArguments": []string{"--map"},
			},
		},
	}
	if got := agentSettingsFromValues(mapValues)["codex"]; got.ExecutablePath == nil || *got.ExecutablePath != "/opt/map/codex" ||
		!reflect.DeepEqual(got.ExtraArguments, []string{"--map"}) {
		t.Fatalf("map-shaped override = %+v, want codex overrides", got)
	}
	if derived := agentSettingsFromValues(map[string]any{"agents": []any{"codex", map[string]any{"isEnabled": true}}}); derived != nil {
		t.Fatalf("override map without executable/extra args = %+v, want nil", derived)
	}
}

func TestAgentOptionsLocalAggregation(t *testing.T) {
	h := newMetaTestHandler(t)
	home := t.TempDir()
	binDir := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	t.Setenv("PATH", binDir)
	writeTestExecutable(t, binDir, "codex")

	workDir := filepath.Join(t.TempDir(), "my-app")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatalf("mkdir workdir: %v", err)
	}
	projectSkills := filepath.Join(workDir, ".claude", "skills")
	writeTestSkill(t, projectSkills, "alpha", "Alpha skill")
	writeTestSkill(t, projectSkills, "beta", strings.Repeat("b", 400))
	userSkills := filepath.Join(home, ".claude", "skills")
	writeTestSkill(t, userSkills, "gamma", "Gamma skill")

	// Workspaces: one local, one on an SSH remote.
	if err := h.projectsStore.Add(projects.Project{ID: "p-local", Name: "my-app", Path: workDir}); err != nil {
		t.Fatalf("add local project: %v", err)
	}
	if err := h.projectsStore.Add(projects.Project{ID: "p-remote", Name: "api", Path: "/srv/api", Remote: " dev-server "}); err != nil {
		t.Fatalf("add remote project: %v", err)
	}

	// Channel members contribute remote hosts.
	if _, err := h.channels.Store().CreateChannel(channels.Channel{
		Kind:       channels.ChannelGroup,
		Name:       "dev-team",
		ProjectKey: "my-app",
		Members: []channels.Member{{
			Handle:    "dev",
			AgentKind: "codex",
			WorkDir:   workDir,
			Remote:    "team-host",
			Enabled:   true,
		}},
	}); err != nil {
		t.Fatalf("create channel: %v", err)
	}

	// remoteBridge status seam contributes live host states and dedupes.
	h.remoteStatusFn = func() any {
		return map[string]hostrouter.HostStatus{
			"dev-server": {Host: "dev-server", Connected: true},
			"status-key": {Host: "", Reconnecting: true, Error: "  ssh: connect failed " + strings.Repeat("!", 400)},
		}
	}

	// Settings: builtin context engine.
	if _, err := h.settingsStore.Patch(map[string]any{"contextEngine": acpservice.ContextEngineBuiltin}); err != nil {
		t.Fatalf("patch settings: %v", err)
	}

	// Cached catalog backs models/thoughts/modes, so the live-session fallback must stay idle.
	now := time.Now().Unix()
	memberCat := agentopts.Catalog{
		At: now - 60,
		Config: []acp.ConfigOption{
			modelOption("m1", "m0", "m1"),
			thoughtOption("high", "low", "high"),
		},
		Modes:       []acp.ModeOption{{ID: "plan", Name: "Plan"}},
		CurrentMode: "plan",
	}
	putCatalogCache(t, h, agentopts.TableMemberOptions, agentopts.MemberOptionsKey("", "claudeCode"), memberCat)
	fallbackCalls := 0
	h.optionsListSessions = func(context.Context) ([]optionsSession, error) {
		fallbackCalls++
		return []optionsSession{{Agent: "claudeCode", CWD: workDir, Modes: []acp.ModeOption{{ID: "fallback", Name: "Fallback"}}}}, nil
	}

	resp := callOptionsRPC(t, h, localRPCContext(), agentopts.OptionsRequest{
		AgentKind: "claudeCode",
		WorkDir:   workDir,
	})

	// Echoed request fields.
	if resp.Remote != "" || resp.AgentKind != "claudeCode" || resp.WorkDir != workDir {
		t.Fatalf("echoed fields = remote:%q kind:%q workdir:%q", resp.Remote, resp.AgentKind, resp.WorkDir)
	}
	// Non-nil collections.
	if resp.Workspaces == nil || resp.Hosts == nil || resp.Engines == nil || resp.Models == nil ||
		resp.Thoughts == nil || resp.Modes == nil || resp.Skills == nil {
		t.Fatalf("response has nil slice: %+v", resp)
	}

	// Workspaces in store order, remote trimmed.
	if len(resp.Workspaces) != 2 {
		t.Fatalf("workspaces = %+v, want 2", resp.Workspaces)
	}
	if resp.Workspaces[0].ID != "p-local" || resp.Workspaces[0].Path != workDir {
		t.Fatalf("workspace[0] = %+v, want local project", resp.Workspaces[0])
	}
	if resp.Workspaces[1].ID != "p-remote" || resp.Workspaces[1].Remote != "dev-server" {
		t.Fatalf("workspace[1] = %+v, want trimmed remote dev-server", resp.Workspaces[1])
	}

	// Hosts: project remotes + channel members + bridge status, sorted and deduped.
	wantHosts := []string{"dev-server", "status-key", "team-host"}
	if len(resp.Hosts) != len(wantHosts) {
		t.Fatalf("hosts = %+v, want %v", resp.Hosts, wantHosts)
	}
	for i, want := range wantHosts {
		if resp.Hosts[i].Host != want {
			t.Fatalf("hosts[%d] = %q, want %q (all: %+v)", i, resp.Hosts[i].Host, want, resp.Hosts)
		}
	}
	if !resp.Hosts[0].Connected {
		t.Fatalf("dev-server host = %+v, want connected", resp.Hosts[0])
	}
	statusHost := resp.Hosts[1]
	if !statusHost.Reconnecting || !strings.HasPrefix(statusHost.Error, "ssh: connect failed") {
		t.Fatalf("status-key host = %+v, want reconnecting with trimmed error", statusHost)
	}
	if len(statusHost.Error) > agentopts.MaxSkillDescBytes+3 {
		t.Fatalf("host error length = %d, want clipped to %d bytes", len(statusHost.Error), agentopts.MaxSkillDescBytes)
	}
	if resp.Hosts[2].Connected || resp.Hosts[2].Reconnecting {
		t.Fatalf("team-host host = %+v, want plain discovered host", resp.Hosts[2])
	}

	// Local engines: builtins in launch order; codex found on PATH.
	if want := len(launch.BuiltinKinds()); len(resp.Engines) != want {
		t.Fatalf("engines = %+v, want %d builtins", resp.Engines, want)
	}
	for i, kind := range launch.BuiltinKinds() {
		if resp.Engines[i].Kind != string(kind) {
			t.Fatalf("engines[%d].kind = %q, want %q", i, resp.Engines[i].Kind, kind)
		}
		if resp.Engines[i].Name == "" {
			t.Fatalf("engines[%d] has empty name", i)
		}
	}
	if codex := engineOption(t, resp.Engines, "codex"); !codex.Installed {
		t.Fatalf("codex engine = %+v, want installed via PATH", codex)
	}
	// Context engine readiness for the builtin engine is effective without bili.
	if resp.Bili.ContextEngine != acpservice.ContextEngineBuiltin {
		t.Fatalf("bili context engine = %q, want builtin", resp.Bili.ContextEngine)
	}
	if !resp.Bili.EffectiveReady || resp.Bili.Unknown {
		t.Fatalf("builtin bili status = %+v, want effective_ready true and known", resp.Bili)
	}

	// Catalog from cache.
	if !resp.Cached || resp.CatalogAt != memberCat.At {
		t.Fatalf("catalog cache = cached:%v at:%d, want true/%d", resp.Cached, resp.CatalogAt, memberCat.At)
	}
	if len(resp.Models) != 2 || resp.Models[0].Value != "m0" || resp.Models[1].Value != "m1" {
		t.Fatalf("models = %+v, want m0,m1", resp.Models)
	}
	if len(resp.Thoughts) != 2 || resp.Thoughts[0].Value != "low" {
		t.Fatalf("thoughts = %+v, want low,high", resp.Thoughts)
	}
	if len(resp.Modes) != 1 || resp.Modes[0].Value != "plan" || resp.CurrentMode != "plan" {
		t.Fatalf("modes = %+v current=%q, want plan", resp.Modes, resp.CurrentMode)
	}
	if fallbackCalls != 0 {
		t.Fatalf("live-session fallback calls = %d, want 0 when cached choices exist", fallbackCalls)
	}

	// Skills: project alpha, clipped beta, then user gamma.
	if got := skillNames(resp.Skills); !reflect.DeepEqual(got, []string{"alpha", "beta", "gamma"}) {
		t.Fatalf("skill names = %v, want [alpha beta gamma]", got)
	}
	if resp.Skills[0].Description != "Alpha skill" || resp.Skills[0].Scope != "project" {
		t.Fatalf("alpha skill = %+v, want project scope and description", resp.Skills[0])
	}
	if resp.Skills[1].Scope != "project" || !strings.HasSuffix(resp.Skills[1].Description, "…") ||
		len(resp.Skills[1].Description) > agentopts.MaxSkillDescBytes+3 {
		t.Fatalf("beta skill = scope:%q descLen:%d suffix:%q, want clipped project description",
			resp.Skills[1].Scope, len(resp.Skills[1].Description), resp.Skills[1].Description[len(resp.Skills[1].Description)-3:])
	}
	if resp.Skills[2].Name != "gamma" || resp.Skills[2].Scope != "user" || resp.Skills[2].Description != "Gamma skill" {
		t.Fatalf("gamma skill = %+v, want user scope", resp.Skills[2])
	}
}

func TestAgentOptionsSkillsCap(t *testing.T) {
	h := newMetaTestHandler(t)
	home := t.TempDir()
	binDir := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	t.Setenv("PATH", binDir)

	userSkills := filepath.Join(home, ".claude", "skills")
	for i := 0; i < agentopts.MaxSkills+5; i++ {
		writeTestSkill(t, userSkills, fmt.Sprintf("s%03d", i), "Skill description")
	}
	workDir := filepath.Join(t.TempDir(), "my-app")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatalf("mkdir workdir: %v", err)
	}

	resp := callOptionsRPC(t, h, localRPCContext(), agentopts.OptionsRequest{
		AgentKind: "claudeCode",
		WorkDir:   workDir,
	})
	if len(resp.Skills) != agentopts.MaxSkills {
		t.Fatalf("skills len = %d, want cap %d", len(resp.Skills), agentopts.MaxSkills)
	}
	if resp.Skills[0].Name != "s000" || resp.Skills[agentopts.MaxSkills-1].Name != fmt.Sprintf("s%03d", agentopts.MaxSkills-1) {
		t.Fatalf("skills boundary names = %q .. %q", resp.Skills[0].Name, resp.Skills[agentopts.MaxSkills-1].Name)
	}
	for i, skill := range resp.Skills {
		if skill.Description != "Skill description" || skill.Scope != "user" {
			t.Fatalf("skills[%d] = %+v, want user scope and description", i, skill)
		}
	}

	// Remote requests never probe local skills, even when user skills exist.
	remoteResp := callOptionsRPC(t, h, localRPCContext(), agentopts.OptionsRequest{
		Remote:    "dev-server",
		AgentKind: "claudeCode",
		WorkDir:   workDir,
	})
	if len(remoteResp.Skills) != 0 {
		t.Fatalf("remote skills = %+v, want none", remoteResp.Skills)
	}
}

func TestAgentOptionsWorkspaceAndHostCaps(t *testing.T) {
	h := newMetaTestHandler(t)
	for i := 0; i < agentopts.MaxWorkspaces+5; i++ {
		id := "p-" + strings.Repeat("0", 2) + string(rune('a'+i%26)) + "-" + itoaTest(i)
		if err := h.projectsStore.Add(projects.Project{ID: id, Name: "workspace-" + itoaTest(i), Path: "/tmp/ws/" + itoaTest(i)}); err != nil {
			t.Fatalf("add project %d: %v", i, err)
		}
	}
	h.remoteStatusFn = func() any {
		statuses := make(map[string]hostrouter.HostStatus, agentopts.MaxHosts+5)
		for i := 0; i < agentopts.MaxHosts+5; i++ {
			host := "host-" + itoaTest(i)
			statuses[host] = hostrouter.HostStatus{Host: host, Connected: true}
		}
		return statuses
	}

	resp := callOptionsRPC(t, h, localRPCContext(), agentopts.OptionsRequest{})
	if len(resp.Workspaces) != agentopts.MaxWorkspaces {
		t.Fatalf("workspaces len = %d, want cap %d", len(resp.Workspaces), agentopts.MaxWorkspaces)
	}
	if len(resp.Hosts) != agentopts.MaxHosts {
		t.Fatalf("hosts len = %d, want cap %d", len(resp.Hosts), agentopts.MaxHosts)
	}
	for i := 1; i < len(resp.Hosts); i++ {
		if resp.Hosts[i-1].Host > resp.Hosts[i].Host {
			t.Fatalf("hosts not sorted at %d: %q > %q", i, resp.Hosts[i-1].Host, resp.Hosts[i].Host)
		}
	}
}

// itoaTest avoids importing strconv just for test ids.
func itoaTest(n int) string {
	if n == 0 {
		return "0"
	}
	var digits []byte
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}

func TestAgentOptionsBiliReadiness(t *testing.T) {
	prepareIsolatedHost := func(t *testing.T) {
		t.Helper()
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
		t.Setenv("PATH", t.TempDir())
	}

	t.Run("builtin vs billion-context with agent api", func(t *testing.T) {
		prepareIsolatedHost(t)
		h := newMetaTestHandler(t)
		if _, err := h.settingsStore.Patch(map[string]any{"contextEngine": acpservice.ContextEngineBuiltin}); err != nil {
			t.Fatalf("patch builtin: %v", err)
		}
		builtin := callOptionsRPC(t, h, localRPCContext(), agentopts.OptionsRequest{})
		if builtin.Bili.ContextEngine != acpservice.ContextEngineBuiltin || !builtin.Bili.EffectiveReady || builtin.Bili.Unknown {
			t.Fatalf("builtin status = %+v, want effective_ready true", builtin.Bili)
		}
		if builtin.Bili.Ready {
			t.Fatalf("builtin status Ready = true without bili installed in temp data dir: %+v", builtin.Bili)
		}

		h2 := newMetaTestHandler(t)
		if _, err := h2.settingsStore.Patch(map[string]any{"contextEngine": acpservice.ContextEngineBillion}); err != nil {
			t.Fatalf("patch billion: %v", err)
		}
		billion := callOptionsRPC(t, h2, localRPCContext(), agentopts.OptionsRequest{})
		if billion.Bili.ContextEngine != acpservice.ContextEngineBillion || billion.Bili.EffectiveReady || billion.Bili.Unknown {
			t.Fatalf("billion status = %+v, want effective_ready false, known", billion.Bili)
		}
	})

	t.Run("fallback probes and unknown", func(t *testing.T) {
		prepareIsolatedHost(t)
		h := newMetaTestHandler(t)
		if _, err := h.settingsStore.Patch(map[string]any{"contextEngine": acpservice.ContextEngineBillion}); err != nil {
			t.Fatalf("patch billion: %v", err)
		}
		// Force the fallback path: no agents API, direct manager status seam.
		h.agentsAPI = nil
		h.optionsBiliStatusFn = func(context.Context) (bilicontext.Status, bool) {
			return bilicontext.Status{NodeInstalled: true, BiliInstalled: false, Ready: false}, true
		}
		probed := callOptionsRPC(t, h, localRPCContext(), agentopts.OptionsRequest{})
		if !probed.Bili.NodeInstalled || probed.Bili.Ready || probed.Bili.EffectiveReady || probed.Bili.Unknown {
			t.Fatalf("fallback probed status = %+v, want node installed, not ready, known", probed.Bili)
		}

		// Even the direct probe unavailable: report implied readiness only.
		h.optionsBiliStatusFn = func(context.Context) (bilicontext.Status, bool) {
			return bilicontext.Status{}, false
		}
		unknown := callOptionsRPC(t, h, localRPCContext(), agentopts.OptionsRequest{})
		if !unknown.Bili.Unknown || unknown.Bili.EffectiveReady {
			t.Fatalf("unknown billion status = %+v, want unknown true effective_ready false", unknown.Bili)
		}

		if _, err := h.settingsStore.Patch(map[string]any{"contextEngine": acpservice.ContextEngineBuiltin}); err != nil {
			t.Fatalf("patch builtin: %v", err)
		}
		unknownBuiltin := callOptionsRPC(t, h, localRPCContext(), agentopts.OptionsRequest{})
		if unknownBuiltin.Bili.Unknown || !unknownBuiltin.Bili.EffectiveReady {
			t.Fatalf("unknown builtin status = %+v, want unknown false effective_ready true", unknownBuiltin.Bili)
		}
	})
}

func TestAgentOptionsLiveSessionFallback(t *testing.T) {
	isolateHostEnv(t)
	h := newMetaTestHandler(t)
	calls := 0
	h.optionsListSessions = func(context.Context) ([]optionsSession, error) {
		calls++
		return []optionsSession{
			{
				Agent:  "codex",
				CWD:    "/tmp/other-work",
				Config: []acp.ConfigOption{modelOption("wrong", "wrong")},
			},
			{
				Agent:       "codex",
				CWD:         "/tmp/my-app/",
				Config:      []acp.ConfigOption{modelOption("right", "right", "right2"), thoughtOption("high", "low", "high")},
				Modes:       []acp.ModeOption{{ID: "code", Name: "Code"}, {ID: "plan", Name: "Plan"}},
				CurrentMode: "code",
			},
			{
				Agent:  "claudeCode",
				CWD:    "/tmp/my-app",
				Config: []acp.ConfigOption{modelOption("other-agent", "other-agent")},
			},
		}, nil
	}

	resp := callOptionsRPC(t, h, localRPCContext(), agentopts.OptionsRequest{
		AgentKind: "codex",
		WorkDir:   "/tmp/my-app",
	})
	if calls != 1 {
		t.Fatalf("session fallback calls = %d, want 1", calls)
	}
	if resp.Cached || resp.CatalogAt != 0 {
		t.Fatalf("fallback response cached=%v at=%d, want uncached", resp.Cached, resp.CatalogAt)
	}
	if len(resp.Models) != 2 || resp.Models[0].Value != "right" {
		t.Fatalf("models = %+v, want cwd-matching right session", resp.Models)
	}
	if len(resp.Thoughts) != 2 || resp.Thoughts[0].Value != "low" {
		t.Fatalf("thoughts = %+v, want low,high", resp.Thoughts)
	}
	if len(resp.Modes) != 2 || resp.Modes[0].Value != "code" || resp.CurrentMode != "code" {
		t.Fatalf("modes = %+v current=%q, want code first", resp.Modes, resp.CurrentMode)
	}

	// Remote requests never consult local live sessions.
	remoteCalls := calls
	remote := callOptionsRPC(t, h, localRPCContext(), agentopts.OptionsRequest{
		Remote:    "dev-server",
		AgentKind: "codex",
		WorkDir:   "/tmp/my-app",
	})
	if calls != remoteCalls {
		t.Fatalf("remote options consulted live sessions: calls %d -> %d", remoteCalls, calls)
	}
	if len(remote.Models) != 0 || len(remote.Thoughts) != 0 || len(remote.Modes) != 0 {
		t.Fatalf("remote fallback choices = models:%v thoughts:%v modes:%v, want none", remote.Models, remote.Thoughts, remote.Modes)
	}
}

func isolateHostEnv(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	t.Setenv("PATH", t.TempDir())
}

// ---------------------------------------------------------------------------
// agent.options: remote isolation
// ---------------------------------------------------------------------------

func TestAgentOptionsRemoteIsolation(t *testing.T) {
	h := newMetaTestHandler(t)
	home := t.TempDir()
	binDir := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	t.Setenv("PATH", binDir)
	// codex is both locally installed and reported by the remote cache; openCode
	// is only installed locally and must never leak into a remote response.
	writeTestExecutable(t, binDir, "codex")
	writeTestExecutable(t, binDir, "opencode")

	workDir := filepath.Join(t.TempDir(), "my-app")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatalf("mkdir workdir: %v", err)
	}
	writeTestSkill(t, filepath.Join(workDir, ".claude", "skills"), "local-only", "Local skill that must not leak")
	if _, err := h.settingsStore.Patch(map[string]any{"contextEngine": acpservice.ContextEngineBuiltin}); err != nil {
		t.Fatalf("patch settings: %v", err)
	}

	// Cached channel-agents inventory for the remote host.
	installs, err := json.Marshal(map[string]string{
		"claudeCode": "/usr/local/bin/claude",
		"codex":      "/usr/local/bin/codex",
	})
	if err != nil {
		t.Fatalf("marshal installs: %v", err)
	}
	h.remoteCache.Put(agentopts.TableMemberAgents, "ssh:dev-server", string(installs))
	h.remoteCache.Put(agentopts.TableMemberAgents, "ssh:bad-host", "not-json")

	// Distinct local and remote catalogs.
	now := time.Now().Unix()
	putCatalogCache(t, h, agentopts.TableMemberOptions, agentopts.MemberOptionsKey("", "claudeCode"), agentopts.Catalog{
		At:     now,
		Config: []acp.ConfigOption{modelOption("local-model", "local-model")},
	})
	putCatalogCache(t, h, agentopts.TableMemberOptions, agentopts.MemberOptionsKey("dev-server", "claudeCode"), agentopts.Catalog{
		At:     now,
		Config: []acp.ConfigOption{modelOption("remote-model", "remote-model")},
	})

	fallbackCalls := 0
	h.optionsListSessions = func(context.Context) ([]optionsSession, error) {
		fallbackCalls++
		return []optionsSession{{Agent: "claudeCode", CWD: workDir, Config: []acp.ConfigOption{modelOption("leak", "leak")}}}, nil
	}

	// Sanity check: the same handler does aggregate local engines, bili and skills.
	local := callOptionsRPC(t, h, localRPCContext(), agentopts.OptionsRequest{AgentKind: "claudeCode", WorkDir: workDir})
	if local.Skills == nil || len(local.Skills) != 1 || local.Skills[0].Name != "local-only" {
		t.Fatalf("local skills = %+v, want local-only sentinel", local.Skills)
	}
	if codex := engineOption(t, local.Engines, "codex"); !codex.Installed {
		t.Fatalf("local codex engine = %+v, want installed", codex)
	}
	if openCode := engineOption(t, local.Engines, "openCode"); !openCode.Installed {
		t.Fatalf("local openCode engine = %+v, want installed", openCode)
	}
	if local.Bili.ContextEngine != acpservice.ContextEngineBuiltin || !local.Bili.EffectiveReady {
		t.Fatalf("local bili = %+v, want builtin ready", local.Bili)
	}
	if fallbackCalls != 1 {
		t.Fatalf("local fallback calls = %d, want 1", fallbackCalls)
	}
	localModel, _ := acp.FindConfig([]acp.ConfigOption{modelOption(local.Models[0].Value, local.Models[0].Value)}, "model")
	if len(local.Models) != 1 || localModel.CurrentValue != "local-model" {
		t.Fatalf("local models = %+v, want local-model", local.Models)
	}

	// Remote response: cache-backed engines/bili only, no local probes or skills.
	remote := callOptionsRPC(t, h, localRPCContext(), agentopts.OptionsRequest{
		Remote:    " dev-server ",
		AgentKind: "claudeCode",
		WorkDir:   workDir,
	})
	if remote.Remote != "dev-server" {
		t.Fatalf("echoed remote = %q, want trimmed dev-server", remote.Remote)
	}
	if !remote.EnginesCached {
		t.Fatalf("remote engines_cached = false, want true with cached inventory")
	}
	if claude := engineOption(t, remote.Engines, "claudeCode"); !claude.Installed {
		t.Fatalf("remote claudeCode = %+v, want installed from cache", claude)
	}
	if codex := engineOption(t, remote.Engines, "codex"); !codex.Installed {
		t.Fatalf("remote codex = %+v, want installed from cache", codex)
	}
	if openCode := engineOption(t, remote.Engines, "openCode"); openCode.Installed {
		t.Fatalf("remote openCode = %+v, want uninstalled (local-only install leaked)", openCode)
	}
	if deepSeek := engineOption(t, remote.Engines, "deepSeek"); deepSeek.Installed {
		t.Fatalf("remote deepSeek = %+v, want uninstalled", deepSeek)
	}
	if !remote.Bili.Unknown || remote.Bili.ContextEngine != "" || remote.Bili.EffectiveReady {
		t.Fatalf("remote bili = %+v, want unknown true and no local context engine", remote.Bili)
	}
	if len(remote.Skills) != 0 {
		t.Fatalf("remote skills = %+v, want none (local skills must not leak)", remote.Skills)
	}
	if fallbackCalls != 1 {
		t.Fatalf("remote options consulted local sessions: calls = %d, want still 1", fallbackCalls)
	}
	if len(remote.Models) != 1 || remote.Models[0].Value != "remote-model" || !remote.Cached {
		t.Fatalf("remote models = %+v cached=%v, want remote-model from remote cache", remote.Models, remote.Cached)
	}

	// A remote host with no cached inventory reports builtins uninstalled.
	uncached := callOptionsRPC(t, h, localRPCContext(), agentopts.OptionsRequest{
		Remote:    "unknown-host",
		AgentKind: "claudeCode",
		WorkDir:   workDir,
	})
	if uncached.EnginesCached {
		t.Fatal("unknown-host engines_cached = true, want false")
	}
	for _, engine := range uncached.Engines {
		if engine.Installed {
			t.Fatalf("unknown-host engine %q installed, want all uninstalled: %+v", engine.Kind, uncached.Engines)
		}
	}
	if !uncached.Bili.Unknown || len(uncached.Skills) != 0 {
		t.Fatalf("unknown-host bili=%+v skills=%v, want unknown and no skills", uncached.Bili, uncached.Skills)
	}

	// Malformed cached inventory degrades to builtins uninstalled without error.
	bad := callOptionsRPC(t, h, localRPCContext(), agentopts.OptionsRequest{
		Remote:    "bad-host",
		AgentKind: "claudeCode",
		WorkDir:   workDir,
	})
	if bad.EnginesCached {
		t.Fatal("bad-host engines_cached = true, want false on malformed JSON")
	}
	for _, engine := range bad.Engines {
		if engine.Installed {
			t.Fatalf("bad-host engine %q installed, want none: %+v", engine.Kind, bad.Engines)
		}
	}
}

// ---------------------------------------------------------------------------
// agent.options: refresh
// ---------------------------------------------------------------------------

func TestAgentOptionsRefreshLocalSession(t *testing.T) {
	h := newMetaTestHandler(t)
	ctx := localRPCContext()
	workDir := "/tmp/my-app"

	var startedID string
	var started acpservice.StartParams
	var closedID string
	h.optionsStart = func(_ context.Context, p acpservice.StartParams) error {
		startedID = p.ID
		started = p
		// An empty meta before ready and a meta for another session are ignored.
		h.broadcast(protocol.EventAgentMeta, acpservice.MetaEvent{ID: p.ID})
		h.broadcast(protocol.EventAgentMeta, acpservice.MetaEvent{
			ID:     "other-session",
			Config: []acp.ConfigOption{modelOption("other", "other")},
		})
		h.broadcast(protocol.EventAgentStatus, acpservice.StatusEvent{ID: p.ID, Status: acpservice.StatusReady})
		h.broadcast(protocol.EventAgentMeta, acpservice.MetaEvent{
			ID: p.ID,
			Config: []acp.ConfigOption{
				modelOption("m1", "m0", "m1"),
				thoughtOption("high", "low", "high"),
			},
			Modes:       []acp.ModeOption{{ID: "plan", Name: "Plan"}, {ID: "build", Name: "Build"}},
			CurrentMode: "plan",
			Commands:    []acp.Command{{Name: "compact", Description: "Compact context"}},
		})
		return nil
	}
	h.optionsClose = func(_ context.Context, id string) { closedID = id }

	resp := callOptionsRPC(t, h, ctx, agentopts.OptionsRequest{
		AgentKind: "codex",
		WorkDir:   workDir,
		Model:     "m0",
		Refresh:   true,
	})

	if resp.RefreshError != "" {
		t.Fatalf("refresh_error = %q, want empty", resp.RefreshError)
	}
	if !resp.Refreshed || resp.Cached {
		t.Fatalf("refresh flags = refreshed:%v cached:%v, want true/false", resp.Refreshed, resp.Cached)
	}
	if resp.CatalogAt <= 0 {
		t.Fatalf("catalog_at = %d, want learned timestamp", resp.CatalogAt)
	}
	if resp.Remote != "" || resp.AgentKind != "codex" || resp.WorkDir != workDir {
		t.Fatalf("echoed fields = remote:%q kind:%q workdir:%q", resp.Remote, resp.AgentKind, resp.WorkDir)
	}

	// Temporary session parameters.
	if !strings.HasPrefix(started.ID, "chan:mobile-opt-") || len(started.ID) != len("chan:mobile-opt-")+12 {
		t.Fatalf("temp session id = %q, want chan:mobile-opt-<12 hex>", started.ID)
	}
	if startedID != started.ID {
		t.Fatalf("started id mismatch: %q vs %q", startedID, started.ID)
	}
	if started.Agent != "codex" || started.Cwd != workDir || started.ProjectID != "ch:options" ||
		started.Version != "1" || started.Model != "m0" {
		t.Fatalf("start params = %+v", started)
	}
	if len(started.Argv) == 0 || !strings.Contains(strings.Join(started.Argv, " "), "codex") {
		t.Fatalf("resolved argv = %v, want codex ACP command", started.Argv)
	}
	if closedID != started.ID {
		t.Fatalf("closed session = %q, want %q", closedID, started.ID)
	}

	// Learned choices are projected into the response.
	if len(resp.Models) != 2 || resp.Models[0].Value != "m0" || resp.Models[1].Value != "m1" {
		t.Fatalf("models = %+v, want m0,m1", resp.Models)
	}
	if len(resp.Thoughts) != 2 || resp.Thoughts[0].Value != "low" {
		t.Fatalf("thoughts = %+v, want low,high", resp.Thoughts)
	}
	if len(resp.Modes) != 2 || resp.Modes[0].Value != "plan" || resp.CurrentMode != "plan" {
		t.Fatalf("modes = %+v current=%q, want plan/build", resp.Modes, resp.CurrentMode)
	}
	if resp.ModelThoughts != nil {
		if got := resp.ModelThoughts["m1"]; len(got) != 2 {
			t.Fatalf("model_thoughts[m1] = %+v, want two levels", got)
		}
	}

	// Refresh persists to the member-options table only (no cover write).
	memberRaw, found := h.remoteCache.Get(agentopts.TableMemberOptions, agentopts.MemberOptionsKey("", "codex"))
	if !found {
		t.Fatal("refresh did not persist member-options catalog")
	}
	var persisted agentopts.Catalog
	if err := json.Unmarshal([]byte(memberRaw), &persisted); err != nil {
		t.Fatalf("decode persisted catalog: %v", err)
	}
	if persisted.At != resp.CatalogAt || len(persisted.Config) != 2 || len(persisted.Commands) != 1 {
		t.Fatalf("persisted catalog = %+v, want refreshed config/commands at %d", persisted, resp.CatalogAt)
	}
	if _, found := h.remoteCache.Get(agentopts.TableCatalog, agentopts.CatalogKey("", "codex", workDir)); found {
		t.Fatal("refresh must not write the catalog cover table")
	}

	// The learned catalog is now readable through agent.catalog.get.
	got := callCatalogGetRPC(t, h, ctx, agentopts.CatalogGetParams{AgentKind: "codex", WorkDir: workDir, FreshOnly: true})
	if !got.Cached || !got.Fresh || got.Catalog.At != resp.CatalogAt {
		t.Fatalf("catalog.get after refresh = cached:%v fresh:%v at:%d", got.Cached, got.Fresh, got.Catalog.At)
	}
	gotModel, _ := acp.FindConfig(got.Catalog.Config, "model")
	if gotModel.CurrentValue != "m1" {
		t.Fatalf("catalog.get model = %q, want m1", gotModel.CurrentValue)
	}

	// Internal subscription is always released.
	h.subMu.Lock()
	remaining := len(h.internalSubs)
	h.subMu.Unlock()
	if remaining != 0 {
		t.Fatalf("internal subscriptions remaining = %d, want 0", remaining)
	}
}

func TestAgentOptionsRefreshFailures(t *testing.T) {
	t.Run("status failed event", func(t *testing.T) {
		h := newMetaTestHandler(t)
		closed := false
		h.optionsStart = func(_ context.Context, p acpservice.StartParams) error {
			h.broadcast(protocol.EventAgentStatus, acpservice.StatusEvent{
				ID:     p.ID,
				Status: acpservice.StatusFailed,
				Error:  "spawn failed: boom",
			})
			return nil
		}
		h.optionsClose = func(context.Context, string) { closed = true }
		resp := callOptionsRPC(t, h, localRPCContext(), agentopts.OptionsRequest{
			AgentKind: "codex", WorkDir: "/tmp/fail-app", Refresh: true,
		})
		if resp.Refreshed || resp.Cached || resp.RefreshError != "spawn failed: boom" {
			t.Fatalf("failed refresh = %+v, want controlled refresh_error", resp)
		}
		if !closed {
			t.Fatal("failed refresh did not close the temporary session")
		}
		if _, found := h.remoteCache.Get(agentopts.TableMemberOptions, agentopts.MemberOptionsKey("", "codex")); found {
			t.Fatal("failed refresh persisted a catalog")
		}
	})

	t.Run("status failed without message", func(t *testing.T) {
		h := newMetaTestHandler(t)
		h.optionsStart = func(_ context.Context, p acpservice.StartParams) error {
			h.broadcast(protocol.EventAgentStatus, acpservice.StatusEvent{ID: p.ID, Status: acpservice.StatusFailed})
			return nil
		}
		h.optionsClose = func(context.Context, string) {}
		resp := callOptionsRPC(t, h, localRPCContext(), agentopts.OptionsRequest{
			AgentKind: "codex", WorkDir: "/tmp/fail-app", Refresh: true,
		})
		if resp.RefreshError != "could not start agent" {
			t.Fatalf("refresh_error = %q, want could not start agent", resp.RefreshError)
		}
	})

	t.Run("request elicit and exit events", func(t *testing.T) {
		cases := []struct {
			name string
			kind string
			emit func(h *handler, id string)
		}{
			{
				name: "request",
				kind: "request",
				emit: func(h *handler, id string) {
					h.broadcast(protocol.EventAgentRequest, acpservice.RequestEvent{ID: id, RequestID: 7})
				},
			},
			{
				name: "elicit",
				kind: "elicit",
				emit: func(h *handler, id string) {
					h.broadcast(protocol.EventAgentElicit, acpservice.ElicitEvent{ID: id})
				},
			},
			{
				name: "exit",
				kind: "exit",
				emit: func(h *handler, id string) {
					h.broadcast(protocol.EventAgentExit, acpservice.ExitEvent{ID: id})
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				h := newMetaTestHandler(t)
				h.optionsStart = func(_ context.Context, p acpservice.StartParams) error {
					tc.emit(h, p.ID)
					return nil
				}
				h.optionsClose = func(context.Context, string) {}
				resp := callOptionsRPC(t, h, localRPCContext(), agentopts.OptionsRequest{
					AgentKind: "codex", WorkDir: "/tmp/" + tc.kind + "-app", Refresh: true,
				})
				if resp.RefreshError != "initialize the agent in a session before loading options" {
					t.Fatalf("%s refresh_error = %q, want initialize guidance", tc.kind, resp.RefreshError)
				}
				if resp.Refreshed {
					t.Fatalf("%s refresh unexpectedly succeeded", tc.kind)
				}
			})
		}
	})

	t.Run("timeout", func(t *testing.T) {
		h := newMetaTestHandler(t)
		closed := false
		h.optionsStart = func(context.Context, acpservice.StartParams) error { return nil }
		h.optionsClose = func(context.Context, string) { closed = true }
		timeoutCtx, cancel := context.WithTimeout(localRPCContext(), 120*time.Millisecond)
		defer cancel()
		resp := callOptionsRPC(t, h, timeoutCtx, agentopts.OptionsRequest{
			AgentKind: "codex", WorkDir: "/tmp/timeout-app", Refresh: true,
		})
		if resp.RefreshError != "loading options timed out" || resp.Refreshed {
			t.Fatalf("timeout refresh = %+v, want loading options timed out", resp)
		}
		if !closed {
			t.Fatal("timeout refresh did not close the temporary session")
		}
	})

	t.Run("start error", func(t *testing.T) {
		h := newMetaTestHandler(t)
		h.optionsStart = func(context.Context, acpservice.StartParams) error {
			return errors.New("start rejected")
		}
		h.optionsClose = func(context.Context, string) {}
		resp := callOptionsRPC(t, h, localRPCContext(), agentopts.OptionsRequest{
			AgentKind: "codex", WorkDir: "/tmp/start-app", Refresh: true,
		})
		if resp.RefreshError != "start rejected" {
			t.Fatalf("refresh_error = %q, want start rejected", resp.RefreshError)
		}
	})

	t.Run("unknown kind", func(t *testing.T) {
		h := newMetaTestHandler(t)
		started := false
		h.optionsStart = func(context.Context, acpservice.StartParams) error {
			started = true
			return nil
		}
		h.optionsClose = func(context.Context, string) {}
		resp := callOptionsRPC(t, h, localRPCContext(), agentopts.OptionsRequest{
			AgentKind: "unknown-kind", WorkDir: "/tmp/unknown-app", Refresh: true,
		})
		if resp.RefreshError != "unknown agent kind: unknown-kind" {
			t.Fatalf("refresh_error = %q, want unknown agent kind", resp.RefreshError)
		}
		if started {
			t.Fatal("unknown agent kind started a temporary session")
		}
	})

	t.Run("remote and missing parameters", func(t *testing.T) {
		h := newMetaTestHandler(t)
		started := false
		h.optionsStart = func(context.Context, acpservice.StartParams) error {
			started = true
			return nil
		}
		remoteResp := callOptionsRPC(t, h, localRPCContext(), agentopts.OptionsRequest{
			Remote: "dev-server", AgentKind: "codex", WorkDir: "/tmp/my-app", Refresh: true,
		})
		if remoteResp.RefreshError != "remote refresh requires desktop connection" || remoteResp.Refreshed {
			t.Fatalf("remote refresh = %+v, want desktop-connection guidance", remoteResp)
		}
		missingKind := callOptionsRPC(t, h, localRPCContext(), agentopts.OptionsRequest{
			WorkDir: "/tmp/my-app", Refresh: true,
		})
		missingDir := callOptionsRPC(t, h, localRPCContext(), agentopts.OptionsRequest{
			AgentKind: "codex", Refresh: true,
		})
		for name, resp := range map[string]agentopts.OptionsResponse{"missing kind": missingKind, "missing dir": missingDir} {
			if resp.RefreshError != "agent_kind and work_dir are required to refresh options" || resp.Refreshed {
				t.Fatalf("%s refresh = %+v, want required-params error", name, resp)
			}
		}
		if started {
			t.Fatal("precondition failures started a temporary session")
		}
	})

	t.Run("nil agent runtime", func(t *testing.T) {
		h := newMetaTestHandler(t)
		started := false
		h.optionsStart = func(context.Context, acpservice.StartParams) error {
			started = true
			return nil
		}
		original := h.agents
		h.agents = nil
		defer func() { h.agents = original }()
		resp := callOptionsRPC(t, h, localRPCContext(), agentopts.OptionsRequest{
			AgentKind: "codex", WorkDir: "/tmp/no-runtime", Refresh: true,
		})
		if resp.RefreshError != "agent runtime is unavailable" || resp.Refreshed {
			t.Fatalf("nil runtime refresh = %+v, want controlled error", resp)
		}
		if started {
			t.Fatal("nil runtime started a temporary session")
		}
	})
}

func TestAgentOptionsPairedCallerRefreshAndScopes(t *testing.T) {
	isolateHostEnv(t)

	t.Run("metadata requires workspace and runtime read", func(t *testing.T) {
		h := newMetaTestHandler(t)
		meta, ok := h.rpc.MethodMeta(protocol.MethodAgentOptions)
		if !ok {
			t.Fatal("agent.options metadata missing")
		}
		want := []string{protocol.ScopeWorkspaceRead, protocol.ScopeRuntimeRead}
		if !reflect.DeepEqual(meta.RequiredScopes, want) {
			t.Fatalf("agent.options required scopes = %v, want %v", meta.RequiredScopes, want)
		}
		if meta.LocalOnly || meta.Public {
			t.Fatalf("agent.options metadata = %+v, want scoped method", meta)
		}
	})

	t.Run("paired caller refresh never starts ACP", func(t *testing.T) {
		h := newMetaTestHandler(t)
		deviceID, scopes := setupPairedHandler(t, h)
		started := 0
		h.optionsStart = func(context.Context, acpservice.StartParams) error {
			started++
			return nil
		}
		h.optionsClose = func(context.Context, string) {}

		pairedCtx := pairedRPCContext(deviceID, 1, scopes...)
		resp := callOptionsRPC(t, h, pairedCtx, agentopts.OptionsRequest{
			AgentKind: "codex",
			WorkDir:   "/tmp/my-app",
			Refresh:   true,
		})
		if resp.Refreshed || resp.RefreshError != "refresh requires the desktop app" {
			t.Fatalf("paired refresh = %+v, want controlled desktop-app error", resp)
		}
		if started != 0 {
			t.Fatalf("paired refresh started %d ACP sessions, want 0", started)
		}
		// No session was launched in the daemon either.
		var listRes struct {
			Sessions []json.RawMessage `json:"sessions"`
		}
		mustCallTestRPC(t, h, localRPCContext(), protocol.MethodAgentList, map[string]any{}, &listRes)
		if len(listRes.Sessions) != 0 {
			t.Fatalf("agent.list sessions = %d, want 0 after paired refresh", len(listRes.Sessions))
		}
	})

	t.Run("revoking runtime read forbids agent.options", func(t *testing.T) {
		h := newMetaTestHandler(t)
		deviceID, scopes := setupPairedHandler(t, h)

		// Before revocation the default mobile scopes satisfy both scopes.
		okCtx := pairedRPCContext(deviceID, 1, scopes...)
		if res := callTestRPC(t, h, okCtx, protocol.MethodAgentOptions, agentopts.OptionsRequest{
			AgentKind: "codex", WorkDir: "/tmp/my-app",
		}); res.Error != nil {
			t.Fatalf("paired options with default scopes failed: %+v", res.Error)
		}

		updated, err := h.pairing.setDeviceScopes(deviceID, []string{protocol.ScopeWorkspaceRead})
		if err != nil {
			t.Fatalf("revoke runtime:read: %v", err)
		}
		if updated.ScopeRev != 2 {
			t.Fatalf("scope_rev after revocation = %d, want 2", updated.ScopeRev)
		}
		// Even if the caller claims runtime:read, the authoritative device scopes
		// from pairing storage decide, and runtime:read was revoked.
		revokedCtx := pairedRPCContext(deviceID, updated.ScopeRev, protocol.ScopeWorkspaceRead, protocol.ScopeRuntimeRead)
		res := callTestRPC(t, h, revokedCtx, protocol.MethodAgentOptions, agentopts.OptionsRequest{
			AgentKind: "codex", WorkDir: "/tmp/my-app",
		})
		pe := wantProtocolError(t, res, protocol.CodeForbiddenScope)
		if !strings.Contains(pe.Message, protocol.ScopeRuntimeRead) {
			t.Fatalf("forbidden_scope message = %q, want mention of runtime:read", pe.Message)
		}
		// runtime:read-only reads are forbidden after the same revocation.
		catRes := callTestRPC(t, h, revokedCtx, protocol.MethodAgentCatalogGet, agentopts.CatalogGetParams{
			AgentKind: "codex", WorkDir: "/tmp/my-app",
		})
		wantProtocolError(t, catRes, protocol.CodeForbiddenScope)
		// The stale revision is rejected before scope checks.
		staleCtx := pairedRPCContext(deviceID, 1, scopes...)
		staleRes := callTestRPC(t, h, staleCtx, protocol.MethodAgentOptions, agentopts.OptionsRequest{})
		wantProtocolError(t, staleRes, protocol.CodeForbiddenScope)
	})
}

// ---------------------------------------------------------------------------
// InProcess control plane parity
// ---------------------------------------------------------------------------

func TestInProcessAgentOptionsAndCacheRPCs(t *testing.T) {
	dir := t.TempDir()
	home := t.TempDir()
	t.Setenv("CODEBAY_DATA_DIR", dir)
	t.Setenv("XDG_DATA_HOME", dir)
	t.Setenv("LOCALAPPDATA", dir)
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	t.Setenv("PATH", t.TempDir())

	p, err := NewInProcess()
	if err != nil {
		t.Fatalf("NewInProcess: %v", err)
	}
	t.Cleanup(p.Close)
	ctx := context.Background()

	// The same methods and metadata are registered on the in-process plane.
	for _, method := range []string{
		protocol.MethodAgentCatalogGet,
		protocol.MethodAgentCatalogSave,
		protocol.MethodAgentOptions,
		protocol.MethodCacheGet,
		protocol.MethodCachePut,
		protocol.MethodCacheDelete,
		protocol.MethodCacheDeletePrefix,
	} {
		meta, ok := p.reg.MethodMeta(method)
		if !ok || !meta.Declared {
			t.Fatalf("in-process method %q missing declared metadata", method)
		}
	}
	if meta, _ := p.reg.MethodMeta(protocol.MethodCacheGet); !meta.LocalOnly {
		t.Fatalf("in-process cache.get metadata = %+v, want LocalOnly", meta)
	}

	// cache.* round trip.
	var okRes agentopts.CacheOKResult
	if err := p.Call(ctx, protocol.MethodCachePut, agentopts.CachePutParams{Table: "desktop-ui", Key: "k1", Value: "v1"}, &okRes); err != nil || !okRes.OK {
		t.Fatalf("in-process cache.put: ok=%v err=%v", okRes.OK, err)
	}
	var getRes agentopts.CacheGetResult
	if err := p.Call(ctx, protocol.MethodCacheGet, agentopts.CacheGetParams{Table: "desktop-ui", Key: "k1"}, &getRes); err != nil || !getRes.Found || getRes.Value != "v1" {
		t.Fatalf("in-process cache.get = %+v err=%v", getRes, err)
	}
	if err := p.Call(ctx, protocol.MethodCachePut, agentopts.CachePutParams{Table: "desktop-ui", Key: "k2", Value: "v2"}, &okRes); err != nil {
		t.Fatalf("in-process cache.put k2: %v", err)
	}
	var prefixRes agentopts.CacheDeletePrefixResult
	if err := p.Call(ctx, protocol.MethodCacheDeletePrefix, agentopts.CacheDeletePrefixParams{Table: "desktop-ui", Prefix: "k"}, &prefixRes); err != nil || prefixRes.Deleted != 2 {
		t.Fatalf("in-process cache.deletePrefix = %+v err=%v", prefixRes, err)
	}
	if err := p.Call(ctx, protocol.MethodCachePut, agentopts.CachePutParams{Table: "desktop-ui", Key: "k3", Value: "v3"}, &okRes); err != nil {
		t.Fatalf("in-process cache.put k3: %v", err)
	}
	if err := p.Call(ctx, protocol.MethodCacheDelete, agentopts.CacheDeleteParams{Table: "desktop-ui", Key: "k3"}, &okRes); err != nil || !okRes.OK {
		t.Fatalf("in-process cache.delete: ok=%v err=%v", okRes.OK, err)
	}

	// Reserved quota table rejected.
	err = p.Call(ctx, protocol.MethodCacheGet, agentopts.CacheGetParams{Table: agentopts.TableQuotaSnapshot, Key: "snap"}, &getRes)
	var pe *protocol.Error
	if !errors.As(err, &pe) || pe.Code != protocol.CodeInvalidParams {
		t.Fatalf("in-process quota cache.get err = %v, want invalid_params", err)
	}

	// agent.catalog.save / get against the same shared cache.
	cat := agentopts.Catalog{
		At:     time.Now().Unix() - 30,
		Config: []acp.ConfigOption{modelOption("gpt-5", "gpt-4.1", "gpt-5"), thoughtOption("high", "low", "high")},
		Modes:  []acp.ModeOption{{ID: "plan", Name: "Plan"}},
	}
	var saveRes agentopts.CatalogSaveResult
	if err := p.Call(ctx, protocol.MethodAgentCatalogSave, agentopts.CatalogSaveParams{AgentKind: "codex", Catalog: cat}, &saveRes); err != nil {
		t.Fatalf("in-process catalog.save: %v", err)
	}
	if len(saveRes.Catalog.ModelThoughts["gpt-5"]) != 2 {
		t.Fatalf("in-process catalog.save model_thoughts = %+v", saveRes.Catalog.ModelThoughts)
	}
	var catGet agentopts.CatalogGetResult
	if err := p.Call(ctx, protocol.MethodAgentCatalogGet, agentopts.CatalogGetParams{AgentKind: "codex", FreshOnly: true}, &catGet); err != nil {
		t.Fatalf("in-process catalog.get: %v", err)
	}
	if !catGet.Cached || !catGet.Fresh || len(catGet.Catalog.Config) == 0 {
		t.Fatalf("in-process catalog.get = %+v, want fresh cached catalog", catGet)
	}

	// agent.options aggregates local stores without any ACP runtime.
	var opts agentopts.OptionsResponse
	if err := p.Call(ctx, protocol.MethodAgentOptions, agentopts.OptionsRequest{
		AgentKind: "codex",
		WorkDir:   "/tmp/my-app",
	}, &opts); err != nil {
		t.Fatalf("in-process agent.options: %v", err)
	}
	if opts.Workspaces == nil || opts.Hosts == nil || opts.Engines == nil || opts.Models == nil ||
		opts.Thoughts == nil || opts.Modes == nil || opts.Skills == nil {
		t.Fatalf("in-process options has nil slice: %+v", opts)
	}
	if len(opts.Engines) != len(launch.BuiltinKinds()) {
		t.Fatalf("in-process engines = %+v, want %d builtins", opts.Engines, len(launch.BuiltinKinds()))
	}
	if !opts.Cached || opts.CatalogAt != cat.At {
		t.Fatalf("in-process options cached=%v at=%d, want true/%d", opts.Cached, opts.CatalogAt, cat.At)
	}
	if len(opts.Models) != 2 || opts.Modes[0].Value != "plan" {
		t.Fatalf("in-process options models=%+v modes=%+v", opts.Models, opts.Modes)
	}

	// refresh=true reports a controlled error: the in-process plane has no ACP runtime.
	var refreshed agentopts.OptionsResponse
	if err := p.Call(ctx, protocol.MethodAgentOptions, agentopts.OptionsRequest{
		AgentKind: "codex",
		WorkDir:   "/tmp/my-app",
		Refresh:   true,
	}, &refreshed); err != nil {
		t.Fatalf("in-process refresh options: %v", err)
	}
	if refreshed.Refreshed || refreshed.RefreshError != "agent runtime is unavailable" {
		t.Fatalf("in-process refresh = refreshed:%v err:%q, want controlled runtime error", refreshed.Refreshed, refreshed.RefreshError)
	}

	// Close is idempotent and releases the shared cache exactly once.
	p.Close()
	p.Close()
	if err := p.Call(ctx, protocol.MethodCacheGet, agentopts.CacheGetParams{Table: "desktop-ui", Key: "k1"}, &getRes); !errors.Is(err, ErrInProcessClosed) {
		t.Fatalf("call after Close err = %v, want ErrInProcessClosed", err)
	}
}

// Compile-time guard: the local settings mapping feeds agentsapi.KindsParams.
var _ = agentsapi.KindsParams{}
