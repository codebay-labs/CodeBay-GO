package launch

import (
	"path/filepath"
	"strings"
	"unicode"
)

// Tokens a user-defined agent's arguments may interpolate. The spelling is part
// of the settings file contract, so all three clients must agree on it.
const (
	TokenID          = "{id}"
	TokenPrompt      = "{prompt}"
	TokenProject     = "{project}"
	TokenProjectName = "{project-name}"
	TokenProjectSlug = "{project-slug}"
	TokenHome        = "{home}"
)

var tokens = []string{TokenID, TokenPrompt, TokenProject, TokenProjectName, TokenProjectSlug, TokenHome}

// expand replaces the tokens it holds and leaves every other brace alone: an
// argument may contain literal text that looks like one.
func expand(values map[string]string, text string) string {
	var pairs []string
	for _, token := range tokens {
		if value, ok := values[token]; ok {
			pairs = append(pairs, token, value)
		}
	}
	if len(pairs) == 0 {
		return text
	}
	return strings.NewReplacer(pairs...).Replace(text)
}

func expandArguments(values map[string]string, args []string) []string {
	out := make([]string, len(args))
	for i, arg := range args {
		out[i] = expand(values, arg)
	}
	return out
}

// launchValues are the tokens for one launch; {id} is added only when resuming.
func launchValues(project Project, machine Machine, prompt string) map[string]string {
	return map[string]string{
		TokenPrompt:      prompt,
		TokenProject:     project.Path,
		TokenProjectName: project.Name,
		TokenProjectSlug: projectSlug(project.Path),
		TokenHome:        machine.normalized().Home,
	}
}

// projectSlug flattens a path the way the CLIs name a per-project directory:
// every non-alphanumeric character becomes a dash.
func projectSlug(path string) string {
	if path == "" {
		return ""
	}
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			return r
		}
		return '-'
	}, filepath.Clean(path))
}

// namesPrompt reports whether the template interpolates the prompt itself, where
// appending it again would send it twice.
func namesPrompt(args []string) bool {
	for _, arg := range args {
		if strings.Contains(arg, TokenPrompt) {
			return true
		}
	}
	return false
}
