// Package policy holds a channel's hard prohibitions: what a member must never
// do on one machine, why, and who to hand the work to instead.
//
// It is deliberately separate from capability probing. A probe answers "can this
// machine build?" — and a shared VM often *can*, which is exactly why a rule is
// needed: the answer we want is "not allowed", not "unable". Prohibitions are
// written by a person, enforced in the daemon that would run the command, and
// cannot be overridden by a member's persona, memory or model judgement.
package policy

import (
	"encoding/json"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// Capability is a coarse class of work a rule can forbid. The classes are broad
// on purpose: an agent can spell one command a hundred ways (`go build`, `make`,
// a script that calls either), so a narrow command list would be a sieve.
type Capability string

const (
	// CapBuild covers compiling, building and running tests.
	CapBuild Capability = "build"
	// CapInstall covers installing dependencies or a toolchain. Agents denied a
	// build often try to install one first, so this is its own class.
	CapInstall Capability = "install"
	// CapWrite covers creating, editing, moving or deleting files.
	CapWrite Capability = "write"
	// CapExec forbids running any command at all: a read-only member.
	CapExec Capability = "exec"
)

// Capabilities lists the classes in the order the UI offers them.
var Capabilities = []Capability{CapBuild, CapInstall, CapWrite, CapExec}

// Label names a capability for a person.
func (c Capability) Label() string {
	switch c {
	case CapBuild:
		return "编译 / 构建 / 跑测试"
	case CapInstall:
		return "安装依赖或工具链"
	case CapWrite:
		return "修改 / 写入 / 删除文件"
	case CapExec:
		return "执行任何命令"
	}
	return string(c)
}

// Valid reports whether c is a class this build knows.
func (c Capability) Valid() bool {
	switch c {
	case CapBuild, CapInstall, CapWrite, CapExec:
		return true
	}
	return false
}

// Rule is one prohibition on one machine. Remote is the SSH host it applies to;
// empty means the local machine. Why and Reroute are not decoration: a denial
// that only says "no" makes an agent retry or install its way around it, so every
// rule carries the reason and the member that should do the work instead.
type Rule struct {
	ID        string     `json:"id,omitempty"`
	ChannelID string     `json:"channel_id,omitempty"`
	Remote    string     `json:"remote"`
	Deny      Capability `json:"deny"`
	// Match narrows the rule to commands containing this text (case-insensitive).
	// Empty applies the whole class. This is how a targeted ban works — one
	// production data host, say — without inventing a capability per service.
	Match string `json:"match,omitempty"`
	// AllowPaths optionally exempts CapWrite calls when every touched path
	// matches one of these glob patterns (e.g. "*.md", "docs/**").
	AllowPaths []string `json:"allow_paths,omitempty"`
	DesignOnly bool     `json:"design_only,omitempty"`
	// CoordinatorOnly is generated for a lead turn; trusted channel MCP still works.
	CoordinatorOnly bool   `json:"coordinator_only,omitempty"`
	Why             string `json:"why,omitempty"`
	Reroute         string `json:"reroute,omitempty"`
	CreatedAt       int64  `json:"created_at,omitempty"`
}

// AppliesTo reports whether the rule governs work on host.
func (r Rule) AppliesTo(host string) bool {
	return strings.TrimSpace(r.Remote) == strings.TrimSpace(host)
}

// Denies reports whether the rule forbids this tool call on its own machine.
func (r Rule) Denies(caps []Capability, text string) bool {
	return r.DeniesPaths(caps, text, nil)
}

// DeniesPaths evaluates the rule taking optional touched file paths into account.
// When AllowPaths is set on a CapWrite rule, the write is permitted if every
// touched path matches at least one allow pattern.
func (r Rule) DeniesPaths(caps []Capability, text string, paths []string) bool {
	if r.Match != "" && !strings.Contains(strings.ToLower(text), strings.ToLower(r.Match)) {
		return false
	}
	matched := false
	for _, c := range caps {
		if c == r.Deny {
			matched = true
			break
		}
	}
	if !matched {
		return false
	}
	if r.DesignOnly && r.Deny == CapWrite && len(paths) > 0 {
		for _, p := range paths {
			if !designArtifactPath(filepath.ToSlash(p)) {
				return true
			}
		}
		return false
	}
	if r.Deny == CapWrite && len(r.AllowPaths) > 0 && len(paths) > 0 {
		allAllowed := true
		for _, p := range paths {
			if !pathMatchesAny(p, r.AllowPaths) {
				allAllowed = false
				break
			}
		}
		if allAllowed {
			return false
		}
	}
	return true
}

func pathMatchesAny(raw string, patterns []string) bool {
	norm := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(raw)), "./")
	base := path.Base(norm)
	for _, pat := range patterns {
		pat = strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(pat)), "./")
		if pat == "" {
			continue
		}
		if strings.HasSuffix(pat, "/**") {
			dir := strings.TrimSuffix(pat, "/**")
			if strings.Contains(norm, "/"+dir+"/") || strings.HasPrefix(norm, dir+"/") || norm == dir {
				return true
			}
			continue
		}
		if ok, _ := path.Match(strings.ToLower(pat), strings.ToLower(base)); ok {
			return true
		}
		if ok, _ := path.Match(strings.ToLower(pat), strings.ToLower(norm)); ok {
			return true
		}
	}
	return false
}

