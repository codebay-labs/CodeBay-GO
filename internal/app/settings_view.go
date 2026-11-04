package app

import (
	"fmt"

	"github.com/egoist/mygo/ui"
)

// Sheet-only sizes, in DIPs; theme.go owns every shared token.
// ponytail: move these to theme.go when another panel needs them.
const (
	settingsPanelWidth  float32 = 720
	settingsPanelHeight float32 = 560
	settingsNavWidth    float32 = 152
	settingsPagePadding float32 = 18
)

// settingsOverlay opens the settings sheet: ⌘, toggles it, Escape closes it.
func (a *App) settingsOverlay(c *ui.Context) {
	if c.Shortcut(ui.Cmd, ui.KeyComma) {
		a.settingsOpen = !a.settingsOpen
	}
	ui.Modal(c, &a.settingsOpen, func() {
		a.settingsPanel(c)
	})
}

// settingsLoadOnce reads settings.json the first time the sheet opens. The
// Swift client may have written it since launch, so a fresh read is right.
func (a *App) settingsLoadOnce() {
	if a.settingsValues != nil {
		return
	}
	doc, err := a.settingsStore.Load()
	if err != nil {
		a.err = err.Error()
		a.settingsValues = map[string]any{}
		return
	}
	a.settingsValues = doc.Values
}

// settingsWrite patches settings.json and shows a refused write in the footer.
// Patch keeps unknown keys and refuses the migration markers, which stay the
// client migration's business, never a form's.
func (a *App) settingsWrite(c *ui.Context, patch map[string]any, writeErr *string) {
	doc, err := a.settingsStore.Patch(patch)
	if err != nil {
		*writeErr = t("保存失败：", "Save failed: ") + err.Error()
		return
	}
	a.settingsValues = doc.Values
	a.applyLanguage()
	if appearance, ok := doc.Values["appearance"].(string); ok {
		a.appearance = appearance
	}
	a.palette = PaletteFor(a.appearance, a.systemDark)
	*writeErr = ""
	c.Invalidate()
}

// settingsPanel is the sheet: a title bar, the page list beside the page, and
// a footer that reports a refused write.
func (a *App) settingsPanel(c *ui.Context) {
	if c.Shortcut(ui.Cmd, ui.KeyComma) {
		a.settingsOpen = false
		return
	}
	a.settingsLoadOnce()
	if a.settingsPage < 0 || a.settingsPage >= len(settingsPages) {
		a.settingsPage = 0
	}
	p := a.palette
	panel := ui.Column(c).Width(settingsPanelWidth).Height(settingsPanelHeight)
	writeErr := ui.Local(panel, "settings-write-error", func() string { return "" })
	panel.Children(func() {
		ui.Row(c).Height(lightsRowHeight).Padding(0, 2).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, t("设置", "Settings")).FontSize(16).Bold().TextColor(p.Ink).Grow(1)
			ui.Text(c, "⌘,").FontSize(11).TextColor(p.Faint)
			if ui.Button(c, t("完成", "Done")).Clicked() {
				a.settingsOpen = false
			}
		})
		ui.Box(c).Height(0.5).Background(p.Separator)
		ui.Row(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
			a.settingsNav(c)
			ui.Box(c).Width(1).Background(p.Separator)
			ui.Scroll(c).Grow(1).MinWidth(0).Padding(settingsPagePadding).Gap(10).Children(func() {
				a.settingsPageBody(c, writeErr)
			})
		})
		ui.Box(c).Height(1).Background(p.Separator)
		ui.Row(c).Height(bottomBarHeight).Gap(8).AlignItems(ui.Center).Children(func() {
			note, color := t("改动立即写入 settings.json", "Changes are written to settings.json immediately"), p.Faint
			if *writeErr != "" {
				note, color = *writeErr, p.Red
			}
			ui.Text(c, note).FontSize(11).TextColor(color).Grow(1).SingleLine()
		})
	})
}

func (a *App) settingsNav(c *ui.Context) {
	p := a.palette
	ui.Column(c).Width(settingsNavWidth).Shrink(0).Padding(8, 8).Gap(1).Children(func() {
		for i, page := range settingsPages {
			row := ui.Row(c).Height(toolButtonSize).Padding(0, 10).Radius(rowRadius).AlignItems(ui.Center)
			switch {
			case i == a.settingsPage:
				row.Background(p.Selection)
			case row.Hovered():
				row.Background(p.Hover)
			}
			row.Children(func() {
				ui.Text(c, page.title()).FontSize(12.5).TextColor(p.Ink).Grow(1)
			})
			if row.Clicked() {
				a.settingsPage = i
			}
		}
	})
}

