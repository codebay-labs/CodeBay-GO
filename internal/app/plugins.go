package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/agentadapters"
	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/launch"
)

const (
	agentPluginSchemaVersion = 1
	agentPluginSizeLimit     = 512 * 1024
	agentPluginFetchTimeout  = 10 * time.Second
)

// AgentPlugin is one .codebayagent document: the schema envelope this build
// writes, or the bare definition a hand-written file may hold.
type AgentPlugin struct {
	SchemaVersion int          `json:"schemaVersion,omitempty"`
	Version       string       `json:"version,omitempty"`
	Author        string       `json:"author,omitempty"`
	Definition    *customAgent `json:"definition,omitempty"`
	customAgent
}

// PluginCheck is one part of a plugin's claim about this machine.
type PluginCheck struct {
	Name   string
	OK     bool
	Detail string
}

// PluginReport is what ValidatePlugin found; Plugin is zero when the JSON did
// not parse.
type PluginReport struct {
	Plugin      customAgent
	Checks      []PluginCheck
	Installable bool
}

// pluginCheckNames is the seven checks every report carries, in display order.
var pluginCheckNames = [7][2]string{
	{"JSON 格式", "JSON format"},
	{"可执行文件", "Executable"},
	{"会话目录", "Sessions folder"},
	{"会话扫描", "Session scan"},
	{"记录字段", "Record fields"},
	{"恢复参数", "Resume arguments"},
	{"新会话命令", "New session command"},
}

// parseAgentPlugin decodes both shapes and applies the defaults a definition
// written by hand may leave out.
func parseAgentPlugin(data []byte) (customAgent, error) {
	text := strings.TrimSpace(string(data))
	if text == "" {
		return customAgent{}, fmt.Errorf("%s", t("插件内容为空。", "The plugin is empty."))
	}
	var plugin AgentPlugin
	if err := json.Unmarshal([]byte(text), &plugin); err != nil {
		return customAgent{}, fmt.Errorf("%s: %v", t("插件 JSON 解析失败", "Plugin JSON could not be parsed"), err)
	}
	if plugin.SchemaVersion > agentPluginSchemaVersion {
		return customAgent{}, fmt.Errorf("%s（%d > %d）", t("插件格式版本过高，请更新 CodeBay", "This plugin needs a newer CodeBay"), plugin.SchemaVersion, agentPluginSchemaVersion)
	}
	definition := plugin.customAgent
	if plugin.Definition != nil {
		definition = *plugin.Definition
	}
	definition.ID = strings.TrimSpace(definition.ID)
	definition.Name = strings.TrimSpace(definition.Name)
	definition.ExecutableName = strings.TrimSpace(definition.ExecutableName)
	if definition.ID == "" {
		definition.ID = pluginSlug(definition.Name)
	}
	switch {
	case definition.Name == "":
		return customAgent{}, fmt.Errorf("%s", t("插件缺少 name。", "This plugin has no name."))
	case definition.ExecutableName == "":
		return customAgent{}, fmt.Errorf("%s", t("插件没有说明要运行哪个可执行文件。", "This plugin does not say which executable to run."))
	case strings.ContainsAny(definition.ID, " :/"):
		return customAgent{}, fmt.Errorf("%s", t("插件 id 不能包含空格、冒号或斜杠。", "A plugin id cannot contain a space, colon or slash."))
	}
	if definition.Scope == "" {
		definition.Scope = string(agentadapters.ScopePerProject)
	}
	return definition, nil
}

// pluginSlug is a name's id shape, as the Swift client derives it.
func pluginSlug(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r > 127:
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	collapsed := make([]string, 0)
	for _, part := range strings.Split(b.String(), "-") {
		if part != "" {
			collapsed = append(collapsed, part)
		}
	}
	if len(collapsed) == 0 {
		return "agent"
	}
	return strings.Join(collapsed, "-")
}

