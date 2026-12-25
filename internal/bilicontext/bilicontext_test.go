package bilicontext

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func buildFakeNodeTarGz(t *testing.T, version string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	prefix := "node-" + version + "-test/"

	script := "#!/bin/sh\necho " + version + "\n"
	if err := tw.WriteHeader(&tar.Header{
		Name:     prefix + "bin/node",
		Mode:     0o755,
		Size:     int64(len(script)),
		Typeflag: tar.TypeReg,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte(script)); err != nil {
		t.Fatal(err)
	}
	if err := tw.WriteHeader(&tar.Header{
		Name:     prefix + "bin/npm",
		Mode:     0o755,
		Linkname: "node",
		Typeflag: tar.TypeSymlink,
	}); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestEnsureNodeDownloadsAndExtractsTarGz(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake shell script")
	}
	archive := buildFakeNodeTarGz(t, "v22.14.0")
	var primaryHits atomic.Int32
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		primaryHits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer primary.Close()

	mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/gzip")
		_, _ = w.Write(archive)
	}))
	defer mirror.Close()

	// Ensure host node lookup cannot satisfy EnsureNode regardless of developer machine installs.
	mgr := NewManager(t.TempDir())
	mgr.testGOOS = runtime.GOOS
	mgr.testGOARCH = runtime.GOARCH
	mgr.resolveExecFn = func(string) (string, error) { return "", os.ErrNotExist }
	mgr.httpClient = mirror.Client()
	mgr.nodeURLs = []string{primary.URL + "/node.tar.gz", mirror.URL + "/node.tar.gz"}

	var logs []string
	nodeBin, npmBin, err := mgr.EnsureNode(context.Background(), func(msg string) {
		logs = append(logs, msg)
	})
	if err != nil {
		t.Fatalf("EnsureNode failed: %v", err)
	}
	if primaryHits.Load() != 1 {
		t.Fatalf("expected primary mirror to be tried once, got %d", primaryHits.Load())
	}
	if !strings.HasPrefix(nodeBin, mgr.baseDir) || !isRegularFile(nodeBin) {
		t.Fatalf("expected managed node at %s, got %s", mgr.baseDir, nodeBin)
	}
	if !isRegularFile(npmBin) {
		t.Fatalf("expected extracted npm symlink at %s", npmBin)
	}
	if len(logs) == 0 {
		t.Fatal("expected progress logs during node download")
	}
}

