package bilicontext

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/launch"
	"gopkg.in/yaml.v3"
)

const (
	defaultAnthropicUpstream   = "https://api.anthropic.com"
	defaultAntigravityUpstream = "https://daily-cloudcode-pa.googleapis.com"
	loopbackNoProxy            = "localhost,127.0.0.1,::1"
)

// PreparedAgent holds the rewritten process arguments, environment, optional
// ACP session _meta overrides, and per-session cleanup callback.
type PreparedAgent struct {
	Argv        []string
	Env         []string
	SessionMeta map[string]any
	Cleanup     func()
	// Direct is true when the built-in engine cannot intercept this agent and
	// the original process configuration is passed through unchanged.
	Direct bool
}

// PrepareAgent ensures Node >= 22, billion-context, and a live managed proxy
// are running, then returns the rewritten argv, environment, optional ACP
// session _meta overrides, and optional per-session cleanup callback for
// agentKind.
func (m *Manager) PrepareAgent(
	ctx context.Context,
	sessionID string,
	agentKind string,
	cwd string,
	argv []string,
	baseEnv []string,
	onProgress ProgressFn,
) (PreparedAgent, error) {
	rt, err := m.EnsureRunning(ctx, baseEnv, onProgress)
	if err != nil {
		return PreparedAgent{}, err
	}
	// Seed from the current process environment when baseEnv is empty (common on
	// remote daemons) so HOME, PATH, USER, and credentials are never wiped.
	env := prependPath(baseEnvOrProcess(baseEnv), filepath.Dir(rt.NodeBin))
	envMap, order := envToMap(env)
	envMap["BILLION_CONTEXT_PROXY"] = rt.Origin
	envMap["BILI_MCP_PROXY"] = rt.Origin

	outArgv := append([]string(nil), argv...)
	var sessionMeta map[string]any
	var cleanup func()

	switch launch.Kind(agentKind) {
	case launch.Claude:
		// Claude Code applies env values from user/project/local settings.json
		// after process env, so resolve the effective upstream in that same
		// precedence order and inject overrides via _meta.claudeCode.options.settings.
		claudeSettings := m.readClaudeSettingsEnv(cwd, strings.TrimSpace(envMap["CLAUDE_CONFIG_DIR"]))
		upstream := strings.TrimSpace(claudeSettings["ANTHROPIC_BASE_URL"])
		if upstream == "" {
			upstream = strings.TrimSpace(envMap["ANTHROPIC_BASE_URL"])
		}
		if upstream == "" {
			upstream = defaultAnthropicUpstream
		}
		envMap["ANTHROPIC_BASE_URL"] = wrapBiliURL(rt.Origin, upstream, "")

		useVertex := strings.TrimSpace(claudeSettings["CLAUDE_CODE_USE_VERTEX"])
		if useVertex == "" {
			useVertex = strings.TrimSpace(envMap["CLAUDE_CODE_USE_VERTEX"])
		}
		if useVertex == "1" || strings.EqualFold(useVertex, "true") {
			vertexUpstream := strings.TrimSpace(claudeSettings["ANTHROPIC_VERTEX_BASE_URL"])
			if vertexUpstream == "" {
				vertexUpstream = strings.TrimSpace(envMap["ANTHROPIC_VERTEX_BASE_URL"])
			}
			if vertexUpstream != "" {
				envMap["ANTHROPIC_VERTEX_BASE_URL"] = wrapBiliURL(rt.Origin, vertexUpstream, "anthropic")
			}
		}

		envMap["DISABLE_AUTO_COMPACT"] = "1"
		envMap["CLAUDE_CODE_GATEWAY_HINT_HEADERS"] = "1"
		envMap["BILI_NATIVE_CLAUDE"] = "0"
		mergeLoopbackNoProxy(envMap)

		claudeEnv := map[string]string{
			"ANTHROPIC_BASE_URL":               envMap["ANTHROPIC_BASE_URL"],
			"DISABLE_AUTO_COMPACT":             "1",
			"CLAUDE_CODE_GATEWAY_HINT_HEADERS": "1",
			"BILI_NATIVE_CLAUDE":               "0",
			"NO_PROXY":                         envMap["NO_PROXY"],
			"no_proxy":                         envMap["no_proxy"],
		}
		if v := envMap["ANTHROPIC_VERTEX_BASE_URL"]; v != "" {
			claudeEnv["ANTHROPIC_VERTEX_BASE_URL"] = v
		}
		sessionMeta = map[string]any{
			"claudeCode": map[string]any{
				"options": map[string]any{
					"settings": map[string]any{
						"env": claudeEnv,
					},
				},
			},
		}

	case launch.Codex:
		applyProxyMITMEnv(envMap, rt)
		mergeLoopbackNoProxy(envMap)

	case launch.OpenCode:
		applyProxyMITMEnv(envMap, rt)
		envMap["BILI_NATIVE_OPENCODE"] = "0"
		mergeLoopbackNoProxy(envMap)
		overlayPath, err := m.writeOpenCodeOverlay(sessionID, rt.Origin)
		if err != nil {
			return PreparedAgent{}, fmt.Errorf("prepare opencode overlay: %w", err)
		}
		envMap["OPENCODE_CONFIG"] = overlayPath
		cleanup = func() { _ = os.Remove(overlayPath) }

	case launch.DeepSeek:
		applyProxyMITMEnv(envMap, rt)
		mergeLoopbackNoProxy(envMap)
		dshHome := m.dshHomeDir(baseEnv)
		profile := dshProfileFromArgv(outArgv)
		nativeJS := filepath.Join(rt.PkgRoot, "dist", "agent", "dsh-native.js")
		gateJS := filepath.Join(rt.PkgRoot, "dist", "agent", "dsh-compaction-gate.js")
		hasNativeFile := rt.PkgRoot != "" && isRegularFile(nativeJS)
		hasGateFile := hasNativeFile && isRegularFile(gateJS)
		patchFiles := collectDSHPatchFiles(dshHome, profile, outArgv)
		mountedNative, mountedGate := dshNativeAlreadyMounted(dshHome, profile, patchFiles)
		nativeActive := hasNativeFile || mountedNative
		if nativeActive {
			// Attach the native dsh plugin to the managed proxy so requests
			// carry x-bili-plugin identity and model max-output headers.
			envMap["BILLION_CONTEXT_ATTACH"] = rt.Origin
			delete(envMap, "BILI_NATIVE_DSH")
			delete(envMap, "BILLION_CONTEXT_PLUGIN")
			delete(envMap, "BILI_PROVIDER_REWRITES")
		} else {
			envMap["BILI_NATIVE_DSH"] = "0"
		}
		patchPath, err := m.writeDSHOverlayPatch(sessionID, rt.Origin, dshOverlayOptions{
			nativeActive:  nativeActive,
			hasNativeFile: hasNativeFile,
			hasGateFile:   hasGateFile,
			mountedNative: mountedNative,
			mountedGate:   mountedGate,
			nativeJS:      nativeJS,
			gateJS:        gateJS,
			patchFiles:    patchFiles,
		})
		if err != nil {
			return PreparedAgent{}, fmt.Errorf("prepare dsh overlay patch: %w", err)
		}
		if !argvHasPatch(outArgv, patchPath) {
			outArgv = append(outArgv, "--patch", patchPath)
		}
		cleanup = func() { _ = os.Remove(patchPath) }

	case launch.Antigravity:
		upstream := strings.TrimSpace(envMap["CLOUD_CODE_URL"])
		if upstream == "" {
			upstream = defaultAntigravityUpstream
		}
		envMap["CLOUD_CODE_URL"] = wrapBiliURL(rt.Origin, upstream, "")
		mergeLoopbackNoProxy(envMap)

	case launch.OMP:
		applyProxyMITMEnv(envMap, rt)
		envMap["BILI_NATIVE_OMP"] = "0"
		envMap["BILI_NATIVE_PI"] = "0"
		mergeLoopbackNoProxy(envMap)

	default:
		applyProxyMITMEnv(envMap, rt)
		mergeLoopbackNoProxy(envMap)
	}

	return PreparedAgent{
		Argv:        outArgv,
		Env:         mapToEnv(envMap, order),
		SessionMeta: sessionMeta,
		Cleanup:     cleanup,
	}, nil
}

