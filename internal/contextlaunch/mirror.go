package contextlaunch

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	// MirrorAuto probes registries concurrently.
	MirrorAuto = "auto"
	// MirrorCN prefers npmmirror for npm.
	MirrorCN = "cn"
	// MirrorOfficial prefers registry.npmjs.org.
	MirrorOfficial = "official"
	// MirrorCustom prefers the configured custom registry.
	MirrorCustom = "custom"

	// DefaultOfficialNPMReg is the official npm registry URL.
	DefaultOfficialNPMReg = "https://registry.npmjs.org"
	// DefaultChinaNPMReg is the China npmmirror registry URL.
	DefaultChinaNPMReg = "https://registry.npmmirror.com"
)

// MirrorConfig controls which npm registry a machine uses.
type MirrorConfig struct {
	Mode        string `json:"mode,omitempty"`
	NPMRegistry string `json:"npm_registry,omitempty"`
}

// NormalizeMirrorConfig normalizes mode and trims trailing slashes on custom URLs.
func NormalizeMirrorConfig(cfg MirrorConfig) MirrorConfig {
	mode := strings.ToLower(strings.TrimSpace(cfg.Mode))
	switch mode {
	case MirrorCN, MirrorOfficial, MirrorCustom:
	default:
		mode = MirrorAuto
	}
	return MirrorConfig{
		Mode:        mode,
		NPMRegistry: strings.TrimRight(strings.TrimSpace(cfg.NPMRegistry), "/"),
	}
}

// MirrorConfigFromValues extracts packageMirror settings from a settings.json map.
func MirrorConfigFromValues(values map[string]any) MirrorConfig {
	blk, _ := values["packageMirror"].(map[string]any)
	if blk == nil {
		return NormalizeMirrorConfig(MirrorConfig{})
	}
	mode, _ := blk["mode"].(string)
	npmReg, _ := blk["npmRegistry"].(string)
	return NormalizeMirrorConfig(MirrorConfig{
		Mode:        mode,
		NPMRegistry: npmReg,
	})
}

func isHTTPURL(raw string) bool {
	low := strings.ToLower(strings.TrimSpace(raw))
	return strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://")
}

// NPMRegistryForMirror returns the explicit npm registry URL to inject into
// npx-based ACP launches, or "" to leave the host's default npm config alone.
func NPMRegistryForMirror(cfg MirrorConfig) string {
	cfg = NormalizeMirrorConfig(cfg)
	switch cfg.Mode {
	case MirrorCN:
		return DefaultChinaNPMReg
	case MirrorOfficial:
		return DefaultOfficialNPMReg
	case MirrorCustom:
		if isHTTPURL(cfg.NPMRegistry) {
			return cfg.NPMRegistry
		}
	}
	return ""
}

var (
	autoNPMMu       sync.Mutex
	autoNPMRegistry string
	autoNPMExpires  time.Time
	autoNPMClient   = &http.Client{Timeout: 3 * time.Second}
	autoNPMProbeURL = [2]string{DefaultOfficialNPMReg, DefaultChinaNPMReg}
)

// ResolveNPMRegistryForMirror returns the explicit npm registry URL for cfg.
// For MirrorAuto it concurrently probes the official and China registries
// (cached for 30 minutes) and returns DefaultChinaNPMReg when it responds faster.
func ResolveNPMRegistryForMirror(ctx context.Context, cfg MirrorConfig) string {
	if explicit := NPMRegistryForMirror(cfg); explicit != "" {
		return explicit
	}
	now := time.Now()
	autoNPMMu.Lock()
	if now.Before(autoNPMExpires) {
		cached := autoNPMRegistry
		autoNPMMu.Unlock()
		return cached
	}
	client := autoNPMClient
	probes := autoNPMProbeURL
	autoNPMMu.Unlock()

	winner := pickFastestMirror(ctx, client, probes[0], probes[1])
	chosen := ""
	if winner == 1 {
		chosen = DefaultChinaNPMReg
	}
	autoNPMMu.Lock()
	autoNPMRegistry = chosen
	autoNPMExpires = time.Now().Add(30 * time.Minute)
	autoNPMMu.Unlock()
	return chosen
}

// pickFastestMirror fires concurrent HEAD probes (3s timeout) and returns the
// index (0 or 1) of the first reachable URL (HTTP status < 500).
func pickFastestMirror(ctx context.Context, client *http.Client, probeA, probeB string) int {
	pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	type result struct {
		idx int
		ok  bool
	}
	ch := make(chan result, 2)
	probe := func(idx int, target string) {
		req, err := http.NewRequestWithContext(pctx, http.MethodHead, target, nil)
		if err != nil {
			ch <- result{idx: idx}
			return
		}
		resp, err := client.Do(req)
		if err != nil {
			ch <- result{idx: idx}
			return
		}
		_ = resp.Body.Close()
		ch <- result{idx: idx, ok: resp.StatusCode < 500}
	}
	go probe(0, probeA)
	go probe(1, probeB)
	for i := 0; i < 2; i++ {
		res := <-ch
		if res.ok {
			return res.idx
		}
	}
	return 0
}
