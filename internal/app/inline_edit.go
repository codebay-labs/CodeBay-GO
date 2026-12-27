package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/codebay-labs/codebay-go/internal/ai"
	"github.com/codebay-labs/codebay-go/internal/completion"
)

const inlineEditSystemPrompt = `You are an expert code editor assistant performing an in-place edit requested by the developer.
Input:
- <file_context>: read-only surrounding code in the file.
- <diagnostics>: optional compiler/LSP errors near the target code.
- <selected_code>: the exact code block to modify.
- <instruction>: what the developer wants changed.

Rules:
1. Return ONLY the replacement for <selected_code> inside <edit></edit> tags.
2. Output no markdown fences, no commentary, no explanation outside <edit></edit>.
3. Preserve surrounding indentation and style byte-for-byte where unchanged.
4. Keep the change minimal and strictly focused on <instruction>.`

type inlineEditState struct {
	open     bool
	tab      *readerTab
	state    *editor.State
	version  uint64
	start    int
	end      int
	original string
	prompt   string
	result   string
	hasDiff  bool
	busy     bool
	err      string
	cancel   context.CancelFunc
}

// openInlineEdit opens the ⌘I floating inline edit bar for the current
// selection (or the current line when nothing is selected).
func (a *App) openInlineEdit() {
	tab := a.readerActive
	if tab == nil || tab.state == nil || tab.external {
		return
	}
	state := tab.state
	text := state.Buffer.String()
	sel := state.Selection()
	start, end := sel.Anchor, sel.Head
	if start > end {
		start, end = end, start
	}
	if start == end {
		// Expand to the full current line so the user can edit a line without
		// selecting it first.
		lineStart := start
		for lineStart > 0 && text[lineStart-1] != '\n' {
			lineStart--
		}
		lineEnd := end
		for lineEnd < len(text) && text[lineEnd] != '\n' {
			lineEnd++
		}
		start, end = lineStart, lineEnd
	}
	if a.inlineEdit != nil && a.inlineEdit.cancel != nil {
		a.inlineEdit.cancel()
	}
	a.inlineEdit = &inlineEditState{
		open:     true,
		tab:      tab,
		state:    state,
		version:  state.Buffer.Version(),
		start:    start,
		end:      end,
		original: text[start:end],
	}
}