func applyProxyMITMEnv(envMap map[string]string, rt RuntimeInfo) {
	envMap["HTTPS_PROXY"] = rt.Origin
	envMap["https_proxy"] = rt.Origin
	envMap["HTTP_PROXY"] = rt.Origin
	envMap["http_proxy"] = rt.Origin
	if rt.CombinedCA != "" {
		envMap["SSL_CERT_FILE"] = rt.CombinedCA
	}
	if rt.RootCA != "" {
		envMap["NODE_EXTRA_CA_CERTS"] = rt.RootCA
	}
}

func mergeLoopbackNoProxy(envMap map[string]string) {
	var parts []string
	seen := map[string]bool{}
	add := func(raw string) {
		for _, h := range strings.Split(raw, ",") {
			h = strings.TrimSpace(h)
			if h == "" {
				continue
			}
			key := strings.ToLower(h)
			if !seen[key] {
				seen[key] = true
				parts = append(parts, h)
			}
		}
	}
	add(envMap["NO_PROXY"])
	add(envMap["no_proxy"])
	add(loopbackNoProxy)
	joined := strings.Join(parts, ",")
	envMap["NO_PROXY"] = joined
	envMap["no_proxy"] = joined
}

func unwrapBiliUpstream(raw string) string {
	s := strings.TrimSpace(raw)
	for {
		idx := strings.Index(s, "/bili/")
		if idx < 0 {
			break
		}
		rest := s[idx+len("/bili/"):]
		// Strip optional /bili/<protocol>/ segment before the real scheme.
		if !strings.HasPrefix(rest, "http://") && !strings.HasPrefix(rest, "https://") {
			if slash := strings.IndexByte(rest, '/'); slash > 0 {
				cand := rest[slash+1:]
				if strings.HasPrefix(cand, "http://") || strings.HasPrefix(cand, "https://") {
					rest = cand
				}
			}
		}
		s = rest
	}
	return s
}

