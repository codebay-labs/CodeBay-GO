package daemoncmd

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/quota"
	"github.com/codebay-labs/codebay-go/internal/rpc"
)

type fakeQuotaRemote struct {
	lastHost   string
	lastForce  bool
	lastCustom []quota.CustomSource
	lastTest   quota.CustomSource
	snapResp   quota.SnapshotResult
	snapErr    error
	testResp   quota.ProviderSnapshot
	testErr    error
	calls      int
	status     any
}

func (f *fakeQuotaRemote) QuotaSnapshot(_ context.Context, remote string, custom []quota.CustomSource, force bool) (quota.SnapshotResult, error) {
	f.lastHost = remote
	f.lastForce = force
	f.lastCustom = append([]quota.CustomSource(nil), custom...)
	f.calls++
	if f.snapErr != nil {
		return quota.SnapshotResult{}, f.snapErr
	}
	return f.snapResp, nil
}

func (f *fakeQuotaRemote) Status() any { return f.status }

func (f *fakeQuotaRemote) QuotaTest(_ context.Context, remote string, src quota.CustomSource) (quota.ProviderSnapshot, error) {
	f.lastHost = remote
	f.lastTest = src
	if f.testErr != nil {
		return quota.ProviderSnapshot{}, f.testErr
	}
	return f.testResp, nil
}

func callQuotaRPC(t *testing.T, reg *rpc.Registry, method string, params any) json.RawMessage {
	t.Helper()
	res, err := invokeQuotaRPC(reg, method, params)
	if err != nil {
		t.Fatalf("call %s: %v", method, err)
	}
	return res
}

