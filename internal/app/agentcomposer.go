package app

import (
	"encoding/base64"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/launch"
)

// agentComposerView is the one input card, on the empty page and in the
// conversation alike: the empty page's sheet, tall field and round send, with
// the conversation's model, effort and permission pickers merged into its foot
// row. tab is the cover session on the empty page, the live tab in the
// conversation, and nil on an empty page whose daemon is not up yet.
func (a *App) agentComposerView(c *ui.Context, tab *Tab) {
	p := a.palette
	tk := homeTokensFor(c.Theme().Dark)
	home := tab == nil || tab.cover
	working := tab != nil && (tab.agentStatus == acpservice.StatusRunning || tab.agentStatus == acpservice.StatusNeedsInput)
	// A startup or sign-in failure has no timeline entry of its own; say it
	// here, just above the input, rather than in a permanent status bar.
	if tab != nil && tab.agentError != "" {
		message := a.agentErrorText(tab)
		ui.Row(c).FillWidth().MaxWidth(agentColumnWidth).Gap(6).AlignItems(ui.Center).Children(func() {
			if svg := Chrome("alert"); svg != nil {
				ui.Icon(c, svg).Size(12, 12).TextColor(p.Red)
			}
			ui.Text(c, message).FontSize(11).TextColor(p.Red).Grow(1).MaxLines(2).Tooltip(message)
		})
	}
	card := ui.Column(c).FillWidth().MaxWidth(agentColumnWidth).Radius(homeCardRadius).
		Background(tk.Card).Border(homeCardBorder, tk.CardBorder).
		Shadow(0, homeCardShadowNearY, homeCardShadowNearBlur, 0, tk.CardShadowNear).
		Shadow(0, homeCardShadowFarY, homeCardShadowFarBlur, 0, tk.CardShadowFar)
	if card.FileDragOver() {
		card.Border(homeCardBorder, p.Brand)
	}
	if dropped := card.DroppedFiles(); len(dropped) > 0 {
		if tab != nil {
			a.agentAddFiles(tab, dropped)
		} else {
			a.addDraftAttachments(dropped)
		}
	}
	card.Children(func() {
		if home {
			// Plan 3 progressive disclosure: workspace + worktree badges on top,
			// one identity capsule and the permission pill in the foot.
			ui.Row(c).FillWidth().Padding(8, homeCardPadR, 0, homeCardPadL).Gap(homeChipGap).AlignItems(ui.Center).Children(func() {
				a.workspacePicker(c)
				a.newWorktreeChip(c)
				ui.Spacer(c)
				ui.Text(c, t("⌘K 快捷指令", "⌘K commands")).FontSize(10.5).TextColor(p.Faint)
			})
		}
		ui.Column(c).FillWidth().Padding(homeCardPadY, homeCardPadR, homeCardPadB, homeCardPadL).Gap(homeInputGap).Children(func() {
			if tab != nil {
				a.agentAttachmentRow(c, tab)
			} else {
				a.draftAttachmentsRow(c)
			}
			draft := &a.draft
			if tab != nil {
				draft = &tab.agentDraft
			}
			placeholder := t("给 Agent 发消息，/ 命令，@ 文件…", "Message the agent, / commands, @ files…")
			if home {
				placeholder = t("描述任务，/ 调用命令，@ 引用文件", "Describe a task, / for commands, @ for files")
			}
			// Keyed so the menus mounting above never renumber the field and drop
			// its focus: an unkeyed sibling shift steals the keyboard mid-type.
			input := ui.TextAreaBase(c.Key("agent-draft"), draft).Lines(homeInputMinLines, homeInputMaxLines).
				FontSize(homeInputFont).LineHeight(homeInputLineHeight).FillWidth().
				Placeholder(placeholder).PlaceholderColor(tk.Placeholder)
			// The panel hangs off the whole card, so mygo counts a press inside the
			// card (the draft field included) as inside the popover and keeps it open.
			// Typing is the intent to leave: a press on the field closes the menu.
			if a.cascaderOpen && input.Pressed() {
				a.cascaderOpen = false
			}
			input.OnPaste(func(text string) bool {
				if tab != nil {
					return a.agentPaste(c, tab, text)
				}
				return a.homePaste(c, text)
			})
			if tab != nil {
				input.OnTextKey(func(k ui.TextKey) bool { return a.agentMenuKey(tab, k) })
				if tab.agentRefocus {
					input.Focus()
					tab.agentRefocus = false
				}
				a.agentSlashMenu(c, tab, input)
				a.agentMentionMenu(c, tab, input)
				tab.agentMenuReveal = false
			}
			// The pickers live at the foot of the input, where the eye lands before
			// sending: the agent and the rewrite on the empty page, the session's
			// model, effort and permission in both.
			// Wrap: on a narrow column the pickers flow to a second line instead of
			// crushing the send button to zero width.
			ui.Row(c).FillWidth().Gap(homeChipGap).AlignItems(ui.Center).Children(func() {
				// Chips wrap inside their own box: a narrow column flows them to a
				// second line there instead of pushing the send button off the right
				// edge or onto a left-packed second row.
				ui.Row(c).Grow(1).Wrap().Gap(homeChipGap).AlignItems(ui.Center).Children(func() {
					if tab != nil {
						a.agentAttachButton(c, tab)
					} else {
						a.homeAttachButton(c, tk)
					}
					if home {
						a.composerIdentityCapsule(c, tk, tab, card)
						a.agentPermissionButton(c, tab)
						a.homeRewriteButton(c, tk)
					} else {
						// Always drawn: the pickers fall back to defaults until the agent's
						// own options arrive, so the foot never shows a hole.
						a.composerIdentityCapsule(c, tk, tab, card)
						a.agentPermissionButton(c, tab)
					}
				})
				if tab != nil && tab.agentUsage != nil && tab.agentUsage.Size > 0 {
					tip := t("上下文用量", "Context usage")
					if tab.agentUsage.Cost != nil {
						tip += " · " + formatCost(tab.agentUsage.Cost)
					}
					ui.Text(c, agentTokens(tab.agentUsage)).FontSize(10.5).TextColor(p.Faint).Tooltip(tip)
				}
				if working {
					stop := ui.ButtonBase(c).Width(homeSendSize).Height(homeSendSize).Radius(homeSendSize / 2).Shrink(0).
						Background(p.Red).Label(t("停止", "Stop"))
					stop.Children(func() {
						ui.Box(c).Width(12).Height(12).Radius(2).Background(ui.RGB(255, 255, 255))
					})
					if stop.Clicked() {
						a.agentStop(tab)
					}
					return
				}
				empty := strings.TrimSpace(*a.homeDraft()) == "" && len(a.draftAttachments) == 0 && len(a.draftImages) == 0 && len(a.draftPasted) == 0
				if tab != nil {
					empty = strings.TrimSpace(tab.agentDraft) == "" && len(tab.agentAttachments) == 0 && tab.agentSlashCmd == "" && len(tab.agentPasted) == 0
				}
				fill, glyph := tk.SendFill, tk.SendGlyph
				if empty {
					fill, glyph = tk.SendIdleFill, tk.SendIdleGlyph
				}
				send := ui.ButtonBase(c).Width(homeSendSize).Height(homeSendSize).
					Radius(homeSendSize / 2).Shrink(0).Background(fill).Label(t("发送", "Send"))
				send.Children(func() {
					if svg := Chrome("arrow-up"); svg != nil {
						ui.Icon(c, svg).Size(homeSendGlyph, homeSendGlyph).TextColor(glyph)
					}
				})
				if !empty && send.Clicked() {
					switch {
					case tab == nil:
						a.startDraft()
					case tab.cover:
						a.sendCover(tab)
					default:
						a.agentSend(tab)
					}
				}
			})
		})
	})
	// Status notes ("uploading remote component", "remote component updated")
	// sit below the whole card: inside it they stole foot width and wrapped
	// the send button onto a second line.
	note := a.status
	if a.rewriteNote != "" {
		note = a.rewriteNote
	}
	if home && note != "" {
		ui.Row(c).FillWidth().MaxWidth(agentColumnWidth).Margin(6, 0, 0, 0).Children(func() {
			// A quiet pill rather than bare type: the platform spinner while
			// the remote bootstrap runs, the note glyph otherwise.
			ui.Row(c).Gap(6).AlignItems(ui.Center).Padding(4, 10, 4, 10).
				Radius(homeChipRadius).Background(tk.Chip).Children(func() {
				host := ""
				if pr, ok := a.project(a.activeProject); ok {
					host = pr.Remote
				}
				if _, _, busy := a.remoteProgressFor(host); busy {
					ui.Spinner(c).FontSize(12).Label(note)
				} else if svg := Chrome("note"); svg != nil {
					ui.Icon(c, svg).Size(12, 12).TextColor(tk.Muted)
				}
				ui.Text(c, note).FontSize(homeNoteFont).TextColor(tk.Muted).MaxLines(1).Ellipsis("…").Tooltip(note)
			})
		})
	}
	if home && c.Shortcut(ui.Cmd, ui.KeyV) {
		a.homePaste(c, "")
	}
	if tab != nil && c.Shortcut(ui.Cmd, ui.KeyEnter) {
		if tab.cover {
			a.sendCover(tab)
		} else {
			a.agentSend(tab)
		}
	}
}

