package contextlaunch

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestMirrorConfigAndFastestProbe(t *testing.T) {
	if got := NormalizeMirrorConfig(MirrorConfig{Mode: "bad", NPMRegistry: "https://r.example/"}); got.Mode != MirrorAuto || got.NPMRegistry != "https://r.example" {
		t.Fatalf("unexpected normalize: %+v", got)
	}
	cfg := MirrorConfigFromValues(map[string]any{
		"packageMirror": map[string]any{
			"mode":        "custom",
			"npmRegistry": "https://corp.example/npm/",
		},
	})
	if cfg.Mode != MirrorCustom || cfg.NPMRegistry != "https://corp.example/npm" {
		t.Fatalf("unexpected MirrorConfigFromValues: %+v", cfg)
	}
	if got := NPMRegistryForMirror(MirrorConfig{Mode: MirrorCN}); got != DefaultChinaNPMReg {
		t.Fatalf("expected cn registry, got %q", got)
	}
	if got := NPMRegistryForMirror(MirrorConfig{Mode: MirrorOfficial}); got != DefaultOfficialNPMReg {
		t.Fatalf("expected official registry, got %q", got)
	}
	if got := NPMRegistryForMirror(cfg); got != "https://corp.example/npm" {
		t.Fatalf("expected custom registry, got %q", got)
	}
	if got := NPMRegistryForMirror(MirrorConfig{Mode: MirrorAuto}); got != "" {
		t.Fatalf("expected empty registry for auto, got %q", got)
	}

	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer bad.Close()
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer good.Close()
	if winner := pickFastestMirror(context.Background(), good.Client(), bad.URL, good.URL); winner != 1 {
		t.Fatalf("expected healthy mirror index 1 to win, got %d", winner)
	}
}

func TestResolveNPMRegistryForMirrorAutoCachesChinaWinner(t *testing.T) {
	prevClient := autoNPMClient
	prevProbes := autoNPMProbeURL
	defer func() {
		autoNPMClient = prevClient
		autoNPMProbeURL = prevProbes
		autoNPMMu.Lock()
		autoNPMRegistry = ""
		autoNPMExpires = time.Time{}
		autoNPMMu.Unlock()
	}()

	var officialHits, cnHits atomic.Int32
	official := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		officialHits.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer official.Close()
	cn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cnHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer cn.Close()

	autoNPMMu.Lock()
	autoNPMRegistry = ""
	autoNPMExpires = time.Time{}
	autoNPMMu.Unlock()
	autoNPMClient = cn.Client()
	autoNPMProbeURL = [2]string{official.URL, cn.URL}

	if got := ResolveNPMRegistryForMirror(context.Background(), MirrorConfig{Mode: MirrorAuto}); got != DefaultChinaNPMReg {
		t.Fatalf("expected DefaultChinaNPMReg when CN probe wins, got %q", got)
	}
	hitsAfterFirst := cnHits.Load()
	if got := ResolveNPMRegistryForMirror(context.Background(), MirrorConfig{Mode: MirrorAuto}); got != DefaultChinaNPMReg {
		t.Fatalf("expected cached DefaultChinaNPMReg, got %q", got)
	}
	if cnHits.Load() != hitsAfterFirst {
		t.Fatalf("expected cached lookup without re-probing: before=%d after=%d", hitsAfterFirst, cnHits.Load())
	}
}
