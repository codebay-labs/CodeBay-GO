package app

import (
	"fmt"
	"strconv"

	"github.com/egoist/mygo/ui"
)

// settingsEditorPage is the file reader's own settings: the typography the user
// can now control, plus the editing aids that used to be fixed. The reader and
// the diff view are the only surfaces these reach.
func (a *App) settingsEditorPage(c *ui.Context, writeErr *string) {
	a.settingsPageHeader(c, t("编辑器", "Editor"),
		t("文件阅读器的字体、排版、显示与保存行为", "Typography, display and save behavior of the file reader"), nil)
	a.settingsEditorPreview(c)

	a.settingsSectionHead(c, t("字体与排版", "Font & Typography"), nil)
	a.settingsCard(c, func() {
		a.settingsFontRow(c, []string{"editor", "fontName"}, writeErr)
		a.settingsStepper(c, t("字号", "Font Size"), "", []string{"editor", "fontSize"},
			13, 9, 24, 1, 1, "%g px", writeErr)
		a.settingsStepper(c, t("行高", "Line Height"), t("行距，按字号的倍数", "Line spacing as a multiple of the font size"), []string{"editor", "lineHeight"},
			1.5, 1.0, 2.5, 0.1, 1, "%.1f×", writeErr)
		a.settingsRow(c, t("制表符宽度", "Tab Width"), "", func() {
			a.settingsSegmented(c, settingsEditorTabSizes(), settingsEditorTabSize(a.settingsValues), func(value string) {
				a.settingsWrite(c, settingsPatch([]string{"editor", "tabSize"}, settingsEditorEncodeTabSize(value)), writeErr)
			})
		})
		a.settingsToggle(c, t("自动换行", "Soft Wrap"), t("长行在视口宽度处折行", "Wraps long lines at the viewport width"),
			[]string{"editor", "softWrap"}, false, writeErr)
	})
	a.settingsFooter(c, t("支持字体族名（如 JetBrains Mono、SF Mono）或 PostScript 名；留空用默认等宽字体，与终端同源。",
		"Accepts a family name (JetBrains Mono, SF Mono) or a PostScript name; empty uses the default monospaced family, the terminal's."))

	a.settingsSectionHead(c, t("显示", "Display"), nil)
	a.settingsCard(c, func() {
		a.settingsRow(c, t("行号", "Line Numbers"), "", func() {
			a.settingsSegmented(c, settingsEditorLineNumberChoices(), settingsEditorEnum(a.settingsValues, "lineNumbers", "on"), func(value string) {
				a.settingsWrite(c, settingsPatch([]string{"editor", "lineNumbers"}, settingsKeepValue(value)), writeErr)
			})
		})
		a.settingsRow(c, t("光标形状", "Cursor Shape"), "", func() {
			a.settingsSegmented(c, settingsEditorCursorChoices(), settingsEditorEnum(a.settingsValues, "cursorStyle", "bar"), func(value string) {
				a.settingsWrite(c, settingsPatch([]string{"editor", "cursorStyle"}, settingsKeepValue(value)), writeErr)
			})
		})
		a.settingsToggle(c, t("高亮当前行", "Highlight Active Line"), "", []string{"editor", "highlightActiveLine"}, true, writeErr)
		a.settingsRow(c, t("空白字符", "Whitespace"), "", func() {
			a.settingsSegmented(c, settingsEditorWhitespaceChoices(), settingsEditorEnum(a.settingsValues, "showWhitespace", "selection"), func(value string) {
				a.settingsWrite(c, settingsPatch([]string{"editor", "showWhitespace"}, settingsKeepValue(value)), writeErr)
			})
		})
		a.settingsToggle(c, t("缩进参考线", "Indent Guides"), "", []string{"editor", "indentGuides"}, true, writeErr)
	})

	a.settingsSectionHead(c, t("编辑与保存", "Editing & Saving"), nil)
	a.settingsCard(c, func() {
		a.settingsToggle(c, t("自动闭合括号与引号", "Auto-Close Brackets and Quotes"),
			t("输入左半边时补上右半边", "Types the closing half when an opening one is typed"),
			[]string{"editor", "autoCloseBrackets"}, true, writeErr)
		a.settingsToggle(c, t("自动保存", "Autosave"), t("停止输入后把改动写回文件", "Writes changes back once typing stops"),
			[]string{"editor", "autosave"}, true, writeErr)
		a.settingsToggle(c, t("保存时格式化", "Format on Save"),
			t("写回文件前让语言服务把文件格式化", "Has the language server format the file before writing it"),
			[]string{"editor", "formatOnSave"}, true, writeErr)
		a.settingsToggle(c, t("保存时整理导入", "Organize Imports on Save"),
			t("补上缺的导入、去掉没用的导入", "Adds missing imports and drops the unused ones"),
			[]string{"editor", "organizeImports"}, true, writeErr)
	})
	a.settingsFooter(c, t("这些设置只影响文件阅读器。", "These settings only affect the file reader."))
}

