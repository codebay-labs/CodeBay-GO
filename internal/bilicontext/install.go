// Package bilicontext auto-installs Node.js (>= 22) and billion-context (bili)
// into a CodeBay-managed directory, supervises a loopback bili proxy process,
// and prepares per-engine environment/overlay routing for all six ACP agents
// without touching the user's global CLI configurations.
package bilicontext

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/lock"
	"github.com/codebay-labs/codebay-go/internal/proxyconfig"
)

const (
	// MinNodeMajor is the minimum Node.js major version required by billion-context
	// (built-in node:sqlite requires Node >= 22).
	MinNodeMajor = 22

	// DefaultNodeVersion is the standalone Node.js LTS downloaded when the host
	// has no suitable Node runtime.
	DefaultNodeVersion = "v22.14.0"

	// DefaultBiliPackage is the npm package installed into CodeBay's managed prefix.
	DefaultBiliPackage = "billion-context"

	defaultNodePrimaryMirror  = "https://nodejs.org/dist"
	defaultNodeFallbackMirror = "https://npmmirror.com/mirrors/node"

	// MirrorAuto probes official and China mirrors concurrently on install.
	MirrorAuto = "auto"
	// MirrorCN prefers npmmirror for both Node.js and npm.
	MirrorCN = "cn"
	// MirrorOfficial prefers nodejs.org and registry.npmjs.org.
	MirrorOfficial = "official"
	// MirrorCustom prefers the configured custom registry/node mirror.
	MirrorCustom = "custom"

	// DefaultOfficialNPMReg is the official npm registry URL.
	DefaultOfficialNPMReg = "https://registry.npmjs.org"
	// DefaultChinaNPMReg is the China npmmirror registry URL.
	DefaultChinaNPMReg    = "https://registry.npmmirror.com"
	defaultNPMFallbackReg = DefaultChinaNPMReg
)

// MirrorConfig controls which Node.js and npm download sources a machine uses.
type MirrorConfig struct {
	Mode        string `json:"mode,omitempty"`
	NPMRegistry string `json:"npm_registry,omitempty"`
	NodeMirror  string `json:"node_mirror,omitempty"`
}

