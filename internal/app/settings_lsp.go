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
	a.lspSelected = "lang:" + key
	a.lspEdit = nil
	a.lspNew = false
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
	a.lspDraftGen++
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

// settingsLSPPage is a master-detail view: the list of languages and custom
// servers on the left, the chosen item's editor on the right.
func (a *App) settingsLSPPage(c *ui.Context, writeErr *string) {
	groups := lsp.Groups()
	servers := lspSettingsServers(a.settingsValues)
	a.ensureLSPSelection(groups, servers)
	root := ui.Column(c).Grow(1).MinHeight(0).Gap(12)
	query := ui.Local(root, "lsp-search", func() string { return "" })
	root.Children(func() {
		a.settingsLSPHeader(c, writeErr)
		ui.Row(c).Grow(1).MinHeight(0).Gap(16).AlignItems(ui.Stretch).Children(func() {
			a.settingsLSPList(c, groups, servers, query, writeErr)
			ui.Scroll(c.Key("lsp-detail-scroll:" + a.lspSelected)).Grow(1).MinWidth(0).MinHeight(0).PaddingEnd(6).Children(func() {
				a.settingsLSPDetail(c, writeErr)
			})
		})
	})
}

// ensureLSPSelection keeps the list choice valid and gives the detail pane a
// draft for it: the first language by default, saved custom rows after Save.
func (a *App) ensureLSPSelection(groups []lsp.LanguageGroup, servers []lspServerSetting) {
	if strings.HasPrefix(a.lspSelected, "lang:") {
		key := strings.TrimPrefix(a.lspSelected, "lang:")
		if _, ok := lsp.GroupByKey(key); ok {
			if a.lspLanguage == nil || a.lspLanguage.key != key {
				a.openLSPLanguageEditor(key)
			}
			return
		}
	}
	if a.lspSelected == "new" {
		if a.lspEdit == nil {
			draft := lspServerSetting{}
			a.lspEdit = &draft
		}
		a.lspNew = true
		a.lspLanguage = nil
		return
	}
	if strings.HasPrefix(a.lspSelected, "server:") {
		id := strings.TrimPrefix(a.lspSelected, "server:")
		for _, server := range servers {
			if server.ID == id {
				if a.lspEdit == nil || a.lspNew || a.lspEdit.ID != id {
					draft := server
					a.lspEdit = &draft
					a.lspNew = false
				}
				a.lspLanguage = nil
				return
			}
		}
	}
	if len(groups) > 0 {
		a.openLSPLanguageEditor(groups[0].Key)
		return
	}
	a.lspSelected = ""
	a.lspLanguage = nil
	a.lspEdit = nil
	a.lspNew = false
}

// settingsLSPHeader is the page title with the global language-service switch
// beside it.
func (a *App) settingsLSPHeader(c *ui.Context, writeErr *string) {
	p := a.settingsPalette()
	enabled := settingsBool(a.settingsValues, true, "editor", "lsp")
	changed := false
	row := ui.Row(c).Gap(16).AlignItems(ui.Center).Tooltip(t("关掉后文件按纯文本编辑，不再启动任何服务器", "Off edits files as plain text and starts no server"))
	row.PaddingY(3).PaddingStart(8).PaddingEnd(4).Radius(8)
	row.Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, t("语言服务", "Language Servers")).FontSize(20).Bold().TextColor(p.Ink)
			ui.Text(c, t("补全、跳转、诊断和格式化都来自语言服务器。认识的服务器装好即用，其它语言可以自己加一个。",
				"Completion, navigation, diagnostics and formatting come from a language server. The ones below start once installed; for anything else, add your own.")).
				FontSize(12.5).TextColor(p.Muted).MaxLines(1).Ellipsis("…")
		})
		ui.Row(c).Shrink(0).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, t("启用语言服务", "Enable Language Servers")).FontSize(12.5).TextColor(p.Ink)
			if a.settingsSwitch(c, &enabled).Changed() {
				changed = true
				a.settingsWrite(c, settingsPatch([]string{"editor", "lsp"}, enabled), writeErr)
			}
		})
	})
	if !changed && row.Clicked() {
		enabled = !enabled
		a.settingsWrite(c, settingsPatch([]string{"editor", "lsp"}, enabled), writeErr)
	}
}