// agentPermissionButton is the permission control: the agent's own modes when
// it offers them, otherwise a client-side auto-approve switch (DeepSeek Harness
// offers no native mode). An agent with its own modes needs no client switch.
func (a *App) agentPermissionButton(c *ui.Context, tab *Tab) {
	if tab == nil {
		tab = &Tab{} // no session yet: the client-side default still draws
	}
	p := a.palette
	// Permission presets are agent-specific: some agents advertise them as a
	// "mode" config option, others as session modes. Use whichever is populated.
	native, hasNative := acp.FindConfig(tab.agentConfig, "mode")
	hasNative = hasNative && len(native.Options) > 0
	hasModes := len(tab.agentModes) > 0
	label := t("逐次确认", "Ask each time")
	if hasNative {
		label = configValueName(native, native.CurrentValue)
	} else if hasModes {
		label = tab.agentCurrentMode
		for _, m := range tab.agentModes {
			if m.ID == tab.agentCurrentMode {
				label = m.Name
			}
		}
	} else if tab.agentAutoApprove {
		label = t("自动允许", "Auto-approve")
	}
	button := ui.ButtonBase(c).Height(32).Padding(0, 10).Gap(6).Radius(10).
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
				if m.Item(name).Checked(v.Value == native.CurrentValue).Chosen() {
					a.agentSetConfig(tab, native.ID, v.Value)
				}
			}
		} else if hasModes {
			for _, mode := range tab.agentModes {
				if m.Item(mode.Name).Checked(mode.ID == tab.agentCurrentMode).Chosen() {
					a.agentSetConfig(tab, "mode", mode.ID)
				}
			}
		} else {
			if m.Item(t("逐次确认", "Ask each time")).Checked(!tab.agentAutoApprove).Chosen() {
				a.agentSetAutoApprove(tab, false)
			}
			if m.Item(t("自动允许", "Auto-approve")).Checked(tab.agentAutoApprove).Chosen() {
				a.agentSetAutoApprove(tab, true)
			}
		}
	})
}

