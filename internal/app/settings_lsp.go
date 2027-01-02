package app

import (
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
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
func (a *App) saveLSPLanguage(draft *lspLanguageDraft, writeErr *string) {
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
	a.settingsWrite(settingsPatch([]string{"lsp", "languages", draft.key}, object), writeErr)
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
func (a *App) settingsLSPPage(writeErr *string) {
	groups := lsp.Groups()
	servers := lspSettingsServers(a.settingsValues)
	a.ensureLSPSelection(groups, servers)
	root := ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Gap(12))
	query := settingsLocal(a, "lsp-search", func() string { return "" })
	root.Children(func() {
		a.settingsLSPHeader(writeErr)
		ui.Row().Style(s.Grow(1), s.MinHeight(0), s.Gap(16), s.Align(s.Stretch)).Children(func() {
			a.settingsLSPList(groups, servers, query, writeErr)
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0), s.Gap(8)).Children(func() {
				ui.ScrollView().TrackScroll(a.scrollState("lsp-detail:"+a.lspSelected)).Key("lsp-detail-scroll:"+a.lspSelected).Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0), s.PaddingEnd(6)).Children(func() {
					a.settingsLSPDetail(writeErr)
				})
				a.settingsLSPDetailActions(writeErr)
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
func (a *App) settingsLSPHeader(writeErr *string) {
	p := a.settingsPalette()
	enabled := settingsBool(a.settingsValues, true, "editor", "lsp")
	changed := false
	row := ui.Row().Style(s.Gap(16), s.Align(s.Center)).Tooltip(t("关掉后文件按纯文本编辑，不再启动任何服务器", "Off edits files as plain text and starts no server"))
	row.Style(s.PaddingY(3), s.PaddingStart(8), s.PaddingEnd(4), s.Radius(8))
	row.Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(t("语言服务", "Language Servers")).Style(panelTitle(p.Ink))
			ui.Text(t("补全、跳转、诊断和格式化都来自语言服务器。认识的服务器装好即用，其它语言可以自己加一个。",
				"Completion, navigation, diagnostics and formatting come from a language server. The ones below start once installed; for anything else, add your own.")).
				Style(s.FontSize(12.5), s.TextColor(p.Muted), s.MaxLines(1), s.Ellipsis("…"))
		})
		ui.Row().Style(s.NoShrink(true), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(t("启用语言服务", "Enable Language Servers")).Style(s.FontSize(12.5), s.TextColor(p.Ink))
			a.settingsSwitch(&enabled).OnChange(func() {
				changed = true
				a.settingsWrite(settingsPatch([]string{"editor", "lsp"}, enabled), writeErr)
			})
		})
	})
	row.OnClick(func() {
		if !changed {
			enabled = !enabled
			a.settingsWrite(settingsPatch([]string{"editor", "lsp"}, enabled), writeErr)
		}
	})
}

// settingsLSPList is the left column: search, the language and custom-server
// rows, and the manual-install card pinned under them.
func (a *App) settingsLSPList(groups []lsp.LanguageGroup, servers []lspServerSetting, query *string, writeErr *string) {
	p := a.settingsPalette()
	enabled := settingsBool(a.settingsValues, true, "editor", "lsp")
	ui.Column().Style(s.Width(settingsLSPListWidth), s.NoShrink(true), s.Gap(10)).Children(func() {
		panelCard(ui.Column(), p).Style(s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip), s.Radius(9)).Children(func() {
			panelSearchRow(p, func() {
				ui.TextInputBase(bindUI(query)).Placeholder(t("搜索语言或服务器", "Search languages or servers")).Style(s.FontSize(12), s.Grow(1), s.MinWidth(0), s.TextColor(p.Ink))
			}).Style(s.Margin(8))
			ui.Box().Style(s.Height(1), s.Background(p.Hairline))
			ui.ScrollView().TrackScroll(a.scrollState("lsp-list")).Key("lsp-list-scroll").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
				watchUI(func() string { return *query }, func(q string) {
					q = strings.ToLower(strings.TrimSpace(q))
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
					ui.Column().Style(s.Padding(6), s.Gap(1)).Children(func() {
						section := func(title string) {
							ui.Text(title).Style(s.FontSize(11), s.TextColor(p.Label), s.PaddingStart(8), s.PaddingTop(6), s.PaddingBottom(2))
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
							a.settingsLSPListServerRow(server, writeErr)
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
							a.settingsLSPListLanguageRow(group, enabled, writeErr)
						}
						if displayed == 0 {
							ui.Text(t("没有匹配的语言或服务器", "No matching language or server")).
								Style(s.FontSize(11.5), s.TextColor(p.Faint), s.Padding(8))
						}
					})
				})
			})
			ui.Box().Style(s.Height(1), s.Background(p.Hairline))
			a.settingsLSPListAddRow(writeErr)
		})
		a.settingsLSPManualCard()
	})
}