// settingsLSPList is the left column: search, the language and custom-server
// rows, and the manual-install card pinned under them.
func (a *App) settingsLSPList(c *ui.Context, groups []lsp.LanguageGroup, servers []lspServerSetting, query *string, writeErr *string) {
	p := a.settingsPalette()
	enabled := settingsBool(a.settingsValues, true, "editor", "lsp")
	q := strings.ToLower(strings.TrimSpace(*query))
	match := func(parts ...string) bool {
		if q == "" {
			return true
		}
		for _, part := range parts {
			if strings.Contains(strings.ToLower(part), q) {
				return true
			}
		}
		return false
	}
	ui.Column(c).Width(settingsLSPListWidth).Shrink(0).Gap(10).Children(func() {
		ui.Column(c).Grow(1).MinHeight(0).Background(p.Surface).Border(1, p.Hairline).Radius(12).Clip().Children(func() {
			ui.Row(c).Padding(8).Gap(6).AlignItems(ui.Center).Children(func() {
				if svg := Chrome("search"); svg != nil {
					ui.Icon(c, svg).Size(12, 12).TextColor(p.Muted)
				}
				ui.TextInput(c, query).Placeholder(t("搜索语言或服务器", "Search languages or servers")).
					FontSize(12).Height(28).Grow(1).MinWidth(0).Background(p.Chip).Border(1, p.Hairline).Radius(7).PaddingX(8)
			})
			ui.Box(c).Height(0.5).Background(p.Separator)
			ui.Scroll(c.Key("lsp-list-scroll")).Grow(1).MinHeight(0).Children(func() {
				ui.Column(c).Padding(6).Gap(1).Children(func() {
					section := func(title string) {
						ui.Text(c, title).FontSize(11).TextColor(p.Label).PaddingStart(8).PaddingTop(6).PaddingBottom(2)
					}
					displayed := 0
					// Custom servers sit above the built-ins: a server someone
					// added is one they still want to tweak or remove.
					customHeader := false
					for _, server := range servers {
						if !match(server.ID, server.Name, server.Command, strings.Join(server.Args, " "), strings.Join(server.Extensions, " "), server.LanguageID) {
							continue
						}
						if !customHeader {
							section(t("自定义服务器", "Custom Servers"))
							customHeader = true
						}
						displayed++
						a.settingsLSPListServerRow(c, server, writeErr)
					}
					langHeader := false
					for _, group := range groups {
						parts := append([]string{group.Name, group.Key, strings.Join(group.Extensions, " ")}, group.Extensions...)
						for _, spec := range group.Candidates {
							parts = append(parts, spec.Name, spec.Command, spec.ID)
						}
						if !match(parts...) {
							continue
						}
						if !langHeader {
							section(t("语言", "Languages"))
							langHeader = true
						}
						displayed++
						a.settingsLSPListLanguageRow(c, group, enabled, writeErr)
					}
					if displayed == 0 {
						ui.Text(c, t("没有匹配的语言或服务器", "No matching language or server")).
							FontSize(11.5).TextColor(p.Faint).Padding(8)
					}
				})
			})
			ui.Box(c).Height(0.5).Background(p.Separator)
			a.settingsLSPListAddRow(c, writeErr)
		})
		a.settingsLSPManualCard(c)
	})
}