func wrapBiliURL(origin, upstream, protocol string) string {
	clean := unwrapBiliUpstream(upstream)
	base := strings.TrimRight(origin, "/") + "/bili/"
	if protocol != "" {
		base += strings.Trim(protocol, "/") + "/"
	}
	return base + clean
}

func (m *Manager) readClaudeSettingsEnv(cwd, claudeConfigDir string) map[string]string {
	var paths []string
	if claudeConfigDir != "" {
		paths = append(paths, filepath.Join(claudeConfigDir, "settings.json"))
	} else if home := m.userHome(); home != "" {
		paths = append(paths, filepath.Join(home, ".claude", "settings.json"))
	}
	if cwd != "" {
		paths = append(paths,
			filepath.Join(cwd, ".claude", "settings.json"),
			filepath.Join(cwd, ".claude", "settings.local.json"),
		)
	}
	out := map[string]string{}
	for _, p := range paths {
		doc, err := readJSONMap(p)
		if err != nil {
			continue
		}
		envObj, ok := doc["env"].(map[string]any)
		if !ok {
			continue
		}
		for k, v := range envObj {
			if s, ok := v.(string); ok {
				out[k] = s
			}
		}
	}
	return out
}

func sanitizeFileToken(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "session"
	}
	return b.String()
}