func invokeQuotaRPC(reg *rpc.Registry, method string, params any) (json.RawMessage, error) {
	reqBody := map[string]any{"id": "1", "method": method}
	if params != nil {
		reqBody["params"] = params
	}
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return nil, err
	}
	out := reg.Handle(context.Background(), raw)
	var resp struct {
		Result json.RawMessage `json:"result"`
		Error  *protocol.Error `json:"error"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return nil, err
	}
	if resp.Error != nil {
		return nil, resp.Error
	}
	return resp.Result, nil
}

func newQuotaRPCTestRegistry(t *testing.T, svc *quota.Service, store *quota.Store, remoteFn func() quotaRemoteBridge) (*rpc.Registry, *quotaCoordinator) {
	t.Helper()
	coord := newQuotaCoordinator(svc, store, nil, nil, nil, remoteFn, nil, nil)
	t.Cleanup(func() { _ = coord.Close() })
	reg := rpc.NewRegistry()
	registerQuotaRPCs(reg, coord)
	return reg, coord
}

func TestQuotaRPCsCRUDAndRemoteForward(t *testing.T) {
	var seenAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"data":{"quota":2500000,"used_quota":500000,"request_count":9,"group":"default"}}`))
	}))
	defer srv.Close()

	store := quota.StoreIn(t.TempDir())
	svc := quota.NewService()
	svc.Client = srv.Client()
	svc.Home = t.TempDir()
	svc.ClaudeConfigDir = t.TempDir()
	svc.OpenCodeDBPath = t.TempDir() + "/missing.db"
	svc.ReadClaudeCreds = func(context.Context) ([]byte, error) { return nil, errors.New("none") }
	svc.ReadCodexAuth = func() ([]byte, error) { return nil, errors.New("none") }
	svc.RunAgyUsage = func(context.Context) ([]byte, bool, error) { return nil, false, nil }

	remote := &fakeQuotaRemote{
		snapResp: quota.SnapshotResult{
			UpdatedAt: 1700000000,
			Providers: []quota.ProviderSnapshot{
				{ID: quota.KindClaude, Kind: quota.KindClaude, Name: "Claude Code", Status: quota.StatusOK},
			},
		},
		testResp: quota.ProviderSnapshot{
			ID:      "src-remote",
			Kind:    quota.KindNewAPI,
			Name:    "Remote Relay",
			Status:  quota.StatusOK,
			Balance: &quota.BalanceInfo{Remaining: 12, Used: 3, Total: 15, Currency: "$"},
		},
	}

	reg, _ := newQuotaRPCTestRegistry(t, svc, store, func() quotaRemoteBridge { return remote })

	const localSecret = "local-token-xyz-123"
	const remoteSecret = "remote-token-abc-789"

	// Save local custom source; response must never echo the secret.
	saveRaw := callQuotaRPC(t, reg, protocol.MethodQuotaSourcesSave, map[string]any{
		"source": map[string]any{
			"name":           "Team Relay",
			"protocol":       quota.KindNewAPI,
			"base_url":       srv.URL,
			"user_id":        "1",
			"quota_per_unit": 500000,
			"currency":       "$",
		},
		"secret": localSecret,
	})
	if strings.Contains(string(saveRaw), localSecret) {
		t.Fatalf("save response leaked secret: %s", saveRaw)
	}
	var saved struct {
		Source quotaSourceView `json:"source"`
	}
	if err := json.Unmarshal(saveRaw, &saved); err != nil {
		t.Fatalf("decode saved: %v", err)
	}
	if !saved.Source.HasSecret || saved.Source.ID == "" {
		t.Fatalf("unexpected saved view: %+v", saved.Source)
	}

	// List sources; response must never echo the secret.
	listRaw := callQuotaRPC(t, reg, protocol.MethodQuotaSourcesList, nil)
	if strings.Contains(string(listRaw), localSecret) {
		t.Fatalf("list response leaked secret: %s", listRaw)
	}

	// Edit without secret preserves existing secret.
	editRaw := callQuotaRPC(t, reg, protocol.MethodQuotaSourcesSave, map[string]any{
		"source": map[string]any{
			"id":             saved.Source.ID,
			"name":           "Team Relay Updated",
			"protocol":       quota.KindNewAPI,
			"base_url":       srv.URL,
			"user_id":        "2",
			"quota_per_unit": 500000,
			"currency":       "¥",
		},
	})
	if strings.Contains(string(editRaw), localSecret) {
		t.Fatalf("edit response leaked secret: %s", editRaw)
	}
	if got := store.Secret(saved.Source.ID); got != localSecret {
		t.Fatalf("expected secret preserved, got %q", got)
	}

	// Test using stored secret without sending secret from the client.
	testRaw := callQuotaRPC(t, reg, protocol.MethodQuotaTest, map[string]any{
		"use_stored_secret": true,
		"source": map[string]any{
			"id":             saved.Source.ID,
			"name":           "Team Relay Updated",
			"protocol":       quota.KindNewAPI,
			"base_url":       srv.URL,
			"user_id":        "2",
			"quota_per_unit": 500000,
			"currency":       "¥",
		},
	})
	if strings.Contains(string(testRaw), localSecret) {
		t.Fatalf("test response leaked secret: %s", testRaw)
	}
	if seenAuth != "Bearer "+localSecret {
		t.Fatalf("expected Authorization Bearer %s, got %q", localSecret, seenAuth)
	}

	// Save a remote custom source and verify snapshot/test forward to remoteBridge.
	remSaveRaw := callQuotaRPC(t, reg, protocol.MethodQuotaSourcesSave, map[string]any{
		"source": map[string]any{
			"name":        "Remote Relay",
			"protocol":    quota.KindNewAPI,
			"base_url":    "https://api.example.com",
			"remote_host": "dev-server",
			"currency":    "$",
		},
		"secret": remoteSecret,
	})
	var remSaved struct {
		Source quotaSourceView `json:"source"`
	}
	if err := json.Unmarshal(remSaveRaw, &remSaved); err != nil {
		t.Fatalf("decode remote saved: %v", err)
	}

	snapRaw := callQuotaRPC(t, reg, protocol.MethodQuotaSnapshot, map[string]any{
		"host":              "dev-server",
		"force":             true,
		"use_stored_custom": true,
	})
	if strings.Contains(string(snapRaw), remoteSecret) || strings.Contains(string(snapRaw), localSecret) {
		t.Fatalf("snapshot response leaked secret: %s", snapRaw)
	}
	if remote.lastHost != "dev-server" || !remote.lastForce || len(remote.lastCustom) != 1 || remote.lastCustom[0].Secret != remoteSecret {
		t.Fatalf("unexpected remote snapshot forward: host=%q force=%v custom=%+v", remote.lastHost, remote.lastForce, remote.lastCustom)
	}

	// Local snapshot with use_stored_custom picks only local sources.
	localSnapRaw := callQuotaRPC(t, reg, protocol.MethodQuotaSnapshot, map[string]any{
		"force":             true,
		"use_stored_custom": true,
	})
	if strings.Contains(string(localSnapRaw), localSecret) {
		t.Fatalf("local snapshot leaked secret: %s", localSnapRaw)
	}
	var localSnap quota.SnapshotResult
	if err := json.Unmarshal(localSnapRaw, &localSnap); err != nil {
		t.Fatalf("decode local snapshot: %v", err)
	}
	foundCustom := false
	for _, p := range localSnap.Providers {
		if p.CustomID == saved.Source.ID && p.Status == quota.StatusOK && p.Balance != nil {
			foundCustom = true
		}
	}
	if !foundCustom {
		t.Fatalf("expected local custom card in snapshot: %+v", localSnap.Providers)
	}

	// Delete source.
	callQuotaRPC(t, reg, protocol.MethodQuotaSourcesDelete, map[string]any{"id": saved.Source.ID})
	if store.Secret(saved.Source.ID) != "" {
		t.Fatalf("expected secret deleted")
	}

	// Remote test using stored secret clears RemoteHost on forward.
	_ = callQuotaRPC(t, reg, protocol.MethodQuotaTest, map[string]any{
		"use_stored_secret": true,
		"source": map[string]any{
			"id":          remSaved.Source.ID,
			"name":        "Remote Relay",
			"protocol":    quota.KindNewAPI,
			"base_url":    "https://api.example.com",
			"remote_host": "dev-server",
			"currency":    "$",
		},
	})
	if remote.lastTest.RemoteHost != "" || remote.lastTest.Secret != remoteSecret {
		t.Fatalf("unexpected remote test forward: %+v", remote.lastTest)
	}
}