// settingsLSPListLanguageRow is one language in the left list, with the state of
// the server it would start right now.
func (a *App) settingsLSPListLanguageRow(c *ui.Context, group lsp.LanguageGroup, enabled bool, writeErr *string) {
	p := a.settingsPalette()
	selected := a.lspSelected == "lang:"+group.Key
	row := ui.Row(c).PaddingY(6).PaddingStart(8).PaddingEnd(8).Radius(8).Gap(8).AlignItems(ui.Center)
	if selected {
		row.Background(p.Selection)
	} else if row.Hovered() {
		row.Background(p.Hover)
	}
	settings := lsp.SettingsForLanguage(group.Key)
	badge, tone := a.lspLanguageBadge(group, settings, enabled)
	row.Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Text(c, group.Name).FontSize(12.5).TextColor(p.Ink).SingleLine().Ellipsis("…").Tooltip(group.Name)
			ui.Text(c, strings.Join(group.Extensions, " ")).FontSize(10.5).TextColor(p.Faint).SingleLine().Ellipsis("…")
		})
		a.settingsPill(c, badge, tone)
	})
	if row.Clicked() && !selected {
		a.openLSPLanguageEditor(group.Key)
		a.lspDraftGen++
		*writeErr = ""
	}
}

// lspLanguageBadge says whether a language has a server installed, is missing
// one, runs with none, or has the service switched off.
func (a *App) lspLanguageBadge(group lsp.LanguageGroup, settings lsp.LanguageSettings, enabled bool) (string, string) {
	if !enabled {
		return t("已关闭", "Off"), "neutral"
	}
	spec := group.Server(settings.Server)
	if spec == nil {
		return t("不使用", "None"), "neutral"
	}
	if _, ok := lsp.Find(spec); ok {
		return t("已安装", "Installed"), "green"
	}
	return t("未安装", "Not installed"), "amber"
}

// settingsLSPListServerRow is one hand-added server in the left list.
func (a *App) settingsLSPListServerRow(c *ui.Context, server lspServerSetting, writeErr *string) {
	p := a.settingsPalette()
	selected := a.lspSelected == "server:"+server.ID
	row := ui.Row(c).PaddingY(6).PaddingStart(8).PaddingEnd(8).Radius(8).Gap(8).AlignItems(ui.Center)
	if selected {
		row.Background(p.Selection)
	} else if row.Hovered() {
		row.Background(p.Hover)
	}
	row.Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Text(c, server.Name).FontSize(12.5).TextColor(p.Ink).SingleLine().Ellipsis("…").Tooltip(server.Name)
			ui.Text(c, strings.Join(server.Extensions, " ")).FontSize(10.5).TextColor(p.Faint).SingleLine().Ellipsis("…")
		})
		a.settingsPill(c, t("自定义", "Custom"), "neutral")
	})
	if row.Clicked() && !selected {
		draft := server
		a.lspSelected = "server:" + server.ID
		a.lspEdit = &draft
		a.lspNew = false
		a.lspLanguage = nil
		a.lspDraftGen++
		*writeErr = ""
	}
}

// settingsLSPListAddRow is the left list's way into a new custom server.
func (a *App) settingsLSPListAddRow(c *ui.Context, writeErr *string) {
	p := a.settingsPalette()
	selected := a.lspSelected == "new"
	row := ui.Row(c).PaddingY(7).PaddingStart(8).PaddingEnd(8).Radius(8).Gap(6).AlignItems(ui.Center)
	if selected {
		row.Background(p.Selection)
	} else if row.Hovered() {
		row.Background(p.Hover)
	}
	row.Children(func() {
		if svg := Chrome("plus"); svg != nil {
			ui.Icon(c, svg).Size(12, 12).TextColor(p.Muted)
		}
		color := p.Muted
		if selected {
			color = p.Ink
		}
		ui.Text(c, t("添加语言服务器", "Add Language Server")).FontSize(12).TextColor(color).Grow(1).SingleLine()
	})
	if row.Clicked() {
		draft := lspServerSetting{}
		a.lspSelected = "new"
		a.lspEdit = &draft
		a.lspNew = true
		a.lspLanguage = nil
		a.lspDraftGen++
		*writeErr = ""
	}
}

