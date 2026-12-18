package app

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/codebay-labs/codebay-go/internal/lsp"
)

// editorFormatOnSave reports whether a save formats the file through its
// language server before writing it.
func (a *App) editorFormatOnSave() bool {
	return settingsBool(a.settingsValues, true, "editor", "formatOnSave")
}

// editorOrganizeImports reports whether a save adds the imports the file is
// missing and drops the ones it no longer uses.
func (a *App) editorOrganizeImports() bool {
	return settingsBool(a.settingsValues, true, "editor", "organizeImports")
}

// saveFixesText reports whether a save asks for anything before writing: a
// writable file whose server is attached, or one whose language formats through
// an outside command, which needs no server at all.
func (a *App) saveFixesText(tab *readerTab) bool {
	if tab == nil || tab.external || tab.state == nil {
		return false
	}
	plan := a.formatPlanFor(tab)
	if plan.kind == "command" {
		return a.editorFormatOnSave() && plan.usable()
	}
	if !a.editorLSP() || tab.lspWorkspace == nil || !tab.lspOpen {
		return false
	}
	return a.editorFormatOnSave() || a.editorOrganizeImports()
}

// formatPlan is how a file is formatted when Format File runs, or when a save
// that formats runs: through its language server, through an outside command,
// or not at all.
type formatPlan struct {
	kind    string
	command string
}

// server reports whether the language server does the formatting.
func (p formatPlan) server() bool { return p.kind != "command" && p.kind != "off" }

// usable reports whether the plan can run as it stands.
func (p formatPlan) usable() bool {
	switch p.kind {
	case "off":
		return false
	case "command":
		return p.command != ""
	}
	return true
}

// formatPlanFor reads a file's formatter out of its language's settings.
func (a *App) formatPlanFor(tab *readerTab) formatPlan {
	settings := lsp.SettingsForPath(a.readerTabAbsPath(tab))
	plan := formatPlan{kind: settings.Formatter, command: settings.FormatCommand}
	if plan.kind == "" {
		plan.kind = "lsp"
	}
	return plan
}

var (
	errNoFormatCommand = errors.New("no formatter command is set")
	errNoFormatOutput  = errors.New("the formatter wrote nothing")
)

// formatThroughCommand runs an outside formatter: it reads the text on stdin and
// writes the formatted text to stdout. {file} becomes the file's path, for the
// formatters that ask for their own name.
func formatThroughCommand(ctx context.Context, command, file, text string) (string, error) {
	args := splitArguments(command)
	if len(args) == 0 {
		return text, errNoFormatCommand
	}
	for i := range args {
		args[i] = strings.ReplaceAll(args[i], "{file}", file)
	}
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Stdin = strings.NewReader(text)
	out, stderr := &strings.Builder{}, &strings.Builder{}
	cmd.Stdout, cmd.Stderr = out, stderr
	if err := cmd.Run(); err != nil {
		if message := strings.TrimSpace(stderr.String()); message != "" {
			return text, fmt.Errorf("%v: %s", err, message)
		}
		return text, err
	}
	result := out.String()
	if strings.TrimSpace(result) == "" && strings.TrimSpace(text) != "" {
		return text, errNoFormatOutput
	}
	return result, nil
}

// organizeImportsEdits is the server's organize-imports action reduced to the
// edits it makes to this file. A server without the action, or one that answers
// a Command instead of an edit, gives no edits rather than an error.
func organizeImportsEdits(ctx context.Context, client *lsp.Client, uri, text string) ([]lsp.TextEdit, error) {
	actions, err := client.CodeActions(ctx, uri,
		lsp.Range{Start: lsp.Position{}, End: lsp.PositionAt(text, len(text))},
		[]string{"source.organizeImports"})
	if err != nil {
		return nil, err
	}
	for _, action := range actions {
		if action.Edit == nil {
			continue
		}
		if edits, ok := action.Edit.Changes[uri]; ok {
			return edits, nil
		}
		for _, document := range action.Edit.DocumentChanges {
			if document.TextDocument.URI == uri {
				return document.Edits, nil
			}
		}
	}
	return nil, nil
}

