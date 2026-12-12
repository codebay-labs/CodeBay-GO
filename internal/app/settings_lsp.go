package app

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/lsp"
)

// lspServerSetting is one hand-added language server, as settings.json keeps it
// under lsp/servers: a command CodeBay starts over stdio and the extensions it
// takes over.
type lspServerSetting struct {
	ID         string
	Name       string
	Command    string
	Args       []string
	Extensions []string
	LanguageID string
}

// lspSettingsServers reads the custom servers out of the settings tree. A row
// without a command or an extension is dropped: it would match nothing, or
// start nothing.
func lspSettingsServers(values map[string]any) []lspServerSetting {
	raw, _ := settingsValue(values, "lsp", "servers").([]any)
	servers := make([]lspServerSetting, 0, len(raw))
	for _, item := range raw {
		object, ok := item.(map[string]any)
		if !ok {
			continue
		}
		server := lspServerSetting{
			ID:         settingsString(object, "id"),
			Name:       settingsString(object, "name"),
			Command:    settingsString(object, "command"),
			LanguageID: settingsString(object, "languageId"),
			Args:       settingsStringList(object, "args"),
			Extensions: normalizeLSPExtensions(settingsStringList(object, "extensions")),
		}
		if server.Command == "" || len(server.Extensions) == 0 {
			continue
		}
		if server.Name == "" {
			server.Name = server.Command
		}
		servers = append(servers, server)
	}
	return servers
}

// settingsStringList reads the strings at key, or nothing.
func settingsStringList(object map[string]any, key string) []string {
	raw, _ := object[key].([]any)
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if text, ok := item.(string); ok {
			out = append(out, text)
		}
	}
	return out
}

// stringListValue is the JSON shape of a string slice, which the settings tree
// keeps as plain lists.
func stringListValue(list []string) []any {
	out := make([]any, 0, len(list))
	for _, item := range list {
		out = append(out, item)
	}
	return out
}

// normalizeLSPExtensions lowercases the list and puts the leading dot back, so
// "swift, .SWIFT" works the way people type it.
func normalizeLSPExtensions(list []string) []string {
	out := make([]string, 0, len(list))
	seen := map[string]bool{}
	for _, item := range list {
		ext := strings.ToLower(strings.TrimSpace(item))
		if ext == "" {
			continue
		}
		if !strings.HasPrefix(ext, ".") {
			ext = "." + ext
		}
		if seen[ext] {
			continue
		}
		seen[ext] = true
		out = append(out, ext)
	}
	return out
}

// lspServersValue is the settings.json shape of the list: plain objects, with
// the empty lists left out.
func lspServersValue(servers []lspServerSetting) []any {
	out := make([]any, 0, len(servers))
	for _, server := range servers {
		object := map[string]any{
			"id":         server.ID,
			"name":       server.Name,
			"command":    server.Command,
			"extensions": stringListValue(server.Extensions),
		}
		if len(server.Args) > 0 {
			object["args"] = stringListValue(server.Args)
		}
		if server.LanguageID != "" {
			object["languageId"] = server.LanguageID
		}
		out = append(out, object)
	}
	return out
}

// applyLSP hands what Settings holds to the resolver: the servers added by
// hand, which match before the built-ins, and the per-language choices of
// server, executable, environment and formatter.
func (a *App) applyLSP() {
	if a.settingsValues == nil {
		return
	}
	lsp.SetLanguages(lspLanguageSettings(a.settingsValues))
	configured := lspSettingsServers(a.settingsValues)
	specs := make([]*lsp.ServerSpec, 0, len(configured))
	for _, server := range configured {
		spec := &lsp.ServerSpec{
			ID:          server.ID,
			Name:        server.Name,
			Command:     server.Command,
			Args:        server.Args,
			Extensions:  server.Extensions,
			LanguageID:  server.LanguageID,
			RootMarkers: []string{".git"},
		}
		if spec.ID == "" {
			spec.ID = "custom-" + strings.TrimPrefix(server.Extensions[0], ".") + "-" + server.Command
		}
		if spec.LanguageID == "" {
			// The language id is mostly the server name; the extension is the
			// best guess when the field is empty.
			spec.LanguageID = strings.TrimPrefix(server.Extensions[0], ".")
		}
		specs = append(specs, spec)
	}
	lsp.SetCustom(specs)
}