// settingsLSPManualCard is the pinned footer of the left column.
func (a *App) settingsLSPManualCard(c *ui.Context) {
	p := a.settingsPalette()
	ui.Column(c).Background(p.Surface).Border(1, p.Hairline).Radius(12).Padding(10).Gap(4).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, t("手动安装", "Install By Hand")).FontSize(12).TextColor(p.Ink).Grow(1).SingleLine()
			if a.settingsSmallButton(c, t("复制说明", "Copy Instructions"), "ghost") {
				c.WriteClipboard(lspInstallGuide())
				a.status = t("安装说明已复制。", "The install instructions are on the clipboard.")
			}
		})
		ui.Text(c, t("包管理器里没有时，装好后把命令和扩展名加进来",
			"When no package manager on this machine has it, install it and add the command and extensions")).
			FontSize(10.5).TextColor(p.Faint).MaxLines(2)
	})
}

// settingsLSPDetail draws the right pane for the item the list picked.
func (a *App) settingsLSPDetail(c *ui.Context, writeErr *string) {
	if a.lspSelected == "new" || strings.HasPrefix(a.lspSelected, "server:") {
		if a.lspEdit != nil {
			a.settingsLSPCustomDetail(c, a.lspEdit, a.lspNew, writeErr)
		}
		return
	}
	if strings.HasPrefix(a.lspSelected, "lang:") {
		key := strings.TrimPrefix(a.lspSelected, "lang:")
		if group, ok := lsp.GroupByKey(key); ok && a.lspLanguage != nil {
			a.settingsLSPLanguageDetail(c, group, a.lspLanguage, writeErr)
		}
	}
}

// settingsLSPLanguageDetail configures one language: its server, the executable
// and environment it starts with, and how its files are formatted.
func (a *App) settingsLSPLanguageDetail(c *ui.Context, group lsp.LanguageGroup, draft *lspLanguageDraft, writeErr *string) {
	p := a.settingsPalette()
	root := ui.Column(c)
	dirty := ui.Local(root, "lsp-language-draft:"+draft.key+":"+strconv.Itoa(a.lspDraftGen), func() lspLanguageDraft { return *draft })
	form := *dirty
	settings := lsp.SettingsForLanguage(draft.key)
	root.Gap(10).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, group.Name).FontSize(20).Bold().TextColor(p.Ink).SingleLine().Ellipsis("…").Shrink(0)
			ui.Text(c, strings.Join(group.Extensions, "  ")).FontSize(12).TextColor(p.Faint).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			badge, tone := a.lspLanguageBadge(group, settings, settingsBool(a.settingsValues, true, "editor", "lsp"))
			a.settingsPill(c, badge, tone)
		})
		a.settingsSectionHead(c, t("语言服务器", "Language Servers"), nil)
		a.settingsGroup(c, func() {
			a.settingsLSPAutoRow(c, group, dirty)
			for _, spec := range group.Candidates {
				a.settingsLSPCandidateRow(c, spec, dirty)
			}
			a.settingsLSPNoneRow(c, dirty)
		})
		a.settingsSectionHead(c, t("启动", "Launch"), nil)
		a.settingsGroup(c, func() {
			a.settingsRow(c, t("可执行文件", "Executable"),
				t("留空自动查找；SDK 自带的可写绝对路径", "Empty finds it for you; an SDK's own binary can be a path"), func() {
					command := form.command
					if a.settingsInput(c, &command, t("自动检测", "Auto"), lspFieldWidth).Changed() {
						dirty.command = command
					}
				})
			a.settingsRow(c, t("启动参数", "Arguments"), t("按空格切分，可留空", "Split on spaces. Optional."), func() {
				args := form.args
				if a.settingsInput(c, &args, "--stdio", lspFieldWidth).Changed() {
					dirty.args = args
				}
			})
			a.settingsRow(c, t("环境变量", "Environment"),
				t("每行一个 NAME=VALUE，GOROOT、GOPATH 这类 SDK 路径写在这里", "One NAME=VALUE per line; an SDK's GOROOT or GOPATH goes here"), func() {
					env := form.env
					if ui.TextArea(c, &env).Height(70).Width(lspFieldWidth).Placeholder("GOROOT=/usr/local/go").FontSize(12).Background(p.Surface).Border(1, p.Edge).Radius(7).Padding(8).Changed() {
						dirty.env = env
					}
				})
		})
		a.settingsSectionHead(c, t("格式化", "Formatting"), nil)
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
						if a.settingsInput(c, &command, "gofumpt", lspFieldWidth).Changed() {
							dirty.formatCommand = command
						}
					})
			}
		})
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Spacer(c)
			if a.settingsSmallButton(c, t("取消", "Cancel"), "ghost") {
				a.openLSPLanguageEditor(draft.key)
				a.lspDraftGen++
				*writeErr = ""
			}
			if a.settingsSmallButton(c, t("保存", "Save"), "primary") {
				a.saveLSPLanguage(c, dirty, writeErr)
			}
		})
		a.settingsFooter(c, t("保存后正在运行的服务器会重启；环境变量只在启动时读一次。",
			"A running server restarts when this is saved; the environment is read once, at start."))
	})
}