func TestQuotaRPCsValidation(t *testing.T) {
	store := quota.StoreIn(t.TempDir())
	reg, _ := newQuotaRPCTestRegistry(t, quota.NewService(), store, nil)

	// Invalid base URL scheme.
	if _, err := invokeQuotaRPC(reg, protocol.MethodQuotaSourcesSave, json.RawMessage(`{"source":{"name":"bad","protocol":"newapi_user","base_url":"ftp://example.com"},"secret":"s"}`)); err == nil {
		t.Fatal("expected ftp base URL rejected")
	}
	// Missing secret on create.
	if _, err := invokeQuotaRPC(reg, protocol.MethodQuotaSourcesSave, json.RawMessage(`{"source":{"name":"bad","protocol":"newapi_user","base_url":"https://api.example.com"}}`)); err == nil {
		t.Fatal("expected missing secret rejected")
	}
	// Remote test with nil bridge.
	if _, err := invokeQuotaRPC(reg, protocol.MethodQuotaTest, json.RawMessage(`{"source":{"name":"bad","protocol":"newapi_user","base_url":"https://api.example.com","remote_host":"dev-server","secret":"s"}}`)); err == nil {
		t.Fatal("expected nil remote bridge rejected")
	}
	// Invalid currency.
	if _, err := invokeQuotaRPC(reg, protocol.MethodQuotaSourcesSave, json.RawMessage(`{"source":{"name":"bad","protocol":"newapi_user","base_url":"https://api.example.com","currency":"EUR"},"secret":"s"}`)); err == nil {
		t.Fatal("expected invalid currency rejected")
	}
}