// composerIdentityCapsule shows the settled identity (agent · model · thought)
// as one read-mostly capsule; clicking it opens the cascader: agent first, then
// the model and thought columns the chosen agent reports. Before the agent
// session reports its options the capsule shows the agent alone — no fake
// "default" segments.
func (a *App) composerIdentityCapsule(c *ui.Context, tk homeTokens, tab *Tab, card ui.Element) {
	kind, label := a.draftAgentKind(), a.draftAgentName()
	if tab != nil && !tab.cover {
		kind, label = tab.AgentKind, tab.AgentName
	}
	button := ui.ButtonBase(c).Height(32).Padding(0, 10).Gap(6).Radius(10).Shrink(0).
		Label(label).Border(1, ui.RGBA(24, 24, 27, 0))
	if a.cascaderOpen {
		button.Background(tk.Card).Border(1, ui.RGBA(24, 24, 27, 0.14)).
			Shadow(0, 2, 6, 0, ui.RGBA(15, 23, 42, 0.05))
	} else {
		button.Background(tk.Chip)
		if button.Hovered() {
			button.Background(tk.Hover)
		}
	}
	button.Children(func() {
		AgentMark(c, kind, 16, agentColor(a.palette, agentsession.AgentKind(kind)))
		ui.Text(c, label).FontSize(12).FontWeight(500).TextColor(tk.Text)
		if tab != nil {
			for _, cat := range []string{"model", "thought_level"} {
				if opt, ok := acp.FindConfig(tab.agentConfig, cat); ok && len(opt.Options) > 0 {
					sep := "·"
					if cat == "model" {
						sep = "/"
					}
					ui.Text(c, sep).FontSize(12).TextColor(tk.Placeholder)
					full := configValueName(opt, opt.CurrentValue)
					shown, weight, color := full, 500, tk.Muted
					if cat == "model" {
						shown, weight, color = modelDisplayName(full), 600, tk.Text
					}
					ui.Text(c, shown).FontSize(12).FontWeight(weight).TextColor(color).
						MaxWidth(140).SingleLine().Ellipsis("…").Tooltip(full)
				}
			}
		}
		chev := "chevron-down"
		if a.cascaderOpen {
			chev = "chevron-up"
		}
		if svg := Chrome(chev); svg != nil {
			ui.Icon(c, svg).Size(14, 14).TextColor(tk.Muted)
		}
	})
	if button.Clicked() {
		a.cascaderOpen = !a.cascaderOpen
	}
	// The design anchors the panel to the whole card, not the capsule: same
	// width, 10px below it (dir-down), so long model ids never truncate early.
	ui.PopoverBase(c, card, &a.cascaderOpen, func(panel ui.Element) {
		panel.AttachTo(card, ui.AnchorBottomStart, ui.AnchorTopStart).Margin(10, 0, 0, 0)
		if a.composerCascader(c, tab, card) {
			if w := card.Bounds().W; w > 0 {
				panel.Width(w)
			}
		}
	})
}

// modelDisplayName drops the provider prefix ("xiaoduo/...") agents put in model
// ids; the capsule and the columns show the model alone, tooltip carries all.
func modelDisplayName(s string) string {
	if i := strings.LastIndex(s, "/"); i >= 0 && i+1 < len(s) {
		return s[i+1:]
	}
	return s
}

// thoughtDescription is the thinking column's hint line, the design's token
// budgets; providers that describe a level themselves win over the gloss.
func thoughtDescription(v acp.ConfigValue) string {
	switch strings.ToLower(v.Value) {
	case "default":
		return t("自动平衡", "Auto balance")
	case "low":
		return "~2k tokens"
	case "medium":
		return "~8k tokens"
	case "high":
		return "~24k tokens"
	case "xhigh":
		return "~48k tokens"
	case "max":
		return t("无上限深度推理", "Unlimited deep reasoning")
	}
	return v.Description
}

// cascaderBodyH sizes the column bodies for the side AttachTo will land on:
// below the card while it fits (120 body + 82 chrome), above it once flipped.
func cascaderBodyH(winH, cardY, cardH float32) float32 {
	below := winH - cardY - cardH - 10
	avail := below
	if below < 120+82 {
		avail = cardY - 10
	}
	return min(max(avail-82, 120), 256)
}