func (m *Manager) writeOpenCodeOverlay(sessionID, origin string) (string, error) {
	path, _, err := m.writeOpenCodeOverlayWith(sessionID, func(upstream string) (string, error) {
		return wrapBiliURL(origin, upstream, ""), nil
	}, true)
	return path, err
}

// writeOpenCodeOverlayWith builds an OPENCODE_CONFIG overlay that points
// loopback HTTP providers at the context proxy. When disableCompaction is
// true (legacy billion-context proxy) OpenCode's native auto-compaction is
// also turned off; the built-in engine keeps native compaction as fallback.
func (m *Manager) writeOpenCodeOverlayWith(sessionID string, wrap func(string) (string, error), disableCompaction bool) (string, bool, error) {
	if err := os.MkdirAll(m.overlaysDir(), 0o755); err != nil {
		return "", false, err
	}
	doc := map[string]any{}
	if home := m.userHome(); home != "" {
		for _, cand := range []string{
			filepath.Join(home, ".config", "opencode", "opencode.json"),
			filepath.Join(home, ".config", "opencode", "opencode.jsonc"),
		} {
			if parsed, err := readJSONMap(cand); err == nil && parsed != nil {
				doc = parsed
				break
			}
		}
	}
	if disableCompaction {
		compaction, _ := doc["compaction"].(map[string]any)
		if compaction == nil {
			compaction = map[string]any{}
		}
		compaction["auto"] = false
		doc["compaction"] = compaction
	}

	// Plain HTTP / loopback providers cannot be intercepted via CONNECT cert-MITM.
	rewritten := false
	if providers, ok := doc["provider"].(map[string]any); ok {
		for _, rawProv := range providers {
			prov, ok := rawProv.(map[string]any)
			if !ok {
				continue
			}
			opts, ok := prov["options"].(map[string]any)
			if !ok {
				continue
			}
			baseURL, ok := opts["baseURL"].(string)
			if !ok {
				continue
			}
			clean := unwrapBiliUpstream(baseURL)
			if strings.HasPrefix(strings.ToLower(clean), "http://") {
				wrapped, err := wrap(clean)
				if err != nil {
					return "", false, err
				}
				opts["baseURL"] = wrapped
				rewritten = true
			}
		}
	}

	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return "", false, err
	}
	outPath := filepath.Join(m.overlaysDir(), "opencode-"+sanitizeFileToken(sessionID)+".json")
	if err := os.WriteFile(outPath, data, 0o600); err != nil {
		return "", false, err
	}
	return outPath, rewritten, nil
}

type dshOverlayOptions struct {
	nativeActive  bool
	hasNativeFile bool
	hasGateFile   bool
	mountedNative bool
	mountedGate   bool
	nativeJS      string
	gateJS        string
	patchFiles    []string
}

var dshWebPresetIDs = []string{
	"preset-standard",
	"preset-ptc",
	"preset-minimal",
	"preset-cordis",
}

