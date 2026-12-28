package bilicontext

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"
)

// DefaultMITMDomains are always whitelisted for TLS interception inside the
// managed billion-context proxy. Additional custom HTTPS provider hosts are
// discovered best-effort from the user's local agent configs.
var DefaultMITMDomains = []string{
	"api.anthropic.com",
	"api.deepseek.com",
	"api.openai.com",
	"chatgpt.com",
	"daily-cloudcode-pa.googleapis.com",
}

// DefaultLauncherModelMaxOutputs seeds known max output token ceilings for
// models absent from billion-context's bundled registry so dsh output-budget
// restore works from the very first turn.
var DefaultLauncherModelMaxOutputs = map[string]int{
	"deepseek-flash":    256000,
	"deepseek-v4-flash": 256000,
	"deepseek-v4-pro":   256000,
}

// RuntimeInfo describes a running managed billion-context proxy instance.
type RuntimeInfo struct {
	Origin          string
	Port            int
	NodeBin         string
	NPMBin          string
	PkgRoot         string
	EntryJS         string
	RootCA          string
	CombinedCA      string
	MITMDomains     []string
	ModelMaxOutputs map[string]int
}

// Manager supervises one loopback billion-context proxy daemon per CodeBay
// daemon process and caches its installed Node/bili locations.
type Manager struct {
	baseDir string

	mu              sync.Mutex
	origin          string
	port            int
	cmd             *exec.Cmd
	done            chan struct{}
	nodeBin         string
	npmBin          string
	pkgRoot         string
	entryJS         string
	rootCA          string
	combinedCA      string
	mitmDomains     []string
	modelMaxOutputs map[string]int
	stderr          *ringBuffer

	// Test hooks.
	testGOOS      string
	testGOARCH    string
	resolveExecFn func(name string) (string, error)
	httpClient    *http.Client
	nodeURLs      []string
	installBiliFn func(ctx context.Context, nodeBin, npmBin, npmDir string, baseEnv []string) error
	ensureCAFn    func(ctx context.Context, rt RuntimeInfo, xdgEnv []string) (rootCA, combinedCA string, err error)
	startProxyFn  func(ctx context.Context, rt RuntimeInfo, proxyEnv []string) (origin string, port int, stop func(), err error)
	customStop    func()
	homeDirFn     func() (string, error)
}

// NewManager creates a Manager storing managed Node, npm, XDG state, and
// per-session overlays under baseDir.
func NewManager(baseDir string) *Manager {
	return &Manager{baseDir: baseDir}
}

func (m *Manager) xdgConfigHome() string { return filepath.Join(m.baseDir, "xdg", "config") }
func (m *Manager) xdgDataHome() string   { return filepath.Join(m.baseDir, "xdg", "data") }
func (m *Manager) xdgStateHome() string  { return filepath.Join(m.baseDir, "xdg", "state") }
func (m *Manager) xdgCacheHome() string  { return filepath.Join(m.baseDir, "xdg", "cache") }
func (m *Manager) overlaysDir() string   { return filepath.Join(m.baseDir, "overlays") }

func (m *Manager) xdgEnvOverrides() map[string]string {
	return map[string]string{
		"XDG_CONFIG_HOME": m.xdgConfigHome(),
		"XDG_DATA_HOME":   m.xdgDataHome(),
		"XDG_STATE_HOME":  m.xdgStateHome(),
		"XDG_CACHE_HOME":  m.xdgCacheHome(),
		"ACP_AUTO_UPDATE": "0",
	}
}

func (m *Manager) userHome() string {
	if m.homeDirFn != nil {
		if h, err := m.homeDirFn(); err == nil {
			return h
		}
		return ""
	}
	h, _ := os.UserHomeDir()
	return h
}

// directLoopbackClient never routes 127.0.0.1 health checks through a user HTTP proxy.
func directLoopbackClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy: nil,
		},
	}
}