func (a *App) composerCascader(c *ui.Context, tab *Tab, card ui.Element) bool {
	p := a.popoverPalette()
	// The reference's selection is a 5% ink wash, not the theme chip plate;
	// dark grounds take the same wash in white.
	sel, hov := ui.RGBA(24, 24, 27, 0.05), ui.RGBA(24, 24, 27, 0.035)
	if p.Dark {
		sel, hov = ui.RGBA(255, 255, 255, 0.10), ui.RGBA(255, 255, 255, 0.06)
	}
	cfg := []acp.ConfigOption(nil)
	if tab != nil {
		cfg = tab.agentConfig
	}
	key := strings.Join(a.composerAgents(), ",")
	if len(cfg) == 0 {
		cfg = a.cascaderCfg[key]
	} else {
		if a.cascaderCfg == nil {
			a.cascaderCfg = map[string][]acp.ConfigOption{}
		}
		a.cascaderCfg[key] = cfg
	}
	lookup := func(cat string) (acp.ConfigOption, bool) {
		return acp.FindConfig(cfg, cat)
	}
	modelOpt, loaded := lookup("model")
	loaded = loaded && len(modelOpt.Options) > 0
	// A live session's agent is fixed: its cascader drops the agent column.
	withAgent := tab == nil || tab.cover
	// Short windows: shrink the column bodies so the footer stays on screen
	// (the design's 256px cap). AttachTo flips the panel above the card when
	// it cannot fit below, so measure the side it will actually land on.
	bodyH := float32(256)
	if a.win != nil {
		if cb := card.Bounds(); cb.H > 0 {
			bodyH = cascaderBodyH(float32(a.win.Bounds().Height), cb.Y, cb.H)
		}
	}
	// column is one grid track: head band over a scrolling body, hairline on
	// its left edge running the full panel height like the reference table.
	column := func(caption string, width float32, grow, leftRule bool, headRight func(), body func()) {
		// The track's wrapper row must carry the grow, not just the inner
		// column: an auto-width wrapper leaves the panel's spare width blank.
		wrap := ui.Row(c).AlignItems(ui.Stretch)
		if grow {
			wrap.Grow(1)
		}
		wrap.Children(func() {
			if leftRule {
				ui.Box(c).Width(1).Background(p.Hairline)
			}
			col := ui.Column(c)
			if grow {
				col.Grow(1)
			} else {
				col.Width(width)
			}
			col.Children(func() {
				ui.Row(c).FillWidth().Padding(8, 14).AlignItems(ui.Center).Children(func() {
					ui.Text(c, caption).FontSize(11).FontWeight(500).TextColor(p.Faint)
					if headRight != nil {
						ui.Spacer(c)
						headRight()
					}
				})
				ui.Box(c).FillWidth().Height(1).Background(p.Hairline)
				body()
			})
		})
	}
	// check reserves its 15px slot on every row so titles never shift when the
	// selection moves; only the confirmed row draws the tick.
	check := func(on bool) {
		ui.Box(c).Width(15).Height(15).Shrink(0).Children(func() {
			if on {
				if svg := Chrome("check"); svg != nil {
					ui.Icon(c, svg).Size(14, 14).TextColor(p.Ink)
				}
			}
		})
	}
	optionRow := func(name, sub string, monoSub, current bool, pick func()) {
		row := ui.Row(c).FillWidth().Padding(8, 10).Gap(8).Radius(10).AlignItems(ui.Center).Tooltip(name)
		if current {
			row.Background(sel)
		} else if row.Hovered() {
			row.Background(hov)
		}
		row.Children(func() {
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				title := ui.Text(c, name).FontSize(13).SingleLine().Ellipsis("…")
				if current {
					title.FontWeight(600).TextColor(p.Ink)
				} else {
					title.FontWeight(500).TextColor(p.Muted)
				}
				if sub != "" {
					st := ui.Text(c, sub).FontSize(10.5).TextColor(p.Faint).SingleLine().Ellipsis("…")
					if monoSub {
						st.Font(homeMonoFont)
					}
				}
			})
			check(current)
		})
		if row.Clicked() {
			pick()
		}
	}
	agentRow := func(kind, name string, on bool) {
		row := ui.Row(c).FillWidth().Padding(8, 10, 8, 14).Radius(10).AlignItems(ui.Stretch).Tooltip(name)
		if on {
			row.Background(sel)
		} else if row.Hovered() {
			row.Background(hov)
		}
		row.Children(func() {
			// The design's selected bar hugs the row's left edge: stretch it
			// minus 8px top/bottom and pull it out through the padding.
			bar := ui.Box(c).Width(2.5).Radius(2).Margin(8, 0, 8, -10).Shrink(0)
			if on {
				bar.Background(p.Ink)
			}
			ui.Row(c).Grow(1).Gap(9).AlignItems(ui.Center).Children(func() {
				AgentMark(c, kind, 16, agentColor(p, agentsession.AgentKind(kind)))
				nm := ui.Text(c, name).FontSize(13).Grow(1).SingleLine().Ellipsis("…")
				if on {
					nm.FontWeight(600).TextColor(p.Ink)
				} else {
					nm.FontWeight(500).TextColor(p.Muted)
				}
			})
		})
		if row.Clicked() {
			a.toggleAgent(kind)
			a.syncCoverSession()
		}
	}
	ui.Column(c).FillWidth().Background(p.Surface).Radius(16).Clip().
		Border(1, ui.RGBA(15, 23, 42, 0.08)).
		Shadow(0, 20, 48, 0, ui.RGBA(15, 23, 42, 0.14)).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Stretch).Children(func() {
			if withAgent {
				column("Agent", 156, false, false, nil, func() {
					chosen := a.composerAgents()
					enabled := a.enabledBuiltinKinds()
					ui.Scroll(c).Height(bodyH).FillWidth().Children(func() {
						ui.Column(c).FillWidth().Padding(6).Gap(2).Children(func() {
							if len(enabled) == 0 && len(a.customAgents()) == 0 {
								row := ui.Row(c).Height(32).Padding(0, 8).Radius(10).AlignItems(ui.Center)
								if row.Hovered() {
									row.Background(hov)
								}
								row.Children(func() {
									ui.Text(c, t("没有启用的 Agent，去设置…", "No agents enabled — open Settings…")).FontSize(12).TextColor(p.Muted)
								})
								if row.Clicked() {
									a.cascaderOpen = false
									a.openAgentSettings()
								}
								return
							}
							for _, name := range enabled {
								if agent, err := launch.Builtin(launch.Kind(name)); err == nil {
									agentRow(name, agent.Name, slices.Contains(chosen, name))
								}
							}
							for _, definition := range a.customAgents() {
								agentRow(customAgentKind(definition.ID), definition.Name, slices.Contains(chosen, customAgentKind(definition.ID)))
							}
						})
					})
				})
			}
			if loaded || !withAgent {
				column(t("模型", "Model"), 0, true, withAgent, func() {
					if loaded {
						ui.Text(c, strconv.Itoa(len(modelOpt.Options))+t(" 个可用", " available")).
							Font(homeMonoFont).FontSize(10).TextColor(p.Faint)
					}
				}, func() {
					ui.Scroll(c).Height(bodyH).FillWidth().Children(func() {
						ui.Column(c).FillWidth().Padding(6).Gap(2).Children(func() {
							if !loaded {
								ui.Text(c, t("等待 Agent 上报模型选项…", "Waiting for the agent to report models…")).
									FontSize(12).TextColor(p.Faint).Padding(8, 10)
								return
							}
							for _, v := range modelOpt.Options {
								name := v.Name
								if name == "" {
									name = acp.HumanValue(v.Value)
								}
								optionRow(modelDisplayName(name), strings.Trim(v.Value, "\""), true, v.Value == modelOpt.CurrentValue, func() {
									if tab != nil {
										a.agentSetConfig(tab, modelOpt.ID, v.Value)
									}
								})
							}
						})
					})
				})
				column(t("思考等级", "Thinking"), 152, false, true, nil, func() {
					ui.Scroll(c).Height(bodyH).FillWidth().Children(func() {
						ui.Column(c).FillWidth().Padding(6).Gap(2).Children(func() {
							if !loaded {
								ui.Text(c, t("等待 Agent 上报思考选项…", "Waiting for the agent to report thinking…")).
									FontSize(12).TextColor(p.Faint).Padding(8, 10)
								return
							}
							if opt, ok := lookup("thought_level"); ok && len(opt.Options) > 0 {
								for _, v := range opt.Options {
									name := v.Name
									if name == "" {
										name = acp.HumanValue(v.Value)
									}
									optionRow(name, thoughtDescription(v), false, v.Value == opt.CurrentValue, func() {
										if tab != nil {
											a.agentSetConfig(tab, opt.ID, v.Value)
											a.cascaderOpen = false
										}
									})
								}
								return
							}
							// Light models report no effort levels: the design shows a
							// confirmed Standard row plus a one-line explanation.
							optionRow("Standard", t("默认快速响应", "Default quick response"), false, true, func() {
								a.cascaderOpen = false
							})
							ui.Text(c, t("当前轻量模型无需配置思考预算，点击即可确认。", "This light model needs no thinking budget; click to confirm.")).
								FontSize(11).TextColor(p.Faint).Padding(8, 10).MaxLines(2)
						})
					})
				})
			}
		})
		ui.Box(c).FillWidth().Height(1).Background(p.Hairline)
		// Footer micro-status: the routing the capsule settles, copyable, plus
		// the keyboard legend. Tab/Enter is what mygo buttons actually do.
		ui.Row(c).FillWidth().Padding(8, 14).Gap(12).AlignItems(ui.Center).Background(p.Surface).Children(func() {
			routingKind := a.draftAgentKind()
			if !withAgent {
				routingKind = tab.AgentKind
			}
			routing := "Routing: " + routingKind
			if loaded {
				thought := "standard"
				if opt, ok := lookup("thought_level"); ok && len(opt.Options) > 0 {
					thought = strings.ToLower(opt.CurrentValue)
				}
				routing += " → " + strings.Trim(modelOpt.CurrentValue, "\"") + " · thinking=" + thought
			}
			ui.Text(c, routing).Font(homeMonoFont).FontSize(11).TextColor(p.Muted).
				Grow(1).SingleLine().Ellipsis("…").Tooltip(routing)
			copyBtn := ui.ButtonBase(c).Height(20).Padding(2, 7).Radius(6).Shrink(0).
				Background(p.Surface).Border(1, p.Hairline).Label(t("复制 ID", "Copy ID"))
			copyBtn.FontSize(10.5).TextColor(p.Muted).Children(func() {
				ui.Text(c, t("复制 ID", "Copy ID")).FontSize(10.5).TextColor(p.Muted)
			})
			if copyBtn.Hovered() {
				copyBtn.Background(p.Hover)
			}
			if copyBtn.Clicked() {
				c.WriteClipboard(routing)
			}
			ui.Text(c, t("Tab 导航 · Enter 确认", "Tab moves · Enter picks")).
				Font(homeMonoFont).FontSize(10).TextColor(p.Faint).Shrink(0)
		})
	})
	return loaded
}

