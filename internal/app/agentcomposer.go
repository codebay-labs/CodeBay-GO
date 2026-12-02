package app

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
)

// agentComposerView is the input card: attachments, the slash-command menu, the
// message field, and the row that attaches files or sends the turn.
func (a *App) agentComposerView(c *ui.Context, tab *Tab) {
	p := a.palette
	working := tab.agentStatus == acpservice.StatusRunning || tab.agentStatus == acpservice.StatusNeedsInput
	ui.Column(c).FillWidth().Padding(6, 16, 12, 16).Gap(6).AlignItems(ui.Center).Children(func() {
		// A startup or sign-in failure has no timeline entry of its own; say it
		// here, just above the input, rather than in a permanent status bar.
		if tab.agentError != "" {
			message := a.agentErrorText(tab)
			ui.Row(c).FillWidth().MaxWidth(agentColumnWidth).Gap(6).AlignItems(ui.Center).Children(func() {
				if svg := Chrome("alert"); svg != nil {
					ui.Icon(c, svg).Size(12, 12).TextColor(p.Red)
				}
				ui.Text(c, message).FontSize(11).TextColor(p.Red).Grow(1).MaxLines(2).Tooltip(message)
			})
		}
		// Flat like the empty page: a hairline edge, no filled card.
		card := ui.Column(c).FillWidth().MaxWidth(agentColumnWidth).Padding(10, 12).Radius(12).Gap(8).
			Border(1, p.Hairline)
		if card.FileDragOver() {
			card.Border(1, p.Brand)
		}
		if dropped := card.DroppedFiles(); len(dropped) > 0 {
			a.agentAddFiles(tab, dropped)
		}
		card.Children(func() {
			a.agentAttachmentRow(c, tab)
			a.agentSlashMenu(c, tab)
			input := ui.TextAreaBase(c, &tab.agentDraft).Lines(1, 8).Grow(1).FontSize(agentBodyFont).
				Placeholder(t("给 Agent 发消息，/ 调用命令…", "Message the agent, / for commands…")).
				PlaceholderColor(p.Faint)
			input.OnPaste(func(text string) bool { return a.agentPaste(c, tab, text) })
			// The model, effort and permission pickers live here, at the foot of
			// the input, where the eye lands before sending.
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				a.agentAttachButton(c, tab)
				a.agentConfigButton(c, tab, "model", "cpu")
				a.agentConfigButton(c, tab, "thought_level", "sparkles")
				a.agentPermissionButton(c, tab)
				ui.Spacer(c)
				if tab.agentUsage != nil && tab.agentUsage.Size > 0 {
					tip := t("上下文用量", "Context usage")
					if tab.agentUsage.Cost != nil {
						tip += " · " + formatCost(tab.agentUsage.Cost)
					}
					ui.Text(c, agentTokens(tab.agentUsage)).FontSize(10.5).TextColor(p.Faint).Tooltip(tip)
				}
				if tab.agentStatus != acpservice.StatusReady && tab.agentStatus != acpservice.StatusClosed {
					a.agentStatusChip(c, tab)
				}
				if working {
					stop := ui.ButtonBase(c).Width(30).Height(30).Radius(15).Shrink(0).
						Background(p.Red).Label(t("停止", "Stop"))
					stop.Children(func() {
						ui.Box(c).Width(10).Height(10).Radius(2).Background(ui.RGB(255, 255, 255))
					})
					if stop.Clicked() {
						a.agentStop(tab)
					}
					return
				}
				empty := strings.TrimSpace(tab.agentDraft) == "" && len(tab.agentAttachments) == 0
				fill := p.Brand
				if empty {
					fill = p.Chip
				}
				send := ui.ButtonBase(c).Width(30).Height(30).Radius(15).Shrink(0).
					Background(fill).Label(t("发送", "Send"))
				send.Children(func() {
					glyph := ui.RGB(255, 255, 255)
					if empty {
						glyph = p.Faint
					}
					if svg := Chrome("arrow-up"); svg != nil {
						ui.Icon(c, svg).Size(15, 15).TextColor(glyph)
					}
				})
				if !empty && send.Clicked() {
					a.agentSend(tab)
				}
			})
		})
	})
	if c.Shortcut(ui.Cmd, ui.KeyEnter) {
		a.agentSend(tab)
	}
}

