package contextlaunch

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/launch"
	"gopkg.in/yaml.v3"
)

// BuiltinTarget describes one live built-in context engine route. BindURL
// registers the upstream/protocol on the route and returns the loopback base
// URL the agent must call instead of the real upstream. MITM fields are used
// only when the engine provides a CONNECT proxy with its own CA.
type BuiltinTarget struct {
	BindURL     func(upstream, protocol string) (string, error)
	MITM        bool
	ProxyOrigin string
	RootCA      string
	CombinedCA  string
}

// PrepareBuiltinAgent rewrites an agent launch to use the in-daemon context
// engine. It preserves the
// Claude settings precedence and loopback NO_PROXY rules, and keeps each
// agent's native compaction as a fallback. When the agent cannot be routed
// through the engine (for example an HTTPS-only client without a MITM-capable
// engine), Direct is true and the original argv/env are returned unchanged.
func PrepareBuiltinAgent(
	baseDir string,
	sessionID string,
	agentKind string,
	cwd string,
	argv []string,
	baseEnv []string,
	target BuiltinTarget,
) (PreparedAgent, error) {
	m := &launchConfig{baseDir: baseDir}
	env := baseEnvOrProcess(baseEnv)
	envMap, order := envToMap(env)
	if home := strings.TrimSpace(envMap["HOME"]); home != "" {
		m.home = home
	} else if profile := strings.TrimSpace(envMap["USERPROFILE"]); profile != "" {
		m.home = profile
	}
	outArgv := append([]string(nil), argv...)
	direct := func() (PreparedAgent, error) {
		return PreparedAgent{Argv: outArgv, Env: baseEnv, Direct: true}, nil
	}
	wrap := func(upstream, protocol string) (string, error) {
		if target.BindURL == nil {
			return "", fmt.Errorf("context engine route is not bound")
		}
		return target.BindURL(strings.TrimSpace(upstream), protocol)
	}
	applyMITM := func() {
		if !target.MITM || target.ProxyOrigin == "" {
			return
		}
		envMap["HTTPS_PROXY"] = target.ProxyOrigin
		envMap["https_proxy"] = target.ProxyOrigin
		envMap["HTTP_PROXY"] = target.ProxyOrigin
		envMap["http_proxy"] = target.ProxyOrigin
		if target.CombinedCA != "" {
			envMap["SSL_CERT_FILE"] = target.CombinedCA
		}
		if target.RootCA != "" {
			envMap["NODE_EXTRA_CA_CERTS"] = target.RootCA
		}
		mergeLoopbackNoProxy(envMap)
	}
	var sessionMeta map[string]any
	var cleanup func()
	envChanged := false

	switch launch.Kind(agentKind) {
	case launch.Claude:
		claudeSettings := m.readClaudeSettingsEnv(cwd, strings.TrimSpace(envMap["CLAUDE_CONFIG_DIR"]))
		upstream := strings.TrimSpace(claudeSettings["ANTHROPIC_BASE_URL"])
		if upstream == "" {
			upstream = strings.TrimSpace(envMap["ANTHROPIC_BASE_URL"])
		}
		if upstream == "" {
			upstream = defaultAnthropicUpstream
		}
		wrapped, err := wrap(upstream, "anthropic")
		if err != nil {
			return PreparedAgent{}, fmt.Errorf("bind anthropic upstream: %w", err)
		}
		envMap["ANTHROPIC_BASE_URL"] = wrapped

		useVertex := strings.TrimSpace(claudeSettings["CLAUDE_CODE_USE_VERTEX"])
		if useVertex == "" {
			useVertex = strings.TrimSpace(envMap["CLAUDE_CODE_USE_VERTEX"])
		}
		var vertexWrapped string
		if useVertex == "1" || strings.EqualFold(useVertex, "true") {
			vertexUpstream := strings.TrimSpace(claudeSettings["ANTHROPIC_VERTEX_BASE_URL"])
			if vertexUpstream == "" {
				vertexUpstream = strings.TrimSpace(envMap["ANTHROPIC_VERTEX_BASE_URL"])
			}
			if vertexUpstream != "" {
				vertexWrapped, err = wrap(vertexUpstream, "anthropic")
				if err != nil {
					return PreparedAgent{}, fmt.Errorf("bind anthropic vertex upstream: %w", err)
				}
				envMap["ANTHROPIC_VERTEX_BASE_URL"] = vertexWrapped
			}
		}
		// Keep native compaction enabled as a fallback.
		mergeLoopbackNoProxy(envMap)
		envChanged = true

		claudeEnv := map[string]string{
			"ANTHROPIC_BASE_URL": wrapped,
			"NO_PROXY":           envMap["NO_PROXY"],
			"no_proxy":           envMap["no_proxy"],
		}
		if vertexWrapped != "" {
			claudeEnv["ANTHROPIC_VERTEX_BASE_URL"] = vertexWrapped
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
		if wrapped, err := wrapCodexLoopbackProvider(cwd, outArgv, env, envMap, wrap); err != nil {
			return PreparedAgent{}, err
		} else if wrapped {
			// A direct loopback binding needs no global CONNECT interception.
			// Keep the original proxy policy for unrelated control requests.
			mergeLoopbackNoProxy(envMap)
			envChanged = true
			break
		}
		if !target.MITM || target.ProxyOrigin == "" {
			return direct()
		}
		// Keep the subscription/provider configuration intact. Register only
		// an explicitly known external HTTPS authority on this route.
		if upstream := CodexModelUpstream(cwd, outArgv, env); upstream != "" {
			if _, err := wrap(upstream, "openai"); err != nil {
				return PreparedAgent{}, fmt.Errorf("bind codex upstream: %w", err)
			}
		}
		applyMITM()
		envChanged = true

	case launch.OpenCode:
		overlayPath, rewritten, err := m.writeOpenCodeOverlayWith(sessionID, func(upstream string) (string, error) {
			return wrap(upstream, "")
		})
		if err != nil {
			return PreparedAgent{}, fmt.Errorf("prepare opencode overlay: %w", err)
		}
		if target.MITM && target.ProxyOrigin != "" {
			applyMITM()
			envChanged = true
		}
		if rewritten || (target.MITM && target.ProxyOrigin != "") {
			if rewritten {
				envMap["OPENCODE_CONFIG"] = overlayPath
				cleanup = func() { _ = os.Remove(overlayPath) }
			} else {
				_ = os.Remove(overlayPath)
			}
			envChanged = true
		} else {
			_ = os.Remove(overlayPath)
			return direct()
		}

	case launch.DeepSeek:
		dshHome := m.dshHomeDir(env)
		profile := dshProfileFromArgv(outArgv)
		patchFiles := collectDSHPatchFiles(dshHome, profile, outArgv)
		entry, err := buildDSHLoopbackFallbackPatch(patchFiles, func(upstream string) (string, error) {
			return wrap(upstream, "")
		})
		if err != nil {
			return PreparedAgent{}, fmt.Errorf("prepare dsh overlay patch: %w", err)
		}
		rewritten := entry != nil
		if rewritten {
			patchPath, err := m.writeDSHBuiltinPatch(sessionID, entry)
			if err != nil {
				return PreparedAgent{}, fmt.Errorf("prepare dsh overlay patch: %w", err)
			}
			if !argvHasPatch(outArgv, patchPath) {
				outArgv = append(outArgv, "--patch", patchPath)
			}
			cleanup = func() { _ = os.Remove(patchPath) }
		}
		if target.MITM && target.ProxyOrigin != "" {
			applyMITM()
			envChanged = true
		}
		if !rewritten && !(target.MITM && target.ProxyOrigin != "") {
			return direct()
		}

	case launch.Antigravity:
		upstream := strings.TrimSpace(envMap["CLOUD_CODE_URL"])
		if upstream == "" {
			upstream = defaultAntigravityUpstream
		}
		wrapped, err := wrap(upstream, "google")
		if err != nil {
			return PreparedAgent{}, fmt.Errorf("bind antigravity upstream: %w", err)
		}
		envMap["CLOUD_CODE_URL"] = wrapped
		// Magpie configures the separate Gemini API base, not CLOUD_CODE_URL.
		// AGY also exposes a custom gateway with a configurable wire protocol.
		// Bind only explicitly configured bases; keep the native cloud route
		// and credentials unchanged.
		for _, spec := range []struct{ key, protocol string }{
			{"GOOGLE_GEMINI_BASE_URL", "google"},
			{"AGY_LLM_GATEWAY_URL", "auto"},
		} {
			if explicit := strings.TrimSpace(envMap[spec.key]); explicit != "" {
				bound, err := wrap(explicit, spec.protocol)
				if err != nil {
					return PreparedAgent{}, fmt.Errorf("bind antigravity %s: %w", spec.key, err)
				}
				envMap[spec.key] = bound
			}
		}
		mergeLoopbackNoProxy(envMap)
		envChanged = true

	case launch.OMP:
		if target.MITM && target.ProxyOrigin != "" {
			applyMITM()
			envChanged = true
		} else {
			return direct()
		}
	default:
		return direct()
	}

	var outEnv []string
	if envChanged {
		outEnv = mapToEnv(envMap, order)
	} else {
		outEnv = baseEnv
	}
	return PreparedAgent{
		Argv:        outArgv,
		Env:         outEnv,
		SessionMeta: sessionMeta,
		Cleanup:     cleanup,
	}, nil
}

func (m *launchConfig) writeDSHBuiltinPatch(sessionID string, entry *yaml.Node) (string, error) {
	if err := os.MkdirAll(m.overlaysDir(), 0o755); err != nil {
		return "", err
	}
	if entry == nil {
		return "", fmt.Errorf("empty dsh patch entry")
	}
	raw, err := yaml.Marshal(&yaml.Node{Kind: yaml.SequenceNode, Content: []*yaml.Node{entry}})
	if err != nil {
		return "", err
	}
	patchPath := filepath.Join(m.overlaysDir(), "dsh-builtin-"+sanitizeFileToken(sessionID)+".patch.yml")
	if err := os.WriteFile(patchPath, raw, 0o600); err != nil {
		return "", err
	}
	return patchPath, nil
}