// lspLanguageSettings reads the per-language blocks out of the settings tree.
// An empty block is the shipped behaviour, so only what differs is written.
func lspLanguageSettings(values map[string]any) map[string]lsp.LanguageSettings {
	raw, _ := settingsValue(values, "lsp", "languages").(map[string]any)
	out := make(map[string]lsp.LanguageSettings, len(raw))
	for key, item := range raw {
		object, ok := item.(map[string]any)
		if !ok {
			continue
		}
		out[key] = lsp.LanguageSettings{
			Server:        settingsString(object, "server"),
			Command:       settingsString(object, "command"),
			Args:          settingsStringList(object, "args"),
			Env:           settingsStringList(object, "env"),
			Formatter:     settingsString(object, "formatter"),
			FormatCommand: settingsString(object, "formatCommand"),
		}
	}
	return out
}

// lspLanguageDraft is one language as the page edits it: text stays text until
// Save, so typing an environment variable does not restart a server per key.
type lspLanguageDraft struct {
	key           string
	server        string
	command       string
	args          string
	env           string
	formatter     string
	formatCommand string
}

// openLSPLanguageEditor starts configuring one language from what is applied
// now.
func (a *App) openLSPLanguageEditor(key string) {
	settings := lsp.SettingsForLanguage(key)
	server := settings.Server
	if server == "" {
		server = "auto"
	}
	formatter := settings.Formatter
	if formatter == "" {
		formatter = "lsp"
	}
	a.lspLanguage = &lspLanguageDraft{
		key:           key,
		server:        server,
		command:       settings.Command,
		args:          strings.Join(settings.Args, " "),
		env:           strings.Join(settings.Env, string([]byte{10})),
		formatter:     formatter,
		formatCommand: settings.FormatCommand,
	}
}

// saveLSPLanguage writes the draft back and closes the page. A language left
// at the defaults keeps an object with just the two choices in it, which is
// what the resolver reads.
func (a *App) saveLSPLanguage(c *ui.Context, draft *lspLanguageDraft, writeErr *string) {
	object := map[string]any{
		"server":        draft.server,
		"formatter":     draft.formatter,
		"command":       nil,
		"args":          nil,
		"env":           nil,
		"formatCommand": nil,
	}
	if command := strings.TrimSpace(draft.command); command != "" {
		object["command"] = command
	}
	if args := splitArguments(draft.args); len(args) > 0 {
		object["args"] = stringListValue(args)
	}
	if env := lspEnvList(draft.env); len(env) > 0 {
		object["env"] = stringListValue(env)
	}
	if command := strings.TrimSpace(draft.formatCommand); command != "" && draft.formatter == "command" {
		object["formatCommand"] = command
	}
	a.settingsWrite(c, settingsPatch([]string{"lsp", "languages", draft.key}, object), writeErr)
	if *writeErr != "" {
		return
	}
	a.lspLanguage = nil
}

// lspEnvList reads one NAME=VALUE per line; commas work too, for a value typed
// on one line. Entries without an equals sign are dropped, not started.
func lspEnvList(text string) []string {
	lines := strings.Split(text, string([]byte{10}))
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		for _, part := range strings.Split(line, ",") {
			entry := strings.TrimSpace(part)
			if entry == "" || !strings.Contains(entry, "=") {
				continue
			}
			out = append(out, entry)
		}
	}
	return out
}

// languageServerChoices are a language's menu: auto, its servers, none.
func languageServerChoices(group lsp.LanguageGroup) []settingsChoice {
	choices := []settingsChoice{{label: t("自动", "Auto"), value: "auto"}}
	for _, spec := range group.Candidates {
		choices = append(choices, settingsChoice{label: spec.Name, value: spec.ID})
	}
	return append(choices, settingsChoice{label: t("无", "None"), value: "none"})
}

// formatterChoices are the three ways a file may be formatted.
func formatterChoices() []settingsChoice {
	return []settingsChoice{
		{label: t("语言服务器", "Language server"), value: "lsp"},
		{label: t("外部命令", "External command"), value: "command"},
		{label: t("关闭", "Off"), value: "off"},
	}
}