// agentPermissionButton is the permission control: the agent's own modes when
// it offers them, plus a client-side auto-approve that relaxes permissions for
// any agent (DeepSeek Harness offers no native mode, so this is its switch).
func (a *App) agentPermissionButton(c *ui.Context, tab *Tab) {
	p := a.palette
	// Permission presets are agent-specific: some agents advertise them as a
	// "mode" config option, others as session modes. Use whichever is populated.
	native, hasNative := acp.FindConfig(tab.agentConfig, "mode")
	hasNative = hasNative && len(native.Options) > 0
	hasModes := len(tab.agentModes) > 0
	label := t("逐次确认", "Ask each time")
	if tab.agentAutoApprove {
		label = t("自动允许", "Auto-approve")
	} else if hasNative {
		label = configValueName(native, native.CurrentValue)
	} else if hasModes {
		label = tab.agentCurrentMode
		for _, m := range tab.agentModes {
			if m.ID == tab.agentCurrentMode {
				label = m.Name
			}
		}
	}
	button := ui.ButtonBase(c).Height(agentChipH).Padding(0, 8).Gap(5).Radius(agentChipRadius).
		Background(p.Chip).Label(t("权限", "Permissions"))
	if button.Hovered() {
		button.Background(p.ChipHover)
	}
	button.Children(func() {
		if svg := Chrome("lock"); svg != nil {
			ui.Icon(c, svg).Size(12, 12).TextColor(p.Muted)
		}
		ui.Text(c, label).FontSize(agentChipFont).TextColor(p.Ink).MaxWidth(140).SingleLine().Ellipsis("…")
		if svg := Chrome("chevron-down"); svg != nil {
			ui.Icon(c, svg).Size(10, 10).TextColor(p.Faint)
		}
	})
	button.PopoverMenuButton(func(m *ui.Menu) {
		if hasNative {
			for _, v := range native.Options {
				name := v.Name
				if name == "" {
					name = acp.HumanValue(v.Value)
				}
				on := !tab.agentAutoApprove && v.Value == native.CurrentValue
				if m.Item(name).Checked(on).Chosen() {
					a.agentSetAutoApprove(tab, false)
					a.agentSetConfig(tab, native.ID, v.Value)
				}
			}
			m.Separator()
		} else if hasModes {
			for _, mode := range tab.agentModes {
				on := !tab.agentAutoApprove && mode.ID == tab.agentCurrentMode
				if m.Item(mode.Name).Checked(on).Chosen() {
					a.agentSetAutoApprove(tab, false)
					a.agentSetConfig(tab, "mode", mode.ID)
				}
			}
			m.Separator()
		}
		if m.Item(t("逐次确认", "Ask each time")).Checked(!tab.agentAutoApprove && !hasNative && !hasModes).Chosen() {
			a.agentSetAutoApprove(tab, false)
		}
		if m.Item(t("自动允许", "Auto-approve")).Checked(tab.agentAutoApprove).Chosen() {
			a.agentSetAutoApprove(tab, true)
		}
	})
}

// agentAttachmentRow shows what the message will carry, each removable.
func (a *App) agentAttachmentRow(c *ui.Context, tab *Tab) {
	if len(tab.agentAttachments) == 0 {
		return
	}
	p := a.palette
	remove := -1
	ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
		for i, att := range tab.agentAttachments {
			chip := ui.Row(c).Key("agent-att:"+att.Name).Gap(5).Height(26).Padding(0, 7).
				Radius(7).AlignItems(ui.Center).Background(p.Chip).Tooltip(att.Name)
			if chip.Hovered() {
				chip.Background(p.ChipHover)
			}
			chip.Children(func() {
				if att.IsImage {
					if data, err := decodeBase64(att.Data); err == nil {
						if src, err := ui.DecodeImage(data); err == nil {
							ui.Image(c, src).Height(18).Fit(ui.Contain).Radius(3)
						}
					}
				} else if svg := Chrome("note"); svg != nil {
					ui.Icon(c, svg).Size(12, 12).TextColor(p.Faint)
				}
				ui.Text(c, att.Name).FontSize(10.5).TextColor(p.Muted).MaxWidth(150).SingleLine().Ellipsis("…")
				close := ui.Row(c).Width(14).Height(14).Radius(7).Shrink(0).Label(t("移除", "Remove"))
				if close.Hovered() {
					close.Background(p.Hover)
				}
				close.Children(func() {
					if svg := Chrome("x"); svg != nil {
						ui.Icon(c, svg).Size(9, 9).TextColor(p.Faint)
					}
				})
				if close.Clicked() {
					remove = i
				}
			})
		}
	})
	if remove >= 0 && remove < len(tab.agentAttachments) {
		tab.agentAttachments = append(tab.agentAttachments[:remove], tab.agentAttachments[remove+1:]...)
	}
}