func probeHealth(ctx context.Context, origin string) bool {
	if origin == "" {
		return false
	}
	hctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(hctx, http.MethodGet, strings.TrimRight(origin, "/")+"/__bili/health", nil)
	if err != nil {
		return false
	}
	resp, err := directLoopbackClient(1500 * time.Millisecond).Do(req)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

// EnsureRunning guarantees Node >= 22, billion-context, CA files, and a live
// loopback proxy instance are ready, reusing an already healthy proxy.
func (m *Manager) EnsureRunning(ctx context.Context, extraEnv []string, onProgress ProgressFn) (RuntimeInfo, error) {
	m.mu.Lock()
	cached := RuntimeInfo{
		Origin:          m.origin,
		Port:            m.port,
		NodeBin:         m.nodeBin,
		NPMBin:          m.npmBin,
		PkgRoot:         m.pkgRoot,
		EntryJS:         m.entryJS,
		RootCA:          m.rootCA,
		CombinedCA:      m.combinedCA,
		MITMDomains:     append([]string(nil), m.mitmDomains...),
		ModelMaxOutputs: cloneIntMap(m.modelMaxOutputs),
	}
	m.mu.Unlock()

	if cached.Origin != "" && probeHealth(ctx, cached.Origin) &&
		cached.NodeBin != "" && cached.EntryJS != "" &&
		(cached.RootCA == "" || isRegularFile(cached.RootCA) || m.ensureCAFn != nil) {
		return cached, nil
	}

	nodeRT, hasNode := m.findNode(ctx)
	pkgRoot, entryJS, hasBili := m.findBili()
	if !hasNode || !hasBili {
		return RuntimeInfo{}, fmt.Errorf("%w (node_ok=%v bili_ok=%v)", ErrNotInstalled, hasNode, hasBili)
	}
	nodeBin, npmBin := nodeRT.nodeBin, nodeRT.npmBin

	m.mu.Lock()
	defer m.mu.Unlock()

	// Re-check health under mutex in case another goroutine started the proxy.
	if m.origin != "" && probeHealth(ctx, m.origin) && m.rootCA != "" {
		return RuntimeInfo{
			Origin:          m.origin,
			Port:            m.port,
			NodeBin:         m.nodeBin,
			NPMBin:          m.npmBin,
			PkgRoot:         m.pkgRoot,
			EntryJS:         m.entryJS,
			RootCA:          m.rootCA,
			CombinedCA:      m.combinedCA,
			MITMDomains:     append([]string(nil), m.mitmDomains...),
			ModelMaxOutputs: cloneIntMap(m.modelMaxOutputs),
		}, nil
	}

	// Clean up any dead previous process before starting a fresh one.
	m.stopLocked()

	for _, dir := range []string{m.xdgConfigHome(), m.xdgDataHome(), m.xdgStateHome(), m.xdgCacheHome(), m.overlaysDir()} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return RuntimeInfo{}, fmt.Errorf("create bili dir %s: %w", dir, err)
		}
	}
	if err := m.ensureConfigFile(); err != nil {
		return RuntimeInfo{}, err
	}

	domains := m.discoverMITMDomainsWithEnv(extraEnv)
	modelMaxOutputs := m.discoverLauncherModelMaxOutputs(extraEnv)
	xdgMap := m.xdgEnvOverrides()
	xdgMap["BILI_MITM_DOMAINS"] = strings.Join(domains, ",")
	// The bundled registry does not recognize agy's internal model aliases.
	// The proxy otherwise falls back to 200k and clamps output prematurely.
	windows := map[string]int{"gemini-pro-orchestrator-neon": 1048576, "gemini-flash-worker-agy": 1048576}
	mergeLauncherLimits(windows, baseEnvOrProcess(extraEnv), "BILI_LAUNCHER_MODEL_WINDOWS")
	if raw, err := json.Marshal(windows); err == nil {
		xdgMap["BILI_LAUNCHER_MODEL_WINDOWS"] = string(raw)
	}
	if len(modelMaxOutputs) > 0 {
		if raw, err := json.Marshal(modelMaxOutputs); err == nil {
			xdgMap["BILI_LAUNCHER_MODEL_MAX_OUTPUTS"] = string(raw)
		}
	}
	proxyEnv := prependPath(mergeEnv(baseEnvOrProcess(extraEnv), xdgMap), filepath.Dir(nodeBin))

	rt := RuntimeInfo{
		NodeBin:         nodeBin,
		NPMBin:          npmBin,
		PkgRoot:         pkgRoot,
		EntryJS:         entryJS,
		MITMDomains:     domains,
		ModelMaxOutputs: cloneIntMap(modelMaxOutputs),
	}

	if m.ensureCAFn != nil {
		rootCA, combinedCA, err := m.ensureCAFn(ctx, rt, proxyEnv)
		if err != nil {
			return RuntimeInfo{}, err
		}
		rt.RootCA, rt.CombinedCA = rootCA, combinedCA
	} else {
		rootCA, combinedCA, err := m.ensureCA(ctx, rt, proxyEnv, onProgress)
		if err != nil {
			return RuntimeInfo{}, err
		}
		rt.RootCA, rt.CombinedCA = rootCA, combinedCA
	}

	if m.startProxyFn != nil {
		origin, port, stop, err := m.startProxyFn(ctx, rt, proxyEnv)
		if err != nil {
			return RuntimeInfo{}, err
		}
		rt.Origin, rt.Port = origin, port
		m.customStop = stop
	} else {
		report(onProgress, "starting billion-context proxy...")
		origin, port, cmd, done, rb, err := m.spawnProxy(ctx, rt, proxyEnv)
		if err != nil {
			return RuntimeInfo{}, err
		}
		rt.Origin, rt.Port = origin, port
		m.cmd, m.done, m.stderr = cmd, done, rb
		if root, combined := m.findCABundlePaths(); root != "" {
			rt.RootCA, rt.CombinedCA = root, combined
		}
		report(onProgress, "billion-context proxy ready at %s", origin)
	}

	m.origin = rt.Origin
	m.port = rt.Port
	m.nodeBin = rt.NodeBin
	m.npmBin = rt.NPMBin
	m.pkgRoot = rt.PkgRoot
	m.entryJS = rt.EntryJS
	m.rootCA = rt.RootCA
	m.combinedCA = rt.CombinedCA
	m.mitmDomains = append([]string(nil), rt.MITMDomains...)
	m.modelMaxOutputs = cloneIntMap(rt.ModelMaxOutputs)
	return rt, nil
}