// lspRowSeparator draws the hairline between the LSP detail rows, sharing the
// settingsRow counter so the first row of a group has none.
func (a *App) lspRowSeparator(c *ui.Context) {
	if a.settingsRows > 0 {
		ui.Box(c).Height(0.5).Background(a.settingsPalette().Separator)
	}
	a.settingsRows++
}

// settingsLSPAutoRow selects the automatic server choice.
func (a *App) settingsLSPAutoRow(c *ui.Context, group lsp.LanguageGroup, draft *lspLanguageDraft) {
	p := a.settingsPalette()
	a.lspRowSeparator(c)
	autoPath := ""
	for _, spec := range group.Candidates {
		if executable, ok := lsp.Installed(spec); ok {
			autoPath = shorten(executable.Command)
			break
		}
	}
	ui.Row(c).PaddingY(9).PaddingStart(14).PaddingEnd(14).MinHeight(36).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Radio(c, &draft.server, "auto", "")
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, t("自动", "Auto")).FontSize(13).TextColor(p.Ink).SingleLine()
			ui.Text(c, t("按顺序使用第一个装好的服务器", "Takes the first installed server in order")).FontSize(11).TextColor(p.Faint).MaxLines(1).Ellipsis("…")
		})
		if autoPath != "" {
			ui.Text(c, autoPath).FontSize(10.5).TextColor(p.Green).MaxWidth(180).SingleLine().Ellipsis("…").Tooltip(autoPath)
		} else {
			ui.Text(c, t("未安装", "Not installed")).FontSize(10.5).TextColor(p.Amber).Shrink(0)
		}
	})
}

// settingsLSPCandidateRow is one built-in server for this language: choosing it
// is the radio, installing it is the button beside its state.
func (a *App) settingsLSPCandidateRow(c *ui.Context, spec *lsp.ServerSpec, draft *lspLanguageDraft) {
	p := a.settingsPalette()
	a.lspRowSeparator(c)
	ui.Row(c).PaddingY(9).PaddingStart(14).PaddingEnd(14).MinHeight(36).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Radio(c, &draft.server, spec.ID, "")
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, spec.Name).FontSize(13).TextColor(p.Ink).SingleLine().Ellipsis("…").Tooltip(spec.Name)
			ui.Text(c, strings.Join(spec.Extensions, "  ")).FontSize(11).TextColor(p.Faint).MaxLines(1).Ellipsis("…")
		})
		a.settingsLSPServerActions(c, spec)
	})
}