// agentSlashMenu lists the commands matching a draft that begins with "/".
func (a *App) agentSlashMenu(c *ui.Context, tab *Tab) {
	if len(tab.agentCommands) == 0 || !strings.HasPrefix(tab.agentDraft, "/") {
		return
	}
	query := strings.TrimPrefix(tab.agentDraft, "/")
	if i := strings.IndexAny(query, " \n"); i >= 0 {
		query = query[:i]
	}
	query = strings.ToLower(query)
	p := a.palette
	var matches []acp.Command
	for _, cmd := range tab.agentCommands {
		if query == "" || strings.Contains(strings.ToLower(cmd.Name), query) {
			matches = append(matches, cmd)
		}
	}
	if len(matches) == 0 {
		return
	}
	if len(matches) > 8 {
		matches = matches[:8]
	}
	ui.Column(c).FillWidth().Gap(2).Padding(4, 4).Radius(8).Background(p.Raised).
		Border(1, p.Hairline).Children(func() {
		for _, cmd := range matches {
			row := ui.Row(c).FillWidth().Gap(8).Padding(4, 6).Radius(6).AlignItems(ui.Center).Label(cmd.Name)
			if row.Hovered() {
				row.Background(p.Hover)
			}
			row.Children(func() {
				ui.Text(c, "/"+cmd.Name).FontSize(12).TextColor(p.Ink).Shrink(0)
				ui.Text(c, cmd.Description).FontSize(11).TextColor(p.Faint).Grow(1).MaxLines(1).Ellipsis("…")
			})
			if row.Clicked() {
				tab.agentDraft = "/" + cmd.Name + " "
			}
		}
	})
}

func (a *App) agentAttachButton(c *ui.Context, tab *Tab) {
	p := a.palette
	button := ui.ButtonBase(c).Width(28).Height(28).Radius(8).Shrink(0).
		Label(t("添加文件或图片", "Add files or images"))
	if button.Hovered() {
		button.Background(p.Hover)
	}
	button.Children(func() {
		if svg := Chrome("plus"); svg != nil {
			ui.Icon(c, svg).Size(15, 15).TextColor(p.Muted)
		}
	})
	if button.Clicked() {
		a.agentPickFiles(tab)
	}
}

// agentPickFiles opens the file dialog and adds the choice to the composer.
func (a *App) agentPickFiles(tab *Tab) {
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:      a.win,
			Title:       t("添加附件", "Add attachments"),
			ButtonLabel: t("添加", "Add"),
			Multiple:    true,
		})
		if err != nil {
			a.post(func() { a.err = err.Error() })
			return
		}
		if len(paths) == 0 {
			return
		}
		a.post(func() { a.agentAddFiles(tab, paths) })
	}()
}

// agentPaste handles a paste into the composer: a picture or files become
// attachments; plain text falls through to the field.
func (a *App) agentPaste(c *ui.Context, tab *Tab, text string) bool {
	data := c.Services().ReadClipboardData(transfer.PNG)
	if png, err := data.Read(transfer.PNG); err == nil && len(png) > 0 {
		a.agentAddImageBytes(tab, png)
		return true
	}
	files, _ := c.Services().ReadClipboardData(transfer.FileList, transfer.URIList).Files()
	if len(files) > 0 {
		a.agentAddFiles(tab, files)
		return true
	}
	if paths := existingFilePaths(text, a.projectPath(tab)); len(paths) > 0 {
		a.agentAddFiles(tab, paths)
		return true
	}
	return false
}

func (a *App) projectPath(tab *Tab) string {
	if project, ok := a.project(tab.ProjectID); ok {
		return project.Path
	}
	return ""
}

func formatCost(cost *acp.Cost) string {
	symbol := "$"
	if cost.Currency != "" && cost.Currency != "USD" {
		symbol = cost.Currency + " "
	}
	return symbol + trimFloat(cost.Amount)
}

func trimFloat(v float64) string {
	s := strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.4f", v), "0"), ".")
	if s == "" {
		return "0"
	}
	return s
}
