package contextlaunch

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/launch"
	"gopkg.in/yaml.v3"
)

// PrepareInstructions runs on the executor after any provider overlay. Only
// the child sees the extra flags or configuration directory.
func PrepareInstructions(ctx context.Context, agent launch.Kind, cwd string, argv, env []string, text string) (PreparedAgent, error) {
	base := PreparedAgent{Argv: argv, Env: env, Direct: true}
	if text == "" || len(argv) == 0 || (agent != launch.DeepSeek && agent != launch.OpenCode && agent != launch.OMP) {
		return base, nil
	}
	probe := func(args ...string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, argv[0], args...)
		cmd.Env = baseEnvOrProcess(env)
		cmd.Dir = cwd
		cmd.WaitDelay = time.Second
		return cmd.Output()
	}
	out := PreparedAgent{Argv: append([]string(nil), argv...), Env: env}
	if agent == launch.OMP {
		help, err := probe("--help")
		if err != nil || !bytes.Contains(help, []byte("--append-system-prompt")) {
			return base, errors.New("OMP append flag unavailable")
		}
		return ompInstructions(cwd, out, text)
	}
	dir, err := os.MkdirTemp("", "codebay-instructions-*")
	if err != nil {
		return base, err
	}
	out.Cleanup = func() { _ = os.RemoveAll(dir) }
	if agent == launch.DeepSeek {
		var raw, patch []byte
		raw, err = probe(append(out.Argv[1:], "--dump-config")...)
		if err == nil {
			patch, err = instructionPatch(raw, text)
		}
		path := filepath.Join(dir, "instructions.yml")
		if err == nil {
			err = os.WriteFile(path, patch, 0600)
		}
		out.Argv = append(out.Argv, "--patch", path)
	} else {
		var version []byte
		version, err = probe("--version")
		if err == nil {
			v, _ := launch.ParseVersion(string(version))
			if !strings.HasPrefix(v, "v2.") {
				err = errors.New("unknown OpenCode config layout")
			}
		}
		if err == nil {
			out.Env, err = openCodeInstructions(dir, cwd, env, text)
		}
	}
	if err != nil {
		out.Cleanup()
		return base, err
	}
	return out, nil
}

// OMP accepts one append argument. Keep an existing prompt file off the
// command line by composing a private copy when the user supplied a path.
func ompInstructions(cwd string, out PreparedAgent, text string) (PreparedAgent, error) {
	const flag = "--append-system-prompt"
	index := -1
	prefix := ""
	for i := 1; i < len(out.Argv); i++ {
		arg := out.Argv[i]
		if arg != flag && !strings.HasPrefix(arg, flag+"=") {
			continue
		}
		if index >= 0 {
			return out, errors.New("ambiguous OMP append arguments")
		}
		if arg == flag {
			i++
			if i >= len(out.Argv) || strings.HasPrefix(out.Argv[i], "--") {
				return out, errors.New("missing OMP append argument")
			}
		} else {
			prefix = flag + "="
		}
		index = i
	}
	if index < 0 {
		out.Argv = append(out.Argv, flag+"="+text)
		return out, nil
	}
	user := strings.TrimPrefix(out.Argv[index], prefix)
	if user != "" && !strings.Contains(user, "\n") {
		path := user
		if !filepath.IsAbs(path) {
			path = filepath.Join(cwd, path)
		}
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			data, err := os.ReadFile(path)
			if err != nil {
				return out, err
			}
			dir, err := os.MkdirTemp("", "codebay-instructions-*")
			if err != nil {
				return out, err
			}
			out.Cleanup = func() { _ = os.RemoveAll(dir) }
			merged := filepath.Join(dir, "append.md")
			if err := os.WriteFile(merged, append(data, "\n\n"+text...), 0600); err != nil {
				out.Cleanup()
				return out, err
			}
			out.Argv[index] = prefix + merged
			return out, nil
		} else if err != nil && !os.IsNotExist(err) {
			return out, err
		}
	}
	out.Argv[index] = prefix + user + "\n\n" + text
	return out, nil
}

// DSH patches replace the whole config. Copy just the effective prompt
// entry, never the provider credentials elsewhere in the profile dump.
func instructionPatch(raw []byte, text string) ([]byte, error) {
	var doc yaml.Node
	if yaml.Unmarshal(raw, &doc) != nil || yamlRootSequence(&doc) == nil {
		return nil, errors.New("invalid DSH profile")
	}
	for _, entry := range yamlRootSequence(&doc).Content {
		if yamlString(mappingValue(entry, "id")) != "system-prompt" || yamlString(mappingValue(entry, "name")) != "@deepseek-ai/dsh-system-prompt" {
			continue
		}
		cfg := mappingValue(entry, "config")
		if cfg == nil || cfg.Kind != yaml.MappingNode {
			break
		}
		suffix := mappingValue(cfg, "personaSuffix")
		if suffix == nil {
			suffix = &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str"}
			cfg.Content = append(cfg.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "personaSuffix"}, suffix)
		}
		if suffix.Kind != yaml.ScalarNode || suffix.Tag != "!!str" {
			break
		}
		if suffix.Value != "" {
			suffix.Value += "\n\n"
		}
		suffix.Value += text
		return yaml.Marshal([]map[string]any{{"id": "system-prompt", "config": cfg}})
	}
	return nil, errors.New("unsupported DSH prompt configuration")
}

// OpenCode 2 reads global AGENTS.md from its config directory. Leave the
// real directory untouched and link through unrelated settings and plugins.
func openCodeInstructions(dir, cwd string, env []string, text string) ([]string, error) {
	values, order := envToMap(baseEnvOrProcess(env))
	source := values["OPENCODE_CONFIG_DIR"]
	if source == "" {
		root := values["XDG_CONFIG_HOME"]
		if root == "" {
			home := values["HOME"]
			if home == "" {
				var err error
				home, err = os.UserHomeDir()
				if err != nil {
					return nil, err
				}
			}
			root = filepath.Join(home, ".config")
		}
		source = filepath.Join(root, "opencode")
	}
	if !filepath.IsAbs(source) {
		source = filepath.Join(cwd, source)
	}
	entries, err := os.ReadDir(source)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	original, err := os.ReadFile(filepath.Join(source, "AGENTS.md"))
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if len(original) > 0 {
		text = string(original) + "\n\n" + text
	}
	if err = os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte(text), 0600); err != nil {
		return nil, err
	}
	for _, e := range entries {
		if strings.EqualFold(e.Name(), "AGENTS.md") {
			continue
		}
		if err = os.Symlink(filepath.Join(source, e.Name()), filepath.Join(dir, e.Name())); err != nil {
			return nil, fmt.Errorf("link OpenCode config: %w", err)
		}
	}
	values["OPENCODE_CONFIG_DIR"] = dir
	return mapToEnv(values, order), nil
}