// the picture itself is the chip, no name bar. Hovering floats a remove badge
// on its top-right corner.
func (a *App) attachmentImageTile(c *ui.Context, key, name, data string, remove, preview func()) {
	p := a.palette
	tile := ui.Column(c).Key(key).Label(name).Width(64).Height(64).Radius(10).Shrink(0).
		Padding(4).Background(p.Raised).Border(1, p.Hairline).Tooltip(name)
	tile.Children(func() {
		ui.Row(c).FillWidth().Height(14).AlignItems(ui.Center).Children(func() {
			ui.Spacer(c)
			close := ui.Row(c).Width(14).Height(14).Radius(7).Shrink(0).
				Label(t("移除图片", "Remove image")).AlignItems(ui.Center).Justify(ui.Center)
			if close.Hovered() {
				close.Background(p.Hover)
			}
			close.Children(func() {
				if svg := Chrome("x"); svg != nil {
					ui.Icon(c, svg).Size(8, 8).TextColor(p.Faint)
				}
			})
			if close.Clicked() {
				remove()
			}
		})
		thumb := ui.Row(c).FillWidth().Grow(1).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			if raw, err := decodeBase64(data); err == nil {
				if src, err := ui.DecodeImage(raw); err == nil {
					ui.Image(c, src).Width(52).Height(40).Fit(ui.Contain).Radius(4)
				}
			}
		})
		if thumb.Clicked() {
			preview()
		}
	})
}