func (m *Manager) ensureConfigFile() error {
	cfgDir := filepath.Join(m.xdgConfigHome(), "billion-context")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		return err
	}
	cfgPath := filepath.Join(cfgDir, "billion-context.json")
	if isRegularFile(cfgPath) {
		return nil
	}
	data := []byte("{\n  \"autoUpdate\": false\n}\n")
	return os.WriteFile(cfgPath, data, 0o644)
}

func fileURLFromPath(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = p
	}
	slash := filepath.ToSlash(abs)
	if !strings.HasPrefix(slash, "/") {
		slash = "/" + slash
	}
	u := url.URL{Scheme: "file", Path: slash}
	return u.String()
}

func (m *Manager) findCABundlePaths() (rootCA, combinedCA string) {
	// billion-context puts CA files under $XDG_DATA_HOME/billion-context/ca/
	// (or billion-context-<channel>/ca/ for non-main builds). Probe both.
	candidates := []string{filepath.Join(m.xdgDataHome(), "billion-context", "ca")}
	if entries, err := os.ReadDir(m.xdgDataHome()); err == nil {
		for _, e := range entries {
			if e.IsDir() && strings.HasPrefix(e.Name(), "billion-context") {
				cand := filepath.Join(m.xdgDataHome(), e.Name(), "ca")
				if cand != candidates[0] {
					candidates = append(candidates, cand)
				}
			}
		}
	}
	for _, dir := range candidates {
		root := filepath.Join(dir, "root-ca.pem")
		combined := filepath.Join(dir, "combined-ca.pem")
		if isRegularFile(root) {
			if isRegularFile(combined) {
				return root, combined
			}
			return root, root
		}
	}
	return "", ""
}

func (m *Manager) ensureCA(ctx context.Context, rt RuntimeInfo, env []string, onProgress ProgressFn) (rootCA, combinedCA string, err error) {
	if root, combined := m.findCABundlePaths(); root != "" {
		return root, combined, nil
	}
	caJS := filepath.Join(rt.PkgRoot, "dist", "ca.js")
	if isRegularFile(caJS) {
		report(onProgress, "initializing billion-context MITM CA...")
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		script := "import(process.argv[1]).then(m => { if (typeof m.ensureRootCA === 'function') return m.ensureRootCA(); throw new Error('ensureRootCA export not found'); })"
		cmd := exec.CommandContext(cctx, rt.NodeBin, "-e", script, fileURLFromPath(caJS))
		cmd.Env = env
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		if runErr := cmd.Run(); runErr != nil {
			// Do not fail hard yet — fall back to letting `bili start` generate the CA on startup.
			report(onProgress, "CA pre-init skipped: %v (%s)", runErr, strings.TrimSpace(out.String()))
		}
	}
	root, combined := m.findCABundlePaths()
	if root == "" {
		// Return expected paths; spawnProxy will re-check once bili start is healthy.
		dir := filepath.Join(m.xdgDataHome(), "billion-context", "ca")
		return filepath.Join(dir, "root-ca.pem"), filepath.Join(dir, "combined-ca.pem"), nil
	}
	return root, combined, nil
}

func pickFreeLoopbackPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}

func (m *Manager) spawnProxy(ctx context.Context, rt RuntimeInfo, env []string) (string, int, *exec.Cmd, chan struct{}, *ringBuffer, error) {
	port, err := pickFreeLoopbackPort()
	if err != nil {
		return "", 0, nil, nil, nil, fmt.Errorf("allocate loopback port for bili: %w", err)
	}
	origin := fmt.Sprintf("http://127.0.0.1:%d", port)
	rb := newRingBuffer(8192)
	args := append(googleFoldArgs(rt), rt.EntryJS, "start", "--host", "127.0.0.1", "--port", strconv.Itoa(port))
	cmd := exec.Command(rt.NodeBin, args...)
	cmd.Env = env
	cmd.Stdout = rb
	cmd.Stderr = rb
	if err := cmd.Start(); err != nil {
		return "", 0, nil, nil, nil, fmt.Errorf("start bili proxy: %w", err)
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()

	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			_ = cmd.Process.Kill()
			return "", 0, nil, nil, nil, ctx.Err()
		case <-done:
			return "", 0, nil, nil, nil, fmt.Errorf("bili proxy exited early: %s", rb.Tail(600))
		default:
		}
		if probeHealth(ctx, origin) {
			return origin, port, cmd, done, rb, nil
		}
		time.Sleep(150 * time.Millisecond)
	}
	_ = cmd.Process.Kill()
	return "", 0, nil, nil, nil, fmt.Errorf("timed out waiting for bili proxy at %s: %s", origin, rb.Tail(600))
}

func (m *Manager) stopLocked() {
	if m.customStop != nil {
		m.customStop()
		m.customStop = nil
	}
	if m.cmd != nil && m.cmd.Process != nil {
		_ = m.cmd.Process.Kill()
		if m.done != nil {
			select {
			case <-m.done:
			case <-time.After(2 * time.Second):
			}
		}
	}
	m.cmd = nil
	m.done = nil
	m.origin = ""
	m.port = 0
}

// Close stops the managed billion-context proxy process if running.
func (m *Manager) Close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stopLocked()
}

var httpsURLRe = regexp.MustCompile(`https://[A-Za-z0-9._-]+(?::\d+)?`)

func (m *Manager) dshHomeDir(extraEnv []string) string {
	if v, ok := envLookup(extraEnv, "DSH_HOME"); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	if m.homeDirFn == nil {
		if v := strings.TrimSpace(os.Getenv("DSH_HOME")); v != "" {
			return v
		}
	}
	if home := m.userHome(); home != "" {
		return filepath.Join(home, ".dsh")
	}
	return ""
}

func (m *Manager) discoverMITMDomains() []string {
	return m.discoverMITMDomainsWithEnv(nil)
}

func (m *Manager) discoverMITMDomainsWithEnv(extraEnv []string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(host string) {
		host = strings.ToLower(strings.TrimSpace(host))
		if host == "" || host == "localhost" || host == "127.0.0.1" || host == "::1" || seen[host] {
			return
		}
		seen[host] = true
		out = append(out, host)
	}
	for _, d := range DefaultMITMDomains {
		add(d)
	}
	home := m.userHome()
	dshHome := m.dshHomeDir(extraEnv)
	if home == "" && dshHome == "" {
		sort.Strings(out)
		return out
	}

	var configFiles []string
	if home != "" {
		if codexHome := strings.TrimSpace(os.Getenv("CODEX_HOME")); codexHome != "" {
			configFiles = append(configFiles, filepath.Join(codexHome, "config.toml"))
		} else {
			configFiles = append(configFiles, filepath.Join(home, ".codex", "config.toml"))
		}
		configFiles = append(configFiles,
			filepath.Join(home, ".config", "opencode", "opencode.json"),
			filepath.Join(home, ".config", "opencode", "opencode.jsonc"),
			filepath.Join(home, ".omp", "agent", "models.yml"),
			filepath.Join(home, ".omp", "agent", "config.yml"),
		)
	}
	if dshHome != "" {
		configFiles = append(configFiles, filepath.Join(dshHome, "settings.yaml"))
		if entries, err := os.ReadDir(filepath.Join(dshHome, "profiles")); err == nil {
			for _, e := range entries {
				if e.IsDir() {
					configFiles = append(configFiles, filepath.Join(dshHome, "profiles", e.Name(), "cordis.patch.yml"))
				}
			}
		}
	}

	for _, f := range configFiles {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		for _, match := range httpsURLRe.FindAllString(string(data), -1) {
			if u, err := url.Parse(unwrapBiliUpstream(match)); err == nil && u.Hostname() != "" {
				add(u.Hostname())
			}
		}
	}
	sort.Strings(out)
	return out
}

