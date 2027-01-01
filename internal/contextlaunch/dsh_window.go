package contextlaunch

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// ReadDSHModelWindow resolves a literal model window on the executing host.
// The provider/model selector and last llm-pi-ai patch must be unambiguous.
// Never borrow a model slug, infer a window from a provider default, read
// credentials, or resolve remote/relative configuration on another machine.
func ReadDSHModelWindow(argv, env []string, model string) (window, maxOutput int) {
	if len(argv) == 0 {
		return 0, 0
	}
	switch strings.ToLower(filepath.Base(argv[0])) {
	case "dsh", "dsh.exe":
	default:
		return 0, 0
	}
	var selector []string
	model = strings.TrimSpace(model)
	var wrapped string
	if json.Unmarshal([]byte(model), &wrapped) == nil {
		model = wrapped
	}
	if json.Unmarshal([]byte(model), &selector) != nil || len(selector) != 2 || selector[0] == "" || selector[1] == "" {
		return 0, 0
	}
	for _, part := range selector {
		if strings.TrimSpace(part) != part || strings.ContainsAny(part, "\r\n\x00") {
			return 0, 0
		}
	}
	envMap, _ := envToMap(baseEnvOrProcess(env))
	home := strings.TrimSpace(envMap["DSH_HOME"])
	if home == "" {
		base := strings.TrimSpace(envMap["HOME"])
		if base == "" {
			base = strings.TrimSpace(envMap["USERPROFILE"])
		}
		if !filepath.IsAbs(base) {
			return 0, 0
		}
		home = filepath.Join(base, ".dsh")
	}
	if !filepath.IsAbs(home) {
		return 0, 0
	}
	profile := "acp"
	seenProfile := false
	var patches []string
	for i := 1; i < len(argv); i++ {
		arg := argv[i]
		var name, value string
		switch {
		case arg == "--profile" || arg == "--patch":
			if i+1 >= len(argv) {
				return 0, 0
			}
			name = arg
			i++
			value = argv[i]
		case strings.HasPrefix(arg, "--profile=") || strings.HasPrefix(arg, "--patch="):
			name, value, _ = strings.Cut(arg, "=")
		default:
			// Unknown launch flags/positionals may override the effective profile.
			return 0, 0
		}
		if value == "" || strings.TrimSpace(value) != value {
			return 0, 0
		}
		if name == "--profile" {
			if seenProfile {
				return 0, 0
			}
			seenProfile = true
			profile = value
			if profile == "." || profile == ".." {
				return 0, 0
			}
			for _, r := range profile {
				if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.') {
					return 0, 0
				}
			}
		} else {
			if !filepath.IsAbs(value) {
				return 0, 0
			}
			patches = append(patches, filepath.Clean(value))
		}
	}
	files := append([]string{filepath.Join(home, "profiles", profile, "cordis.patch.yml")}, patches...)
	var last *yaml.Node
	seen := map[string]bool{}
	for i, path := range files {
		if seen[path] {
			return 0, 0
		}
		seen[path] = true
		data, err := readBudgetFile(path, 2<<20)
		if err != nil {
			if i == 0 && os.IsNotExist(err) {
				continue
			}
			return 0, 0
		}
		var doc, extra yaml.Node
		decoder := yaml.NewDecoder(bytes.NewReader(data))
		if decoder.Decode(&doc) != nil || decoder.Decode(&extra) != io.EOF {
			return 0, 0
		}
		seq := yamlRootSequence(&doc)
		if seq == nil {
			return 0, 0
		}
		var entry *yaml.Node
		for _, item := range seq.Content {
			if item.Kind != yaml.MappingNode {
				return 0, 0
			}
			// Duplicate/aliased ids could hide a later llm-pi-ai override.
			id, ok := dshMappingField(item, "id")
			if !ok {
				return 0, 0
			}
			if id == nil {
				continue
			}
			if id.Kind != yaml.ScalarNode || id.Tag != "!!str" {
				return 0, 0
			}
			if id.Value != "llm-pi-ai" {
				continue
			}
			if entry != nil {
				return 0, 0
			}
			entry = item
		}
		if entry != nil {
			last = entry
		}
	}
	if last == nil {
		return 0, 0
	}
	cfg, ok := dshMappingField(last, "config")
	if !ok {
		return 0, 0
	}
	providers, ok := dshMappingField(cfg, "providers")
	if !ok {
		return 0, 0
	}
	provider, ok := dshMappingField(providers, selector[0])
	if !ok {
		return 0, 0
	}
	models, ok := dshMappingField(provider, "models")
	if !ok || models == nil || models.Kind != yaml.SequenceNode {
		return 0, 0
	}
	var match *yaml.Node
	for _, m := range models.Content {
		id, ok := dshMappingField(m, "id")
		if !ok || id == nil || id.Kind != yaml.ScalarNode || id.Tag != "!!str" {
			return 0, 0
		}
		if id.Value == selector[1] {
			if match != nil {
				return 0, 0
			}
			match = m
		}
	}
	if match == nil {
		return 0, 0
	}
	// A modelOverrides entry can supersede model fields. Do not choose a
	// precedence from an unsupported configuration shape.
	overrides, ok := dshMappingField(provider, "modelOverrides")
	if !ok {
		return 0, 0
	}
	if overrides != nil {
		override, ok := dshMappingField(overrides, selector[1])
		if !ok || override != nil {
			return 0, 0
		}
	}
	wn, ok := dshMappingField(match, "contextWindow")
	if !ok {
		return 0, 0
	}
	window = dshPositiveInt(wn)
	if window == 0 {
		return 0, 0
	}
	out, ok := dshMappingField(match, "maxTokens")
	if !ok {
		return 0, 0
	}
	// DSH uses route.defaultMaxTokens only as a last-resort catalog
	// capability, not as an explicit request cap. Only model.maxTokens
	// is propagated as the configured output cap. Leave the other case
	// unknown so the proxy can read the actual request or reserve safely.
	if out != nil {
		maxOutput = dshPositiveInt(out)
		if maxOutput == 0 || maxOutput >= window {
			return 0, 0
		}
	}
	return window, maxOutput
}

// dshMappingField rejects duplicate keys and merge/alias semantics rather
// than accidentally reading a different effective field than DSH resolves.
func dshMappingField(node *yaml.Node, key string) (*yaml.Node, bool) {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil, false
	}
	var value *yaml.Node
	seen := map[string]bool{}
	for i := 0; i+1 < len(node.Content); i += 2 {
		k := node.Content[i]
		if k.Kind != yaml.ScalarNode || k.Tag != "!!str" || seen[k.Value] {
			return nil, false
		}
		seen[k.Value] = true
		if k.Value == key {
			value = node.Content[i+1]
			if value.Kind == yaml.AliasNode {
				return nil, false
			}
		}
	}
	return value, true
}

func dshPositiveInt(n *yaml.Node) int {
	if n == nil || n.Kind != yaml.ScalarNode || n.Tag != "!!int" {
		return 0
	}
	// DSH's YAML schema expects a positive integer. Restrict to decimal literal
	// syntax, not environment interpolation, floats or quoted numeric strings.
	if n.Value == "" {
		return 0
	}
	for _, r := range n.Value {
		if r < '0' || r > '9' {
			return 0
		}
	}
	v, err := strconv.ParseInt(n.Value, 10, 32)
	if err != nil || v <= 0 || v > maxKnownContextWindow {
		return 0
	}
	return int(v)
}