// settingsLSPListLanguageRow is one language in the left list, with the state of
// the server it would start right now.
func (a *App) settingsLSPListLanguageRow(group lsp.LanguageGroup, enabled bool, writeErr *string) {
	p := a.settingsPalette()
	selected := a.lspSelected == "lang:"+group.Key
	row := ui.Row().Style(s.Padding(9, 0, 9, 0), s.PaddingStart(9), s.PaddingEnd(9), s.Radius(8), s.Gap(8), s.Align(s.Center))
	row.Style(panelRowState(p, selected))
	settings := lsp.SettingsForLanguage(group.Key)
	badge, tone := a.lspLanguageBadge(group, settings, enabled)
	row.Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			ui.Text(group.Name).Style(s.FontSize(13), s.FontWeight(550), s.TextColor(p.Ink), s.SingleLine(true), s.Ellipsis("…")).Tooltip(group.Name)
			ui.Text(lspListSubtitle(group, settings)).Style(s.FontSize(11), s.TextColor(p.Faint), s.SingleLine(true), s.Ellipsis("…"))
		})
		a.settingsPill(badge, tone)
	})
	row.OnClick(func() {
		if !selected {
			a.openLSPLanguageEditor(group.Key)
			a.lspDraftGen++
			*writeErr = ""
		}
	})
}

func lspListSubtitle(group lsp.LanguageGroup, settings lsp.LanguageSettings) string {
	if spec := group.Server(settings.Server); spec != nil {
		return spec.Name + " · " + strings.Join(group.Extensions, " ")
	}
	return strings.Join(group.Extensions, " ")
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
	if _, ok := a.installedLSP(spec); ok {
		return t("已安装", "Installed"), "green"
	}
	return t("未安装", "Not installed"), "amber"
}

// settingsLSPListServerRow is one hand-added server in the left list.
func (a *App) settingsLSPListServerRow(server lspServerSetting, writeErr *string) {
	p := a.settingsPalette()
	selected := a.lspSelected == "server:"+server.ID
	row := ui.Row().Style(s.Padding(9, 0, 9, 0), s.PaddingStart(9), s.PaddingEnd(9), s.Radius(8), s.Gap(8), s.Align(s.Center))
	row.Style(panelRowState(p, selected))
	row.Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			ui.Text(server.Name).Style(s.FontSize(12.5), s.TextColor(p.Ink), s.SingleLine(true), s.Ellipsis("…")).Tooltip(server.Name)
			ui.Text(strings.Join(server.Extensions, " ")).Style(s.FontSize(10.5), s.TextColor(p.Faint), s.SingleLine(true), s.Ellipsis("…"))
		})
		a.settingsPill(t("自定义", "Custom"), "neutral")
	})
	row.OnClick(func() {
		if !selected {
			draft := server
			a.lspSelected = "server:" + server.ID
			a.lspEdit = &draft
			a.lspNew = false
			a.lspLanguage = nil
			a.lspDraftGen++
			*writeErr = ""
		}
	})
}

// settingsLSPListAddRow is the left list's way into a new custom server.
func (a *App) settingsLSPListAddRow(writeErr *string) {
	p := a.settingsPalette()
	selected := a.lspSelected == "new"
	row := ui.Row().Style(s.Padding(7, 0, 7, 0), s.PaddingStart(8), s.PaddingEnd(8), s.Radius(8), s.Gap(6), s.Align(s.Center))
	row.Style(panelRowState(p, selected))
	row.Children(func() {
		if svg := Chrome("plus"); svg != nil {
			ui.Icon(svg).Style(s.Width(12), s.Height(12), s.TextColor(p.Muted))
		}
		color := p.Muted
		if selected {
			color = p.Ink
		}
		ui.Text(t("添加语言服务器", "Add Language Server")).Style(s.FontSize(12), s.TextColor(color), s.Grow(1), s.SingleLine(true))
	})
	row.OnClick(func() {
		draft := lspServerSetting{}
		a.lspSelected = "new"
		a.lspEdit = &draft
		a.lspNew = true
		a.lspLanguage = nil
		a.lspDraftGen++
		*writeErr = ""
	})
}