func (m *Manager) discoverLauncherModelMaxOutputs(extraEnv []string) map[string]int {
	out := cloneIntMap(DefaultLauncherModelMaxOutputs)
	if out == nil {
		out = map[string]int{}
	}
	if dshHome := m.dshHomeDir(extraEnv); dshHome != "" {
		profilesDir := filepath.Join(dshHome, "profiles")
		if entries, err := os.ReadDir(profilesDir); err == nil {
			var files []string
			for _, e := range entries {
				if e.IsDir() {
					files = append(files, filepath.Join(profilesDir, e.Name(), "cordis.patch.yml"))
				}
			}
			sort.Strings(files)
			for _, f := range files {
				data, err := os.ReadFile(f)
				if err != nil {
					continue
				}
				collectModelMaxOutputsFromYAML(data, out)
			}
		}
	}

	if len(extraEnv) > 0 || m.homeDirFn == nil {
		mergeLauncherLimits(out, baseEnvOrProcess(extraEnv), "BILI_LAUNCHER_MODEL_MAX_OUTPUTS")
	}
	return out
}

func mergeLauncherLimits(out map[string]int, env []string, key string) {
	rawOverride, _ := envLookup(env, key)
	if strings.TrimSpace(rawOverride) != "" {
		var parsed map[string]any
		if err := json.Unmarshal([]byte(rawOverride), &parsed); err == nil {
			for k, v := range parsed {
				modelID := strings.TrimSpace(k)
				if modelID == "" {
					continue
				}
				n, ok := jsonPositiveInt(v)
				if ok {
					out[modelID] = n
				}
			}
		}
	}
}

func collectModelMaxOutputsFromYAML(data []byte, out map[string]int) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return
	}
	seq := yamlRootSequence(&doc)
	if seq == nil {
		return
	}
	for _, entry := range seq.Content {
		if entry == nil || entry.Kind != yaml.MappingNode {
			continue
		}
		id := yamlString(mappingValue(entry, "id"))
		cfg := mappingValue(entry, "config")
		if cfg == nil || cfg.Kind != yaml.MappingNode {
			continue
		}
		switch id {
		case "llm-pi-ai":
			provs := mappingValue(cfg, "providers")
			if provs == nil || provs.Kind != yaml.MappingNode {
				continue
			}
			for i := 0; i+1 < len(provs.Content); i += 2 {
				provNode := provs.Content[i+1]
				if provNode == nil || provNode.Kind != yaml.MappingNode {
					continue
				}
				defaultMax := yamlPositiveInt(mappingValue(provNode, "defaultMaxTokens"))
				models := mappingValue(provNode, "models")
				if models == nil || models.Kind != yaml.SequenceNode {
					continue
				}
				for _, mNode := range models.Content {
					if mNode == nil || mNode.Kind != yaml.MappingNode {
						continue
					}
					modelID := yamlString(mappingValue(mNode, "id"))
					maxOut := yamlPositiveInt(mappingValue(mNode, "maxTokens"))
					if maxOut <= 0 {
						maxOut = defaultMax
					}
					if modelID != "" && maxOut > 0 {
						out[modelID] = maxOut
					}
				}
			}
		case "llm-deepseek", "llm-deepseek-account":
			defaultMax := yamlPositiveInt(mappingValue(cfg, "maxTokens"))
			models := mappingValue(cfg, "models")
			if models != nil && models.Kind == yaml.SequenceNode && len(models.Content) > 0 {
				for _, mNode := range models.Content {
					if mNode == nil || mNode.Kind != yaml.MappingNode {
						continue
					}
					modelID := yamlString(mappingValue(mNode, "id"))
					maxOut := yamlPositiveInt(mappingValue(mNode, "maxTokens"))
					if maxOut <= 0 {
						maxOut = defaultMax
					}
					if modelID != "" && maxOut > 0 {
						out[modelID] = maxOut
					}
				}
			} else if defaultMax > 0 {
				for modelID := range DefaultLauncherModelMaxOutputs {
					out[modelID] = defaultMax
				}
			}
		}
	}
}