// submitInlineEdit asks the configured AI model to rewrite the selected region
// according to the user's instruction, then shows an inline preview for Apply/Discard.
func (a *App) submitInlineEdit() {
	ie := a.inlineEdit
	if ie == nil || !ie.open || ie.busy {
		return
	}
	instruction := strings.TrimSpace(ie.prompt)
	if instruction == "" {
		return
	}
	if ie.tab == nil || ie.state == nil || ie.tab.state != ie.state {
		ie.err = t("文件已关闭。", "The file is closed.")
		return
	}
	settings := a.aiSettings()
	config := a.completionConfig()
	model := config.Model
	if model == "" {
		model = settings.Model
	}
	apiKey := ai.NewKeyStore().Load()
	chatURL, _ := completionEndpoints(config, settings)
	if model == "" || apiKey == "" || chatURL == "" {
		ie.err = t("请先在设置 → AI 里配置服务器、模型与密钥。", "Configure server, model, and API key in Settings → AI first.")
		return
	}
	text := ie.state.Buffer.String()
	if ie.end > len(text) || ie.start > ie.end {
		ie.err = t("选区已失效，请重新打开。", "Selection is stale; reopen Inline Edit.")
		return
	}
	beforeStart := max(ie.start-1800, 0)
	afterEnd := min(ie.end+1800, len(text))
	languageName := ""
	if lang := ie.state.Buffer.Language(); lang != nil {
		languageName = lang.Name
	}
	line := completion.LineOf(text, ie.start)
	diags := completion.RenderDiagnostics(completionDiagnostics(ie.tab), line, 6, 800)

	var user strings.Builder
	fmt.Fprintf(&user, "<file path=%q language=%q>\n<file_context>\n%s\n[... selected_code ...]\n%s\n</file_context>\n</file>\n",
		ie.tab.path, languageName, text[beforeStart:ie.start], text[ie.end:afterEnd])
	if diags != "" {
		user.WriteString("\n<diagnostics>\n" + diags + "\n</diagnostics>\n")
	}
	user.WriteString("\n<selected_code>\n" + ie.original + "\n</selected_code>\n")
	user.WriteString("\n<instruction>\n" + instruction + "\n</instruction>")

	if ie.cancel != nil {
		ie.cancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	ie.cancel = cancel
	ie.busy = true
	ie.err = ""
	ie.hasDiff = false
	ie.result = ""

	go func() {
		client := completion.NewClient()
		raw, err := client.NES(ctx, completion.NESRequest{
			Endpoint:    chatURL,
			Model:       model,
			Key:         apiKey,
			System:      inlineEditSystemPrompt,
			User:        user.String(),
			MaxTokens:   max(len(ie.original)/2+512, 1024),
			Temperature: 0.1,
		}, 0)
		a.post(func() {
			if a.inlineEdit != ie {
				return
			}
			ie.busy = false
			ie.cancel = nil
			if err != nil {
				ie.err = err.Error()
				return
			}
			cleaned := completion.CleanNES(raw)
			if cleaned == "" && strings.TrimSpace(raw) != "" {
				cleaned = strings.TrimSpace(raw)
			}
			ie.result = cleaned
			ie.hasDiff = true
		})
	}()
}

// applyInlineEdit writes the previewed edit into the buffer as one undoable
// transaction and closes the bar.
func (a *App) applyInlineEdit() {
	ie := a.inlineEdit
	if ie == nil || !ie.open || !ie.hasDiff || ie.state == nil || ie.tab == nil || ie.tab.state != ie.state {
		return
	}
	if ie.state.Buffer.Version() != ie.version {
		ie.err = t("文件在生成期间已被修改，未应用。", "The file changed while generating; nothing was applied.")
		return
	}
	ie.state.Buffer.Transact(func() {
		ie.state.Buffer.Edit(editor.Edit{Start: ie.start, End: ie.end, Text: ie.result})
	})
	cursor := ie.start + len(ie.result)
	ie.state.Select(cursor, cursor)
	a.closeInlineEdit()
}

// closeInlineEdit cancels any in-flight inline edit request and closes the bar.
func (a *App) closeInlineEdit() {
	if a.inlineEdit == nil {
		return
	}
	if a.inlineEdit.cancel != nil {
		a.inlineEdit.cancel()
		a.inlineEdit.cancel = nil
	}
	a.inlineEdit.open = false
}

// inlineEditDialog renders the ⌘I inline edit bar and diff preview.
func (a *App) inlineEditDialog() {
	watchUI(func() string {
		ie := a.inlineEdit
		if ie == nil {
			return "nil"
		}
		return fmt.Sprintf("%t|%t|%t|%s|%d", ie.open, ie.busy, ie.hasDiff, ie.err, len(ie.result))
	}, func(string) { a.inlineEditDialogView() })
}

func (a *App) inlineEditDialogView() {
	ie := a.inlineEdit
	if ie == nil || !ie.open {
		return
	}
	p := a.palette
	font := a.editorFont()
	modalUI(&ie.open, func() {
		panelForm(560).Children(func() {
			ui.Row().Style(style.Align(style.Center), style.Justify(style.SpaceBetween)).Children(func() {
				ui.Text(t("AI 行内编辑", "AI Inline Edit")).Style(panelTitle(p.Ink))
				ui.Text("⌘I").Style(style.Font(font.Family), style.FontSize(11), style.TextColor(p.Faint))
			})
			promptInput := ui.TextInput(bindUI(&ie.prompt)).
				Placeholder(t("描述想做的修改，回车生成预览…", "Describe the change, press Enter to preview…")).
				OnSubmit(func() {
					if ie.hasDiff {
						a.applyInlineEdit()
					} else {
						a.submitInlineEdit()
					}
				}).AutoFocus().Style(style.Width(style.Fill))
			promptInput.OnChange(func() {
				if ie.hasDiff {
					ie.hasDiff = false
					ie.result = ""
					ie.err = ""
				}
			})

			if ie.err != "" {
				ui.Text(ie.err).Style(style.FontSize(11), style.TextColor(p.Red), style.MaxLines(3))
			}

			if ie.hasDiff {
				ui.Column().Style(
					style.Width(style.Fill),
					style.MaxHeight(dialogHeight(260, dialogInsets+154)),
					style.Padding(8, 10),
					style.Background(p.Surface),
					style.BorderWidth(1),
					style.BorderColor(p.Separator),
					style.Radius(6),
					style.Gap(4),
					style.Overflow(style.Scroll),
				).Children(func() {
					ui.Text(t("预览修改", "Proposed change")).Style(style.FontSize(10.5), style.TextColor(p.Faint))
					if ie.original != "" {
						ui.Text(ie.original).Style(style.Font(font.Family), style.FontSize(11), style.TextColor(p.Red), style.Background(p.Red.Alpha(0.10)), style.Padding(4, 6), style.Radius(4))
					}
					ui.Text(ie.result).Style(style.Font(font.Family), style.FontSize(11), style.TextColor(p.Green), style.Background(p.Green.Alpha(0.10)), style.Padding(4, 6), style.Radius(4))
				})
			}

			panelActions().Children(func() {
				if ie.busy {
					ui.Text(t("正在生成修改…", "Generating edit…")).Style(style.FontSize(11.5), style.TextColor(p.Muted))
					ui.Button(t("取消", "Cancel")).OnClick(a.closeInlineEdit)
					return
				}
				ui.Button(t("放弃", "Discard")).OnClick(a.closeInlineEdit)
				if ie.hasDiff {
					ui.Button(t("重新生成", "Regenerate")).OnClick(a.submitInlineEdit)
					panelPrimaryButton(t("应用修改", "Apply")).OnClick(a.applyInlineEdit)
				} else {
					panelPrimaryButton(t("生成预览", "Preview")).OnClick(a.submitInlineEdit)
				}
			})
		})
	})
	if !ie.open && ie.cancel != nil {
		ie.cancel()
		ie.cancel = nil
	}
}