// settingsLSPNoneRow selects running no server for this language.
func (a *App) settingsLSPNoneRow(c *ui.Context, draft *lspLanguageDraft) {
	p := a.settingsPalette()
	a.lspRowSeparator(c)
	ui.Row(c).PaddingY(9).PaddingStart(14).PaddingEnd(14).MinHeight(36).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Radio(c, &draft.server, "none", "")
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, t("不使用语言服务器", "No Language Server")).FontSize(13).TextColor(p.Ink).SingleLine()
			ui.Text(c, t("按纯文本编辑，不启动任何服务器", "Edit as plain text; start no server")).FontSize(11).TextColor(p.Faint).MaxLines(1).Ellipsis("…")
		})
	})
}

// settingsLSPServerActions shows whether spec is installed, and the way to get
// it when it is not.
func (a *App) settingsLSPServerActions(c *ui.Context, spec *lsp.ServerSpec) {
	p := a.settingsPalette()
	if executable, ok := lsp.Installed(spec); ok {
		ui.Text(c, shorten(executable.Command)).FontSize(10.5).TextColor(p.Green).
			MaxWidth(180).SingleLine().Ellipsis("…").Tooltip(executable.Command)
		return
	}
	if a.lspInstallSpec == spec && a.lspInstallBusy {
		ui.Text(c, t("安装中…", "Installing…")).FontSize(10.5).TextColor(p.Muted).Shrink(0)
		return
	}
	ui.Row(c).Shrink(0).Gap(6).AlignItems(ui.Center).Children(func() {
		if a.lspInstallSpec == spec && a.lspInstallFailed {
			ui.Text(c, a.lspInstallStatus).FontSize(10).TextColor(p.Red).Shrink(0)
		} else {
			ui.Text(c, t("未安装", "Not installed")).FontSize(10.5).TextColor(p.Amber).Shrink(0)
		}
		argv, installable := lsp.InstallPlan(spec)
		if !installable {
			if a.settingsSmallButton(c, t("复制命令", "Copy Command"), "plain") {
				c.WriteClipboard(lsp.InstallHint(spec))
				a.status = t("安装命令已复制。", "The install command is on the clipboard.")
			}
			return
		}
		label := t("安装", "Install")
		if a.lspInstallSpec == spec && a.lspInstallFailed {
			label = t("重试", "Retry")
		}
		ui.Row(c).Shrink(0).Tooltip(strings.Join(argv, " ")).Children(func() {
			if a.settingsSmallButton(c, label, "primary") {
				a.installLSPFromSettings(spec)
			}
		})
	})
}