// retryReaderLSP asks the open files for a server again: adding, installing or
// removing one changes what they should get without a reopen.
func (a *App) retryReaderLSP() {
	if !a.editorLSP() {
		a.stopReaderLSP()
		return
	}
	for _, tab := range a.readerTabs {
		if tab == nil || tab.state == nil || tab.lspWorkspace != nil || tab.lspStarting {
			continue
		}
		tab.lspHint = ""
		tab.lspMissing = false
		a.ensureReaderLSP(tab)
	}
	if tab := a.readerActive; tab != nil && tab.lspWorkspace == nil {
		a.lspHint = tab.lspHint
	}
}

// stopReaderLSP shuts the servers down when the language service is switched
// off, and clears the state that would otherwise still claim they are up.
func (a *App) stopReaderLSP() {
	a.shutdownLSP()
	for _, tab := range a.readerTabs {
		if tab == nil {
			continue
		}
		if tab.state != nil {
			tab.state.SetDiagnostics(tab.lspVersion, nil)
			a.bindLSP(tab.state, nil)
		}
		tab.lspWorkspace = nil
		tab.lspURI = ""
		tab.lspLanguage = ""
		tab.lspStarting = false
		tab.lspOpen = false
		tab.lspVersion = 0
		tab.lspText = ""
		tab.lspHint = ""
		tab.lspMissing = false
		tab.pendingDef = 0
	}
	a.lspHint = ""
}

// openLSPSettings opens the settings window on this page, for the reader
// status bar.
func (a *App) openLSPSettings() {
	a.lspCardOpen = false
	a.settingsPage = settingsPageIndex("lsp")
	a.openSettings()
}

// settingsLSPPage lists the built-in servers, the ones this machine already
// has, and the servers the user adds by hand.
func (a *App) settingsLSPPage(c *ui.Context, writeErr *string) {
	p := a.palette
	if a.lspLanguage != nil {
		a.settingsLSPLanguageEditor(c, writeErr)
		return
	}
	if a.lspEdit != nil {
		a.settingsLSPEditor(c, writeErr)
		return
	}
	servers := lspSettingsServers(a.settingsValues)
	ui.Column(c).Gap(10).Children(func() {
		ui.Column(c).Gap(2).Children(func() {
			ui.Text(c, t("语言服务", "Language Servers")).FontSize(22).Bold().TextColor(p.Ink)
			ui.Text(c, t("补全、跳转、诊断和格式化都来自语言服务器。认识的服务器装好即用，其它语言可以自己加一个。",
				"Completion, navigation, diagnostics and formatting come from a language server. The ones below start once installed; for anything else, add your own.")).
				FontSize(12.5).TextColor(p.Muted).MaxLines(2)
		})
		a.settingsGroup(c, func() {
			a.settingsToggle(c, t("启用语言服务", "Enable Language Servers"),
				t("关掉后文件按纯文本编辑，不再启动任何服务器", "Off edits files as plain text and starts no server"),
				[]string{"editor", "lsp"}, true, writeErr)
		})
		a.settingsSectionTitle(c, t("语言", "Languages"))
		a.settingsGroup(c, func() {
			for _, group := range lsp.Groups() {
				a.settingsLSPLanguageRow(c, group, writeErr)
			}
		})
		a.settingsFooter(c, t("每种语言一个服务器，也可指定可执行文件、启动参数、环境变量（GOROOT、GOPATH 这类 SDK 路径就写在这里）和格式化器。",
			"One server per language, and optionally its executable, arguments, environment (an SDK's GOROOT or GOPATH goes here) and formatter."))
		a.settingsSectionTitle(c, t("常见语言", "Common Languages"))
		a.settingsGroup(c, func() {
			for _, spec := range lsp.Specs() {
				a.settingsLSPServerRow(c, spec)
			}
		})
		a.settingsFooter(c, t("装好就能用。不在 PATH 上也找得到：~/go/bin、~/.cargo/bin、Homebrew 和 npm 的常用目录都在查找范围里。",
			"Once installed it starts by itself. It is found off PATH too: ~/go/bin, ~/.cargo/bin, Homebrew and the usual npm directories are searched."))
		a.settingsSectionTitle(c, t("自定义服务器", "Custom Servers"))
		a.settingsGroup(c, func() {
			for _, server := range servers {
				a.settingsLSPCustomRow(c, server, writeErr)
			}
			a.settingsRow(c, t("添加语言服务器", "Add Language Server"),
				t("任何说 stdio 协议的命令都能加，用扩展名决定它接管哪些文件",
					"Any command that speaks stdio can be added; its extensions decide which files it takes"),
				func() {
					if ui.Button(c, t("添加", "Add")).FontSize(11).Clicked() {
						draft := lspServerSetting{}
						a.lspEdit = &draft
						a.lspNew = true
					}
				})
		})
		a.settingsGroup(c, func() {
			a.settingsRow(c, t("手动安装", "Install By Hand"),
				t("包管理器里没有时，装好后把命令和扩展名加进来",
					"When no package manager on this machine has it, install it and add the command and extensions"),
				func() {
					if ui.Button(c, t("复制说明", "Copy Instructions")).FontSize(11).Clicked() {
						c.WriteClipboard(lspInstallGuide())
						a.status = t("安装说明已复制。", "The install instructions are on the clipboard.")
					}
				})
		})
		a.settingsFooter(c, lspInstallGuide())
	})
}