// Check returns the first rule that forbids this work on host, or nil. Rules are
// read in order, so a channel's own ordering decides which reason is shown.
func Check(rules []Rule, host string, caps []Capability, text string) *Rule {
	return CheckPaths(rules, host, caps, text, nil)
}

// CheckPaths returns the first rule denying the call with optional path metadata.
func CheckPaths(rules []Rule, host string, caps []Capability, text string, paths []string) *Rule {
	for i := range rules {
		r := rules[i]
		if r.AppliesTo(host) && r.DeniesPaths(caps, text, paths) {
			return &r
		}
	}
	return nil
}

// HostLabel names a machine the way the UI does.
func HostLabel(host string) string {
	if strings.TrimSpace(host) == "" {
		return "本机"
	}
	return host
}

// Note is the rule as an agent reads it: what is forbidden, why, and where the
// work goes instead. The "do not install" sentence is load-bearing — without it a
// denied build turns into an attempted toolchain download.
func (r Rule) Note() string {
	var b strings.Builder
	b.WriteString("- ")
	b.WriteString(HostLabel(r.Remote))
	b.WriteString("：禁止")
	b.WriteString(r.DeniedLabel())
	if r.Match != "" {
		b.WriteString("（涉及「")
		b.WriteString(r.Match)
		b.WriteString("」时）")
	}
	if why := strings.TrimSpace(r.Why); why != "" {
		b.WriteString("。原因：")
		b.WriteString(why)
	}
	b.WriteString("。这是频道策略，不是环境缺失：不要重试、不要安装工具链、不要绕过。")
	if to := strings.TrimSpace(r.Reroute); to != "" {
		b.WriteString("请把这部分交给 @")
		b.WriteString(strings.TrimPrefix(to, "@"))
		b.WriteString("。")
	}
	return b.String()
}