func cloneIntMap(src map[string]int) map[string]int {
	if src == nil {
		return nil
	}
	dst := make(map[string]int, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func jsonPositiveInt(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) || n <= 0 || n != math.Trunc(n) {
			return 0, false
		}
		if n > float64(math.MaxInt) {
			return 0, false
		}
		return int(n), true
	case int:
		return n, n > 0
	case string:
		p, err := strconv.Atoi(strings.TrimSpace(n))
		return p, err == nil && p > 0
	default:
		return 0, false
	}
}

func envLookup(env []string, key string) (string, bool) {
	var val string
	found := false
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if ok && k == key {
			val = v
			found = true
		}
	}
	return val, found
}

type ringBuffer struct {
	mu   sync.Mutex
	buf  []byte
	max  int
	full bool
	pos  int
}

func newRingBuffer(maxBytes int) *ringBuffer {
	return &ringBuffer{buf: make([]byte, maxBytes), max: maxBytes}
}

func (r *ringBuffer) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, b := range p {
		r.buf[r.pos] = b
		r.pos++
		if r.pos >= r.max {
			r.pos = 0
			r.full = true
		}
	}
	return len(p), nil
}

func (r *ringBuffer) Tail(limit int) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var data []byte
	if r.full {
		data = append(data, r.buf[r.pos:]...)
		data = append(data, r.buf[:r.pos]...)
	} else {
		data = append(data, r.buf[:r.pos]...)
	}
	s := strings.TrimSpace(string(data))
	if len(s) > limit {
		return s[len(s)-limit:]
	}
	return s
}

func baseEnvOrProcess(base []string) []string {
	if len(base) == 0 {
		return os.Environ()
	}
	return append([]string(nil), base...)
}

func mergeEnv(base []string, overrides map[string]string) []string {
	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if ok && overrides != nil {
			if _, replace := overrides[k]; replace {
				continue
			}
		}
		out = append(out, kv)
	}
	for k, v := range overrides {
		out = append(out, k+"="+v)
	}
	return out
}

func envToMap(env []string) (map[string]string, []string) {
	m := make(map[string]string, len(env))
	order := make([]string, 0, len(env))
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if _, exists := m[k]; !exists {
			order = append(order, k)
		}
		m[k] = v
	}
	return m, order
}

func mapToEnv(m map[string]string, order []string) []string {
	seen := make(map[string]bool, len(m))
	out := make([]string, 0, len(m))
	for _, k := range order {
		if v, ok := m[k]; ok && !seen[k] {
			seen[k] = true
			out = append(out, k+"="+v)
		}
	}
	var extras []string
	for k := range m {
		if !seen[k] {
			extras = append(extras, k)
		}
	}
	sort.Strings(extras)
	for _, k := range extras {
		out = append(out, k+"="+m[k])
	}
	return out
}

func prependPath(env []string, dir string) []string {
	if strings.TrimSpace(dir) == "" {
		return env
	}
	m, order := envToMap(env)
	pathKey := "PATH"
	for k := range m {
		if strings.EqualFold(k, "PATH") {
			pathKey = k
			break
		}
	}
	sep := string(os.PathListSeparator)
	cur := m[pathKey]
	if cur == "" {
		m[pathKey] = dir
	} else {
		parts := strings.Split(cur, sep)
		found := false
		for _, p := range parts {
			if p == dir {
				found = true
				break
			}
		}
		if !found {
			m[pathKey] = dir + sep + cur
		}
	}
	return mapToEnv(m, order)
}

func readJSONMap(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(stripJSONC(data), &out); err != nil {
		return nil, err
	}
	return out, nil
}
