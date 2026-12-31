package contextlaunch

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"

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

func (m *launchConfig) readClaudeSettingsEnv(cwd, claudeConfigDir string) map[string]string {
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

func (m *launchConfig) writeOpenCodeOverlayWith(sessionID string, wrap func(string) (string, error)) (string, bool, error) {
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
			clean := strings.TrimSpace(baseURL)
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
		clean := strings.TrimSpace(baseNode.Value)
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