// Notes renders the rules that govern one machine as a prompt block, empty when
// the machine has none.
func Notes(rules []Rule, host string) string {
	var lines []string
	for _, r := range rules {
		if r.AppliesTo(host) {
			lines = append(lines, r.Note())
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return "[本机绝对禁止 / Hard prohibitions on this machine]\n" + strings.Join(lines, "\n")
}

// DeniedLabel describes the precise prohibition, including bounded role exceptions.
func (r Rule) DeniedLabel() string {
	if r.DesignOnly {
		switch r.Deny {
		case CapWrite:
			return "修改允许的工作区文档与独立设计产物以外的文件"
		case CapExec:
			return "执行任意脚本或未经允许的命令"
		}
	}
	return r.Deny.Label()
}

// Denial is what the daemon answers a forbidden tool call with. ACP's permission
// reply carries only an option id, so the reason reaches the agent through the
// turn's prompt (Notes) and the topic, not through this string; it is kept for
// logs and the topic's own record.
func (r Rule) Denial() string {
	return "频道策略禁止：" + r.DeniedLabel() + "（" + HostLabel(r.Remote) + "）"
}

// buildWords and installWords are the coarse signals a command carries. They are
// deliberately broad: a narrow list would be a sieve against an agent that can
// spell one action a hundred ways.
var buildWords = commandPattern([]string{
	"go build", "go test", "go vet", "go install ./", "cargo build", "cargo test",
	"make", "cmake", "ninja", "gradle", "mvn", "xcodebuild", "swift build", "swift test",
	"npm run build", "npm test", "pnpm build", "pnpm test", "yarn build", "yarn test",
	"tsc", "pytest", "jest", "vitest", "rspec", "rake test", "gcc", "g++", "clang",
	"javac", "dotnet build", "mix compile", "zig build",
})

var installWords = commandPattern([]string{
	"apt-get", "apt install", "yum install", "dnf install", "pacman -s", "brew install",
	"pip install", "pip3 install", "npm install", "npm i ", "npm ci", "pnpm install", "pnpm add",
	"yarn add", "yarn install", "go install", "cargo install", "gem install", "bundle install",
	"rustup", "nvm install", "sdk install", "asdf install", "corepack", "conda install",
	"curl -fsSL", "wget -qO-", "setup.py install", "poetry install", "uv sync",
})

var writeWords = commandPattern([]string{
	"sed -i", "perl -i", "tee ", "rm ", "rmdir ", "mv ", "cp ", "truncate ",
	"git commit", "git checkout", "git reset", "git restore", "git apply", "git cherry-pick",
	"write_file", "edit_file", "apply_patch", " > ", " >> ",
})

// Classify reads a tool call into the coarse classes it belongs to.
func Classify(title, kind string, rawInput []byte) ([]Capability, string) {
	return ClassifyTool(title, kind, rawInput, nil)
}

// ClassifyTool classifies a tool call using structured ACP kind and location
// metadata when available, falling back to command text signals.
func ClassifyTool(title, kind string, rawInput []byte, locations []string) ([]Capability, string) {
	normKind := strings.ToLower(strings.TrimSpace(kind))
	text := strings.ToLower(strings.Join([]string{title, kind, inputText(rawInput)}, " "))
	text = strings.Join(strings.Fields(text), " ")
	switch normKind {
	case "read", "search", "fetch", "think":
		return nil, text
	case "edit", "write", "delete", "create":
		return []Capability{CapWrite}, text
	}
	caps := []Capability{CapExec}
	// Task reports describe work, including commands, without running it.
	if strings.TrimSpace(title) == "mcp__codebay-channel__task_report" && normKind == "other" {
		return caps, text
	}
	if buildWords.MatchString(text) {
		caps = append(caps, CapBuild)
	}
	if installWords.MatchString(text) {
		caps = append(caps, CapInstall)
	}
	if writeWords.MatchString(text) {
		caps = append(caps, CapWrite)
	}
	return caps, text
}

// Match command names at token boundaries, including paths and shell chains.
// Keep option prefixes such as sed -i.bak and redirection operators intact.
func commandPattern(words []string) *regexp.Regexp {
	var patterns []string
	for _, word := range words {
		if strings.HasPrefix(word, " ") {
			patterns = append(patterns, regexp.QuoteMeta(word))
			continue
		}
		pattern := `\b` + regexp.QuoteMeta(strings.TrimSpace(word))
		if !strings.Contains(word, " -") && !strings.HasSuffix(word, "./") && !strings.HasSuffix(word, "++") {
			pattern += `\b`
		}
		patterns = append(patterns, pattern)
	}
	return regexp.MustCompile("(?i)" + strings.Join(patterns, "|"))
}

// inputText pulls every string out of a tool's rawInput, bounded: an agent may
// nest its command under any key, and a huge payload must not be walked whole.
func inputText(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	if len(raw) > 64*1024 {
		raw = raw[:64*1024]
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return string(raw)
	}
	// Shell adapters supply a human description alongside the executable input.
	if obj, ok := v.(map[string]any); ok {
		if _, ok := obj["command"].(string); ok {
			delete(obj, "description")
		}
	}
	var out []string
	var walk func(any, int)
	walk = func(node any, depth int) {
		if depth > 6 || len(out) > 64 {
			return
		}
		switch t := node.(type) {
		case string:
			out = append(out, t)
		case []any:
			for _, item := range t {
				walk(item, depth+1)
			}
		case map[string]any:
			for k, item := range t {
				out = append(out, k)
				walk(item, depth+1)
			}
		}
	}
	walk(v, 0)
	return strings.Join(out, " ")
}