// settingsLSPManualCard is the pinned footer of the left column.
func (a *App) settingsLSPManualCard() {
	c := ui.Current()
	p := a.settingsPalette()
	panelCard(ui.Column(), p).Style(s.Padding(10), s.Gap(4)).Children(func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(t("手动安装", "Install By Hand")).Style(s.FontSize(12), s.TextColor(p.Ink), s.Grow(1), s.SingleLine(true))
			a.settingsSmallButton(t("复制说明", "Copy Instructions"), "ghost").OnClick(func() {
				c.WriteClipboard(lspInstallGuide())
				a.status = t("安装说明已复制。", "The install instructions are on the clipboard.")
			})
		})
		ui.Text(t("包管理器里没有时，装好后把命令和扩展名加进来",
			"When no package manager on this machine has it, install it and add the command and extensions")).
			Style(s.FontSize(10.5), s.TextColor(p.Faint), s.MaxLines(2))
	})
}

// settingsLSPDetail draws the right pane for the item the list picked.
func (a *App) settingsLSPDetail(writeErr *string) {
	if a.lspSelected == "new" || strings.HasPrefix(a.lspSelected, "server:") {
		if a.lspEdit != nil {
			a.settingsLSPCustomDetail(a.lspEdit, a.lspNew, writeErr)
		}
		return
	}
	if strings.HasPrefix(a.lspSelected, "lang:") {
		key := strings.TrimPrefix(a.lspSelected, "lang:")
		if group, ok := lsp.GroupByKey(key); ok && a.lspLanguage != nil {
			a.settingsLSPLanguageDetail(group, a.lspLanguage, writeErr)
		}
	}
}

// settingsLSPLanguageDetail configures one language: its server, the executable
// and environment it starts with, and how its files are formatted.
func (a *App) settingsLSPLanguageDetail(group lsp.LanguageGroup, draft *lspLanguageDraft, writeErr *string) {
	p := a.settingsPalette()
	root := ui.Column()
	dirty := a.lspLanguageForm(draft)
	form := *dirty
	settings := lsp.SettingsForLanguage(draft.key)
	root.Style(s.Gap(14)).Children(func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(group.Name).Style(panelTitle(p.Ink), s.SingleLine(true), s.Ellipsis("…"), s.NoShrink(true))
			ui.Text(strings.Join(group.Extensions, "  ")).Style(s.FontSize(12), s.TextColor(p.Faint), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
			badge, tone := a.lspLanguageBadge(group, settings, settingsBool(a.settingsValues, true, "editor", "lsp"))
			a.settingsPill(badge, tone)
		})
		a.settingsSectionHead(t("语言服务器", "Language Servers"), nil)
		a.settingsGroup(func() {
			a.settingsLSPAutoRow(group, dirty)
			for _, spec := range group.Candidates {
				a.settingsLSPCandidateRow(spec, dirty)
			}
			a.settingsLSPNoneRow(dirty)
		})
		a.settingsSectionHead(t("启动", "Launch"), nil)
		a.settingsGroup(func() {
			a.settingsRow(t("可执行文件", "Executable"),
				t("留空自动查找；SDK 自带的可写绝对路径", "Empty finds it for you; an SDK's own binary can be a path"), func() {
					command := form.command
					a.settingsInput(&command, t("自动检测", "Auto"), lspFieldWidth).OnChange(func() {
						dirty.command = command
					})
				})
			a.settingsRow(t("启动参数", "Arguments"), t("按空格切分，可留空", "Split on spaces. Optional."), func() {
				args := form.args
				a.settingsInput(&args, "--stdio", lspFieldWidth).OnChange(func() {
					dirty.args = args
				})
			})
			a.settingsRow(t("环境变量", "Environment"),
				t("每行一个 NAME=VALUE，GOROOT、GOPATH 这类 SDK 路径写在这里", "One NAME=VALUE per line; an SDK's GOROOT or GOPATH goes here"), func() {
					env := form.env
					field := bindUI(&env)
					ui.TextArea(field).OnChange(func() { env = field.Peek() }).Placeholder("GOROOT=/usr/local/go").Style(s.Height(70), s.Width(lspFieldWidth), s.FontSize(12), panelFieldStyle(p), s.Padding(8)).OnChange(func() {
						dirty.env = env
					})
				})
		})
		a.settingsSectionHead(t("格式化", "Formatting"), nil)
		a.settingsGroup(func() {
			a.settingsRow(t("格式化器", "Formatter"), t("保存和「格式化文件」都用它", "Used by save and Format File alike"), func() {
				a.settingsValueMenu(dirty.formatter, formatterChoices(), func(value string) {
					dirty.formatter = value
					a.refreshSettings()
				})
			})
			if dirty.formatter == "command" {
				a.settingsRow(t("格式化命令", "Format Command"),
					t("从标准输入读、写到标准输出；{file} 换成文件路径", "Reads stdin, writes stdout; {file} becomes the path"), func() {
						command := form.formatCommand
						a.settingsInput(&command, "gofumpt", lspFieldWidth).OnChange(func() {
							dirty.formatCommand = command
						})
					})
			}
		})

		a.settingsFooter(t("保存后正在运行的服务器会重启；环境变量只在启动时读一次。",
			"A running server restarts when this is saved; the environment is read once, at start."))
	})
}