// fixThenSave asks the server to organize the imports and format the text, then
// writes the result. The two asks cannot share one snapshot of the document: the
// ranges come back in the text the server holds, so the organized text is sent
// ahead of the format.
func (a *App) fixThenSave(tab *readerTab, text string, version uint64) {
	state := tab.state
	client, uri := tab.lspWorkspace.client, tab.lspURI
	plan := a.formatPlanFor(tab)
	abs := a.readerTabAbsPath(tab)
	wantImports := a.editorOrganizeImports() && client != nil && tab.lspOpen
	wantFormat := a.editorFormatOnSave() && plan.usable() && (client != nil || !plan.server())
	tabSize := a.editorTabSize()
	if tabSize <= 0 {
		tabSize = 4
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		result := text
		if wantImports {
			if edits, err := organizeImportsEdits(ctx, client, uri, text); err == nil {
				if next, ok := applyTextEdits(text, edits); ok {
					result = next
				}
			}
		}
		if wantFormat && plan.server() {
			if result != text {
				// The version is only a marker for the write below: the frame
				// after it sends the buffer's real text and version.
				_ = client.DidChange(uri, int(version)+1, result)
			}
			edits, err := client.Formatting(ctx, uri, lsp.FormattingOptions{TabSize: tabSize, InsertSpaces: true})
			if err == nil {
				if next, ok := applyTextEdits(result, edits); ok {
					result = next
				}
			}
		} else if wantFormat {
			if next, err := formatThroughCommand(ctx, plan.command, abs, result); err == nil {
				result = next
			}
		}
		a.post(func() {
			if state != tab.state || state.Buffer.Version() != version {
				// Typed while the server worked: write what was asked for, and
				// make the next frame hand the server the buffer that exists.
				tab.lspVersion = 0
				a.writeTab(tab, text, version)
				return
			}
			if result != text {
				replaceBufferText(state, text, result)
			}
			a.writeTab(tab, result, state.Buffer.Version())
		})
	}()
}

// replaceBufferText turns the whole buffer into text as one undoable change and
// keeps the caret where it was.
func replaceBufferText(state *editor.State, old, text string) {
	caret := state.Selection().Head
	if caret > len(text) {
		caret = len(text)
	}
	buffer := state.Buffer
	buffer.Transact(func() {
		buffer.Edit(editor.Edit{Start: 0, End: len(old), Text: text})
	})
	state.Select(caret, caret)
}

// organizeImportsPreview fixes up the active file's imports and saves it.
func (a *App) organizeImportsPreview() {
	tab := a.readerActive
	if tab == nil || tab.external || tab.state == nil || !a.editorLSP() {
		return
	}
	if tab.lspWorkspace == nil || !tab.lspOpen {
		a.ensureReaderLSP(tab)
		return
	}
	state := tab.state
	text := state.Buffer.String()
	version := state.Buffer.Version()
	tab.syncDocument(text, version)
	client, uri := tab.lspWorkspace.client, tab.lspURI
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		edits, err := organizeImportsEdits(ctx, client, uri, text)
		next, ok := applyTextEdits(text, edits)
		a.post(func() {
			if err != nil || state != tab.state || state.Buffer.Version() != version {
				return
			}
			if !ok || next == text {
				a.status = t("导入已经整理好了", "Imports are already tidy")
				return
			}
			replaceBufferText(state, text, next)
			a.saveReaderTab(tab)
		})
	}()
}

// editorMenu adds the language service's fixes to the editor's context menu:
// a right click is where a code editor keeps them, and they have no button
// anywhere else in the reader.
func (a *App) editorMenu(m *ui.Menu, tab *readerTab) {
	if tab != nil {
		m.Item(t("引用到 Agent", "Quote in Agent")).Shortcut(ui.Cmd, ui.KeyL).OnClick(func() {
			a.quoteEditor(tab)
		})
	}
	if tab == nil || tab.external || !a.editorLSP() {
		return
	}
	m.Item(t("格式化文件", "Format File")).Shortcut(ui.Cmd|ui.Alt, ui.KeyL).OnClick(func() {
		a.formatPreview()
	})
	m.Item(t("整理导入", "Organize Imports")).Shortcut(ui.Cmd|ui.Alt, ui.KeyO).OnClick(func() {
		a.organizeImportsPreview()
	})
}