// ValidatePlugin tests a plugin against this machine and project before it
// becomes an agent. It reads the filesystem and writes nothing.
func ValidatePlugin(ctx context.Context, jsonText, projectPath string) PluginReport {
	checks := make([]PluginCheck, 0, len(pluginCheckNames))
	definition, err := parseAgentPlugin([]byte(jsonText))
	if err != nil {
		checks = append(checks, PluginCheck{Name: checkName(0), Detail: err.Error()})
		for i := 1; i < len(pluginCheckNames); i++ {
			checks = append(checks, PluginCheck{Name: checkName(i), Detail: t("未检查：JSON 无法解析。", "Not checked: the JSON could not be parsed.")})
		}
		return PluginReport{Checks: checks}
	}
	checks = append(checks, PluginCheck{Name: checkName(0), OK: true, Detail: fmt.Sprintf(t("有效插件：%s", "Valid plugin: %s"), definition.Name)})

	executable, resolveErr := launch.Machine{}.Resolver().Resolve(definition.ExecutableName)
	if resolveErr != nil {
		checks = append(checks, PluginCheck{Name: checkName(1), Detail: fmt.Sprintf("%s: %v", t("找不到这个命令", "No such command"), resolveErr)})
	} else {
		checks = append(checks, PluginCheck{Name: checkName(1), OK: true, Detail: executable})
	}

	directory := resolvePluginDirectory(definition.SessionsDirectory, projectPath)
	directoryExists := directory != ""
	if directoryExists {
		if info, statErr := os.Stat(directory); statErr != nil || !info.IsDir() {
			directoryExists = false
		}
	}
	switch {
	case definition.SessionsDirectory == "":
		checks = append(checks, PluginCheck{Name: checkName(2), Detail: t("插件没有配置 sessionsDirectory。", "This plugin does not say where its sessions live.")})
	case directoryExists:
		checks = append(checks, PluginCheck{Name: checkName(2), OK: true, Detail: shorten(directory)})
	default:
		checks = append(checks, PluginCheck{Name: checkName(2), Detail: fmt.Sprintf(t("目录不存在：%s", "There is no folder at %s"), shorten(directory))})
	}

	var found []agentsession.AgentSession
	var scanErr error
	if directoryExists && projectPath != "" {
		home, _ := os.UserHomeDir()
		adapter := agentadapters.NewCustom(agentadapters.CustomAgentDefinition{
			ID:                definition.ID,
			Name:              definition.Name,
			SessionsDirectory: definition.SessionsDirectory,
			Scope:             agentadapters.CustomScope(definition.Scope),
			WatchDirectories:  definition.WatchDirectories,
			FileExtensions:    definition.FileExtensions,
			IDFields:          definition.IDFields,
			TitleFields:       definition.TitleFields,
		})
		found, scanErr = adapter.Scan(ctx,
			agentadapters.Project{ID: "plugin:" + definition.ID, Path: projectPath},
			agentadapters.Settings{Home: home})
	}
	switch {
	case projectPath == "":
		checks = append(checks, PluginCheck{Name: checkName(3), Detail: t("没有选择项目，无法扫描会话。", "No project is selected to scan sessions for.")})
	case !directoryExists:
		checks = append(checks, PluginCheck{Name: checkName(3), Detail: t("会话目录不存在，无法扫描。", "There is no sessions folder to scan.")})
	case scanErr != nil:
		checks = append(checks, PluginCheck{Name: checkName(3), Detail: fmt.Sprintf("%s: %v", t("扫描失败", "The scan failed"), scanErr)})
	case len(found) == 0:
		checks = append(checks, PluginCheck{Name: checkName(3), Detail: t("没有扫到会话记录：先在这个项目里运行一次该 Agent。", "No sessions were found: run the agent once in this project first.")})
	default:
		newest := found[0].Title
		if newest == "" {
			newest = found[0].ID
		}
		checks = append(checks, PluginCheck{Name: checkName(3), OK: true, Detail: fmt.Sprintf(t("在 %s 扫到 %d 条，最新：%s", "Found %d session(s) under %s. Newest: %s"), shorten(projectPath), len(found), newest)})
	}

	if len(found) == 0 {
		checks = append(checks, PluginCheck{Name: checkName(4), Detail: t("没有可检查的记录。", "There is no record to check.")})
	} else {
		named, example := 0, ""
		for _, session := range found {
			if session.ID != "" && session.Title != "" {
				named++
				if example == "" {
					example = session.Title
				}
			}
		}
		if named == 0 {
			checks = append(checks, PluginCheck{Name: checkName(4), Detail: t("记录缺少 id 或 title：检查 idFields 与 titleFields。", "The records have no id or title: check idFields and titleFields.")})
		} else {
			checks = append(checks, PluginCheck{Name: checkName(4), OK: true, Detail: fmt.Sprintf(t("%d/%d 条记录带 id 和 title，例如 %s", "%d of %d records have an id and title, e.g. %s"), named, len(found), example)})
		}
	}

	if len(definition.ResumeArguments) == 0 {
		checks = append(checks, PluginCheck{Name: checkName(5), Detail: t("resumeArguments 为空：无法恢复已有会话。", "resumeArguments is empty, so an existing session cannot be resumed.")})
	} else {
		command := append([]string{definition.ExecutableName}, definition.ResumeArguments...)
		checks = append(checks, PluginCheck{Name: checkName(5), OK: true, Detail: strings.Join(command, " ")})
	}

	if projectPath == "" {
		checks = append(checks, PluginCheck{Name: checkName(6), Detail: t("没有项目目录，无法构造命令行。", "There is no project folder to build a command line for.")})
	} else {
		agent := launch.CustomAgent(launch.Kind(customAgentKind(definition.ID)), definition.Name, launch.Template{
			Executable:      definition.ExecutableName,
			NewArguments:    definition.NewSessionArguments,
			ResumeArguments: definition.ResumeArguments,
		})
		spec, buildErr := launch.New(launch.Request{
			Agent:     agent,
			Project:   launch.Project{Name: filepath.Base(projectPath), Path: projectPath},
			Directory: projectPath,
		}, "ping")
		if buildErr != nil {
			checks = append(checks, PluginCheck{Name: checkName(6), Detail: fmt.Sprintf("%s: %v", t("命令行构造失败", "The command line could not be built"), buildErr)})
		} else {
			checks = append(checks, PluginCheck{Name: checkName(6), OK: true, Detail: strings.Join(spec.Argv, " ")})
		}
	}

	installable := len(checks) == len(pluginCheckNames)
	for _, check := range checks {
		if !check.OK {
			installable = false
			break
		}
	}
	return PluginReport{Plugin: definition, Checks: checks, Installable: installable}
}