// settingsLSPLanguageRow is one language's choice: which of its servers runs,
// where it is, and the way into its setup.
func (a *App) settingsLSPLanguageRow(c *ui.Context, group lsp.LanguageGroup, writeErr *string) {
	settings := lsp.SettingsForLanguage(group.Key)
	current := settings.Server
	if current == "" {
		current = "auto"
	}
	detail := strings.Join(group.Extensions, "  ") + "  ·  " + lspLanguageState(group, settings)
	a.settingsRow(c, group.Name, detail, func() {
		a.settingsValueMenu(c, current, languageServerChoices(group), func(value string) {
			a.settingsWrite(c, settingsPatch([]string{"lsp", "languages", group.Key, "server"}, value), writeErr)
		})
		if ui.Button(c, t("配置", "Configure")).FontSize(10.5).Clicked() {
			a.openLSPLanguageEditor(group.Key)
		}
	})
}

// lspLanguageState says what a language would start right now: the chosen
// server's executable, that it is missing, or that none should run.
func lspLanguageState(group lsp.LanguageGroup, settings lsp.LanguageSettings) string {
	spec := group.Server(settings.Server)
	if spec == nil {
		return t("不使用语言服务器", "No language server")
	}
	if executable, ok := lsp.Find(spec); ok {
		return shorten(executable.Command)
	}
	return t("未安装 ", "Not installed ") + spec.Name
}