func TestPrepareAgentAllSixEngines(t *testing.T) {
	base := t.TempDir()
	home := t.TempDir()
	mgr := NewManager(base)
	mgr.homeDirFn = func() (string, error) { return home, nil }

	// Seed fake managed node >= 22 + fake bili entry.
	nodeBin := managedNodePath(mgr.nodeDir(), runtime.GOOS)
	if err := os.MkdirAll(filepath.Dir(nodeBin), 0o755); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake node script")
	}
	if err := os.WriteFile(nodeBin, []byte("#!/bin/sh\necho v22.14.0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(managedNPMPath(mgr.nodeDir(), runtime.GOOS), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, entryJS := managedBiliEntry(mgr.npmDir(), runtime.GOOS)
	if err := os.MkdirAll(filepath.Dir(entryJS), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(entryJS, []byte("// fake bili\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	rootCA := filepath.Join(base, "root-ca.pem")
	combinedCA := filepath.Join(base, "combined-ca.pem")
	_ = os.WriteFile(rootCA, []byte("ROOT"), 0o644)
	_ = os.WriteFile(combinedCA, []byte("COMBINED"), 0o644)

	health := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/__bili/health" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer health.Close()

	mgr.ensureCAFn = func(context.Context, RuntimeInfo, []string) (string, string, error) {
		return rootCA, combinedCA, nil
	}
	mgr.startProxyFn = func(context.Context, RuntimeInfo, []string) (string, int, func(), error) {
		return health.URL, 18999, func() {}, nil
	}

	// Seed Claude settings and OpenCode JSONC config (with comments + plain HTTP provider).
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(home, ".claude", "settings.json"), []byte(`{"env":{"ANTHROPIC_BASE_URL":"http://127.0.0.1:9999/bili/https://custom.anthropic.example","CLAUDE_CODE_USE_VERTEX":"1","ANTHROPIC_VERTEX_BASE_URL":"https://vertex.example"}}`), 0o644)

	if err := os.MkdirAll(filepath.Join(home, ".config", "opencode"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(home, ".config", "opencode", "opencode.jsonc"), []byte(`{
		// comment
		"provider": {
			"local": { "options": { "baseURL": "http://127.0.0.1:3425/v1", } },
			"remote": { "options": { "baseURL": "https://api.example.com/v1" } }
		}
	}`), 0o644)

	// 1. Claude
	prep, err := mgr.PrepareAgent(context.Background(), "chan:1", "claudeCode", base, []string{"npx", "-y", "claude-acp"}, []string{"NO_PROXY=corp.local", "HOME=" + home}, nil)
	if err != nil {
		t.Fatalf("claude PrepareAgent: %v", err)
	}
	em, _ := envToMap(prep.Env)
	if want := health.URL + "/bili/https://custom.anthropic.example"; em["ANTHROPIC_BASE_URL"] != want {
		t.Fatalf("claude ANTHROPIC_BASE_URL = %q, want %q", em["ANTHROPIC_BASE_URL"], want)
	}
	if want := health.URL + "/bili/anthropic/https://vertex.example"; em["ANTHROPIC_VERTEX_BASE_URL"] != want {
		t.Fatalf("claude ANTHROPIC_VERTEX_BASE_URL = %q, want %q", em["ANTHROPIC_VERTEX_BASE_URL"], want)
	}
	if em["DISABLE_AUTO_COMPACT"] != "1" || em["BILI_NATIVE_CLAUDE"] != "0" || em["HTTPS_PROXY"] != "" {
		t.Fatalf("unexpected claude env: %+v", em)
	}
	if !strings.Contains(em["NO_PROXY"], "corp.local") || !strings.Contains(em["NO_PROXY"], "127.0.0.1") {
		t.Fatalf("NO_PROXY did not merge: %q", em["NO_PROXY"])
	}
	if !strings.HasPrefix(em["PATH"], filepath.Dir(nodeBin)) {
		t.Fatalf("PATH did not prepend managed node dir: %q", em["PATH"])
	}
	ccMeta, ok := prep.SessionMeta["claudeCode"].(map[string]any)
	if !ok {
		t.Fatalf("expected claudeCode _meta, got %#v", prep.SessionMeta)
	}
	ccOpts := ccMeta["options"].(map[string]any)
	ccSettings := ccOpts["settings"].(map[string]any)
	ccEnv := ccSettings["env"].(map[string]string)
	if want := health.URL + "/bili/https://custom.anthropic.example"; ccEnv["ANTHROPIC_BASE_URL"] != want {
		t.Fatalf("claude _meta ANTHROPIC_BASE_URL = %q, want %q", ccEnv["ANTHROPIC_BASE_URL"], want)
	}
	if want := health.URL + "/bili/anthropic/https://vertex.example"; ccEnv["ANTHROPIC_VERTEX_BASE_URL"] != want {
		t.Fatalf("claude _meta ANTHROPIC_VERTEX_BASE_URL = %q, want %q", ccEnv["ANTHROPIC_VERTEX_BASE_URL"], want)
	}
	if ccEnv["DISABLE_AUTO_COMPACT"] != "1" || ccEnv["CLAUDE_CODE_GATEWAY_HINT_HEADERS"] != "1" || ccEnv["BILI_NATIVE_CLAUDE"] != "0" {
		t.Fatalf("unexpected claude _meta flags: %+v", ccEnv)
	}
	if ccEnv["NO_PROXY"] != em["NO_PROXY"] || ccEnv["no_proxy"] != em["no_proxy"] {
		t.Fatalf("claude _meta NO_PROXY mismatch: %+v vs %+v", ccEnv, em)
	}

	// 2. Codex
	prep, err = mgr.PrepareAgent(context.Background(), "chan:2", "codex", base, []string{"npx", "-y", "codex-acp"}, nil, nil)
	if err != nil {
		t.Fatalf("codex PrepareAgent: %v", err)
	}
	if prep.SessionMeta != nil {
		t.Fatalf("codex SessionMeta should be nil, got %#v", prep.SessionMeta)
	}
	em, _ = envToMap(prep.Env)
	if em["HTTPS_PROXY"] != health.URL || em["SSL_CERT_FILE"] != combinedCA || em["NODE_EXTRA_CA_CERTS"] != rootCA || em["HOME"] == "" {
		t.Fatalf("unexpected codex env: HTTPS_PROXY=%q SSL=%q CA=%q HOME=%q", em["HTTPS_PROXY"], em["SSL_CERT_FILE"], em["NODE_EXTRA_CA_CERTS"], em["HOME"])
	}

	// 3. OpenCode
	prep, err = mgr.PrepareAgent(context.Background(), "chan:3/a", "openCode", base, []string{"opencode", "acp"}, []string{"HOME=" + home}, nil)
	if err != nil {
		t.Fatalf("openCode PrepareAgent: %v", err)
	}
	if prep.SessionMeta != nil {
		t.Fatalf("openCode SessionMeta should be nil, got %#v", prep.SessionMeta)
	}
	em, _ = envToMap(prep.Env)
	if em["HTTPS_PROXY"] != health.URL || em["BILI_NATIVE_OPENCODE"] != "0" || em["OPENCODE_CONFIG"] == "" {
		t.Fatalf("unexpected opencode env: %+v", em)
	}
	rawOverlay, err := os.ReadFile(em["OPENCODE_CONFIG"])
	if err != nil {
		t.Fatalf("read opencode overlay: %v", err)
	}
	var ov map[string]any
	if err := json.Unmarshal(rawOverlay, &ov); err != nil {
		t.Fatalf("parse opencode overlay: %v", err)
	}
	if comp := ov["compaction"].(map[string]any); comp["auto"] != false {
		t.Fatalf("expected compaction.auto=false, got %+v", comp)
	}
	localURL := ov["provider"].(map[string]any)["local"].(map[string]any)["options"].(map[string]any)["baseURL"].(string)
	if want := health.URL + "/bili/http://127.0.0.1:3425/v1"; localURL != want {
		t.Fatalf("opencode local baseURL = %q, want %q", localURL, want)
	}
	remoteURL := ov["provider"].(map[string]any)["remote"].(map[string]any)["options"].(map[string]any)["baseURL"].(string)
	if remoteURL != "https://api.example.com/v1" {
		t.Fatalf("opencode https baseURL should stay untouched, got %q", remoteURL)
	}
	prep.Cleanup()
	if isRegularFile(em["OPENCODE_CONFIG"]) {
		t.Fatal("cleanup did not remove opencode overlay")
	}

	// 4. DeepSeek (including loopback Magpie gateway rewrite in --patch overlay)
	dshProfileDir := filepath.Join(home, ".dsh", "profiles", "acp")
	if err := os.MkdirAll(dshProfileDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dshProfileDir, "cordis.patch.yml"), []byte(`- id: llm-pi-ai # magpie
  config:
    providers:
      magpie:
        api: openai-completions
        baseURL: http://127.0.0.1:3425/v1
      xiaoduo:
        api: openai-responses
        baseURL: https://new-api.xiaoduoai.com/v1
- id: agent-default-model
  config:
    provider: magpie
`), 0o644)
	prep, err = mgr.PrepareAgent(context.Background(), "chan:4", "deepSeek", base, []string{"dsh", "--profile", "acp"}, []string{"HOME=" + home}, nil)
	if err != nil {
		t.Fatalf("deepseek PrepareAgent: %v", err)
	}
	if prep.SessionMeta != nil {
		t.Fatalf("deepseek SessionMeta should be nil, got %#v", prep.SessionMeta)
	}
	argv := prep.Argv
	em, _ = envToMap(prep.Env)
	if em["HTTPS_PROXY"] != health.URL || em["BILI_NATIVE_DSH"] != "0" {
		t.Fatalf("unexpected deepseek env: %+v", em)
	}
	if len(argv) != 5 || argv[3] != "--patch" || !isRegularFile(argv[4]) {
		t.Fatalf("expected --patch overlay in deepseek argv, got %v", argv)
	}
	patchBytes, _ := os.ReadFile(argv[4])
	patchStr := string(patchBytes)
	wantMagpie := "baseURL: " + health.URL + "/bili/http://127.0.0.1:3425/v1"
	if !strings.Contains(patchStr, "compaction-basic") || !strings.Contains(patchStr, "auto: false") || !strings.Contains(patchStr, wantMagpie) || strings.Contains(patchStr, "xiaoduo") {
		t.Fatalf("unexpected dsh patch content:\n%s", patchStr)
	}
	if prep.Cleanup == nil {
		t.Fatal("expected cleanup callback for dsh overlay patch")
	}
	prep.Cleanup()
	if isRegularFile(argv[4]) {
		t.Fatal("cleanup did not remove dsh overlay patch")
	}

	// 5. Antigravity
	prep, err = mgr.PrepareAgent(context.Background(), "chan:5", "antigravity", base, []string{"agy", "acp"}, []string{"HOME=" + home}, nil)
	if err != nil {
		t.Fatalf("antigravity PrepareAgent: %v", err)
	}
	if prep.SessionMeta != nil {
		t.Fatalf("antigravity SessionMeta should be nil, got %#v", prep.SessionMeta)
	}
	em, _ = envToMap(prep.Env)
	if want := health.URL + "/bili/" + defaultAntigravityUpstream; em["CLOUD_CODE_URL"] != want {
		t.Fatalf("antigravity CLOUD_CODE_URL = %q, want %q", em["CLOUD_CODE_URL"], want)
	}
	if em["HTTPS_PROXY"] != "" {
		t.Fatalf("antigravity should not set HTTPS_PROXY, got %q", em["HTTPS_PROXY"])
	}

	// 6. OMP
	prep, err = mgr.PrepareAgent(context.Background(), "chan:6", "omp", base, []string{"omp", "acp"}, []string{"HOME=" + home}, nil)
	if err != nil {
		t.Fatalf("omp PrepareAgent: %v", err)
	}
	if prep.SessionMeta != nil {
		t.Fatalf("omp SessionMeta should be nil, got %#v", prep.SessionMeta)
	}
	em, _ = envToMap(prep.Env)
	if em["HTTPS_PROXY"] != health.URL || em["SSL_CERT_FILE"] != combinedCA || em["BILI_NATIVE_OMP"] != "0" || em["BILI_NATIVE_PI"] != "0" {
		t.Fatalf("unexpected omp env: %+v", em)
	}
}

func TestManagerHealthReuseAndRestart(t *testing.T) {
	base := t.TempDir()
	mgr := NewManager(base)
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake node script")
	}
	nodeBin := managedNodePath(mgr.nodeDir(), runtime.GOOS)
	_ = os.MkdirAll(filepath.Dir(nodeBin), 0o755)
	_ = os.WriteFile(nodeBin, []byte("#!/bin/sh\necho v22.14.0\n"), 0o755)
	_ = os.WriteFile(managedNPMPath(mgr.nodeDir(), runtime.GOOS), []byte("#!/bin/sh\nexit 0\n"), 0o755)
	_, entryJS := managedBiliEntry(mgr.npmDir(), runtime.GOOS)
	_ = os.MkdirAll(filepath.Dir(entryJS), 0o755)
	_ = os.WriteFile(entryJS, []byte("// fake\n"), 0o644)

	var healthy atomic.Bool
	healthy.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if healthy.Load() {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	var starts, stops atomic.Int32
	mgr.ensureCAFn = func(context.Context, RuntimeInfo, []string) (string, string, error) {
		p := filepath.Join(base, "ca.pem")
		_ = os.WriteFile(p, []byte("CA"), 0o644)
		return p, p, nil
	}
	mgr.startProxyFn = func(context.Context, RuntimeInfo, []string) (string, int, func(), error) {
		starts.Add(1)
		return srv.URL, 18998, func() { stops.Add(1) }, nil
	}

	if _, err := mgr.EnsureRunning(context.Background(), nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.EnsureRunning(context.Background(), nil, nil); err != nil {
		t.Fatal(err)
	}
	if starts.Load() != 1 {
		t.Fatalf("expected healthy proxy reuse, got %d starts", starts.Load())
	}

	healthy.Store(false)
	// Next call sees unhealthy health endpoint and restarts.
	healthy.Store(true)
	mgr.origin = "http://127.0.0.1:1" // unreachable
	if _, err := mgr.EnsureRunning(context.Background(), nil, nil); err != nil {
		t.Fatal(err)
	}
	if starts.Load() != 2 || stops.Load() != 1 {
		t.Fatalf("expected restart after dead proxy: starts=%d stops=%d", starts.Load(), stops.Load())
	}
	mgr.Close()
	if stops.Load() != 2 {
		t.Fatalf("expected Close to invoke stop, got %d stops", stops.Load())
	}
}

func TestEnsureRunningFailsWhenNotInstalled(t *testing.T) {
	mgr := NewManager(t.TempDir())
	mgr.resolveExecFn = func(string) (string, error) { return "", os.ErrNotExist }
	_, err := mgr.EnsureRunning(context.Background(), nil, nil)
	if !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("expected ErrNotInstalled, got %v", err)
	}
}

func TestStatusAndInstallFlow(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake shell script")
	}
	archive := buildFakeNodeTarGz(t, "v22.14.0")
	mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/gzip")
		_, _ = w.Write(archive)
	}))
	defer mirror.Close()

	base := t.TempDir()
	mgr := NewManager(base)
	mgr.testGOOS = runtime.GOOS
	mgr.testGOARCH = runtime.GOARCH
	mgr.resolveExecFn = func(string) (string, error) { return "", os.ErrNotExist }
	mgr.httpClient = mirror.Client()
	mgr.nodeURLs = []string{mirror.URL + "/node.tar.gz"}
	mgr.installBiliFn = func(_ context.Context, _, _, npmDir string, _ []string) error {
		root, entry := managedBiliEntry(npmDir, runtime.GOOS)
		if err := os.MkdirAll(filepath.Dir(entry), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(root, "package.json"), []byte(`{"version":"0.1.219"}`), 0o644); err != nil {
			return err
		}
		return os.WriteFile(entry, []byte("// fake bili\n"), 0o644)
	}
	mgr.ensureCAFn = func(context.Context, RuntimeInfo, []string) (string, string, error) {
		ca := filepath.Join(base, "ca.pem")
		return ca, ca, os.WriteFile(ca, []byte("CA"), 0o644)
	}

	before := mgr.Status(context.Background())
	if before.Ready || before.NodeInstalled || before.BiliInstalled {
		t.Fatalf("expected not ready before install, got %+v", before)
	}
	after, err := mgr.Install(context.Background(), nil, nil)
	if err != nil {
		t.Fatalf("Install failed: %v", err)
	}
	if !after.Ready || !after.NodeInstalled || !after.BiliInstalled || after.NodeVersion != "v22.14.0" || after.BiliVersion != "0.1.219" {
		t.Fatalf("unexpected status after install: %+v", after)
	}
	check := mgr.Status(context.Background())
	if !check.Ready || check.BiliVersion != "0.1.219" {
		t.Fatalf("unexpected rechecked status: %+v", check)
	}
}