func (a *App) lspLanguageForm(draft *lspLanguageDraft) *lspLanguageDraft {
	return settingsLocal(a, "lsp-language-draft:"+draft.key+":"+strconv.Itoa(a.lspDraftGen), func() lspLanguageDraft { return *draft })
}

func (a *App) lspServerForm(draft *lspServerSetting, isNew bool) *lspServerSetting {
	key := "lsp-server-draft:new:" + strconv.Itoa(a.lspDraftGen)
	if !isNew {
		key = "lsp-server-draft:" + draft.ID + ":" + strconv.Itoa(a.lspDraftGen)
	}
	return settingsLocal(a, key, func() lspServerSetting { return *draft })
}

// Keep Save reachable even when a language form has many server candidates
// or the settings window is short. Both footer actions use the same draft as
// the scrollable detail, not a second copy.
func (a *App) settingsLSPDetailActions(writeErr *string) {
	if draft := a.lspLanguage; draft != nil && strings.HasPrefix(a.lspSelected, "lang:") {
		dirty := a.lspLanguageForm(draft)
		ui.Row().Style(s.Width(s.Fill), s.Padding(8, 6), s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			ui.Spacer()
			a.settingsSmallButton(t("取消", "Cancel"), "ghost").OnClick(func() {
				a.openLSPLanguageEditor(draft.key)
				a.lspDraftGen++
				*writeErr = ""
			})
			a.settingsSmallButton(t("保存", "Save"), "primary").OnClick(func() { a.saveLSPLanguage(dirty, writeErr) })
		})
		return
	}
	if draft := a.lspEdit; draft != nil {
		isNew := a.lspNew
		dirty := a.lspServerForm(draft, isNew)
		ui.Row().Style(s.Width(s.Fill), s.Padding(8, 6), s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			if !isNew {
				a.settingsSmallButton(t("移除", "Remove"), "danger").OnClick(func() { a.removeLSPServer(*draft, writeErr) })
			}
			ui.Spacer()
			a.settingsSmallButton(t("取消", "Cancel"), "ghost").OnClick(func() {
				a.cancelLSPCustom(isNew, *draft)
				*writeErr = ""
			})
			a.settingsSmallButton(t("保存", "Save"), "primary").OnClick(func() { a.saveLSPDraft(*draft, dirty, writeErr) })
		})
	}
}

// lspRowSeparator draws the hairline between the LSP detail rows, sharing the
// settingsRow counter so the first row of a group has none.
func (a *App) lspRowSeparator() {
	if a.settingsRows > 0 {
		ui.Box().Style(s.Height(1), s.Background(a.settingsPalette().Hairline))
	}
	a.settingsRows++
}