// agentAttachmentRow shows what the message will carry, each removable.
func (a *App) agentAttachmentRow(c *ui.Context, tab *Tab) {
	if len(tab.agentAttachments) == 0 && tab.agentSlashCmd == "" && len(tab.agentPasted) == 0 {
		return
	}
	p := a.palette
	remove, removePasted := -1, -1
	ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
		if tab.agentSlashCmd != "" {
			chip := ui.Row(c).Key("agent-slashcmd").Gap(5).Height(26).Padding(0, 7).
				Radius(7).AlignItems(ui.Center).Background(p.Chip).Tooltip("/" + tab.agentSlashCmd)
			if chip.Hovered() {
				chip.Background(p.ChipHover)
			}
			chip.Children(func() {
				if svg := Chrome("terminal"); svg != nil {
					ui.Icon(c, svg).Size(12, 12).TextColor(p.Faint)
				}
				ui.Text(c, "/"+tab.agentSlashCmd).FontSize(10.5).TextColor(p.Muted).MaxWidth(150).SingleLine().Ellipsis("…")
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
					tab.agentSlashCmd = ""
				}
			})
		}
		for i, txt := range tab.agentPasted {
			a.pastedTextChip(c, fmt.Sprintf("agent-pasted:%d", i), txt, func() { removePasted = i })
		}
		for i, att := range tab.agentAttachments {
			if att.IsImage {
				a.attachmentImageTile(c, "agent-att:"+att.Name, att.Name, att.Data, func() { remove = i }, func() { a.previewAttachmentData(att.Name, att.Data, att.MimeType) })
				continue
			}
			chip := ui.Row(c).Key("agent-att:"+att.Name).Gap(5).Height(26).Padding(0, 7).
				Radius(7).AlignItems(ui.Center).Background(p.Chip).Tooltip(att.Name)
			if chip.Hovered() {
				chip.Background(p.ChipHover)
			}
			chip.Children(func() {
				if svg := Chrome("note"); svg != nil {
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
	if removePasted >= 0 && removePasted < len(tab.agentPasted) {
		tab.agentPasted = slices.Delete(tab.agentPasted, removePasted, removePasted+1)
	}
}

// slashMatches is the command menu's answer for the draft's leading "/word".
func (a *App) slashMatches(tab *Tab) ([]acp.Command, string) {
	if len(tab.agentCommands) == 0 || !strings.HasPrefix(tab.agentDraft, "/") {
		return nil, ""
	}
	query := strings.TrimPrefix(tab.agentDraft, "/")
	if i := strings.IndexAny(query, " \n"); i >= 0 {
		query = query[:i]
	}
	query = strings.ToLower(query)
	search := strings.ToLower(strings.TrimSpace(tab.slashSearch))
	var matches []acp.Command
	for _, cmd := range tab.agentCommands {
		name := strings.ToLower(cmd.Name)
		if query != "" && !strings.Contains(name, query) {
			continue
		}
		if search != "" && !strings.Contains(name, search) &&
			!strings.Contains(strings.ToLower(cmd.Description), search) {
			continue
		}
		matches = append(matches, cmd)
	}
	return matches, query
}

// slashGroup is the header a command row falls under: its namespace prefix,
// or one shared bucket for flat names, mirroring the model picker's groups.
func slashGroup(name string) string {
	if i := strings.IndexAny(name, "/:"); i > 0 {
		return name[:i]
	}
	return t("命令", "Commands")
}

// agentSlashMenu lists the commands matching a draft that begins with "/":
// every match, wheel-scrollable, with the arrow-key highlight revealed.
func (a *App) agentSlashMenu(c *ui.Context, tab *Tab, anchor ui.Element) {
	// Any edit lifts an Escape dismissal: deleting the trigger and retyping it
	// lands on the same draft string, which must reopen the menu.
	if tab.agentMenuEsc != "" && tab.agentDraft != tab.agentMenuEsc {
		tab.agentMenuEsc = ""
	}
	matches, query := a.slashMatches(tab)
	if len(matches) == 0 || tab.agentMenuEsc == tab.agentDraft {
		return
	}
	if key := query + "\x00" + tab.slashSearch; tab.agentSlashQuery != key {
		tab.agentSlashQuery, tab.agentSlashSel = key, 0
	}
	tab.agentSlashSel = clampMenuSel(tab.agentSlashSel, len(matches))
	p := a.palette
	// A floating panel over the field: an inline list stretched the input card.
	open := true
	ui.PopoverBase(c, anchor, &open, func(panel ui.Element) {
		panel.Width(480).Padding(4).Radius(8).Background(p.Surface).Border(1, p.Edge).Shadow(0, 18, 48, 0, ui.RGBA(0, 0, 0, 0.28)).Clip()
		panel.AttachTo(anchor, ui.AnchorTopStart, ui.AnchorBottomStart).Margin(6, 0, 0, 0)
		ui.Column(c).FillWidth().Gap(2).Children(func() {
			// A plain input, not SearchField: the field box swallows OnTextKey, and
			// the menu must answer arrows and Enter from its search box too.
			ui.Row(c).FillWidth().Gap(6).Padding(4, 6).Radius(6).Background(p.Chip).AlignItems(ui.Center).Children(func() {
				if svg := Chrome("search"); svg != nil {
					ui.Icon(c, svg).Size(12, 12).TextColor(p.Faint)
				}
				in := ui.TextInputBase(c, &tab.slashSearch).Grow(1).FontSize(12).
					Placeholder(t("搜索命令…", "Search commands…")).PlaceholderColor(p.Faint).
					Label(t("搜索命令", "Search commands"))
				in.OnTextKey(func(k ui.TextKey) bool { return a.agentMenuKey(tab, k) })
			})
			ui.Scroll(c).MaxHeight(264).FillWidth().Padding(4).Gap(2).Children(func() {
				group := ""
				for i, cmd := range matches {
					if g := slashGroup(cmd.Name); g != group {
						group = g
						ui.Text(c, g).FontSize(10.5).TextColor(p.Faint).Padding(6, 8, 2, 8)
					}
					row := ui.Row(c).FillWidth().Gap(8).Padding(4, 6).Radius(6).AlignItems(ui.Center).Label(cmd.Name)
					switch {
					case i == tab.agentSlashSel:
						row.Background(p.Selection)
					case row.Hovered():
						row.Background(p.Hover)
					}
					row.Children(func() {
						ui.Text(c, "/"+cmd.Name).FontSize(12).TextColor(p.Ink).Shrink(0)
						ui.Text(c, cmd.Description).FontSize(11).TextColor(p.Faint).Grow(1).MaxLines(1).Ellipsis("…")
					})
					if i == tab.agentSlashSel && tab.agentMenuReveal {
						row.ScrollIntoView()
					}
					if row.Clicked() {
						a.agentPickSlash(tab, cmd)
					}
				}
			})
		})
	})
	if !open {
		tab.agentMenuEsc = tab.agentDraft
	}
}

func (a *App) agentPickSlash(tab *Tab, cmd acp.Command) {
	tab.agentSlashCmd, tab.agentDraft, tab.agentRefocus = cmd.Name, "", true
}

// agentPickMention takes a file out of the draft and into the attachment
// chips: the reference rides protected, not as editable "@path" text.
func (a *App) agentPickMention(tab *Tab, rel string, at int) {
	tab.agentDraft = tab.agentDraft[:at]
	tab.agentRefocus = true
	a.agentAddFiles(tab, []string{a.attachmentPath(tab.ProjectID, rel)})
}

// clampMenuSel keeps a highlight inside a menu that shrinks under it.
func clampMenuSel(i, n int) int {
	if i < 0 {
		return 0
	}
	if i >= n {
		return n - 1
	}
	return i
}

// agentMenuKey drives both composer menus from the field: arrows move the
// highlight, Enter takes it, Escape dismisses until the draft changes again.
func (a *App) agentMenuKey(tab *Tab, k ui.TextKey) bool {
	if k.Mods != 0 {
		return false
	}
	escaped := tab.agentMenuEsc == tab.agentDraft
	slash, _ := a.slashMatches(tab)
	slashOpen := len(slash) > 0 && !escaped
	mention, at := a.mentionMatches(tab)
	mentionOpen := len(mention) > 0
	switch k.Key {
	case ui.KeyDown, ui.KeyUp:
		step := 1
		if k.Key == ui.KeyUp {
			step = -1
		}
		switch {
		case slashOpen:
			tab.agentSlashSel = clampMenuSel(tab.agentSlashSel+step, len(slash))
			tab.agentMenuReveal = true
			return true
		case mentionOpen:
			tab.agentMentionSel = clampMenuSel(tab.agentMentionSel+step, len(mention))
			tab.agentMenuReveal = true
			return true
		}
	case ui.KeyEnter:
		if slashOpen {
			a.agentPickSlash(tab, slash[clampMenuSel(tab.agentSlashSel, len(slash))])
			return true
		}
		if mentionOpen {
			rel := mention[clampMenuSel(tab.agentMentionSel, len(mention))]
			a.agentPickMention(tab, rel, at)
			return true
		}
	case ui.KeyBackspace:
		// An empty draft has one caret position, so the last chip goes whole.
		if k.Text() == "" {
			if tab.agentSlashCmd != "" {
				tab.agentSlashCmd = ""
				return true
			}
			if n := len(tab.agentAttachments); n > 0 {
				tab.agentAttachments = tab.agentAttachments[:n-1]
				return true
			}
		}
	case ui.KeyEscape:
		if slashOpen || mentionOpen {
			tab.agentMenuEsc = tab.agentDraft
			return true
		}
	}
	return false
}

// agentMentionMenu lists project files matching a trailing "@query"; choosing
// one keeps the mention in the text and rides the same attachment chain as the
// picker, so remote files reach the agent as resource_link / image blocks.
// mentionMatches is the file menu's answer for the draft's trailing "@word".
func (a *App) mentionMatches(tab *Tab) ([]string, int) {
	query, at, ok := mentionQuery(tab.agentDraft)
	if !ok || tab.agentMenuEsc == tab.agentDraft {
		return nil, 0
	}
	project, ok := a.project(tab.ProjectID)
	if !ok {
		return nil, 0
	}
	data := a.panelsFor(project.ID)
	a.ensurePanels(project)
	if !data.loaded {
		return nil, 0
	}
	a.ensureFullFiles(project, data)
	return mentionFiles(data.files, query, tab.mentionSearch), at
}

func (a *App) agentMentionMenu(c *ui.Context, tab *Tab, anchor ui.Element) {
	matches, at := a.mentionMatches(tab)
	if len(matches) == 0 {
		return
	}
	if key := tab.agentDraft[at+1:] + "\x00" + tab.mentionSearch; tab.agentMentionQuery != key {
		tab.agentMentionQuery, tab.agentMentionSel = key, 0
		tab.mentionDirs = nil
	}
	tab.agentMentionSel = clampMenuSel(tab.agentMentionSel, len(matches))
	// A query or search flattens the tree open so every hit stays visible.
	filtering := tab.mentionSearch != "" || tab.agentDraft[at+1:] != ""
	p := a.palette
	open := true
	ui.PopoverBase(c, anchor, &open, func(panel ui.Element) {
		panel.Width(480).Padding(4).Radius(8).Background(p.Surface).Border(1, p.Edge).Shadow(0, 18, 48, 0, ui.RGBA(0, 0, 0, 0.28)).Clip()
		panel.AttachTo(anchor, ui.AnchorTopStart, ui.AnchorBottomStart).Margin(6, 0, 0, 0)
		ui.Column(c).FillWidth().Gap(2).Children(func() {
			ui.Row(c).FillWidth().Gap(6).Padding(4, 6).Radius(6).Background(p.Chip).AlignItems(ui.Center).Children(func() {
				if svg := Chrome("search"); svg != nil {
					ui.Icon(c, svg).Size(12, 12).TextColor(p.Faint)
				}
				in := ui.TextInputBase(c, &tab.mentionSearch).Grow(1).FontSize(12).
					Placeholder(t("搜索文件…", "Search files…")).PlaceholderColor(p.Faint).
					Label(t("搜索文件", "Search files"))
				in.OnTextKey(func(k ui.TextKey) bool { return a.agentMenuKey(tab, k) })
			})
			ui.Scroll(c).MaxHeight(264).FillWidth().Padding(4).Gap(2).Children(func() {
				var draw func(nodes []*mentionNode, depth int)
				draw = func(nodes []*mentionNode, depth int) {
					for _, n := range nodes {
						indent := 6 + float32(depth)*14
						if n.dir {
							openDir := filtering || tab.mentionDirs[n.rel]
							row := ui.Row(c).FillWidth().Gap(6).Padding(4, 6).PaddingStart(indent).Radius(6).AlignItems(ui.Center).Label(n.name)
							if row.Hovered() {
								row.Background(p.Hover)
							}
							row.Children(func() {
								chev := "chevron-right"
								if openDir {
									chev = "chevron-down"
								}
								if svg := Chrome(chev); svg != nil {
									ui.Icon(c, svg).Size(10, 10).TextColor(p.Faint)
								}
								if svg := FileIcon(n.name, true, openDir, p.Dark); svg != nil {
									ui.Image(c, svg).Size(14, 14)
								}
								ui.Text(c, n.name).FontSize(12).TextColor(p.Ink).Grow(1).SingleLine().Ellipsis("…")
							})
							if row.Clicked() {
								if tab.mentionDirs == nil {
									tab.mentionDirs = map[string]bool{}
								}
								tab.mentionDirs[n.rel] = !openDir
							}
							if openDir {
								draw(n.kids, depth+1)
							}
							continue
						}
						row := ui.Row(c).FillWidth().Gap(6).Padding(4, 6).PaddingStart(indent).Radius(6).AlignItems(ui.Center).Label(n.rel)
						switch {
						case matches[tab.agentMentionSel] == n.rel:
							row.Background(p.Selection)
						case row.Hovered():
							row.Background(p.Hover)
						}
						row.Children(func() {
							if svg := FileIcon(n.name, false, false, p.Dark); svg != nil {
								ui.Image(c, svg).Size(14, 14)
							}
							ui.Text(c, n.name).FontSize(12).TextColor(p.Ink).Grow(1).SingleLine().Ellipsis("…")
						})
						if matches[tab.agentMentionSel] == n.rel && tab.agentMenuReveal {
							row.ScrollIntoView()
						}
						if row.Clicked() {
							a.agentPickMention(tab, n.rel, at)
						}
					}
				}
				draw(mentionTree(matches), 0)
			})
		})
	})
	if !open {
		tab.agentMenuEsc = tab.agentDraft
	}
}

// mentionQuery finds the "@word" still being typed: an "@" glued to a word (an
// email) is not a mention, and a space ends the token, closing the menu.
func mentionQuery(draft string) (query string, at int, ok bool) {
	at = strings.LastIndex(draft, "@")
	if at < 0 {
		return "", 0, false
	}
	if at > 0 && !strings.ContainsRune(" \n\t(\"'", rune(draft[at-1])) {
		return "", 0, false
	}
	query = draft[at+1:]
	if strings.ContainsAny(query, " \n\t") {
		return "", 0, false
	}
	return query, at, true
}

// mentionFiles keeps tree paths containing the query, basename hits first,
// capped like the slash menu so a big tree stays a menu, not a wall.
func mentionFiles(files []string, query, search string) []string {
	q := strings.ToLower(query)
	s := strings.ToLower(strings.TrimSpace(search))
	var base, rest []string
	for _, f := range files {
		low := strings.ToLower(f)
		if q != "" && !strings.Contains(low, q) {
			continue
		}
		if s != "" && !strings.Contains(low, s) {
			continue
		}
		if strings.Contains(strings.ToLower(filepath.Base(f)), q) {
			base = append(base, f)
		} else {
			rest = append(rest, f)
		}
	}
	matches := append(base, rest...)
	// ponytail: 200-row ceiling; the tree scrolls, a virtual list is the upgrade
	// if a monorepo ever makes even the filtered tree slow.
	if len(matches) > 200 {
		matches = matches[:200]
	}
	return matches
}

// mentionNode is one folder or file of the file tree.
type mentionNode struct {
	name string
	rel  string
	dir  bool
	kids []*mentionNode
}

// mentionTree nests the flat matches into folders, directories first.
func mentionTree(rels []string) []*mentionNode {
	root := &mentionNode{dir: true}
	for _, rel := range rels {
		n := root
		parts := strings.Split(rel, "/")
		for i, part := range parts {
			var kid *mentionNode
			for _, k := range n.kids {
				if k.name == part {
					kid = k
					break
				}
			}
			if kid == nil {
				kid = &mentionNode{name: part, rel: strings.Join(parts[:i+1], "/"), dir: i < len(parts)-1}
				n.kids = append(n.kids, kid)
			}
			n = kid
		}
	}
	var sortKids func(n *mentionNode)
	sortKids = func(n *mentionNode) {
		sort.Slice(n.kids, func(i, j int) bool {
			if n.kids[i].dir != n.kids[j].dir {
				return n.kids[i].dir
			}
			return n.kids[i].name < n.kids[j].name
		})
		for _, k := range n.kids {
			sortKids(k)
		}
	}
	sortKids(root)
	return root.kids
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
// A remote project picks over the palette instead: the dialog only sees this
// Mac, whose files the remote agent cannot read.
func (a *App) agentPickFiles(tab *Tab) {
	if project, ok := a.project(tab.ProjectID); ok && project.Remote != "" {
		a.openFilePick(project, func(paths []string) { a.agentAddFiles(tab, paths) })
		return
	}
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

// pasteInlineMax caps what the editor buffer carries: mygo shapes a whole
// paragraph in one CoreText pass, so a megabyte paste freezes the window for
// seconds. Longer pastes ride as a chip and join the prompt at send.
const pasteInlineMax = 32 << 10

// pasteParaMax caps one paragraph: CoreText re-shapes the edited paragraph on
// every keystroke at roughly a millisecond per KB (measured on darwin), so a
// single 10KB line already stutters typing even under the total cap.
const pasteParaMax = 4 << 10

// longPaste reports whether a paste must ride as a chip: over the total cap,
// or carrying one paragraph too long to re-shape per keystroke.
func longPaste(text string) bool {
	if len(text) > pasteInlineMax {
		return true
	}
	for _, para := range strings.Split(text, "\n") {
		if len(para) > pasteParaMax {
			return true
		}
	}
	return false
}

// takeLongPaste stores an over-size paste as a send-time block instead of
// editor text, and reports whether it took it.
func (a *App) takeLongPaste(tab *Tab, text string) bool {
	if !longPaste(text) {
		return false
	}
	if tab != nil {
		tab.agentPasted = append(tab.agentPasted, text)
	} else {
		a.draftPasted = append(a.draftPasted, text)
	}
	return true
}

// pastedPrompt joins the send-time paste blocks after the typed draft.
func pastedPrompt(draft string, pasted []string) string {
	if len(pasted) == 0 {
		return draft
	}
	return strings.TrimSpace(draft + "\n\n" + strings.Join(pasted, "\n\n"))
}

// pastedTextChip is the chip an over-size paste rides as: name, size and a
// remove cross; the full text joins the prompt at send.
func (a *App) pastedTextChip(c *ui.Context, key, text string, remove func()) {
	p := a.palette
	label := t("粘贴的文本", "Pasted text") + " · " + pastedSize(len(text))
	chip := ui.Row(c).Key(key).Gap(5).Height(24).Padding(0, 7).Radius(7).
		AlignItems(ui.Center).Background(p.Chip).Tooltip(pastedPreview(text))
	if chip.Hovered() {
		chip.Background(p.ChipHover)
	}
	chip.Children(func() {
		if svg := Chrome("note"); svg != nil {
			ui.Icon(c, svg).Size(12, 12).TextColor(p.Faint)
		}
		ui.Text(c, label).FontSize(10.5).TextColor(p.Muted).MaxWidth(180).SingleLine().Ellipsis("…")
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
			remove()
		}
	})
}

func pastedSize(n int) string {
	if n >= 1<<20 {
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%.0f KB", float64(n)/1024)
}

// pastedPreview keeps the tooltip a snippet: a megabyte tooltip would shape
// the very text the chip exists to keep out of the layout.
func pastedPreview(text string) string {
	r := []rune(text)
	if len(r) > 200 {
		return string(r[:200]) + "…"
	}
	return text
}

// agentPaste handles a paste into the composer: a picture or files become
// attachments; plain text falls through to the field.
func (a *App) agentPaste(c *ui.Context, tab *Tab, text string) bool {
	if a.takeLongPaste(tab, text) {
		return true
	}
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

// homePaste takes a clipboard picture into the blank page's draft images: a
// remote empty page has no cover tab to hold attachments, so the draft carries
// them until a launch sends them with the first prompt.
func (a *App) homePaste(c *ui.Context, text string) bool {
	if a.takeLongPaste(nil, text) {
		return true
	}
	if png, err := c.Services().ReadClipboardData(transfer.PNG).Read(transfer.PNG); err == nil && len(png) > 0 && len(png) <= 8<<20 {
		go func() {
			data, mime := compressImage(png, "image/png")
			a.post(func() {
				a.draftImages = append(a.draftImages, agentAttachment{
					Name: t("粘贴的图片", "Pasted image"), IsImage: true,
					MimeType: mime, Data: base64.StdEncoding.EncodeToString(data),
				})
			})
		}()
		return true
	}
	return a.pasteClipboardAttachments(c, text)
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