func TestMirrorConfigAndFastestProbe(t *testing.T) {
	if got := NormalizeMirrorConfig(MirrorConfig{Mode: "bad", NPMRegistry: "https://r.example/"}); got.Mode != MirrorAuto || got.NPMRegistry != "https://r.example" {
		t.Fatalf("unexpected normalize: %+v", got)
	}
	cfg := MirrorConfigFromValues(map[string]any{
		"packageMirror": map[string]any{
			"mode":        "custom",
			"npmRegistry": "https://corp.example/npm/",
			"nodeMirror":  "https://corp.example/node/",
		},
	})
	if cfg.Mode != MirrorCustom || cfg.NPMRegistry != "https://corp.example/npm" || cfg.NodeMirror != "https://corp.example/node" {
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

	mgr := NewManager(t.TempDir())
	cnURLs := mgr.nodeDownloadURLsFor(context.Background(), "node.tar.gz", MirrorConfig{Mode: MirrorCN})
	if len(cnURLs) < 2 || !strings.Contains(cnURLs[0], "npmmirror.com") || !strings.Contains(cnURLs[1], "nodejs.org") {
		t.Fatalf("unexpected cn node URLs: %v", cnURLs)
	}
	customURLs := mgr.nodeDownloadURLsFor(context.Background(), "node.tar.gz", cfg)
	if len(customURLs) < 3 || customURLs[0] != "https://corp.example/node/"+DefaultNodeVersion+"/node.tar.gz" {
		t.Fatalf("unexpected custom node URLs: %v", customURLs)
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

func TestClaudeSettingsPrecedenceAndDefaultMITMDomains(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake node script")
	}
	base := t.TempDir()
	home := t.TempDir()
	cwd := t.TempDir()
	mgr := NewManager(base)
	mgr.homeDirFn = func() (string, error) { return home, nil }

	foundDeepSeek := false
	for _, d := range mgr.discoverMITMDomains() {
		if d == "api.deepseek.com" {
			foundDeepSeek = true
			break
		}
	}
	if !foundDeepSeek {
		t.Fatalf("expected api.deepseek.com in default MITM domains, got %v", mgr.discoverMITMDomains())
	}

	nodeBin := managedNodePath(mgr.nodeDir(), runtime.GOOS)
	_ = os.MkdirAll(filepath.Dir(nodeBin), 0o755)
	_ = os.WriteFile(nodeBin, []byte("#!/bin/sh\necho v22.14.0\n"), 0o755)
	_ = os.WriteFile(managedNPMPath(mgr.nodeDir(), runtime.GOOS), []byte("#!/bin/sh\nexit 0\n"), 0o755)
	_, entryJS := managedBiliEntry(mgr.npmDir(), runtime.GOOS)
	_ = os.MkdirAll(filepath.Dir(entryJS), 0o755)
	_ = os.WriteFile(entryJS, []byte("// fake bili\n"), 0o644)

	ca := filepath.Join(base, "ca.pem")
	_ = os.WriteFile(ca, []byte("CA"), 0o644)
	health := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer health.Close()
	mgr.ensureCAFn = func(context.Context, RuntimeInfo, []string) (string, string, error) { return ca, ca, nil }
	mgr.startProxyFn = func(context.Context, RuntimeInfo, []string) (string, int, func(), error) {
		return health.URL, 18997, func() {}, nil
	}

	// User settings, project settings, project local settings, and process env all differ.
	// Precedence: settings.local.json > project settings.json > user settings.json > process env.
	_ = os.MkdirAll(filepath.Join(home, ".claude"), 0o755)
	_ = os.WriteFile(filepath.Join(home, ".claude", "settings.json"), []byte(`{"env":{"ANTHROPIC_BASE_URL":"http://127.0.0.1:3425"}}`), 0o644)
	_ = os.MkdirAll(filepath.Join(cwd, ".claude"), 0o755)
	_ = os.WriteFile(filepath.Join(cwd, ".claude", "settings.json"), []byte(`{"env":{"ANTHROPIC_BASE_URL":"https://project.example"}}`), 0o644)
	_ = os.WriteFile(filepath.Join(cwd, ".claude", "settings.local.json"), []byte(`{"env":{"ANTHROPIC_BASE_URL":"https://local.example"}}`), 0o644)

	prep, err := mgr.PrepareAgent(context.Background(), "chan:prec", "claudeCode", cwd, []string{"npx", "-y", "claude-acp"}, []string{
		"HOME=" + home,
		"ANTHROPIC_BASE_URL=https://proc.example",
	}, nil)
	if err != nil {
		t.Fatalf("PrepareAgent: %v", err)
	}
	want := health.URL + "/bili/https://local.example"
	em, _ := envToMap(prep.Env)
	if em["ANTHROPIC_BASE_URL"] != want {
		t.Fatalf("env ANTHROPIC_BASE_URL = %q, want %q", em["ANTHROPIC_BASE_URL"], want)
	}
	ccEnv := prep.SessionMeta["claudeCode"].(map[string]any)["options"].(map[string]any)["settings"].(map[string]any)["env"].(map[string]string)
	if ccEnv["ANTHROPIC_BASE_URL"] != want {
		t.Fatalf("sessionMeta ANTHROPIC_BASE_URL = %q, want %q", ccEnv["ANTHROPIC_BASE_URL"], want)
	}
}