// settingsEditorPreview shows the reader typography over a short code sample.
func (a *App) settingsEditorPreview(c *ui.Context) {
	p := a.settingsPalette()
	family := settingsString(a.settingsValues, "editor", "fontName")
	if family == "" {
		family = defaultMonoFamily()
	}
	size := settingsInt(a.settingsValues, 13, "editor", "fontSize")
	lineHeight := settingsFloat(a.settingsValues, 1.5, "editor", "lineHeight")
	type span struct {
		text  string
		color ui.Color
	}
	lines := [][]span{
		{{"package", p.Brand}, {" main", p.Ink}},
		{},
		{{"import", p.Brand}, {" ", p.Ink}, {"\"fmt\"", p.Green}},
		{},
		{{"func", p.Brand}, {" main() {", p.Ink}},
		{{"    fmt.Println(", p.Ink}, {"\"hello\"", p.Green}, {")", p.Ink}},
	}
	a.settingsCard(c, func() {
		ui.Column(c).Children(func() {
			ui.Row(c).Height(30).PaddingX(12).Gap(8).AlignItems(ui.Center).Background(p.Chip).Children(func() {
				ui.Text(c, "main.go").FontSize(11).TextColor(p.Muted).Grow(1)
				ui.Text(c, fmt.Sprintf("%s · %d px · %.1f×", family, size, lineHeight)).
					FontSize(10.5).TextColor(p.Faint).MaxLines(1).Ellipsis("…")
			})
			ui.Column(c).Padding(12).Gap(4).Children(func() {
				for i, spans := range lines {
					ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
						ui.Text(c, strconv.Itoa(i+1)).FontSize(11).TextColor(p.Faint).MinWidth(14)
						if i == 4 {
							ui.Box(c).Width(2).Height(14).Background(p.Brand)
						}
						ui.Row(c).Gap(0).Children(func() {
							for _, s := range spans {
								if s.text == " " {
									ui.Box(c).Width(4).Height(1)
									continue
								}
								ui.Text(c, s.text).FontSize(11).TextColor(s.color)
							}
						})
					})
				}
			})
		})
	})
}

// settingsEditorEnum reads one of the editor's named choices at
// editor/<key>. An absent key still shows the contract's default rather than an
// empty menu.
func settingsEditorEnum(values map[string]any, key, def string) string {
	if value := settingsString(values, "editor", key); value != "" {
		return value
	}
	return def
}

// settingsEditorTabSize is the tab-width menu's current value: the integer the
// file stores, as the string the choices are keyed by.
func settingsEditorTabSize(values map[string]any) string {
	return strconv.Itoa(settingsInt(values, 0, "editor", "tabSize"))
}

// settingsEditorEncodeTabSize stores the menu's string as the integer the
// contract asks for.
func settingsEditorEncodeTabSize(value string) any {
	size, err := strconv.Atoi(value)
	if err != nil {
		return 0
	}
	return size
}

// settingsEditorTabSizes are the indentation widths the editor offers; 0 follows
// the language's own default.
func settingsEditorTabSizes() []settingsChoice {
	return []settingsChoice{
		{t("自动", "Auto"), "0"},
		{"2", "2"},
		{"3", "3"},
		{"4", "4"},
		{"8", "8"},
	}
}

// settingsEditorLineNumberChoices are the line-number modes the reader draws.
func settingsEditorLineNumberChoices() []settingsChoice {
	return []settingsChoice{
		{t("关闭", "Off"), "off"},
		{t("绝对", "Absolute"), "on"},
		{t("相对", "Relative"), "relative"},
	}
}

// settingsEditorCursorChoices are the caret shapes the reader offers.
func settingsEditorCursorChoices() []settingsChoice {
	return []settingsChoice{
		{t("竖线", "Bar"), "bar"},
		{t("方块", "Block"), "block"},
		{t("下划线", "Underline"), "underline"},
	}
}

// settingsEditorWhitespaceChoices are the whitespace-rendering modes.
func settingsEditorWhitespaceChoices() []settingsChoice {
	return []settingsChoice{
		{t("不显示", "Hide"), "none"},
		{t("选中时", "Selection"), "selection"},
		{t("始终", "Always"), "all"},
	}
}
