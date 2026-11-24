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

// applyCustomLSP hands the servers Settings holds to the resolver, which matches
// them before the built-ins from then on.
func (a *App) applyCustomLSP() {
	if a.settingsValues == nil {
		return
	}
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
			a.customAgentField(c, writeErr, t("名称", "Name"), t("列表里显示的名字，留空用命令名", "Shown in the list; empty uses the command"),
				"sourcekit-lsp", &server.Name, &dirty.Name)
			a.customAgentField(c, writeErr, t("命令", "Command"), t("命令名或绝对路径，和终端里能跑的一样", "A command on PATH or an absolute path, as it runs in your shell"),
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
			a.customAgentField(c, writeErr, t("语言 ID", "Language Id"), t("发给服务器的语言标识，留空用第一个扩展名", "Language id sent to the server; empty uses the first extension"),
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

// lspInstallGuide is the paragraph that answers how to install one of these,
// and how to make it run here.
func lspInstallGuide() string {
	return t("怎么装：npm install -g、pip install、go install、gem install、brew install 都行；终端里能跑，CodeBay 就能启动。",
		"Install with npm install -g, pip install, go install, gem install or brew install; if it runs in your shell, CodeBay can start it.")
}