// InstallOptions configures an explicit machine-level Node/bili installation.
type InstallOptions struct {
	Env    []string     `json:"env,omitempty"`
	Mirror MirrorConfig `json:"mirror,omitempty"`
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
		NodeMirror:  strings.TrimRight(strings.TrimSpace(cfg.NodeMirror), "/"),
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
	nodeMirror, _ := blk["nodeMirror"].(string)
	return NormalizeMirrorConfig(MirrorConfig{
		Mode:        mode,
		NPMRegistry: npmReg,
		NodeMirror:  nodeMirror,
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

func appendUnique(out []string, seen map[string]bool, items ...string) []string {
	for _, s := range items {
		s = strings.TrimRight(strings.TrimSpace(s), "/")
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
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

// ErrNotInstalled is returned when a session requests billion-context on a
// machine where Node.js (>= 22) or billion-context has not been installed yet.
var ErrNotInstalled = errors.New("billion-context is not installed on this machine; install it in Settings -> Agents")

// Status reports the read-only installation and runtime state of Node.js (>= 22)
// and billion-context on this machine.
type Status struct {
	NodeInstalled bool   `json:"node_installed"`
	NodePath      string `json:"node_path,omitempty"`
	NodeVersion   string `json:"node_version,omitempty"`
	BiliInstalled bool   `json:"bili_installed"`
	BiliPath      string `json:"bili_path,omitempty"`
	BiliVersion   string `json:"bili_version,omitempty"`
	Ready         bool   `json:"ready"`
	Running       bool   `json:"running"`
	Origin        string `json:"origin,omitempty"`
}

// ProgressFn receives human-readable status updates during install/startup.
type ProgressFn func(msg string)

func report(fn ProgressFn, format string, args ...any) {
	if fn != nil {
		fn(fmt.Sprintf(format, args...))
	}
}

// nodeRuntime locates a usable Node.js executable and its companion npm CLI.
type nodeRuntime struct {
	nodeBin string
	npmBin  string
	managed bool
}

func (m *Manager) nodeDir() string { return filepath.Join(m.baseDir, "node") }
func (m *Manager) npmDir() string  { return filepath.Join(m.baseDir, "npm") }

func managedNodePath(nodeDir, goos string) string {
	if goos == "windows" {
		return filepath.Join(nodeDir, "node.exe")
	}
	return filepath.Join(nodeDir, "bin", "node")
}

func managedNPMPath(nodeDir, goos string) string {
	if goos == "windows" {
		return filepath.Join(nodeDir, "npm.cmd")
	}
	return filepath.Join(nodeDir, "bin", "npm")
}

func managedBiliEntry(npmDir, goos string) (pkgRoot, entryJS string) {
	if goos == "windows" {
		pkgRoot = filepath.Join(npmDir, "node_modules", DefaultBiliPackage)
	} else {
		pkgRoot = filepath.Join(npmDir, "lib", "node_modules", DefaultBiliPackage)
	}
	return pkgRoot, filepath.Join(pkgRoot, "dist", "index.js")
}

func isRegularFile(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

func parseNodeMajor(out string) (int, bool) {
	s := strings.TrimSpace(out)
	s = strings.TrimPrefix(s, "v")
	if s == "" {
		return 0, false
	}
	majorStr, _, _ := strings.Cut(s, ".")
	major, err := strconv.Atoi(majorStr)
	if err != nil || major <= 0 {
		return 0, false
	}
	return major, true
}

func probeNodeVersion(ctx context.Context, nodeBin string) (string, int, error) {
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(pctx, nodeBin, "-v")
	out, err := cmd.Output()
	if err != nil {
		return "", 0, err
	}
	ver := strings.TrimSpace(string(out))
	major, ok := parseNodeMajor(ver)
	if !ok {
		return "", 0, fmt.Errorf("unrecognized node version output %q", ver)
	}
	return ver, major, nil
}

func probeNodeMajor(ctx context.Context, nodeBin string) (int, error) {
	_, major, err := probeNodeVersion(ctx, nodeBin)
	return major, err
}

func readBiliVersion(pkgRoot string) string {
	data, err := os.ReadFile(filepath.Join(pkgRoot, "package.json"))
	if err != nil {
		return ""
	}
	var pkg struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(data, &pkg) != nil {
		return ""
	}
	return strings.TrimSpace(pkg.Version)
}

// Status performs a read-only check of Node.js (>= 22), billion-context, and
// whether this Manager's loopback proxy is currently healthy.
func (m *Manager) Status(ctx context.Context) Status {
	var st Status
	if rt, ok := m.findNode(ctx); ok {
		st.NodeInstalled = true
		st.NodePath = rt.nodeBin
		if ver, _, err := probeNodeVersion(ctx, rt.nodeBin); err == nil {
			st.NodeVersion = ver
		}
	}
	if pkgRoot, entryJS, ok := m.findBili(); ok {
		st.BiliInstalled = true
		st.BiliPath = entryJS
		st.BiliVersion = readBiliVersion(pkgRoot)
	}
	st.Ready = st.NodeInstalled && st.BiliInstalled
	m.mu.Lock()
	origin := m.origin
	m.mu.Unlock()
	if origin != "" && probeHealth(ctx, origin) {
		st.Running = true
		st.Origin = origin
	}
	return st
}

// Install explicitly installs Node.js (>= 22) if missing, installs
// billion-context into the managed npm prefix, and initializes XDG directories
// and MITM CA files. It is invoked only from machine-level Settings -> Agents.
func (m *Manager) Install(ctx context.Context, extraEnv []string, onProgress ProgressFn) (Status, error) {
	return m.InstallWithOptions(ctx, InstallOptions{Env: extraEnv}, onProgress)
}

// InstallWithOptions runs Install using the specified environment and mirror config.
func (m *Manager) InstallWithOptions(ctx context.Context, opts InstallOptions, onProgress ProgressFn) (Status, error) {
	cfg := NormalizeMirrorConfig(opts.Mirror)
	nodeBin, npmBin, err := m.ensureNodeWithMirror(ctx, cfg, onProgress)
	if err != nil {
		return m.Status(ctx), err
	}
	pkgRoot, entryJS, err := m.ensureBiliWithMirror(ctx, nodeBin, npmBin, opts.Env, cfg, onProgress)
	if err != nil {
		return m.Status(ctx), err
	}
	for _, dir := range []string{m.xdgConfigHome(), m.xdgDataHome(), m.xdgStateHome(), m.xdgCacheHome(), m.overlaysDir()} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return m.Status(ctx), fmt.Errorf("create bili dir %s: %w", dir, err)
		}
	}
	if err := m.ensureConfigFile(); err != nil {
		return m.Status(ctx), err
	}
	domains := m.discoverMITMDomains()
	xdgMap := m.xdgEnvOverrides()
	xdgMap["BILI_MITM_DOMAINS"] = strings.Join(domains, ",")
	proxyEnv := prependPath(mergeEnv(baseEnvOrProcess(opts.Env), xdgMap), filepath.Dir(nodeBin))
	rt := RuntimeInfo{
		NodeBin:     nodeBin,
		NPMBin:      npmBin,
		PkgRoot:     pkgRoot,
		EntryJS:     entryJS,
		MITMDomains: domains,
	}
	if m.ensureCAFn != nil {
		if _, _, err := m.ensureCAFn(ctx, rt, proxyEnv); err != nil {
			return m.Status(ctx), err
		}
	} else {
		if _, _, err := m.ensureCA(ctx, rt, proxyEnv, onProgress); err != nil {
			return m.Status(ctx), err
		}
	}
	return m.Status(ctx), nil
}

func companionNPM(nodeBin, goos string) string {
	dir := filepath.Dir(nodeBin)
	name := "npm"
	if goos == "windows" {
		name = "npm.cmd"
	}
	cand := filepath.Join(dir, name)
	if isRegularFile(cand) {
		return cand
	}
	if resolved, err := (launch.Machine{}).Resolver().Resolve("npm"); err == nil {
		return resolved
	}
	return ""
}

func (m *Manager) resolveExec(name string) (string, error) {
	if m.resolveExecFn != nil {
		return m.resolveExecFn(name)
	}
	return (launch.Machine{}).Resolver().Resolve(name)
}

func (m *Manager) findNode(ctx context.Context) (nodeRuntime, bool) {
	goos := m.goos()
	// 1. Managed standalone Node runtime.
	mNode := managedNodePath(m.nodeDir(), goos)
	if isRegularFile(mNode) {
		if major, err := probeNodeMajor(ctx, mNode); err == nil && major >= MinNodeMajor {
			return nodeRuntime{nodeBin: mNode, npmBin: managedNPMPath(m.nodeDir(), goos), managed: true}, true
		}
	}
	// 2. Host Node runtime >= 22 with usable npm.
	if hostNode, err := m.resolveExec("node"); err == nil {
		if major, err := probeNodeMajor(ctx, hostNode); err == nil && major >= MinNodeMajor {
			if npmBin := companionNPM(hostNode, goos); npmBin != "" {
				return nodeRuntime{nodeBin: hostNode, npmBin: npmBin}, true
			}
		}
	}
	return nodeRuntime{}, false
}

// EnsureNode returns a Node.js >= 22 executable and companion npm path,
// downloading the official Node.js LTS archive into the managed directory if needed.
func (m *Manager) EnsureNode(ctx context.Context, onProgress ProgressFn) (string, string, error) {
	return m.ensureNodeWithMirror(ctx, NormalizeMirrorConfig(MirrorConfig{}), onProgress)
}

func (m *Manager) ensureNodeWithMirror(ctx context.Context, cfg MirrorConfig, onProgress ProgressFn) (string, string, error) {
	if rt, ok := m.findNode(ctx); ok {
		return rt.nodeBin, rt.npmBin, nil
	}
	if err := os.MkdirAll(m.baseDir, 0o755); err != nil {
		return "", "", fmt.Errorf("create managed bili dir: %w", err)
	}
	unlock, err := m.acquireInstallLock()
	if err != nil {
		return "", "", err
	}
	defer unlock()

	// Re-check after acquiring the cross-process lock.
	if rt, ok := m.findNode(ctx); ok {
		return rt.nodeBin, rt.npmBin, nil
	}

	if err := m.installNode(ctx, cfg, onProgress); err != nil {
		return "", "", err
	}
	goos := m.goos()
	nodeBin := managedNodePath(m.nodeDir(), goos)
	npmBin := managedNPMPath(m.nodeDir(), goos)
	if !isRegularFile(nodeBin) {
		return "", "", fmt.Errorf("node binary missing after extraction: %s", nodeBin)
	}
	if major, err := probeNodeMajor(ctx, nodeBin); err != nil || major < MinNodeMajor {
		return "", "", fmt.Errorf("installed node failed version check (need >= %d): %v", MinNodeMajor, err)
	}
	return nodeBin, npmBin, nil
}

func (m *Manager) acquireInstallLock() (func(), error) {
	if err := os.MkdirAll(m.baseDir, 0o755); err != nil {
		return nil, err
	}
	deadline := time.Now().Add(2 * time.Minute)
	for {
		h, err := lock.AcquireNamed(m.baseDir, "install.lock")
		if err == nil {
			return h.Release, nil
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("timed out waiting for billion-context install lock: %w", err)
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func nodeArchiveInfo(goos, goarch, ver string) (filename string, isZip bool, err error) {
	var osPart, archPart, ext string
	switch goos {
	case "darwin":
		osPart, ext = "darwin", ".tar.gz"
	case "linux":
		osPart, ext = "linux", ".tar.gz"
	case "windows":
		osPart, ext, isZip = "win", ".zip", true
	default:
		return "", false, fmt.Errorf("unsupported OS %q for automatic Node.js install", goos)
	}
	switch goarch {
	case "amd64":
		archPart = "x64"
	case "arm64":
		archPart = "arm64"
	default:
		return "", false, fmt.Errorf("unsupported arch %q for automatic Node.js install", goarch)
	}
	return fmt.Sprintf("node-%s-%s-%s%s", ver, osPart, archPart, ext), isZip, nil
}

func (m *Manager) nodeDownloadURLsFor(ctx context.Context, filename string, cfg MirrorConfig) []string {
	if len(m.nodeURLs) > 0 {
		return append([]string(nil), m.nodeURLs...)
	}
	var urls []string
	if custom := strings.TrimSpace(os.Getenv("CODEBAY_NODE_MIRRORS")); custom != "" {
		for _, raw := range strings.Split(custom, ",") {
			if base := strings.TrimRight(strings.TrimSpace(raw), "/"); base != "" {
				urls = append(urls, base+"/"+DefaultNodeVersion+"/"+filename)
			}
		}
	}
	if len(urls) > 0 {
		return urls
	}
	officialURL := defaultNodePrimaryMirror + "/" + DefaultNodeVersion + "/" + filename
	cnURL := defaultNodeFallbackMirror + "/" + DefaultNodeVersion + "/" + filename
	seen := map[string]bool{}
	cfg = NormalizeMirrorConfig(cfg)
	switch cfg.Mode {
	case MirrorCN:
		return appendUnique(urls, seen, cnURL, officialURL)
	case MirrorOfficial:
		return appendUnique(urls, seen, officialURL, cnURL)
	case MirrorCustom:
		if isHTTPURL(cfg.NodeMirror) {
			urls = appendUnique(urls, seen, cfg.NodeMirror+"/"+DefaultNodeVersion+"/"+filename)
		}
		return appendUnique(urls, seen, cnURL, officialURL)
	default:
		// Auto mode: race HEAD probes so blocked origins never burn minutes timing out.
		probeOfficial := defaultNodePrimaryMirror + "/" + DefaultNodeVersion + "/SHASUMS256.txt"
		probeCN := defaultNodeFallbackMirror + "/" + DefaultNodeVersion + "/SHASUMS256.txt"
		if pickFastestMirror(ctx, m.downloadClient(), probeOfficial, probeCN) == 1 {
			return appendUnique(urls, seen, cnURL, officialURL)
		}
		return appendUnique(urls, seen, officialURL, cnURL)
	}
}

func (m *Manager) npmRegistriesFor(ctx context.Context, cfg MirrorConfig) []string {
	seen := map[string]bool{}
	var regs []string
	cfg = NormalizeMirrorConfig(cfg)
	switch cfg.Mode {
	case MirrorCN:
		return appendUnique(regs, seen, DefaultChinaNPMReg, DefaultOfficialNPMReg)
	case MirrorOfficial:
		return appendUnique(regs, seen, DefaultOfficialNPMReg, DefaultChinaNPMReg)
	case MirrorCustom:
		if isHTTPURL(cfg.NPMRegistry) {
			regs = appendUnique(regs, seen, cfg.NPMRegistry)
		}
		return appendUnique(regs, seen, DefaultChinaNPMReg, DefaultOfficialNPMReg)
	default:
		if pickFastestMirror(ctx, m.downloadClient(),
			DefaultOfficialNPMReg+"/"+DefaultBiliPackage,
			DefaultChinaNPMReg+"/"+DefaultBiliPackage,
		) == 1 {
			return appendUnique(regs, seen, DefaultChinaNPMReg, DefaultOfficialNPMReg)
		}
		return appendUnique(regs, seen, DefaultOfficialNPMReg, DefaultChinaNPMReg)
	}
}

func (m *Manager) downloadClient() *http.Client {
	if m.httpClient != nil {
		return m.httpClient
	}
	return &http.Client{Transport: proxyconfig.Transport()}
}

func (m *Manager) installNode(ctx context.Context, cfg MirrorConfig, onProgress ProgressFn) error {
	goos, goarch := m.goos(), m.goarch()
	filename, isZip, err := nodeArchiveInfo(goos, goarch, DefaultNodeVersion)
	if err != nil {
		return err
	}
	urls := m.nodeDownloadURLsFor(ctx, filename, cfg)
	tmpArchive := filepath.Join(m.baseDir, "download-"+randHex(6)+"-"+filename)
	defer os.Remove(tmpArchive)

	var lastErr error
	downloaded := false
	for i, u := range urls {
		if i == 0 {
			report(onProgress, "downloading Node.js %s (%s/%s)...", DefaultNodeVersion, goos, goarch)
		} else {
			report(onProgress, "retrying Node.js %s download from mirror...", DefaultNodeVersion)
		}
		if err := m.downloadFile(ctx, u, tmpArchive); err != nil {
			lastErr = fmt.Errorf("%s: %w", u, err)
			continue
		}
		downloaded = true
		break
	}
	if !downloaded {
		return fmt.Errorf("failed to download Node.js %s: %w", DefaultNodeVersion, lastErr)
	}

	tmpDir := filepath.Join(m.baseDir, "node.tmp-"+randHex(6))
	defer os.RemoveAll(tmpDir)
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		return err
	}

	report(onProgress, "extracting Node.js %s...", DefaultNodeVersion)
	if isZip {
		err = extractZipStripTop(tmpArchive, tmpDir)
	} else {
		err = extractTarGzStripTop(tmpArchive, tmpDir)
	}
	if err != nil {
		return fmt.Errorf("extract Node.js archive: %w", err)
	}

	target := m.nodeDir()
	_ = os.RemoveAll(target)
	if err := os.Rename(tmpDir, target); err != nil {
		return fmt.Errorf("activate Node.js runtime: %w", err)
	}
	report(onProgress, "Node.js %s installed at %s", DefaultNodeVersion, target)
	return nil
}

func (m *Manager) downloadFile(ctx context.Context, rawURL, dst string) error {
	dctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(dctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	resp, err := m.downloadClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(f, resp.Body)
	closeErr := f.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

func stripTopSegment(name string) (string, bool) {
	cleaned := filepath.ToSlash(strings.TrimPrefix(name, "./"))
	cleaned = strings.TrimPrefix(cleaned, "/")
	if cleaned == "" {
		return "", false
	}
	_, rest, ok := strings.Cut(cleaned, "/")
	if !ok || rest == "" {
		return "", false
	}
	rel := filepath.Clean(filepath.FromSlash(rest))
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
		return "", false
	}
	return rel, true
}

func safeJoin(root, rel string) (string, error) {
	dst := filepath.Join(root, rel)
	cleanRoot := filepath.Clean(root) + string(os.PathSeparator)
	if !strings.HasPrefix(filepath.Clean(dst)+string(os.PathSeparator), cleanRoot) && filepath.Clean(dst) != filepath.Clean(root) {
		return "", fmt.Errorf("archive entry escapes destination: %q", rel)
	}
	return dst, nil
}

func extractTarGzStripTop(archivePath, dstDir string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		rel, ok := stripTopSegment(hdr.Name)
		if !ok {
			continue
		}
		target, err := safeJoin(dstDir, rel)
		if err != nil {
			return err
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, os.FileMode(hdr.Mode).Perm()|0o755); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			_ = os.Remove(target)
			mode := os.FileMode(hdr.Mode).Perm()
			if mode == 0 {
				mode = 0o644
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(out, tr)
			closeErr := out.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
		case tar.TypeSymlink:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			// Reject absolute symlink targets pointing outside the extracted tree.
			if filepath.IsAbs(hdr.Linkname) {
				continue
			}
			resolved := filepath.Clean(filepath.Join(filepath.Dir(target), hdr.Linkname))
			cleanRoot := filepath.Clean(dstDir) + string(os.PathSeparator)
			if !strings.HasPrefix(resolved+string(os.PathSeparator), cleanRoot) && resolved != filepath.Clean(dstDir) {
				continue
			}
			_ = os.Remove(target)
			if err := os.Symlink(hdr.Linkname, target); err != nil {
				return err
			}
		}
	}
}

func extractZipStripTop(archivePath, dstDir string) error {
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return err
	}
	defer zr.Close()
	for _, entry := range zr.File {
		rel, ok := stripTopSegment(entry.Name)
		if !ok {
			continue
		}
		target, err := safeJoin(dstDir, rel)
		if err != nil {
			return err
		}
		if entry.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		rc, err := entry.Open()
		if err != nil {
			return err
		}
		mode := entry.Mode().Perm()
		if mode == 0 {
			mode = 0o644
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
		if err != nil {
			_ = rc.Close()
			return err
		}
		_, copyErr := io.Copy(out, rc)
		_ = rc.Close()
		closeErr := out.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}

func (m *Manager) findBili() (pkgRoot, entryJS string, ok bool) {
	goos := m.goos()
	// 1. Managed npm prefix.
	mRoot, mEntry := managedBiliEntry(m.npmDir(), goos)
	if isRegularFile(mEntry) {
		return mRoot, mEntry, true
	}
	// 2. Existing global bili executable.
	var candidates []string
	if resolved, err := m.resolveExec("bili"); err == nil {
		candidates = append(candidates, resolved)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates, filepath.Join(home, ".local", "bin", "bili"))
		if goos == "windows" {
			candidates = append(candidates, filepath.Join(home, "AppData", "Roaming", "npm", "bili.cmd"))
		}
	}
	for _, cand := range candidates {
		if !isRegularFile(cand) {
			continue
		}
		realPath, err := filepath.EvalSymlinks(cand)
		if err != nil {
			realPath = cand
		}
		// dist/index.js -> package root is parent of dist/
		dir := filepath.Dir(realPath)
		if filepath.Base(dir) == "dist" && filepath.Base(realPath) == "index.js" {
			root := filepath.Dir(dir)
			if isRegularFile(filepath.Join(root, "dist", "index.js")) {
				return root, filepath.Join(root, "dist", "index.js"), true
			}
		}
		// Windows npm shim sits alongside node_modules/billion-context/dist/index.js
		shimRoot := filepath.Join(dir, "node_modules", DefaultBiliPackage)
		if isRegularFile(filepath.Join(shimRoot, "dist", "index.js")) {
			return shimRoot, filepath.Join(shimRoot, "dist", "index.js"), true
		}
	}
	return "", "", false
}

// EnsureBili returns the package root and dist/index.js entry of billion-context,
// installing it via npm into the managed prefix when not already present.
func (m *Manager) EnsureBili(ctx context.Context, nodeBin, npmBin string, baseEnv []string, onProgress ProgressFn) (string, string, error) {
	return m.ensureBiliWithMirror(ctx, nodeBin, npmBin, baseEnv, NormalizeMirrorConfig(MirrorConfig{}), onProgress)
}

func (m *Manager) ensureBiliWithMirror(ctx context.Context, nodeBin, npmBin string, baseEnv []string, cfg MirrorConfig, onProgress ProgressFn) (string, string, error) {
	if root, entry, ok := m.findBili(); ok {
		return root, entry, nil
	}
	if err := os.MkdirAll(m.npmDir(), 0o755); err != nil {
		return "", "", fmt.Errorf("create managed npm prefix: %w", err)
	}
	unlock, err := m.acquireInstallLock()
	if err != nil {
		return "", "", err
	}
	defer unlock()

	if root, entry, ok := m.findBili(); ok {
		return root, entry, nil
	}

	if m.installBiliFn != nil {
		if err := m.installBiliFn(ctx, nodeBin, npmBin, m.npmDir(), baseEnv); err != nil {
			return "", "", err
		}
	} else {
		if err := m.runNPMInstallBili(ctx, nodeBin, npmBin, baseEnv, cfg, onProgress); err != nil {
			return "", "", err
		}
	}

	root, entry := managedBiliEntry(m.npmDir(), m.goos())
	if !isRegularFile(entry) {
		return "", "", fmt.Errorf("billion-context entry missing after install: %s", entry)
	}
	report(onProgress, "billion-context installed at %s", root)
	return root, entry, nil
}

func (m *Manager) runNPMInstallBili(ctx context.Context, nodeBin, npmBin string, baseEnv []string, cfg MirrorConfig, onProgress ProgressFn) error {
	if npmBin == "" {
		return errors.New("npm executable not found alongside node")
	}
	base := prependPath(mergeEnv(baseEnvOrProcess(baseEnv), nil), filepath.Dir(nodeBin))
	prefixArg := "--prefix=" + m.npmDir()
	registries := m.npmRegistriesFor(ctx, cfg)

	var lastErr error
	for i, reg := range registries {
		if i == 0 {
			report(onProgress, "installing %s from %s...", DefaultBiliPackage, reg)
		} else {
			report(onProgress, "retrying %s install from %s...", DefaultBiliPackage, reg)
		}
		args := []string{
			"install", "-g", DefaultBiliPackage, prefixArg,
			"--no-audit", "--no-fund",
			"--fetch-timeout=20000", "--fetch-retries=1",
			"--registry=" + reg,
		}
		ictx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		cmd := exec.CommandContext(ictx, npmBin, args...)
		cmd.Env = mergeEnv(base, map[string]string{"npm_config_registry": reg})
		var buf bytes.Buffer
		cmd.Stdout = &buf
		cmd.Stderr = &buf
		err := cmd.Run()
		cancel()
		if err == nil {
			return nil
		}
		tail := strings.TrimSpace(buf.String())
		if len(tail) > 400 {
			tail = tail[len(tail)-400:]
		}
		lastErr = fmt.Errorf("npm %v: %w (%s)", args, err, tail)
	}
	return fmt.Errorf("failed to install %s: %w", DefaultBiliPackage, lastErr)
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (m *Manager) goos() string {
	if m.testGOOS != "" {
		return m.testGOOS
	}
	return runtime.GOOS
}

func (m *Manager) goarch() string {
	if m.testGOARCH != "" {
		return m.testGOARCH
	}
	return runtime.GOARCH
}
