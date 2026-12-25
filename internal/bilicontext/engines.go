package bilicontext

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/launch"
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
		envMap["BILI_NATIVE_DSH"] = "0"
		mergeLoopbackNoProxy(envMap)
		patchPath, err := m.writeDSHOverlayPatch(sessionID, rt.Origin, outArgv, envMap["DSH_HOME"])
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
	if err := os.MkdirAll(m.overlaysDir(), 0o755); err != nil {
		return "", err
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
	// Disable OpenCode's native auto-compaction to prevent double compression.
	compaction, _ := doc["compaction"].(map[string]any)
	if compaction == nil {
		compaction = map[string]any{}
	}
	compaction["auto"] = false
	doc["compaction"] = compaction

	// Plain HTTP / loopback providers cannot be intercepted via CONNECT cert-MITM.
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
				opts["baseURL"] = wrapBiliURL(origin, clean, "")
			}
		}
	}

	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return "", err
	}
	outPath := filepath.Join(m.overlaysDir(), "opencode-"+sanitizeFileToken(sessionID)+".json")
	if err := os.WriteFile(outPath, data, 0o600); err != nil {
		return "", err
	}
	return outPath, nil
}

func (m *Manager) writeDSHOverlayPatch(sessionID, origin string, argv []string, dshHomeEnv string) (string, error) {
	if err := os.MkdirAll(m.overlaysDir(), 0o755); err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString(`# Managed by CodeBay: disable dsh native auto-compaction and route loopback HTTP providers via billion-context.
- id: compaction-basic
  name: "@deepseek-ai/dsh-compaction-basic"
  config:
    auto: false
`)

	var patchFiles []string
	dshHome := strings.TrimSpace(dshHomeEnv)
	if dshHome == "" {
		if home := m.userHome(); home != "" {
			dshHome = filepath.Join(home, ".dsh")
		}
	}
	if dshHome != "" {
		patchFiles = append(patchFiles, filepath.Join(dshHome, "profiles", "acp", "cordis.patch.yml"))
	}
	for i := 0; i+1 < len(argv); i++ {
		if argv[i] == "--patch" && strings.TrimSpace(argv[i+1]) != "" {
			patchFiles = append(patchFiles, argv[i+1])
		}
	}

	rewrites := map[string]string{}
	for _, f := range patchFiles {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		for provName, rawURL := range extractDSHLoopbackProviders(string(data)) {
			rewrites[provName] = wrapBiliURL(origin, rawURL, "")
		}
	}
	if len(rewrites) > 0 {
		names := make([]string, 0, len(rewrites))
		for k := range rewrites {
			names = append(names, k)
		}
		sort.Strings(names)
		b.WriteString("- id: llm-pi-ai\n  config:\n    providers:\n")
		for _, name := range names {
			fmt.Fprintf(&b, "      %s:\n        baseURL: %s\n", name, rewrites[name])
		}
	}

	patchPath := filepath.Join(m.overlaysDir(), "dsh-"+sanitizeFileToken(sessionID)+".patch.yml")
	if err := os.WriteFile(patchPath, []byte(b.String()), 0o600); err != nil {
		return "", err
	}
	return patchPath, nil
}

// extractDSHLoopbackProviders scans a cordis patch YAML for llm-pi-ai provider
// entries whose baseURL uses plain HTTP on a loopback host (bypassed by dsh's
// fetch proxy stack).
func extractDSHLoopbackProviders(yamlText string) map[string]string {
	out := map[string]string{}
	inLLM := false
	inProviders := false
	providersIndent := -1
	currentProv := ""
	currentProvIndent := -1

	stripComment := func(s string) string {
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

	for _, rawLine := range strings.Split(yamlText, "\n") {
		noComment := stripComment(rawLine)
		trimmed := strings.TrimSpace(noComment)
		if trimmed == "" {
			continue
		}
		indent := len(noComment) - len(strings.TrimLeft(noComment, " \t"))
		if strings.HasPrefix(trimmed, "- id:") {
			id := strings.TrimSpace(strings.TrimPrefix(trimmed, "- id:"))
			id = strings.Trim(id, `"'`)
			inLLM = id == "llm-pi-ai"
			inProviders = false
			providersIndent = -1
			currentProv = ""
			currentProvIndent = -1
			continue
		}
		if !inLLM {
			continue
		}
		if trimmed == "providers:" {
			inProviders = true
			providersIndent = indent
			currentProv = ""
			currentProvIndent = -1
			continue
		}
		if !inProviders {
			continue
		}
		if indent <= providersIndent {
			inProviders = false
			currentProv = ""
			currentProvIndent = -1
			continue
		}
		if currentProv == "" || indent <= currentProvIndent {
			if strings.HasSuffix(trimmed, ":") && !strings.HasPrefix(trimmed, "-") {
				key := strings.TrimSpace(strings.TrimSuffix(trimmed, ":"))
				key = strings.Trim(key, `"'`)
				if key != "" {
					currentProv = key
					currentProvIndent = indent
				}
			}
			continue
		}
		if strings.HasPrefix(trimmed, "baseURL:") && indent > currentProvIndent {
			val := strings.TrimSpace(strings.TrimPrefix(trimmed, "baseURL:"))
			val = strings.Trim(val, `"'`)
			clean := unwrapBiliUpstream(val)
			if isLoopbackHTTPURL(clean) {
				out[currentProv] = clean
			}
		}
	}
	return out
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
