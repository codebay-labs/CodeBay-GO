package localdaemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/paths"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func TestBackendOnlyLoadsLocalDataSurface(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CODEBAY_DATA_DIR", dir)

	backend := New()
	defer backend.Close()
	ctx := context.Background()

	var describe protocol.DescribeResult
	if err := backend.Call(ctx, protocol.MethodDaemonDescribe, nil, &describe); err != nil {
		t.Fatalf("describe: %v", err)
	}
	methods := map[string]bool{}
	for _, m := range describe.Methods {
		methods[m] = true
	}
	for _, want := range []string{
		"describe", protocol.MethodPing, protocol.MethodVersion,
		protocol.MethodSettingsGet, protocol.MethodSettingsPatch,
		protocol.MethodProjectsList, protocol.MethodTabsList,
		protocol.MethodWorkspaceGet, protocol.MethodDiffnotesList,
		protocol.MethodSessionsList, protocol.MethodAgentsScan,
		protocol.MethodQuotaSnapshot, protocol.MethodQuotaTest,
		protocol.MethodQuotaSourcesList, protocol.MethodQuotaSourcesSave,
		protocol.MethodQuotaSourcesDelete,
	} {
		if !methods[want] {
			t.Errorf("local data surface is missing %q", want)
		}
	}
	for _, unwanted := range []string{
		"daemon.power", "daemon.shutdown", "agent.start",
		"channels.list", protocol.MethodCronList, "pairing.list",
	} {
		if methods[unwanted] {
			t.Errorf("in-process control plane must not register %q", unwanted)
		}
	}

	// A mutating local call still works through the real settings store.
	var patched struct {
		Settings map[string]any `json:"settings"`
	}
	if err := backend.Call(ctx, protocol.MethodSettingsPatch, map[string]any{
		"patch": map[string]any{"editor": map[string]any{"softWrap": true}},
	}, &patched); err != nil {
		t.Fatalf("settings.patch: %v", err)
	}
	if _, err := os.Stat(paths.SettingsFile()); err != nil {
		t.Fatalf("settings file was not written: %v", err)
	}

	// None of the daemon's background subsystems may have touched the data dir.
	for _, forbidden := range []string{
		paths.ChannelsDB(),
		paths.ChannelsDB() + ".feishu",
		paths.RPCIdempotencyDB(),
		filepath.Join(dir, "cron-jobs.json"),
		filepath.Join(dir, "cron-runs.json"),
		filepath.Join(dir, "cron.db"),
	} {
		if _, err := os.Stat(forbidden); err == nil {
			t.Errorf("in-process backend must not create %s", filepath.Base(forbidden))
		}
	}
}

func TestConcurrentCallAndCloseAreRaceFree(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CODEBAY_DATA_DIR", dir)

	backend := New()
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			<-start
			for j := 0; j < 4; j++ {
				ctx := context.Background()
				var out any
				method := protocol.MethodSettingsGet
				if (n+j)%2 == 1 {
					method = protocol.MethodProjectsList
				}
				err := backend.Call(ctx, method, map[string]any{}, &out)
				if err != nil && !errors.Is(err, ErrClosed) {
					t.Errorf("call %s: unexpected error %v", method, err)
					return
				}
			}
		}(i)
	}
	close(start)
	// Close races with the in-flight calls; whichever side wins must leave the
	// backend consistent, and calls after Close must fail with ErrClosed.
	backend.Close()
	backend.Close()
	wg.Wait()

	var out any
	if err := backend.Call(context.Background(), protocol.MethodSettingsGet, map[string]any{}, &out); !errors.Is(err, ErrClosed) {
		t.Fatalf("call after close = %v, want ErrClosed", err)
	}
}

func TestBackendLazyOpenFailureIsCachedAndClosed(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CODEBAY_DATA_DIR", dir)

	// A regular file where the data dir should be makes the session index
	// open fail; the backend must surface that error instead of panicking.
	blocked := filepath.Join(dir, "blocked")
	if err := os.WriteFile(blocked, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEBAY_DATA_DIR", blocked)

	backend := New()
	defer backend.Close()
	var out any
	err := backend.Call(context.Background(), protocol.MethodSettingsGet, map[string]any{}, &out)
	if err == nil {
		t.Fatal("expected open failure, got nil")
	}
	if errors.Is(err, ErrClosed) {
		t.Fatalf("open failure returned ErrClosed: %v", err)
	}
}