// settingsLSPAutoRow selects the automatic server choice.
func (a *App) settingsLSPAutoRow(group lsp.LanguageGroup, draft *lspLanguageDraft) {
	p := a.settingsPalette()
	a.lspRowSeparator()
	autoPath := ""
	for _, spec := range group.Candidates {
		if executable, ok := a.installedLSP(spec); ok {
			autoPath = shorten(executable.Command)
			break
		}
	}
	ui.Row().Style(s.Padding(9, 0, 9, 0), s.PaddingStart(14), s.PaddingEnd(14), s.MinHeight(36), s.Gap(10), s.Align(s.Center)).Children(func() {
		ui.Radio(bindUI(&draft.server), "auto", "")
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(t("自动", "Auto")).Style(s.FontSize(13), s.TextColor(p.Ink), s.SingleLine(true))
			ui.Text(t("按顺序使用第一个装好的服务器", "Takes the first installed server in order")).Style(s.FontSize(11), s.TextColor(p.Faint), s.MaxLines(1), s.Ellipsis("…"))
		})
		if autoPath != "" {
			ui.Text(autoPath).Style(s.FontSize(10.5), s.TextColor(p.Green), s.MaxWidth(180), s.SingleLine(true), s.Ellipsis("…")).Tooltip(autoPath)
		} else {
			ui.Text(t("未安装", "Not installed")).Style(s.FontSize(10.5), s.TextColor(p.Amber), s.NoShrink(true))
		}
	})
}

// settingsLSPCandidateRow is one built-in server for this language: choosing it
// is the radio, installing it is the button beside its state.
func (a *App) settingsLSPCandidateRow(spec *lsp.ServerSpec, draft *lspLanguageDraft) {
	p := a.settingsPalette()
	a.lspRowSeparator()
	ui.Row().Style(s.Padding(9, 0, 9, 0), s.PaddingStart(14), s.PaddingEnd(14), s.MinHeight(36), s.Gap(10), s.Align(s.Center)).Children(func() {
		ui.Radio(bindUI(&draft.server), spec.ID, "")
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(spec.Name).Style(s.FontSize(13), s.TextColor(p.Ink), s.SingleLine(true), s.Ellipsis("…")).Tooltip(spec.Name)
			ui.Text(strings.Join(spec.Extensions, "  ")).Style(s.FontSize(11), s.TextColor(p.Faint), s.MaxLines(1), s.Ellipsis("…"))
		})
		a.settingsLSPServerActions(spec)
	})
}

// settingsLSPNoneRow selects running no server for this language.
func (a *App) settingsLSPNoneRow(draft *lspLanguageDraft) {
	p := a.settingsPalette()
	a.lspRowSeparator()
	ui.Row().Style(s.Padding(9, 0, 9, 0), s.PaddingStart(14), s.PaddingEnd(14), s.MinHeight(36), s.Gap(10), s.Align(s.Center)).Children(func() {
		ui.Radio(bindUI(&draft.server), "none", "")
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(t("不使用语言服务器", "No Language Server")).Style(s.FontSize(13), s.TextColor(p.Ink), s.SingleLine(true))
			ui.Text(t("按纯文本编辑，不启动任何服务器", "Edit as plain text; start no server")).Style(s.FontSize(11), s.TextColor(p.Faint), s.MaxLines(1), s.Ellipsis("…"))
		})
	})
}

// settingsLSPServerActions shows whether spec is installed, and the way to get
// it when it is not.
func (a *App) settingsLSPServerActions(spec *lsp.ServerSpec) {
	c := ui.Current()
	p := a.settingsPalette()
	if executable, ok := a.installedLSP(spec); ok {
		ui.Text(shorten(executable.Command)).Style(s.FontSize(10.5), s.TextColor(p.Green), s.MaxWidth(180), s.SingleLine(true), s.Ellipsis("…")).Tooltip(executable.Command)
		return
	}
	if a.lspInstallSpec == spec && a.lspInstallBusy {
		ui.Text(t("安装中…", "Installing…")).Style(s.FontSize(10.5), s.TextColor(p.Muted), s.NoShrink(true))
		return
	}
	ui.Row().Style(s.NoShrink(true), s.Gap(6), s.Align(s.Center)).Children(func() {
		if a.lspInstallSpec == spec && a.lspInstallFailed {
			ui.Text(a.lspInstallStatus).Style(s.FontSize(metaFont), s.TextColor(p.Red))
		} else {
			ui.Text(t("未安装", "Not installed")).Style(s.FontSize(10.5), s.TextColor(p.Amber), s.NoShrink(true))
		}
		argv, installable := a.lspInstallPlan("", spec)
		if !installable {
			a.settingsSmallButton(t("复制命令", "Copy Command"), "plain").OnClick(func() {
				c.WriteClipboard(lsp.InstallHint(spec))
				a.status = t("安装命令已复制。", "The install command is on the clipboard.")
			})
			return
		}
		label := t("安装", "Install")
		if a.lspInstallSpec == spec && a.lspInstallFailed {
			label = t("重试", "Retry")
		}
		ui.Row().Style(s.NoShrink(true)).Tooltip(strings.Join(argv, " ")).Children(func() {
			a.settingsSmallButton(label, "primary").OnClick(func() {
				a.installLSPFromSettings(spec)
			})
		})
	})
}