func (m *Manager) writeDSHOverlayPatch(sessionID, origin string, opts dshOverlayOptions) (string, error) {
	if err := os.MkdirAll(m.overlaysDir(), 0o755); err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("# Managed by CodeBay: configure billion-context for dsh and disable native auto-compaction.\n")

	// Block A: insert native plugin entries only when not already mounted.
	if opts.hasNativeFile && !opts.mountedNative {
		b.WriteString("- insert:\n")
		fmt.Fprintf(&b, "    - id: bili-native\n      name: %s\n", strconv.Quote(fileURLFromPath(opts.nativeJS)))
		if opts.hasGateFile && !opts.mountedGate {
			fmt.Fprintf(&b, "    - id: bili-compaction-gate\n      name: %s\n", strconv.Quote(fileURLFromPath(opts.gateJS)))
		}
	}

	// Block B: always disable host-plane auto-compaction.
	b.WriteString(`- id: compaction-basic
  config:
    auto: false
`)

	// Block C: disable /compact when bili owns the dsh lane (#7154).
	if opts.nativeActive {
		b.WriteString(`- id: command-compact
  disabled: true
`)
	}

	// Block D: gate web presets only when bili-compaction-gate is available (#3354/#3662).
	if opts.hasGateFile || opts.mountedGate {
		for _, presetID := range dshWebPresetIDs {
			fmt.Fprintf(&b, "- id: %s\n  inject: [biliBasicCompactionPolicy]\n", presetID)
		}
	}

	// Block E: keep MALFORMED_RESPONSE retryable without clobbering user configs (#2605).
	if opts.nativeActive {
		for _, id := range []string{"llm-deepseek", "llm-deepseek-account"} {
			if patchFilesTouchID(opts.patchFiles, id) {
				continue
			}
			fmt.Fprintf(&b, `- id: %s
  config:
    retryPolicy:
      mode: normal
      retryableCodes: [EMPTY_RESPONSE, RATE_LIMIT, SERVER, TIMEOUT, TRANSPORT, MALFORMED_RESPONSE]
`, id)
		}
	}

	// Block F: in fallback non-native mode, rewrite loopback HTTP providers by
	// cloning the full llm-pi-ai config node so dsh's whole-config patch
	// semantics do not drop user fields (api, apiKeyEnv, models, etc.).
	if !opts.nativeActive {
		entry, err := buildDSHLoopbackFallbackPatch(opts.patchFiles, func(upstream string) (string, error) {
			return wrapBiliURL(origin, upstream, ""), nil
		})
		if err != nil {
			return "", err
		}
		if entry != nil {
			seq := &yaml.Node{Kind: yaml.SequenceNode, Content: []*yaml.Node{entry}}
			raw, err := yaml.Marshal(seq)
			if err != nil {
				return "", fmt.Errorf("marshal dsh llm-pi-ai overlay: %w", err)
			}
			b.Write(raw)
		}
	}

	patchPath := filepath.Join(m.overlaysDir(), "dsh-"+sanitizeFileToken(sessionID)+".patch.yml")
	if err := os.WriteFile(patchPath, []byte(b.String()), 0o600); err != nil {
		return "", err
	}
	return patchPath, nil
}

func dshProfileFromArgv(argv []string) string {
	for i := 0; i < len(argv); i++ {
		arg := argv[i]
		if arg == "--profile" && i+1 < len(argv) {
			if p := strings.TrimSpace(argv[i+1]); p != "" {
				return p
			}
		} else if strings.HasPrefix(arg, "--profile=") {
			if p := strings.TrimSpace(strings.TrimPrefix(arg, "--profile=")); p != "" {
				return p
			}
		}
	}
	return "acp"
}

func collectDSHPatchFiles(dshHome, profile string, argv []string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		clean := filepath.Clean(p)
		if seen[clean] {
			return
		}
		seen[clean] = true
		out = append(out, p)
	}
	if dshHome != "" && profile != "" {
		add(filepath.Join(dshHome, "profiles", profile, "cordis.patch.yml"))
	}
	for i := 0; i < len(argv); i++ {
		arg := argv[i]
		if arg == "--patch" && i+1 < len(argv) {
			add(argv[i+1])
		} else if strings.HasPrefix(arg, "--patch=") {
			add(strings.TrimPrefix(arg, "--patch="))
		}
	}
	return out
}

func dshNativeAlreadyMounted(dshHome, profile string, patchFiles []string) (mountedNative, mountedGate bool) {
	if dshHome != "" && profile != "" {
		pkgPath := filepath.Join(dshHome, "profiles", profile, "package.json")
		if data, err := os.ReadFile(pkgPath); err == nil {
			var manifest struct {
				DSH struct {
					Profile struct {
						Bundles []string `json:"bundles"`
					} `json:"profile"`
				} `json:"dsh"`
			}
			if json.Unmarshal(data, &manifest) == nil {
				for _, b := range manifest.DSH.Profile.Bundles {
					if b == DefaultBiliPackage {
						mountedNative = true
						mountedGate = true
						break
					}
				}
			}
		}
	}
	if mountedNative && mountedGate {
		return true, true
	}
	for _, f := range patchFiles {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		if patchDataTouchesID(data, "bili-native") {
			mountedNative = true
		}
		if patchDataTouchesID(data, "bili-compaction-gate") {
			mountedGate = true
		}
	}
	return mountedNative, mountedGate
}