func checkName(index int) string {
	return t(pluginCheckNames[index][0], pluginCheckNames[index][1])
}

// pluginPathSlug is how the scanner flattens a project path: every rune that
// is not a letter or digit becomes a dash, with no run collapsed.
func pluginPathSlug(path string) string {
	var b strings.Builder
	for _, r := range path {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r > 127 {
			b.WriteRune(r)
			continue
		}
		b.WriteByte('-')
	}
	return b.String()
}

// resolvePluginDirectory substitutes the definition's placeholders. Unknown
// braces stay verbatim, as the scanner leaves them.
func resolvePluginDirectory(template, projectPath string) string {
	template = strings.TrimSpace(template)
	if template == "" {
		return ""
	}
	home, _ := os.UserHomeDir()
	name, slug := filepath.Base(projectPath), pluginPathSlug(projectPath)
	directory := template
	for token, value := range map[string]string{
		"{project}":      projectPath,
		"{project-name}": name,
		"{project-slug}": slug,
		"{home}":         home,
	} {
		directory = strings.ReplaceAll(directory, token, value)
	}
	switch {
	case directory == "~":
		directory = home
	case strings.HasPrefix(directory, "~/"):
		directory = filepath.Join(home, directory[2:])
	}
	return filepath.Clean(directory)
}

// readPluginFile reads one local plugin within the size a plugin may be.
func readPluginFile(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("%s: %v", t("读不到插件文件", "The plugin file could not be read"), err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("%s", t("这是一个文件夹，不是插件文件。", "That is a folder, not a plugin file."))
	}
	if info.Size() > agentPluginSizeLimit {
		return "", fmt.Errorf("%s", t("插件文件过大。", "That file is too large to be an agent plugin."))
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("%s: %v", t("读不到插件文件", "The plugin file could not be read"), err)
	}
	return string(data), nil
}

// fetchPluginURL downloads a plugin over https only: this app runs what the
// plugin names, and plain HTTP would let the network rewrite that in transit.
func fetchPluginURL(ctx context.Context, address string) (string, string, error) {
	address = strings.TrimSpace(address)
	parsed, err := url.Parse(address)
	if err != nil || parsed.Host == "" {
		return "", "", fmt.Errorf("%s", t("这不是一个有效的网址。", "That does not look like a web address."))
	}
	if !strings.EqualFold(parsed.Scheme, "https") {
		return "", "", fmt.Errorf("%s", t("插件只能从 https 地址安装。", "A plugin can only be installed from an https address."))
	}
	ctx, cancel := context.WithTimeout(ctx, agentPluginFetchTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return "", "", err
	}
	request.Header.Set("Accept", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return "", "", fmt.Errorf("%s: %v", t("下载插件失败", "The plugin could not be downloaded"), err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return "", "", fmt.Errorf(t("插件地址返回 HTTP %d", "The plugin address answered with HTTP %d"), response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, agentPluginSizeLimit+1))
	if err != nil {
		return "", "", fmt.Errorf("%s: %v", t("下载插件失败", "The plugin could not be downloaded"), err)
	}
	if len(data) > agentPluginSizeLimit {
		return "", "", fmt.Errorf("%s", t("插件文件过大。", "That file is too large to be an agent plugin."))
	}
	return string(data), parsed.Host, nil
}

// installAgentPlugin saves a tested plugin and rescans; a re-install replaces
// the same id and keeps the sessions it already found.
func (a *App) installAgentPlugin(definition customAgent) error {
	if err := a.saveCustomAgent(definition); err != nil {
		return err
	}
	if project, ok := a.project(a.activeProject); ok {
		a.scanProject(project)
	}
	return nil
}