// settingsLSPCustomDetail adds or edits one hand-added server in the detail
// pane.
func (a *App) settingsLSPCustomDetail(c *ui.Context, draft *lspServerSetting, isNew bool, writeErr *string) {
	p := a.settingsPalette()
	title := t("添加语言服务器", "Add Language Server")
	if !isNew {
		title = draft.Name
		if title == "" {
			title = draft.Command
		}
	}
	root := ui.Column(c)
	key := "lsp-server-draft:new:" + strconv.Itoa(a.lspDraftGen)
	if !isNew {
		key = "lsp-server-draft:" + draft.ID + ":" + strconv.Itoa(a.lspDraftGen)
	}
	dirty := ui.Local(root, key, func() lspServerSetting { return *draft })
	server := *dirty
	root.Gap(10).Children(func() {
		ui.Column(c).Gap(2).Children(func() {
			ui.Text(c, title).FontSize(20).Bold().TextColor(p.Ink).SingleLine().Ellipsis("…")
			ui.Text(c, t("CodeBay 以 stdio 启动这个命令，把它回的话当作语言服务画进编辑器。",
				"CodeBay starts this command over stdio and treats its answers as a language server.")).
				FontSize(12).TextColor(p.Muted).MaxLines(2)
		})
		a.settingsSectionHead(c, t("启动", "Launch"), nil)
		a.settingsGroup(c, func() {
			a.lspTextField(c, t("名称", "Name"), t("列表里显示的名字，留空用命令名", "Shown in the list; empty uses the command"),
				"sourcekit-lsp", &server.Name, &dirty.Name)
			a.lspTextField(c, t("命令", "Command"), t("命令名或绝对路径，和终端里能跑的一样", "A command on PATH or an absolute path, as it runs in your shell"),
				"sourcekit-lsp, or /usr/local/bin/zls", &server.Command, &dirty.Command)
			args := strings.Join(server.Args, " ")
			a.settingsRow(c, t("参数", "Arguments"), t("按空格切分，可留空", "Split on spaces. Optional."), func() {
				if a.settingsInput(c, &args, "--stdio", lspFieldWidth).Changed() {
					dirty.Args = splitArguments(args)
				}
			})
			extensions := strings.Join(server.Extensions, ", ")
			a.settingsRow(c, t("扩展名", "Extensions"), t("逗号分隔，点可省略；决定接管哪些文件", "Comma separated, dot optional; decides which files it takes"), func() {
				if a.settingsInput(c, &extensions, ".swift, .h", lspFieldWidth).Changed() {
					dirty.Extensions = normalizeLSPExtensions(splitCommas(extensions))
				}
			})
			a.lspTextField(c, t("语言 ID", "Language Id"), t("发给服务器的语言标识，留空用第一个扩展名", "Language id sent to the server; empty uses the first extension"),
				"swift", &server.LanguageID, &dirty.LanguageID)
		})
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if !isNew {
				if a.settingsSmallButton(c, t("移除", "Remove"), "danger") {
					a.removeLSPServer(c, server, writeErr)
				}
			}
			ui.Spacer(c)
			if a.settingsSmallButton(c, t("取消", "Cancel"), "ghost") {
				a.cancelLSPCustom(isNew, *draft)
				*writeErr = ""
			}
			if a.settingsSmallButton(c, t("保存", "Save"), "primary") {
				a.saveLSPDraft(c, server, dirty, writeErr)
			}
		})
		a.settingsFooter(c, lspInstallGuide())
	})
}

// cancelLSPCustom throws the custom draft away and goes back to the saved row
// or, for a new one, to the first language.
func (a *App) cancelLSPCustom(isNew bool, original lspServerSetting) {
	a.lspEdit = nil
	a.lspNew = false
	a.lspLanguage = nil
	if isNew {
		a.lspSelected = ""
	} else {
		a.lspSelected = "server:" + original.ID
	}
	a.lspDraftGen++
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
	a.lspSelected = "server:" + saved.ID
	a.lspDraftGen++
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
	if *writeErr != "" {
		return
	}
	a.lspEdit = nil
	a.lspNew = false
	a.lspLanguage = nil
	a.lspSelected = ""
	a.lspDraftGen++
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
	a.lspSelected = "new"
	a.lspEdit = &draft
	a.lspNew = true
	a.lspLanguage = nil
	a.lspDraftGen++
}

// OpenLSPLanguageEditorForRender opens one language's form, for the renderer.
func (a *App) OpenLSPLanguageEditorForRender(key string) {
	a.settingsPage = settingsPageIndex("lsp")
	a.lspEdit = nil
	a.lspNew = false
	a.openLSPLanguageEditor(key)
	a.lspDraftGen++
}

// lspInstallGuide is the paragraph that answers how to install one of these,
// and how to make it run here.
func lspInstallGuide() string {
	return t("怎么装：npm install -g、pip install、go install、gem install、brew install 都行；终端里能跑，CodeBay 就能启动。",
		"Install with npm install -g, pip install, go install, gem install or brew install; if it runs in your shell, CodeBay can start it.")
}

// lspFieldWidth is the control column width of the LSP detail forms.
const lspFieldWidth float32 = 260

func (a *App) lspTextField(c *ui.Context, title, note, placeholder string, current, dirty *string) {
	value := *current
	a.settingsRow(c, title, note, func() {
		if a.settingsInput(c, &value, placeholder, lspFieldWidth).Changed() {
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