func patchFilesTouchID(patchFiles []string, targetID string) bool {
	for _, f := range patchFiles {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		if patchDataTouchesID(data, targetID) {
			return true
		}
	}
	return false
}

func patchDataTouchesID(data []byte, targetID string) bool {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err == nil {
		if seq := yamlRootSequence(&doc); seq != nil {
			return yamlSequenceHasID(seq, targetID)
		}
	}
	return patchLinesTouchID(string(data), targetID)
}

func yamlSequenceHasID(seq *yaml.Node, targetID string) bool {
	for _, entry := range seq.Content {
		if entry == nil || entry.Kind != yaml.MappingNode {
			continue
		}
		if yamlString(mappingValue(entry, "id")) == targetID {
			return true
		}
		if ins := mappingValue(entry, "insert"); ins != nil && ins.Kind == yaml.SequenceNode {
			if yamlSequenceHasID(ins, targetID) {
				return true
			}
		}
	}
	return false
}

func patchLinesTouchID(text, targetID string) bool {
	for _, rawLine := range strings.Split(text, "\n") {
		line := strings.TrimSpace(stripYAMLLineComment(rawLine))
		line = strings.TrimSpace(strings.TrimPrefix(line, "-"))
		if !strings.HasPrefix(line, "id:") {
			continue
		}
		val := strings.TrimSpace(strings.TrimPrefix(line, "id:"))
		val = strings.Trim(val, `"'`)
		if val == targetID {
			return true
		}
	}
	return false
}

func stripYAMLLineComment(s string) string {
	inSingle, inDouble := false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\'' && !inDouble {
			inSingle = !inSingle
		} else if c == '"' && !inSingle {
			inDouble = !inDouble
		} else if c == '#' && !inSingle && !inDouble {
			return s[:i]
		}
	}
	return s
}

func buildDSHLoopbackFallbackPatch(patchFiles []string, wrap func(string) (string, error)) (*yaml.Node, error) {
	var lastEntry *yaml.Node
	for _, f := range patchFiles {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var doc yaml.Node
		if err := yaml.Unmarshal(data, &doc); err != nil {
			continue
		}
		seq := yamlRootSequence(&doc)
		if seq == nil {
			continue
		}
		for _, entry := range seq.Content {
			if entry == nil || entry.Kind != yaml.MappingNode {
				continue
			}
			if yamlString(mappingValue(entry, "id")) == "llm-pi-ai" {
				lastEntry = entry
			}
		}
	}
	if lastEntry == nil {
		return nil, nil
	}
	cfg := mappingValue(lastEntry, "config")
	if cfg == nil || cfg.Kind != yaml.MappingNode {
		return nil, nil
	}
	clonedCfg := cloneYAMLNode(cfg)
	provs := mappingValue(clonedCfg, "providers")
	if provs == nil || provs.Kind != yaml.MappingNode {
		return nil, nil
	}
	rewritten := false
	for i := 0; i+1 < len(provs.Content); i += 2 {
		provNode := provs.Content[i+1]
		if provNode == nil || provNode.Kind != yaml.MappingNode {
			continue
		}
		baseNode := mappingValue(provNode, "baseURL")
		if baseNode == nil || baseNode.Kind != yaml.ScalarNode {
			continue
		}
		clean := unwrapBiliUpstream(strings.TrimSpace(baseNode.Value))
		if isLoopbackHTTPURL(clean) {
			baseNode.Tag = "!!str"
			baseNode.Style = 0
			wrapped, err := wrap(clean)
			if err != nil {
				return nil, err
			}
			baseNode.Value = wrapped
			rewritten = true
		}
	}
	if !rewritten {
		return nil, nil
	}
	out := &yaml.Node{Kind: yaml.MappingNode}
	out.Content = append(out.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "id"},
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "llm-pi-ai"},
	)
	if nameNode := mappingValue(lastEntry, "name"); nameNode != nil {
		out.Content = append(out.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "name"},
			cloneYAMLNode(nameNode),
		)
	}
	out.Content = append(out.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "config"},
		clonedCfg,
	)
	return out, nil
}