func (a *App) settingsPageBody(c *ui.Context, writeErr *string) {
	switch settingsPages[a.settingsPage].key {
	case "general":
		a.settingsGeneralPage(c, writeErr)
	case "appearance":
		a.settingsAppearancePage(c, writeErr)
	case "terminal":
		a.settingsTerminalPage(c, writeErr)
	case "notifications":
		a.settingsNotificationsPage(c, writeErr)
	case "ai":
		a.settingsAIPage(c, writeErr)
	case "agents":
		a.settingsAgentsPage(c, writeErr)
	case "floating":
		a.settingsFloatingPage(c, writeErr)
	case "about":
		a.settingsAboutPage(c)
	}
}

// settingsTitle heads one page with its name and a one-line summary.
func settingsTitle(c *ui.Context, p Palette, title, detail string) {
	ui.Column(c).Gap(2).Children(func() {
		ui.Text(c, title).FontSize(15).Bold().TextColor(p.Ink)
		if detail != "" {
			ui.Text(c, detail).FontSize(11).TextColor(p.Muted)
		}
	})
}

// settingsRow lays one setting out as the original app's settings do: title
// and detail on the left, the control on the right, a hairline under the row.
func (a *App) settingsRow(c *ui.Context, label, detail string, control func()) ui.Element {
	p := a.palette
	row := ui.Row(c).Padding(14, 2).PaddingY(9).MinHeight(44).Gap(12).AlignItems(ui.Center)
	row.Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, label).FontSize(13).TextColor(p.Ink)
			if detail != "" {
				ui.Text(c, detail).FontSize(11).TextColor(p.Faint).MaxLines(2)
			}
		})
		control()
	})
	ui.Box(c).Height(0.5).Background(p.Separator)
	return row
}

func (a *App) settingsSelectField(c *ui.Context, label string, path []string, choices []settingsChoice, current string, encode func(string) any, writeErr *string) {
	selected := settingsChoiceLabel(choices, current)
	a.settingsRow(c, label, "", func() {
		if !ui.Select(c, &selected, settingsChoiceLabels(choices)).Width(180).Changed() {
			return
		}
		value, ok := settingsChoiceValue(choices, selected)
		if !ok {
			return
		}
		a.settingsWrite(c, settingsPatch(path, encode(value)), writeErr)
	})
}

func (a *App) settingsToggle(c *ui.Context, label, detail string, path []string, def bool, writeErr *string) {
	value := settingsBool(a.settingsValues, def, path...)
	changed := false
	row := a.settingsRow(c, label, detail, func() {
		if ui.Switch(c, &value).Changed() {
			changed = true
			a.settingsWrite(c, settingsPatch(path, value), writeErr)
		}
	})
	// A click on the row's words flips the switch, as a settings row does.
	if !changed && row.Clicked() {
		value = !value
		a.settingsWrite(c, settingsPatch(path, value), writeErr)
	}
}

func (a *App) settingsTextField(c *ui.Context, label, detail, placeholder string, path []string, removeEmpty bool, writeErr *string) {
	value := settingsString(a.settingsValues, path...)
	a.settingsRow(c, label, detail, func() {
		if !ui.TextInput(c, &value).Placeholder(placeholder).Width(240).Changed() {
			return
		}
		var stored any = value
		if removeEmpty && value == "" {
			stored = nil
		}
		a.settingsWrite(c, settingsPatch(path, stored), writeErr)
	})
}

func (a *App) settingsStepper(c *ui.Context, label, detail string, path []string, def, lo, hi, step, scale float64, format string, writeErr *string) {
	value := settingsClamp(settingsFloat(a.settingsValues, def, path...), lo, hi)
	a.settingsRow(c, label, detail, func() {
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Text(c, fmt.Sprintf(format, value*scale)).FontSize(12).TextColor(a.palette.Muted).MinWidth(52)
			if ui.Stepper(c, &value, lo, hi, step).Changed() {
				a.settingsWrite(c, settingsPatch(path, value), writeErr)
			}
		})
	})
}

func (a *App) settingsIntStepper(c *ui.Context, label, detail string, path []string, def, lo, hi, step int, suffix string, writeErr *string) {
	value := settingsClamp(float64(settingsInt(a.settingsValues, def, path...)), float64(lo), float64(hi))
	a.settingsRow(c, label, detail, func() {
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Text(c, fmt.Sprintf("%d%s", int(value), suffix)).FontSize(12).TextColor(a.palette.Muted).MinWidth(52)
			if ui.Stepper(c, &value, float64(lo), float64(hi), float64(step)).Changed() {
				a.settingsWrite(c, settingsPatch(path, int(value)), writeErr)
			}
		})
	})
}