// settingsLSPCustomDetail adds or edits one hand-added server in the detail
// pane.
func (a *App) settingsLSPCustomDetail(draft *lspServerSetting, isNew bool, writeErr *string) {
	p := a.settingsPalette()
	title := t("添加语言服务器", "Add Language Server")
	if !isNew {
		title = draft.Name
		if title == "" {
			title = draft.Command
		}
	}
	root := ui.Column()
	dirty := a.lspServerForm(draft, isNew)
	server := *dirty
	root.Style(s.Gap(14)).Children(func() {
		ui.Column().Style(s.Gap(2)).Children(func() {
			ui.Text(title).Style(panelTitle(p.Ink), s.SingleLine(true), s.Ellipsis("…"))
			ui.Text(t("CodeBay 以 stdio 启动这个命令，把它回的话当作语言服务画进编辑器。",
				"CodeBay starts this command over stdio and treats its answers as a language server.")).
				Style(s.FontSize(12), s.TextColor(p.Muted), s.MaxLines(2))
		})
		a.settingsSectionHead(t("启动", "Launch"), nil)
		a.settingsGroup(func() {
			a.lspTextField(t("名称", "Name"), t("列表里显示的名字，留空用命令名", "Shown in the list; empty uses the command"),
				"sourcekit-lsp", &server.Name, &dirty.Name)
			a.lspTextField(t("命令", "Command"), t("命令名或绝对路径，和终端里能跑的一样", "A command on PATH or an absolute path, as it runs in your shell"),
				"sourcekit-lsp, or /usr/local/bin/zls", &server.Command, &dirty.Command)
			args := strings.Join(server.Args, " ")
			a.settingsRow(t("参数", "Arguments"), t("按空格切分，可留空", "Split on spaces. Optional."), func() {
				a.settingsInput(&args, "--stdio", lspFieldWidth).OnChange(func() {
					dirty.Args = splitArguments(args)
				})
			})
			extensions := strings.Join(server.Extensions, ", ")
			a.settingsRow(t("扩展名", "Extensions"), t("逗号分隔，点可省略；决定接管哪些文件", "Comma separated, dot optional; decides which files it takes"), func() {
				a.settingsInput(&extensions, ".swift, .h", lspFieldWidth).OnChange(func() {
					dirty.Extensions = normalizeLSPExtensions(splitCommas(extensions))
				})
			})
			a.lspTextField(t("语言 ID", "Language Id"), t("发给服务器的语言标识，留空用第一个扩展名", "Language id sent to the server; empty uses the first extension"),
				"swift", &server.LanguageID, &dirty.LanguageID)
		})
		a.settingsFooter(lspInstallGuide())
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
func (a *App) saveLSPDraft(server lspServerSetting, draft *lspServerSetting, writeErr *string) {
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
	a.settingsWrite(settingsPatch([]string{"lsp", "servers"}, lspServersValue(servers)), writeErr)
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
func (a *App) removeLSPServer(server lspServerSetting, writeErr *string) {
	servers := lspSettingsServers(a.settingsValues)
	kept := make([]lspServerSetting, 0, len(servers))
	for _, other := range servers {
		if other.ID == server.ID {
			continue
		}
		kept = append(kept, other)
	}
	a.settingsWrite(settingsPatch([]string{"lsp", "servers"}, lspServersValue(kept)), writeErr)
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
	argv, ok := a.lspInstallPlan("", spec)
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

func (a *App) lspTextField(title, note, placeholder string, current, dirty *string) {
	value := *current
	a.settingsRow(title, note, func() {
		a.settingsInput(&value, placeholder, lspFieldWidth).OnChange(func() {
			*dirty = value
		})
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

func (a *App) installedLSP(spec *lsp.ServerSpec) (lsp.Executable, bool) {
	if spec != nil {
		if info := a.lspServerInfo("", spec.ID); info != nil && info.Installed {
			return lsp.Executable{Spec: spec, Command: info.Executable, Args: info.Args}, true
		}
	}
	return lsp.Executable{}, false
}