func yamlRootSequence(doc *yaml.Node) *yaml.Node {
	if doc == nil {
		return nil
	}
	if doc.Kind == yaml.DocumentNode {
		if len(doc.Content) == 0 {
			return nil
		}
		doc = doc.Content[0]
	}
	if doc.Kind == yaml.SequenceNode {
		return doc
	}
	return nil
}

func mappingValue(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func yamlString(n *yaml.Node) string {
	if n == nil || n.Kind != yaml.ScalarNode {
		return ""
	}
	return strings.TrimSpace(n.Value)
}

func yamlPositiveInt(n *yaml.Node) int {
	if n == nil || n.Kind != yaml.ScalarNode {
		return 0
	}
	if n.Tag == "!!js" {
		return 0
	}
	v, err := strconv.Atoi(strings.TrimSpace(n.Value))
	if err != nil || v <= 0 {
		return 0
	}
	return v
}

func cloneYAMLNode(n *yaml.Node) *yaml.Node {
	if n == nil {
		return nil
	}
	cp := *n
	if len(n.Content) > 0 {
		cp.Content = make([]*yaml.Node, len(n.Content))
		for i, c := range n.Content {
			cp.Content[i] = cloneYAMLNode(c)
		}
	}
	return &cp
}

func isLoopbackHTTPURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "http") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "127.0.0.1" || host == "localhost" || host == "::1"
}

func argvHasPatch(argv []string, target string) bool {
	for i := 0; i+1 < len(argv); i++ {
		if argv[i] == "--patch" && argv[i+1] == target {
			return true
		}
	}
	return false
}

// stripJSONC removes // and /* */ comments and trailing commas outside JSON strings.
func stripJSONC(src []byte) []byte {
	var out []byte
	inStr := false
	esc := false
	for i := 0; i < len(src); i++ {
		c := src[i]
		if inStr {
			out = append(out, c)
			if esc {
				esc = false
			} else if c == '\\' {
				esc = true
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		if c == '"' {
			inStr = true
			out = append(out, c)
			continue
		}
		if c == '/' && i+1 < len(src) && src[i+1] == '/' {
			i += 2
			for i < len(src) && src[i] != '\n' {
				i++
			}
			if i < len(src) {
				out = append(out, src[i])
			}
			continue
		}
		if c == '/' && i+1 < len(src) && src[i+1] == '*' {
			i += 2
			for i+1 < len(src) && !(src[i] == '*' && src[i+1] == '/') {
				i++
			}
			i++
			continue
		}
		out = append(out, c)
	}
	// Strip trailing commas before } or ].
	cleaned := make([]byte, 0, len(out))
	inStr, esc = false, false
	for i := 0; i < len(out); i++ {
		c := out[i]
		if inStr {
			cleaned = append(cleaned, c)
			if esc {
				esc = false
			} else if c == '\\' {
				esc = true
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		if c == '"' {
			inStr = true
			cleaned = append(cleaned, c)
			continue
		}
		if c == ',' {
			j := i + 1
			for j < len(out) && (out[j] == ' ' || out[j] == '\t' || out[j] == '\r' || out[j] == '\n') {
				j++
			}
			if j < len(out) && (out[j] == '}' || out[j] == ']') {
				continue
			}
		}
		cleaned = append(cleaned, c)
	}
	return cleaned
}