// settingsLSPLanguageEditor configures one language: its server, the
// executable and environment it starts with, and how its files are formatted.
func (a *App) settingsLSPLanguageEditor(c *ui.Context, writeErr *string) {
	p := a.palette
	draft := a.lspLanguage
	group, _ := lsp.GroupByKey(draft.key)
	root := ui.Column(c)
	dirty := ui.Local(root, "lsp-language-draft", func() lspLanguageDraft { return *draft })
	form := *dirty
	root.Gap(10).Children(func() {
		ui.Row(c).Height(30).Gap(8).AlignItems(ui.Center).Children(func() {
			a.settingsBackButton(c, t("语言服务", "Language Servers"), func() {
				a.lspLanguage = nil
			})
			ui.Spacer(c)
		})
		ui.Column(c).Gap(2).Children(func() {
			ui.Text(c, group.Name).FontSize(22).Bold().TextColor(p.Ink)
			ui.Text(c, strings.Join(group.Extensions, "  ")).FontSize(12.5).TextColor(p.Muted).MaxLines(1)
		})
		a.settingsSectionTitle(c, t("语言服务器", "Language Server"))
		a.settingsGroup(c, func() {
			a.settingsRow(c, t("服务器", "Server"), t("自动按顺序挑第一个装好的", "Auto takes the first one installed"), func() {
				a.settingsValueMenu(c, dirty.server, languageServerChoices(group), func(value string) {
					dirty.server = value
				})
			})
			a.settingsRow(c, t("可执行文件", "Executable"),
				t("留空自动查找；SDK 自带的可写绝对路径", "Empty finds it for you; an SDK's own binary can be a path"), func() {
					command := form.command
					if ui.TextInput(c, &command).Placeholder(t("自动检测", "Auto")).Width(220).Changed() {
						dirty.command = command
					}
				})
			a.settingsRow(c, t("启动参数", "Arguments"), t("按空格切分，可留空", "Split on spaces. Optional."), func() {
				args := form.args
				if ui.TextInput(c, &args).Placeholder("--stdio").Width(220).Changed() {
					dirty.args = args
				}
			})
			a.settingsRow(c, t("环境变量", "Environment"),
				t("每行一个 NAME=VALUE，GOROOT、GOPATH 这类 SDK 路径写在这里", "One NAME=VALUE per line; an SDK's GOROOT or GOPATH goes here"), func() {
					env := form.env
					if ui.TextArea(c, &env).Height(76).Width(220).Placeholder("GOROOT=/usr/local/go").Changed() {
						dirty.env = env
					}
				})
		})
		a.settingsSectionTitle(c, t("格式化", "Formatting"))
		a.settingsGroup(c, func() {
			a.settingsRow(c, t("格式化器", "Formatter"), t("保存和「格式化文件」都用它", "Used by save and Format File alike"), func() {
				a.settingsValueMenu(c, dirty.formatter, formatterChoices(), func(value string) {
					dirty.formatter = value
				})
			})
			if dirty.formatter == "command" {
				a.settingsRow(c, t("格式化命令", "Format Command"),
					t("从标准输入读、写到标准输出；{file} 换成文件路径", "Reads stdin, writes stdout; {file} becomes the path"), func() {
						command := form.formatCommand
						if ui.TextInput(c, &command).Placeholder("gofumpt").Width(220).Changed() {
							dirty.formatCommand = command
						}
					})
			}
		})
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Spacer(c)
			if ui.Button(c, t("取消", "Cancel")).FontSize(11).Clicked() {
				a.lspLanguage = nil
			}
			if ui.Button(c, t("保存", "Save")).FontSize(11).Clicked() {
				a.saveLSPLanguage(c, dirty, writeErr)
			}
		})
		a.settingsFooter(c, t("保存后正在运行的服务器会重启；环境变量只在启动时读一次。",
			"A running server restarts when this is saved; the environment is read once, at start."))
	})
}

// settingsLSPServerRow is one built-in server: what it takes, whether this
// machine has it, and the way to get it when it does not.
func (a *App) settingsLSPServerRow(c *ui.Context, spec *lsp.ServerSpec) {
	p := a.palette
	a.settingsRow(c, spec.Name, strings.Join(spec.Extensions, "  "), func() {
		if executable, ok := lsp.Find(spec); ok {
			ui.Text(c, shorten(executable.Command)).FontSize(10.5).TextColor(p.Green).
				MaxWidth(220).SingleLine().Ellipsis("…").Tooltip(executable.Command)
			return
		}
		if a.lspInstallSpec == spec && a.lspInstallBusy {
			ui.Text(c, t("安装中…", "Installing…")).FontSize(10.5).TextColor(p.Muted)
			return
		}
		ui.Text(c, t("未安装", "Not installed")).FontSize(10.5).TextColor(p.Amber)
		argv, installable := lsp.InstallPlan(spec)
		if !installable {
			if ui.Button(c, t("复制命令", "Copy Command")).FontSize(10.5).Clicked() {
				c.WriteClipboard(lsp.InstallHint(spec))
				a.status = t("安装命令已复制。", "The install command is on the clipboard.")
			}
			return
		}
		label := t("安装", "Install")
		if a.lspInstallSpec == spec && a.lspInstallFailed {
			label = t("重试", "Retry")
			ui.Text(c, a.lspInstallStatus).FontSize(10).TextColor(p.Red).MaxLines(1).Ellipsis("…")
		}
		if ui.Button(c, label).FontSize(10.5).Tooltip(strings.Join(argv, " ")).Clicked() {
			a.installLSPFromSettings(spec)
		}
	})
}

// settingsLSPCustomRow is one server the user added, with its way back into the
// editor and off the list.
func (a *App) settingsLSPCustomRow(c *ui.Context, server lspServerSetting, writeErr *string) {
	p := a.palette
	command := server.Command
	if len(server.Args) > 0 {
		command += " " + strings.Join(server.Args, " ")
	}
	a.settingsRow(c, server.Name, command, func() {
		ui.Text(c, strings.Join(server.Extensions, "  ")).FontSize(10.5).TextColor(p.Muted)
		if ui.Button(c, t("编辑", "Edit")).FontSize(10.5).Clicked() {
			draft := server
			a.lspEdit = &draft
			a.lspNew = false
		}
		if ui.Button(c, t("移除", "Remove")).FontSize(10.5).Clicked() {
			a.removeLSPServer(c, server, writeErr)
		}
	})
}

// settingsLSPEditor adds or edits one custom server.
func (a *App) settingsLSPEditor(c *ui.Context, writeErr *string) {
	p := a.palette
	draft := a.lspEdit
	title := t("添加语言服务器", "Add Language Server")
	if !a.lspNew {
		title = draft.Name
	}
	root := ui.Column(c)
	dirty := ui.Local(root, "lsp-server-draft", func() lspServerSetting { return *draft })
	server := *dirty
	root.Gap(10).Children(func() {
		ui.Row(c).Height(30).Gap(8).AlignItems(ui.Center).Children(func() {
			a.settingsBackButton(c, t("语言服务", "Language Servers"), func() {
				a.lspEdit = nil
				a.lspNew = false
			})
			ui.Spacer(c)
		})
		ui.Column(c).Gap(2).Children(func() {
			ui.Text(c, title).FontSize(22).Bold().TextColor(p.Ink)
			ui.Text(c, t("CodeBay 以 stdio 启动这个命令，把它回的话当作语言服务画进编辑器。",
				"CodeBay starts this command over stdio and treats its answers as a language server.")).
				FontSize(12.5).TextColor(p.Muted).MaxLines(2)
		})
		a.settingsSectionTitle(c, t("启动", "Launch"))
		a.settingsGroup(c, func() {
			a.lspTextField(c, t("名称", "Name"), t("列表里显示的名字，留空用命令名", "Shown in the list; empty uses the command"),
				"sourcekit-lsp", &server.Name, &dirty.Name)
			a.lspTextField(c, t("命令", "Command"), t("命令名或绝对路径，和终端里能跑的一样", "A command on PATH or an absolute path, as it runs in your shell"),
				"sourcekit-lsp, or /usr/local/bin/zls", &server.Command, &dirty.Command)
			args := strings.Join(server.Args, " ")
			a.settingsRow(c, t("参数", "Arguments"), t("按空格切分，可留空", "Split on spaces. Optional."), func() {
				if ui.TextInput(c, &args).Placeholder("--stdio").Width(220).Changed() {
					dirty.Args = splitArguments(args)
				}
			})
			extensions := strings.Join(server.Extensions, ", ")
			a.settingsRow(c, t("扩展名", "Extensions"), t("逗号分隔，点可省略；决定接管哪些文件", "Comma separated, dot optional; decides which files it takes"), func() {
				if ui.TextInput(c, &extensions).Placeholder(".swift, .h").Width(220).Changed() {
					dirty.Extensions = normalizeLSPExtensions(splitCommas(extensions))
				}
			})
			a.lspTextField(c, t("语言 ID", "Language Id"), t("发给服务器的语言标识，留空用第一个扩展名", "Language id sent to the server; empty uses the first extension"),
				"swift", &server.LanguageID, &dirty.LanguageID)
		})
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if !a.lspNew {
				if ui.Button(c, t("移除", "Remove")).FontSize(11).Clicked() {
					a.removeLSPServer(c, server, writeErr)
					a.lspEdit = nil
					a.lspNew = false
				}
			}
			ui.Spacer(c)
			if ui.Button(c, t("取消", "Cancel")).FontSize(11).Clicked() {
				a.lspEdit = nil
				a.lspNew = false
			}
			if ui.Button(c, t("保存", "Save")).FontSize(11).Clicked() {
				a.saveLSPDraft(c, server, dirty, writeErr)
			}
		})
		a.settingsFooter(c, lspInstallGuide())
	})
}

// saveLSPDraft validates the editor and writes the list back.
func (a *App) saveLSPDraft(c *ui.Context, server lspServerSetting, draft *lspServerSetting, writeErr *string) {
	saved := *draft
	saved.Extensions = normalizeLSPExtensions(saved.Extensions)
	if strings.TrimSpace(saved.Command) == "" {
		*writeErr = t("命令不能为空", "The command is required")
		return
	}
	if len(saved.Extensions) == 0 {
		*writeErr = t("至少写一个扩展名，如 .swift", "Write at least one extension, such as .swift")
		return
	}
	if strings.TrimSpace(saved.Name) == "" {
		saved.Name = saved.Command
	}
	servers := lspSettingsServers(a.settingsValues)
	replaced := false
	for i := range servers {
		if server.ID != "" && servers[i].ID == server.ID {
			servers[i] = saved
			replaced = true
		}
	}
	if !replaced {
		if saved.ID == "" {
			saved.ID = slugForAgent(saved.Name)
		}
		if saved.ID == "" {
			saved.ID = "server"
		}
		base := saved.ID
		for i := 2; lspServerIDTaken(servers, saved.ID); i++ {
			saved.ID = base + "-" + strconv.Itoa(i)
		}
		servers = append(servers, saved)
	}
	a.settingsWrite(c, settingsPatch([]string{"lsp", "servers"}, lspServersValue(servers)), writeErr)
	if *writeErr != "" {
		return
	}
	a.lspEdit = nil
	a.lspNew = false
}

// lspServerIDTaken says another row already answers to this id.
func lspServerIDTaken(servers []lspServerSetting, id string) bool {
	for _, server := range servers {
		if server.ID == id {
			return true
		}
	}
	return false
}

// removeLSPServer drops one row and leaves the rest alone.
func (a *App) removeLSPServer(c *ui.Context, server lspServerSetting, writeErr *string) {
	servers := lspSettingsServers(a.settingsValues)
	kept := make([]lspServerSetting, 0, len(servers))
	for _, other := range servers {
		if other.ID == server.ID {
			continue
		}
		kept = append(kept, other)
	}
	a.settingsWrite(c, settingsPatch([]string{"lsp", "servers"}, lspServersValue(kept)), writeErr)
}

// installLSPFromSettings runs a built-in server install without the reader
// dialog: the click on Install is the consent, and the command is its tooltip.
func (a *App) installLSPFromSettings(spec *lsp.ServerSpec) {
	if spec == nil || a.lspInstallBusy {
		return
	}
	argv, ok := lsp.InstallPlan(spec)
	if !ok {
		return
	}
	a.lspInstallSpec = spec
	a.lspInstallTab = nil
	a.lspInstallCommand = argv
	a.lspInstallOpen = false
	a.lspInstallStatus = ""
	a.lspInstallFailed = false
	a.installLSP()
}

// OpenLSPServerEditorForRender opens the custom server form, for the renderer.
func (a *App) OpenLSPServerEditorForRender() {
	a.settingsPage = settingsPageIndex("lsp")
	draft := lspServerSetting{Name: "sourcekit-lsp", Command: "/usr/bin/sourcekit-lsp", Extensions: []string{".swift"}, LanguageID: "swift"}
	a.lspEdit = &draft
	a.lspNew = true
}

// OpenLSPLanguageEditorForRender opens one language's form, for the renderer.
func (a *App) OpenLSPLanguageEditorForRender(key string) {
	a.settingsPage = settingsPageIndex("lsp")
	a.lspEdit = nil
	a.lspNew = false
	a.openLSPLanguageEditor(key)
}

// lspInstallGuide is the paragraph that answers how to install one of these,
// and how to make it run here.
func lspInstallGuide() string {
	return t("怎么装：npm install -g、pip install、go install、gem install、brew install 都行；终端里能跑，CodeBay 就能启动。",
		"Install with npm install -g, pip install, go install, gem install or brew install; if it runs in your shell, CodeBay can start it.")
}

func (a *App) lspTextField(c *ui.Context, title, note, placeholder string, current, dirty *string) {
	value := *current
	a.settingsRow(c, title, note, func() {
		if ui.TextInput(c, &value).Placeholder(placeholder).Width(220).Changed() {
			*dirty = value
		}
	})
}

func splitCommas(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func splitArguments(raw string) []string {
	return strings.Fields(raw)
}

func slugForAgent(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	return strings.TrimRight(b.String(), "-")
}
