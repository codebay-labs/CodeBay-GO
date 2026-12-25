package app

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

// agentComposerView is the one input card, on the empty page and in the
// conversation alike: the empty page's sheet, tall field and round send, with
// the conversation's model, effort and permission pickers merged into its foot
// row. tab is the cover session on the empty page, the live tab in the
// conversation, and nil on an empty page whose daemon is not up yet.
func (a *App) agentComposerView(tab *Tab) {
	c := ui.Current()
	p := a.palette
	tk := homeTokensFor(p.Dark)
	home := tab == nil || tab.cover
	working := tab != nil && (tab.agentStatus == acpservice.StatusRunning || tab.agentStatus == acpservice.StatusNeedsInput)
	// A startup or sign-in failure has no timeline entry of its own; say it
	// here, just above the input, rather than in a permanent status bar.
	if tab != nil && tab.agentError != "" {
		message := a.agentErrorText(tab)
		ui.Row().Style(style.Width(style.Fill), style.MaxWidth(agentColumnWidth), style.Gap(6), style.Align(style.Center)).Children(func() {
			if svg := Chrome("alert"); svg != nil {
				ui.Icon(svg).Style(style.Width(12), style.Height(12), style.TextColor(p.Red))
			}
			ui.Text(message).Style(style.FontSize(11), style.TextColor(p.Red), style.Grow(1), style.MaxLines(2)).Tooltip(message)
		})
	}
	// Dual-surface approval bar, interactive elicitation prompt, and queued
	// follow-up chips sit directly above the composer so the user never has to
	// hunt through scrollback.
	if !home && tab != nil {
		a.agentComposerApprovalBar(tab)
		a.agentComposerElicitBar(tab)
		a.agentPendingPermissionBar(tab)
		a.agentComposerQueueBar(tab)
	}
	cardRadius := homeCardRadius
	padT, padR, padB, padL := homeCardPadY, homeCardPadR, homeCardPadB, homeCardPadL
	minLines, maxLines := homeInputMinLines, homeInputMaxLines
	inputFont, inputLineH := homeInputFont, homeInputLineHeight
	sendSize := homeSendSize
	if !home {
		// In an active conversation give the composer a comfortable 2–8 line
		// resting height so writing prompts feels natural without squeezing the transcript.
		cardRadius = 14
		padT, padR, padB, padL = 12, 14, 10, 14
		minLines, maxLines = 2, 8
		inputFont, inputLineH = agentBodyFont, conversationLineHeight
		sendSize = 30
	}
	embedded := a.mode() == workspace.Code && (!a.centerChat() || !home || c.Size().Peek().Width < 448)
	if embedded {
		padL, padR, padT, padB = 8, 8, 8, 8
		sendSize = 28
		cardRadius = 12
		if home {
			minLines = 2
			inputFont = agentBodyFont
		}
	}
	card := ui.Column().Style(style.Width(style.Fill), style.MaxWidth(agentColumnWidth), style.Radius(cardRadius), style.Background(tk.Card), style.BorderWidth(homeCardBorder), style.BorderColor(tk.CardBorder), style.Shadow(style.BoxShadow{X: 0, Y: homeCardShadowNearY, Blur: homeCardShadowNearBlur, Spread: 0, Color: tk.CardShadowNear}, style.BoxShadow{X: 0, Y: homeCardShadowFarY, Blur: homeCardShadowFarBlur, Spread: 0, Color: tk.CardShadowFar}))
	dragging := ui.NewSignal(false)
	card.OnFileDragOver(dragging.Set)
	card.Style(style.BorderColor(func() style.Color {
		if dragging.Get() {
			return p.Brand
		}
		return tk.CardBorder
	}))
	attach := func(paths []string) {
		if tab != nil {
			a.agentAddFiles(tab, paths)
		} else {
			a.addDraftAttachments(paths)
		}
	}
	card.OnFileDrop(attach)
	card.OnDragOver(func(file explorerFile, over bool) { dragging.Set(over && file.projectID == a.activeProject) })
	card.OnDrop(func(file explorerFile, _ ui.Point) {
		dragging.Set(false)
		if file.projectID == a.activeProject {
			attach([]string{a.attachmentPath(file.projectID, file.path)})
		}
	})
	// Observe only the breakpoints, so resizing never remounts the draft.
	measure := func() int {
		w := card.Bounds().W
		if w <= 0 {
			w = min(c.Size().Peek().Width, agentColumnWidth)
		}
		if working {
			w -= 68
		}
		switch {
		case w < 238:
			return 0
		case w < 360:
			return 1
		case w < 448:
			return 2
		default:
			return 3
		}
	}
	card.Children(func() {
		if home {
			watchUI(measure, func(size int) {
				// Workspace + worktree badges on top,
				// one identity capsule and the permission pill in the foot.
				ui.Row().Style(style.Width(style.Fill), style.Padding(8, padR, 0, padL), style.Gap(homeChipGap), style.Align(style.Center)).Children(func() {
					hint := size >= 3
					treeIcon := size < 2
					limit := []float32{55, 100, 130, 150}[size]
					a.workspacePicker(max(40, limit))
					a.newWorktreeChip(treeIcon)
					ui.Spacer()
					if hint {
						ui.Text(t("⌘K 快捷指令", "⌘K commands")).Style(style.FontSize(10.5), style.TextColor(p.Faint))
					}
				})
			})
		}
		ui.Column().Style(style.Width(style.Fill), style.Padding(padT, padR, padB, padL), style.Gap(homeInputGap)).Children(func() {
			if tab != nil {
				a.agentAttachmentRow(tab)
			} else {
				a.draftAttachmentsRow()
			}
			draft := &a.draft
			if tab != nil {
				draft = &tab.agentDraft
			}
			placeholder := t("给 Agent 发消息，/ 命令，@ 文件…", "Message the agent, / commands, @ files…")
			switch {
			case home:
				placeholder = t("描述任务，/ 调用命令，@ 引用文件", "Describe a task, / for commands, @ for files")
			case tab != nil && tab.agentRequest != nil:
				placeholder = t("上方有待处理审批（⌘↵ 允许 · ⌘⌫ 拒绝），也可继续输入排队…", "Approval pending above (⌘↵ allow · ⌘⌫ reject), or type to queue…")
			case tab != nil && tab.agentStatus == acpservice.StatusDormant:
				placeholder = t("输入消息自动恢复会话继续对话…", "Type a message to wake and resume this session…")
			case working:
				placeholder = t("运行中：Enter 加入跟进队列 · ⌘↵ 立即打断纠正…", "Running: Enter to queue · ⌘↵ to interrupt & steer…")
			}
			// Keyed so the menus mounting above never renumber the field and drop
			// its focus: an unkeyed sibling shift steals the keyboard mid-type.
			draftValue := bindUI(draft)
			if tab == nil {
				a.draftSignal = draftValue
				ui.OnCleanup(func() {
					if a.draftSignal == draftValue {
						a.draftSignal = nil
					}
				})
			}
			input := ui.TextAreaBase(draftValue)
			input.Lines(minLines, maxLines).
				Placeholder(bindStringUI(func() string {
					if hint := a.agentActiveNextHint(tab); hint != "" {
						return hint + "  ⇥ Tab"
					}
					if home && measure() < 2 {
						return t("描述任务，/ 命令，@ 文件", "Task, / commands, @ files")
					}
					return placeholder
				})).Key("agent-draft").
				Style(style.FontSize(inputFont), style.LineHeight(inputLineH), style.Width(style.Fill), style.PlaceholderColor(tk.Placeholder))
				// The panel hangs off the whole card, so mygo counts a press inside the
				// card (the draft field included) as inside the popover and keeps it open.
				// Typing is the intent to leave: a press on the field closes the menu.
			input.OnClick(func() {
				a.cascaderOpen = false
			})
			input.OnPaste(func(text string) bool {
				if tab != nil {
					return a.agentPaste(tab, text)
				}
				return a.homePaste(text)
			})
			if tab != nil {
				input.OnTextKey(func(k ui.TextKey) bool {
					if a.agentMenuKey(tab, k) {
						return true
					}
					if k.Mods == 0 && k.Key == ui.KeyTab && tab.agentDraft == "" {
						if hint := a.agentActiveNextHint(tab); hint != "" {
							tab.agentDraft = hint
							k.SetText(hint)
							n := utf8.RuneCountInString(hint)
							input.SetTextSelection(n, n)
							a.refreshModel()
							return true
						}
					}
					if k.Mods == 0 && k.Key == ui.KeyEscape && tab.agentDraft == "" {
						if hint := a.agentActiveNextHint(tab); hint != "" {
							tab.agentDismissedNextHint = hint
							a.refreshModel()
							return true
						}
					}
					return a.agentComposerKey(tab, k)
				})
				ui.AfterFrame(func() {
					if tab.agentRefocus {
						input.Focus()
						tab.agentRefocus = false
					}
				})
				watchUI(func() string {
					return fmt.Sprintf("%s\x00%t", tab.agentDraft, tab.agentMenuEsc == tab.agentDraft)
				}, func(string) {
					a.agentSlashMenu(tab, input.Element)
					a.agentMentionMenu(tab, input.Element)
				})
				tab.agentMenuReveal = false
			} else {
				input.OnTextKey(func(k ui.TextKey) bool {
					if k.Mods == 0 && k.Key == ui.KeyEnter && strings.TrimSpace(a.draft) != "" {
						a.startDraft()
						return true
					}
					return false
				})
			}
			ui.Box().Style(style.Width(style.Fill), style.Height(1), style.Background(p.Hairline))
			ui.Row().Style(style.Width(style.Fill), style.Gap(4), style.Align(style.Center)).Children(func() {
				ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Gap(4), style.Align(style.Center)).Children(func() {
					watchUI(measure, func(size int) {
						if size < 3 {
							a.compactComposerMenu(tab)
						} else {
							if tab != nil {
								a.agentAttachButton(tab)
							} else {
								a.homeAttachButton(tk)
							}
							if home {
								a.homeRewriteButton(tk)
							} else {
								a.agentRewriteButton(tk, tab)
							}
						}
						a.composerIdentityCapsule(tk, tab, card, size)
						a.permissionPicker(tab, size < 2)
					})
				})
				type sendState struct{ empty, tiny bool }
				watchUI(func() sendState {
					empty := strings.TrimSpace(draftValue.Peek()) == ""
					if tab != nil {
						empty = empty && len(tab.agentAttachments) == 0 && tab.agentSlashCmd == "" && len(tab.agentPasted) == 0
					} else {
						empty = empty && len(a.draftAttachments) == 0 && len(a.draftImages) == 0 && len(a.draftPasted) == 0
					}
					return sendState{empty, working && measure() == 0}
				}, func(status sendState) {
					empty := status.empty
					if working {
						if !empty {
							// Single clean split-action pill while running: click queues
							// (Enter), chevron offers immediate interrupt-and-steer (⌘↵).
							ui.Row().Style(style.Height(sendSize), style.Radius(sendSize/2), style.Background(p.Brand), style.Overflow(style.Clip), style.NoShrink(true), style.Align(style.Center)).Children(func() {
								queueBtn := ui.ButtonBase().Style(style.Height(sendSize), style.Padding(0, 6, 0, 10), style.NoShrink(true)).
									Label(t("加入队列", "Queue")).
									Tooltip(t("加入跟进队列 (Enter) · ⌘↵ 立即打断纠正", "Queue follow-up (Enter) · ⌘↵ interrupt & steer"))
								queueBtn.Children(func() {
									if status.tiny {
										ui.Icon(Chrome("list")).Style(style.Width(12), style.Height(12), style.TextColor(style.RGB(255, 255, 255)))
										return
									}
									ui.Text(t("排队", "Queue")).Style(style.FontSize(11), style.FontWeight(600), style.TextColor(style.RGB(255, 255, 255)))
								})
								queueBtn.OnClick(func() {
									a.agentQueueAdd(tab)
								})
								ui.Box().Style(style.Width(1), style.Height(14), style.Background(style.RGBA(255, 255, 255, 0.28)))
								more := ui.ButtonBase().Style(style.Height(sendSize), style.Padding(0, 7, 0, 5), style.NoShrink(true)).
									Label(t("发送方式", "Send mode")).Tooltip(t("选择排队或打断发送", "Queue or interrupt & steer"))
								more.Children(func() {
									if svg := Chrome("chevron-down"); svg != nil {
										ui.Icon(svg).Style(style.Width(10), style.Height(10), style.TextColor(style.RGBA(255, 255, 255, 0.9)))
									}
								})
								more.PopoverMenuButton(func(m *ui.Menu) {
									m.Item(t("加入跟进队列 (Enter)", "Queue after turn (Enter)")).OnClick(func() {
										a.agentQueueAdd(tab)
									})
									m.Item(t("立即打断并发送 (⌘⏎)", "Interrupt & steer now (⌘⏎)")).OnClick(func() {
										a.agentSteer(tab)
									})
								})
							})
						}
						stop := ui.ButtonBase().Style(style.Width(sendSize), style.Height(sendSize), style.Radius(sendSize/2), style.NoShrink(true), style.Background(p.Red)).Label(t("停止", "Stop")).Tooltip(t("停止当前轮次", "Stop current turn"))
						stop.Children(func() {
							ui.Box().Style(style.Width(10), style.Height(10), style.Radius(2), style.Background(style.RGB(255, 255, 255)))
						})
						stop.OnClick(func() {
							a.agentStop(tab)
						})
						return
					}
					fill, glyph := tk.SendFill, tk.SendGlyph
					if empty {
						fill, glyph = tk.SendIdleFill, tk.SendIdleGlyph
					}
					send := ui.ButtonBase().Style(style.Width(sendSize), style.Height(sendSize), style.Radius(sendSize/2), style.NoShrink(true), style.Background(fill)).Label(t("发送", "Send"))
					send.Children(func() {
						glyphSize := homeSendGlyph
						if !home {
							glyphSize = 14
						}
						if svg := Chrome("arrow-up"); svg != nil {
							ui.Icon(svg).Style(style.Width(glyphSize), style.Height(glyphSize), style.TextColor(glyph))
						}
					})
					send.OnClick(func() {
						if !empty {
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
		})
	})
	// Status notes ("uploading remote component", "Reply copied", "Queued...")
	// sit below the whole card so both the cover page and active conversations
	// surface clear feedback without stealing foot width.
	statusNote := func() string {
		if home {
			if a.rewriteNote != "" {
				return a.rewriteNote
			}
			return a.status
		}
		if tab == nil {
			return ""
		}
		if a.rewriteNote != "" {
			return a.rewriteNote
		}
		if tab.agentStatusNote != "" && time.Since(tab.agentStatusNoteAt) < 4*time.Second {
			c.After(500*time.Millisecond, a.ProbeFrame)
			return tab.agentStatusNote
		}
		return ""
	}
	remoteBusy := func() bool {
		host := ""
		if pr, ok := a.project(a.activeProject); ok {
			host = pr.Remote
		}
		_, _, busy := a.remoteProgressFor(host)
		return busy
	}
	watchUI(func() string {
		return fmt.Sprintf("%s|%t", statusNote(), remoteBusy())
	}, func(string) {
		note := statusNote()
		if note == "" {
			return
		}
		ui.Row().Style(style.Width(style.Fill), style.MaxWidth(agentColumnWidth), style.Margin(6, 0, 0, 0)).Children(func() {
			// A quiet pill rather than bare type: the platform spinner while
			// the remote bootstrap runs, the note glyph otherwise.
			ui.Row().Style(style.Gap(6), style.Align(style.Center), style.Padding(4, 10, 4, 10), style.Radius(homeChipRadius), style.Background(tk.Chip)).Children(func() {
				if home {
					if remoteBusy() {
						ui.Spinner().Style(style.FontSize(12)).Label(note)
					} else if svg := Chrome("note"); svg != nil {
						ui.Icon(svg).Style(style.Width(12), style.Height(12), style.TextColor(tk.Muted))
					}
				} else if svg := Chrome("check"); svg != nil {
					ui.Icon(svg).Style(style.Width(12), style.Height(12), style.TextColor(p.Green))
				}
				ui.Text(note).Style(style.FontSize(homeNoteFont), style.TextColor(tk.Muted), style.MaxLines(1), style.Ellipsis("…")).Tooltip(note)
			})
		})
	})
	if home {
		ui.Shortcut(ui.Cmd, ui.KeyV, func() {
			a.homePaste("")
		})
	}
	if !home && tab != nil && tab.agentRequest != nil {
		ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyEnter, func() {
			a.agentApproveAlways(tab)
			return
		})
		ui.Shortcut(ui.Cmd, ui.KeyEnter, func() {
			a.agentApprovePrimary(tab)
			return
		})
		ui.Shortcut(ui.Cmd, ui.KeyBackspace, func() {
			if strings.TrimSpace(tab.agentDraft) != "" {
				return
			}
			a.agentApprove(tab, "")
		})
	} else if tab != nil {
		ui.Shortcut(ui.Cmd, ui.KeyEnter, func() {
			switch {
			case tab.cover:
				a.sendCover(tab)
			case working:
				a.agentSteer(tab)
			default:
				a.agentSend(tab)
			}
		})
	}
}

func (a *App) agentPermissionButton(tab *Tab) {
	a.permissionPicker(tab, false)
}

func (a *App) permissionPicker(tab *Tab, iconOnly bool) {
	if tab != nil {
		watchUI(func() string {
			return fmt.Sprintf("%p|%v|%v|%v|%p|%v", tab, tab.agentConfig, tab.agentModes, tab.agentCurrentMode, tab.agentPendingPerm, a.mode())
		}, func(string) { a.permissionPickerView(tab, iconOnly) })
		return
	}
	a.permissionPickerView(tab, iconOnly)
}

func (a *App) permissionPickerView(tab *Tab, iconOnly bool) {
	if tab == nil {
		return
	}
	p := a.palette
	// Permission presets are agent-specific: some agents advertise them as a
	// "mode" config option, others as session modes. Use whichever is populated.
	native, hasNative := acp.FindConfig(tab.agentConfig, "mode")
	hasNative = hasNative && len(native.Options) > 0
	hasModes := len(tab.agentModes) > 0
	if !hasNative && !hasModes {
		return
	}
	label := ""
	if hasNative {
		label = permissionModeLabel(native.CurrentValue, configValueName(native, native.CurrentValue))
	} else {
		modeName := tab.agentCurrentMode
		for _, m := range tab.agentModes {
			if m.ID == tab.agentCurrentMode {
				modeName = m.Name
			}
		}
		label = permissionModeLabel(tab.agentCurrentMode, modeName)
	}
	compact := a.mode() == workspace.Code || (!tab.cover && tab.ID != "")
	h, padX, rad, maxW := float32(32), float32(10), float32(10), float32(140)
	if compact {
		h, padX, rad, maxW = 28, 8, 8, 96
	}
	if a.mode() == workspace.Code {
		maxW = 76
		padX = 6
	}
	hasPending := tab.agentPendingPerm != nil
	button := ui.ButtonBase().Style(style.Height(h), style.Padding(0, padX), style.Gap(5), style.Radius(rad), style.Background(p.Chip)).Label(t("权限", "Permissions"))
	if a.mode() == workspace.Code {
		button.Style(style.Shrink(0)).Tooltip(label)
	}
	if hasPending {
		pendingName := agentPendingPermissionLabel(tab, tab.agentPendingPerm)
		button.Tooltip(fmt.Sprintf(t("本轮结束后将切换为：%s", "Will switch to %s after current turn"), pendingName))
	}
	button.Style(style.Hover(style.Background(p.ChipHover)))
	button.Children(func() {
		if svg := Chrome("lock"); svg != nil {
			iconCol := p.Muted
			if hasPending {
				iconCol = p.Amber
			}
			ui.Icon(svg).Style(style.Width(11), style.Height(11), style.TextColor(iconCol))
		}
		if !iconOnly {
			ui.Text(label).Style(style.FontSize(agentChipFont), style.TextColor(p.Ink), style.MaxWidth(maxW), style.SingleLine(true), style.Ellipsis("…"))
		}
		if hasPending {
			ui.Box().Style(style.Width(5), style.Height(5), style.Radius(3), style.Background(p.Amber), style.NoShrink(true))
		}
		if svg := Chrome("chevron-down"); !iconOnly && svg != nil {
			ui.Icon(svg).Style(style.Width(10), style.Height(10), style.TextColor(p.Faint))
		}
	})
	button.PopoverMenuButton(func(m *ui.Menu) {
		if hasNative {
			for _, v := range native.Options {
				name := permissionModeLabel(v.Value, v.Name)
				if hasPending && tab.agentPendingPerm.Kind == "config" && tab.agentPendingPerm.Value == v.Value {
					name += t(" · 下轮生效", " · next turn")
				}
				m.Item(name).Checked(v.Value == native.CurrentValue).OnClick(func() {
					a.agentSetConfig(tab, native.ID, v.Value)
				})
			}
		} else {
			for _, mode := range tab.agentModes {
				name := permissionModeLabel(mode.ID, mode.Name)
				if hasPending && tab.agentPendingPerm.Kind == "mode" && tab.agentPendingPerm.Value == mode.ID {
					name += t(" · 下轮生效", " · next turn")
				}
				m.Item(name).Checked(mode.ID == tab.agentCurrentMode).OnClick(func() {
					a.agentSetConfig(tab, "mode", mode.ID)
				})
			}
		}
	})
}

// agentPendingPermissionLabel formats a PendingPermission into a user-facing name.
func agentPendingPermissionLabel(tab *Tab, perm *acpservice.PendingPermission) string {
	if perm == nil {
		return ""
	}
	switch perm.Kind {
	case "auto_approve":
		if perm.Enabled {
			return t("自动允许", "Auto-approve")
		}
		return t("逐次确认", "Ask each time")
	case "mode":
		if tab != nil {
			for _, m := range tab.agentModes {
				if m.ID == perm.Value && m.Name != "" {
					return permissionModeLabel(m.ID, m.Name)
				}
			}
		}
		return permissionModeLabel(perm.Value, "")
	case "config":
		if tab != nil {
			for _, opt := range tab.agentConfig {
				if opt.ID == perm.ConfigID || (perm.ConfigID == "" && (opt.Category == "mode" || opt.ID == "mode")) {
					if name := configValueName(opt, perm.Value); name != "" {
						if opt.Category == "mode" || opt.ID == "mode" {
							return permissionModeLabel(perm.Value, name)
						}
						return name
					}
				}
			}
		}
		return acp.HumanValue(perm.Value)
	}
	return perm.Value
}

// agentPendingPermissionBar shows a queued permission mode switch right above
// the composer, mirroring the follow-up queue bar: users can let it take effect
// on the next turn, interrupt the current turn to apply immediately, or cancel.
func (a *App) agentPendingPermissionBar(tab *Tab) {
	watchUI(func() string {
		if tab == nil {
			return ""
		}
		return fmt.Sprintf("%p|%v", tab.agentPendingPerm, tab.agentPendingPerm != nil)
	}, func(string) { a.agentPendingPermissionBarView(tab) })
}

func (a *App) agentPendingPermissionBarView(tab *Tab) {
	if tab == nil || tab.agentPendingPerm == nil {
		return
	}
	p := a.palette
	target := agentPendingPermissionLabel(tab, tab.agentPendingPerm)
	ui.Row().Style(style.Width(style.Fill), style.MaxWidth(agentColumnWidth), style.Padding(6, 10), style.Radius(agentCardRadius), style.Gap(8), style.Align(style.Center), style.Background(mixColor(p.Raised, p.Amber, 0.08)), style.BorderWidth(1), style.BorderColor(mixColor(p.Hairline, p.Amber, 0.35))).Children(func() {
		if svg := Chrome("lock"); svg != nil {
			ui.Icon(svg).Style(style.Width(12), style.Height(12), style.TextColor(p.Amber), style.NoShrink(true))
		}
		ui.Textf(t("权限将切换为 %s · 本轮结束后生效", "Permission switching to %s · applies next turn"), target).
			Style(style.FontSize(11), style.TextColor(p.Ink), style.Grow(1), style.SingleLine(true), style.Ellipsis("…"))
		nowBtn := ui.ButtonBase().Style(style.Height(22), style.Padding(0, 8), style.Radius(6), style.Background(p.Chip)).
			Label(t("立即生效", "Apply now")).Tooltip(t("打断当前轮次并立即切换权限", "Interrupt current turn and switch permissions now"))
		nowBtn.Style(style.Hover(style.Background(p.ChipHover)))
		nowBtn.Children(func() {
			ui.Text(t("立即打断生效", "Interrupt & apply")).Style(style.FontSize(10.5), style.FontWeight(style.Bold), style.TextColor(p.Brand))
		})
		nowBtn.OnClick(func() {
			a.agentPendingPermAction(tab, "apply_now")
		})
		cancelBtn := ui.ButtonBase().Style(style.Width(20), style.Height(20), style.Radius(5)).Label(t("取消权限切换", "Cancel permission switch"))
		cancelBtn.Style(style.Hover(style.Background(p.Hover)))
		cancelBtn.Children(func() {
			if svg := Chrome("x"); svg != nil {
				ui.Icon(svg).Style(style.Width(10), style.Height(10), style.TextColor(p.Faint))
			}
		})
		cancelBtn.OnClick(func() {
			a.agentPendingPermAction(tab, "cancel")
		})
	})
}

// coverModelLoadTimeout caps how long the cover picker spins waiting for an
// agent to report its models before showing a setup/retry prompt.
var coverModelLoadTimeout = 20 * time.Second

func (a *App) cascaderCacheKey() string {
	return a.activeRemoteHost() + "|" + strings.Join(a.composerAgents(), ",")
}

func (a *App) applyCascaderPick(tab *Tab, cacheKey, configID, value string) {
	if opts := a.cascaderCfg[cacheKey]; len(opts) > 0 {
		updated := append([]acp.ConfigOption(nil), opts...)
		for i := range updated {
			if updated[i].ID == configID {
				updated[i].CurrentValue = value
			}
		}
		a.cascaderCfg[cacheKey] = updated
	}
	if tab != nil {
		a.agentSetConfig(tab, configID, value)
	} else if a.runs != nil {
		if cur := a.runs.Get(a.activeTab); cur != nil && !cur.IsAgent() && cur.Term() == nil {
			if cur.pendingConfig == nil {
				cur.pendingConfig = map[string]string{}
			}
			cur.pendingConfig[configID] = value
		}
	}
	a.cascaderOpen = false
	a.refreshModel()
}

// composerIdentityCapsule shows the settled identity (agent · model · thought)
// as one read-mostly capsule; clicking it opens the cascader: agent first, then
// the model and thought options the chosen agent reports. Before the agent
// session reports its options the capsule shows the agent alone — no fake
// "default" segments.
func (a *App) composerIdentityCapsule(tk homeTokens, tab *Tab, card ui.Element, size int) {
	watchUI(func() string {
		cfg := []acp.ConfigOption(nil)
		if tab != nil {
			cfg = tab.agentConfig
		} else {
			cfg = a.cascaderCfg[a.cascaderCacheKey()]
		}
		return fmt.Sprintf("%p|%v|%s|%s|%v|%t", tab, cfg, a.draftAgentKind(), a.draftAgentName(), a.cascaderOpen, a.mode() == workspace.Code)
	}, func(string) { a.composerIdentityCapsuleView(tk, tab, card, size) })
}

func (a *App) composerIdentityCapsuleView(tk homeTokens, tab *Tab, card ui.Element, size int) {
	c := ui.Current()
	kind, label := a.draftAgentKind(), a.draftAgentName()
	if tab != nil && !tab.cover {
		kind, label = tab.AgentKind, tab.AgentName
	}
	button := ui.ButtonBase().Style(style.Height(28), style.Padding(0, 6), style.Gap(4), style.Radius(8), style.Shrink(1), style.MinWidth(0), style.MaxWidth(300), style.BorderWidth(1), style.BorderColor(style.RGBA(0, 0, 0, 0))).Label(label)
	if size == 0 {
		button.Style(style.Width(28), style.Padding(0), style.Justify(style.Center))
	} else if size < 3 {
		button.Style(style.Grow(1), style.MaxWidth(225))
	}
	if a.cascaderOpen {
		button.Style(style.Background(tk.Card), style.BorderWidth(1), style.BorderColor(style.RGBA(24, 24, 27, 0.14)), style.Shadow(style.BoxShadow{X: 0, Y: 2, Blur: 6, Spread: 0, Color: style.RGBA(15, 23, 42, 0.05)}))
	} else {
		button.Style(style.Background(tk.Chip))
		button.Style(style.Hover(style.Background(tk.Hover)))
	}
	button.Children(func() {
		AgentMark(kind, 14, agentColor(a.palette, agentsession.AgentKind(kind)))
		summary := label
		cfg := []acp.ConfigOption(nil)
		if tab != nil {
			cfg = tab.agentConfig
		} else {
			cfg = a.cascaderCfg[a.cascaderCacheKey()]
		}
		if len(cfg) > 0 {
			if opt, ok := acp.FindConfig(cfg, "model"); ok && len(opt.Options) > 0 {
				summary = modelDisplayName(configValueName(opt, opt.CurrentValue))
			}
			if opt, ok := acp.FindConfig(cfg, "thought_level"); ok && len(opt.Options) > 0 {
				summary += " · " + configValueName(opt, opt.CurrentValue)
			}
		}
		button.Tooltip(label + " / " + summary)
		if size == 0 {
			return
		}
		if size == 1 {
			summary = strings.TrimPrefix(summary, "Gemini ")
		}
		ui.Text(summary).Style(style.FontSize(11.5), style.FontWeight(500), style.TextColor(tk.Text), style.Shrink(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
		chev := "chevron-down"
		if a.cascaderOpen {
			chev = "chevron-up"
		}
		if svg := Chrome(chev); svg != nil {
			ui.Icon(svg).Style(style.Width(14), style.Height(14), style.TextColor(tk.Muted))
		}
	})
	button.OnClick(func() {
		a.cascaderOpen = !a.cascaderOpen
	})
	place := ui.Placement{Side: ui.SideTop, Align: style.Start, Offset: 8}
	if (tab == nil || tab.cover) && (a.mode() != workspace.Code || a.centerChat()) {
		place.Side = ui.SideBottom
	}
	ui.PopoverBase(card, bindUI(&a.cascaderOpen), func(panel ui.Element) {
		width := ui.NewSignal(composerPopoverWidth(card.Bounds().W, c.Size().Peek().Width))
		ui.OnFrame(func(ui.Frame) bool {
			width.Set(composerPopoverWidth(card.Bounds().W, c.Size().Peek().Width))
			return true
		})
		panel.Style(style.Width(width.Get))
		a.composerCascader(tab, card)
	}, place)
}

func composerPopoverWidth(card, window float32) float32 {
	if card <= 0 {
		card = window
	}
	return max(1, min(560, card, window-16))
}

// modelDisplayName drops the provider prefix ("xiaoduo/...") agents put in model
// ids; the capsule and the menu show the model alone, tooltip carries all.
func modelDisplayName(s string) string {
	if i := strings.LastIndex(s, "/"); i >= 0 && i+1 < len(s) {
		return s[i+1:]
	}
	return s
}

// modelOptionSub is the second line of a model row: the provider bucket when the
// agent grouped its values (DeepSeek Harness), otherwise the value as a person
// reads it. The raw JSON of a DSH value is an id, not a label.
func modelOptionSub(v acp.ConfigValue) string {
	if v.GroupName != "" {
		return v.GroupName
	}
	return acp.HumanValue(v.Value)
}

// thoughtDescription is the thinking column's hint line, the design's token
// budgets; providers that describe a level themselves win over the gloss.
func thoughtDescription(v acp.ConfigValue) string {
	if v.Description != "" {
		return v.Description
	}
	switch strings.ToLower(acp.HumanValue(v.Value)) {
	case "default":
		return t("自动平衡", "Auto balance")
	case "low":
		return "~2k tokens"
	case "medium":
		return "~8k tokens"
	case "high":
		return "~24k tokens"
	case "xhigh", "extra":
		return "~48k tokens"
	case "max":
		return t("无上限深度推理", "Unlimited deep reasoning")
	}
	return v.Description
}

// Reserve space for the picker controls on the roomier side of the card.
func cascaderBodyH(winH, cardY, cardH, chrome float32) float32 {
	return max(54, min(256, max(cardY, winH-cardY-cardH)-18-chrome))
}

func (a *App) composerCascader(tab *Tab, card ui.Element) bool {
	watchUI(func() string {
		cfg := []acp.ConfigOption(nil)
		tabStatus := ""
		if tab != nil {
			cfg = tab.agentConfig
			tabStatus = tab.agentStatus
		}
		key := a.cascaderCacheKey()
		if len(cfg) == 0 {
			cfg = a.cascaderCfg[key]
		}
		withAgent := tab == nil || tab.cover
		modelOpt, loaded := acp.FindConfig(cfg, "model")
		loaded = loaded && len(modelOpt.Options) > 0
		timedOut := withAgent && !loaded && !a.coverStartedAt.IsZero() && time.Since(a.coverStartedAt) >= coverModelLoadTimeout
		return fmt.Sprintf("%p|%s|%v|%d|%s|%t|%v|%t|%t", tab, tabStatus, cfg, a.coverFails, a.coverError, timedOut, a.composerAgents(), a.cascaderOpen, card.Bounds().W >= 448)
	}, func(string) { a.composerCascaderView(tab, card) })
	return true
}

func (a *App) composerCascaderView(tab *Tab, card ui.Element) bool {
	c := ui.Current()
	p := a.popoverPalette()
	// The reference's selection is a 5% ink wash, not the theme chip plate;
	// dark grounds take the same wash in white.
	sel, hov := style.RGBA(24, 24, 27, 0.05), style.RGBA(24, 24, 27, 0.035)
	if p.Dark {
		sel, hov = style.RGBA(255, 255, 255, 0.10), style.RGBA(255, 255, 255, 0.06)
	}
	cfg := []acp.ConfigOption(nil)
	if tab != nil {
		cfg = tab.agentConfig
	}
	// The fallback menus are per host: another server's models must not show
	// while this project's own are still loading.
	key := a.cascaderCacheKey()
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
	// A live session's agent is fixed: its cascader omits the agent picker.
	withAgent := tab == nil || tab.cover
	bounds := card.Bounds()
	win := c.Size().Peek()
	width := composerPopoverWidth(bounds.W, win.Width)

	wide := width >= 448
	kind := a.draftAgentKind()
	if !withAgent {
		kind = tab.AgentKind
	}
	coverFailed := withAgent && (a.coverFails >= 3 || a.coverError != "")
	readyNoModels := tab != nil && tab.agentStatus == acpservice.StatusReady && !loaded
	timedOut := withAgent && !loaded && !a.coverStartedAt.IsZero() && time.Since(a.coverStartedAt) >= coverModelLoadTimeout
	stalled := coverFailed || readyNoModels || timedOut
	// loadState is the model list's body while no options are reported: a
	// turning spinner with the agent's name while the start is in flight, or an
	// actionable configure/retry prompt once loading failed, returned no models,
	// or timed out.
	loadState := func() {
		name := a.draftAgentName()
		if tab != nil && !tab.cover {
			name = tab.AgentName
		}
		if !stalled {
			ui.Row().Style(style.Width(style.Fill), style.Padding(14, 12), style.Gap(8), style.Align(style.Center)).Children(func() {
				ui.Spinner().Style(style.FontSize(14)).Label(t("正在加载模型", "Loading models"))
				ui.Text(t("正在加载 ", "Loading ")+name+t(" 的模型…", " models…")).
					Style(style.FontSize(12), style.TextColor(p.Muted), style.SingleLine(true), style.Ellipsis("…"))
			})
			return
		}
		title := t("无法加载 "+name+" 的模型", "Could not load "+name+" models")
		if readyNoModels {
			title = t("未检测到 "+name+" 的可用模型", "No models configured for "+name)
		} else if timedOut {
			title = t("加载 "+name+" 模型超时", "Timed out loading "+name+" models")
		}
		hint := launch.ACPLoginHint(launch.Kind(kind))
		detail := ""
		if a.coverError != "" {
			detail = a.coverError
			lower := strings.ToLower(detail)
			if (strings.Contains(lower, "authentication required") || strings.Contains(lower, "(-32000)")) && hint != "" {
				detail += " · " + t("运行 ", "Run ") + hint + t(" 登录", " to sign in")
			}
		} else if hint != "" {
			detail = t("请先配置 "+name+"，或在终端运行 "+hint+" 登录后重试", "Configure "+name+" in Settings, or run "+hint+" to sign in and retry")
		} else {
			detail = t("请先在设置中配置 "+name+" 的模型或凭证后重试", "Configure "+name+" models or credentials in Settings, then retry")
		}
		ui.Column().Style(style.Width(style.Fill), style.Padding(12, 12), style.Gap(8)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
				if svg := Chrome("alert"); svg != nil {
					ui.Icon(svg).Style(style.Width(13), style.Height(13), style.TextColor(p.Amber), style.NoShrink(true))
				}
				ui.Text(title).Style(style.FontSize(12), style.FontWeight(600), style.TextColor(p.Ink), style.SingleLine(true), style.Ellipsis("…"))
			})
			ui.Text(detail).Style(style.FontSize(11), style.TextColor(p.Muted), style.MaxLines(2)).Tooltip(detail)
			ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
				cfgBtn := ui.ButtonBase().Label(t("去配置", "Configure")).Style(style.Height(26), style.Padding(0, 10), style.Radius(7), style.Background(p.SelectedRow), style.Hover(style.Background(p.Hover)))
				cfgBtn.Children(func() {
					ui.Text(t("去配置", "Configure")).Style(style.FontSize(11.5), style.FontWeight(600), style.TextColor(p.Brand))
				})
				cfgBtn.OnClick(func() {
					a.cascaderOpen = false
					a.openAgentSettingsFor(a.activeRemoteHost())
				})
				retryBtn := ui.ButtonBase().Label(t("重试", "Retry")).Style(style.Height(26), style.Padding(0, 10), style.Radius(7), style.Background(p.Chip), style.Hover(style.Background(p.Hover)))
				retryBtn.Children(func() {
					ui.Text(t("重试", "Retry")).Style(style.FontSize(11.5), style.FontWeight(500), style.TextColor(p.Ink))
				})
				retryBtn.OnClick(func() {
					a.retryCoverSession()
				})
			})
		})
	}
	// check reserves its 15px slot on every row so titles never shift when the
	// selection moves; only the confirmed row draws the tick.
	check := func(on bool) {
		ui.Box().Style(style.Width(15), style.Height(15), style.NoShrink(true)).Children(func() {
			if on {
				if svg := Chrome("check"); svg != nil {
					ui.Icon(svg).Style(style.Width(14), style.Height(14), style.TextColor(p.Ink))
				}
			}
		})
	}
	optionRow := func(name, sub string, monoSub, current bool, pick func()) {
		row := ui.ButtonBase().Label(name).Tooltip(name).Style(style.Width(style.Fill), style.Padding(8, 10), style.Gap(8), style.Radius(10), style.Align(style.Center), style.Justify(style.Start))
		if current {
			row.Style(style.Background(sel))
		} else {
			row.Style(style.Hover(style.Background(hov)))
		}
		row.Children(func() {
			ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2), style.Align(style.Start)).Children(func() {
				title := ui.Text(name).Style(style.FontSize(13), style.SingleLine(true), style.Ellipsis("…"))
				if current {
					title.Style(style.FontWeight(600), style.TextColor(p.Ink))
				} else {
					title.Style(style.FontWeight(500), style.TextColor(p.Muted))
				}
				if sub != "" {
					st := ui.Text(sub).Style(style.FontSize(10.5), style.TextColor(p.Faint), style.SingleLine(true), style.Ellipsis("…"))
					if monoSub {
						st.Style(style.Font(homeMonoFont))
					}
				}
			})
			check(current)
		})
		row.OnClick(func() {
			pick()
		})
	}
	routing := kind
	thought, hasThought := lookup("thought_level")
	if loaded {
		routing += " → " + acp.HumanValue(modelOpt.CurrentValue)
	}
	if hasThought {
		routing += " · thinking=" + thought.CurrentValue
	}
	divider := func() { ui.Box().Style(style.Width(style.Fill), style.Height(1), style.Background(p.Hairline)) }
	segment := func(agentID, label, tip string, on bool, click func()) {
		b := ui.ButtonBase().Label(label).Tooltip(tip).Style(style.Height(28), style.Grow(1), style.MinWidth(52), style.Padding(0, 4), style.Radius(6), style.Justify(style.Center))
		ink := p.Muted
		if on {
			b.Style(style.Background(p.SelectedRow))
			ink = p.Brand
		} else {
			b.Style(style.Hover(style.Background(p.Hover)))
		}
		b.Children(func() {
			if agentID != "" {
				AgentMark(agentID, 14, agentColor(a.palette, agentsession.AgentKind(agentID)))
				ui.Box().Style(style.Width(5))
			}
			ui.Text(label).Style(style.FontSize(11.5), style.TextColor(ink), style.FontWeight(500), style.SingleLine(true), style.Ellipsis("…"))
		})
		b.OnClick(click)
	}
	ui.Column().Style(style.Width(style.Fill), style.Background(p.Surface), style.Radius(13), style.Overflow(style.Clip), style.BorderWidth(1), style.BorderColor(p.Hairline), style.Shadow(style.BoxShadow{Y: 8, Blur: 24, Color: style.RGBA(15, 23, 42, 0.12)})).Children(func() {
		if withAgent {
			ui.Row().Style(style.Width(style.Fill), style.Padding(7, 9), style.Gap(4), style.Align(style.Center)).Children(func() {
				enabled := a.enabledBuiltinKinds()
				if !wide || len(enabled) > 4 || len(enabled) == 0 {
					ui.Text("Agent").Style(style.FontSize(11), style.TextColor(p.Muted))
					ui.Spacer()
					a.composerAgentButton()
					return
				}
				for _, id := range enabled {
					if agent, err := launch.Builtin(launch.Kind(id)); err == nil {
						segment(id, agent.Name, agent.Name, id == kind, func() { a.toggleAgent(id); a.syncCoverSession() })
					}
				}
			})
			divider()
		}
		ui.Row().Style(style.Width(style.Fill), style.Padding(5, 12, 0, 12), style.Align(style.Center)).Children(func() {
			ui.Text(t("模型", "Model")).Style(style.FontSize(11), style.TextColor(p.Muted))
			ui.Spacer()
			copy := ui.ButtonBase().Label(t("复制 ID", "Copy ID")).Tooltip("Routing: "+routing).Style(style.Height(21), style.Padding(0, 4), style.Radius(4), style.Hover(style.Background(p.Hover)))
			copy.Children(func() { ui.Text(t("复制 ID", "Copy ID")).Style(style.FontSize(10.5), style.TextColor(p.Faint)) })
			copy.OnClick(func() { c.WriteClipboard(routing) })
		})
		chrome := float32(88)
		if withAgent {
			chrome += 48
		}
		if !wide {
			chrome += 20
		}
		levelWidth := width - 30
		if wide {
			levelWidth -= 72
		}
		perRow := max(1, int(levelWidth/54))
		if n := len(thought.Options); n > perRow {
			chrome += 30 * float32((n-1)/perRow)
		}
		ui.ScrollView().Style(style.MaxHeight(cascaderBodyH(win.Height, bounds.Y, bounds.H, chrome)), style.Width(style.Fill)).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.Padding(6), style.Gap(2)).Children(func() {
				if !loaded {
					loadState()
					return
				}
				for _, v := range modelOpt.Options {
					name := v.Name
					if name == "" {
						name = acp.HumanValue(v.Value)
					}
					optionRow(modelDisplayName(name), modelOptionSub(v), v.GroupName == "", v.Value == modelOpt.CurrentValue, func() {
						a.applyCascaderPick(tab, key, modelOpt.ID, v.Value)
					})
				}
			})
		})
		divider()
		foot := ui.Column().Style(style.Width(style.Fill), style.Padding(9, 12), style.Gap(7))
		if wide {
			foot.Style(style.Direction(style.Horizontal), style.Align(style.Center))
		}
		foot.Children(func() {
			ui.Text(t("思考等级", "Thinking")).Style(style.FontSize(11), style.TextColor(p.Muted))
			if !loaded {
				if stalled {
					ui.Text(t("配置后可选", "Available after setup")).Style(style.FontSize(11), style.TextColor(p.Faint))
				} else {
					ui.Text(t("模型加载后可选", "Available once models load")).Style(style.FontSize(11), style.TextColor(p.Faint))
				}
				return
			}
			if !hasThought || len(thought.Options) == 0 {
				ui.Text(t("标准", "Standard")).Style(style.FontSize(11), style.TextColor(p.Faint))
				return
			}
			levels := ui.Row().Style(style.Wrap(true), style.Gap(2), style.Padding(2), style.Background(p.Chip), style.Radius(8))
			if wide {
				levels.Style(style.Grow(1))
			} else {
				levels.Style(style.Width(style.Fill))
			}
			levels.Children(func() {
				for _, v := range thought.Options {
					name := configValueName(thought, v.Value)
					segment("", name, name+" "+thoughtDescription(v), v.Value == thought.CurrentValue, func() {
						a.applyCascaderPick(tab, key, thought.ID, v.Value)
					})
				}
			})
		})
	})
	return loaded
}

// composerThumb returns a cached decoded ImageSource for a base64 attachment
// tile so typing and streaming frames never re-decode images on the main thread.
func (a *App) composerThumb(cache *map[string]ui.ImageSource, key, data string) ui.ImageSource {
	if *cache == nil {
		*cache = map[string]ui.ImageSource{}
	}
	cacheKey := fmt.Sprintf("%s:%d", key, len(data))
	if src, ok := (*cache)[cacheKey]; ok {
		return src
	}
	raw, err := decodeBase64(data)
	if err != nil {
		return nil
	}
	src, err := ui.DecodeImage(raw)
	if err != nil {
		return nil
	}
	(*cache)[cacheKey] = src
	return src
}

// the picture itself is the chip, no name bar. Hovering floats a remove badge
// on its top-right corner.
func (a *App) attachmentImageTile(key, name, data string, remove, preview func()) {
	p := a.palette
	tile := ui.Column().Key(key).Label(name).Style(style.Width(64), style.Height(64), style.Radius(10), style.NoShrink(true), style.Padding(4), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.Hairline)).Tooltip(name)
	tile.Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Height(14), style.Align(style.Center)).Children(func() {
			ui.Spacer()
			close := ui.Row().Style(style.Width(14), style.Height(14), style.Radius(7), style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center)).Label(t("移除图片", "Remove image"))
			close.Style(style.Hover(style.Background(p.Hover)))
			close.Children(func() {
				if svg := Chrome("x"); svg != nil {
					ui.Icon(svg).Style(style.Width(8), style.Height(8), style.TextColor(p.Faint))
				}
			})
			close.OnClick(func() {
				remove()
			})
		})
		thumb := ui.Row().Style(style.Width(style.Fill), style.Grow(1), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
			cache := &a.homeComposerThumbs
			if a.runs != nil {
				if tab := a.runs.Get(a.activeTab); tab != nil && tab.IsAgent() {
					cache = &tab.agentComposerThumbs
				}
			}
			if src := a.composerThumb(cache, key, data); src != nil {
				ui.Image(func() ui.ImageSource { return src }).Fit(ui.Contain).Style(style.Width(52), style.Height(40), style.Radius(4))
			}
		})
		thumb.OnClick(func() {
			preview()
		})
	})
}

// agentAttachmentRow shows what the message will carry, each removable.
func (a *App) agentAttachmentRow(tab *Tab) {
	watchUI(func() string {
		if tab.agentSlashCmd == "" && len(tab.agentAttachments) == 0 && len(tab.agentPasted) == 0 {
			return ""
		}
		var b strings.Builder
		fmt.Fprintf(&b, "cmd:%s;", tab.agentSlashCmd)
		for _, txt := range tab.agentPasted {
			fmt.Fprintf(&b, "p:%d:%s;", len(txt), txt)
		}
		for _, att := range tab.agentAttachments {
			fmt.Fprintf(&b, "a:%s:%s:%t:%d;", att.Name, att.Path, att.IsImage, len(att.Data))
		}
		return b.String()
	}, func(snapshot string) {
		if snapshot != "" {
			a.agentAttachmentRowView(tab)
		}
	})
}

func (a *App) agentAttachmentRowView(tab *Tab) {
	if len(tab.agentAttachments) == 0 && tab.agentSlashCmd == "" && len(tab.agentPasted) == 0 {
		return
	}
	p := a.palette
	ui.Row().Style(style.Width(style.Fill), style.Wrap(true), style.Gap(6), style.Align(style.Center)).Children(func() {
		if tab.agentSlashCmd != "" {
			chip := ui.Row().Key("agent-slashcmd").Style(style.Gap(5), style.Height(26), style.Padding(0, 7), style.Radius(7), style.Align(style.Center), style.Background(p.Chip)).Tooltip("/" + tab.agentSlashCmd)
			chip.Style(style.Hover(style.Background(p.ChipHover)))
			chip.Children(func() {
				if svg := Chrome("terminal"); svg != nil {
					ui.Icon(svg).Style(style.Width(12), style.Height(12), style.TextColor(p.Faint))
				}
				ui.Text("/"+tab.agentSlashCmd).Style(style.FontSize(10.5), style.TextColor(p.Muted), style.MaxWidth(150), style.SingleLine(true), style.Ellipsis("…"))
				close := ui.Row().Style(style.Width(14), style.Height(14), style.Radius(7), style.NoShrink(true)).Label(t("移除", "Remove"))
				close.Style(style.Hover(style.Background(p.Hover)))
				close.Children(func() {
					if svg := Chrome("x"); svg != nil {
						ui.Icon(svg).Style(style.Width(9), style.Height(9), style.TextColor(p.Faint))
					}
				})
				close.OnClick(func() {
					tab.agentSlashCmd = ""
				})
			})
		}
		for i, txt := range tab.agentPasted {
			a.pastedTextChip(fmt.Sprintf("agent-pasted:%d", i), txt, func() {
				tab.agentPasted = slices.Delete(tab.agentPasted, i, i+1)
			})
		}
		for i, att := range tab.agentAttachments {
			if att.IsImage {
				a.attachmentImageTile("agent-att:"+att.Name, att.Name, att.Data, func() {
					tab.agentAttachments = slices.Delete(tab.agentAttachments, i, i+1)
				}, func() { a.previewAttachmentData(att.Name, att.Data, att.MimeType) })
				continue
			}
			chip := ui.Row().Key("agent-att:"+att.Name).Style(style.Gap(5), style.Height(26), style.Padding(0, 7), style.Radius(7), style.Align(style.Center), style.Background(p.Chip)).Tooltip(att.Name)
			chip.Style(style.Hover(style.Background(p.ChipHover)))
			chip.Children(func() {
				if svg := Chrome("note"); svg != nil {
					ui.Icon(svg).Style(style.Width(12), style.Height(12), style.TextColor(p.Faint))
				}
				ui.Text(att.Name).Style(style.FontSize(10.5), style.TextColor(p.Muted), style.MaxWidth(150), style.SingleLine(true), style.Ellipsis("…"))
				close := ui.Row().Style(style.Width(14), style.Height(14), style.Radius(7), style.NoShrink(true)).Label(t("移除", "Remove"))
				close.Style(style.Hover(style.Background(p.Hover)))
				close.Children(func() {
					if svg := Chrome("x"); svg != nil {
						ui.Icon(svg).Style(style.Width(9), style.Height(9), style.TextColor(p.Faint))
					}
				})
				close.OnClick(func() {
					tab.agentAttachments = slices.Delete(tab.agentAttachments, i, i+1)
				})
			})
		}
	})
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
func (a *App) agentSlashMenu(tab *Tab, anchor ui.Element) {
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
	open := ui.NewSignal(true)
	ui.PopoverBase(anchor, open, func(panel ui.Element) {
		panel.Style(style.Width(480), style.Padding(4), style.Radius(8), style.Background(p.Surface), style.BorderWidth(1), style.BorderColor(p.Edge), style.Shadow(style.BoxShadow{X: 0, Y: 18, Blur: 48, Spread: 0, Color: style.RGBA(0, 0, 0, 0.28)}), style.Overflow(style.Clip))
		ui.Column().Style(style.Width(style.Fill), style.Gap(2)).Children(func() {
			// A plain input, not SearchField: the field box swallows OnTextKey, and
			// the menu must answer arrows and Enter from its search box too.
			ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Padding(4, 6), style.Radius(6), style.Background(p.Chip), style.Align(style.Center)).Children(func() {
				if svg := Chrome("search"); svg != nil {
					ui.Icon(svg).Style(style.Width(12), style.Height(12), style.TextColor(p.Faint))
				}
				in := ui.TextInputBase(bindUI(&tab.slashSearch))
				in.
					Placeholder(t("搜索命令…", "Search commands…")).Style(style.Grow(1), style.FontSize(12), style.MinHeight(28), style.Padding(4, 8), style.PlaceholderColor(p.Faint)).
					Label(t("搜索命令", "Search commands"))
				in.OnTextKey(func(k ui.TextKey) bool { return a.agentMenuKey(tab, k) })
			})
			ui.ScrollView().Style(style.MaxHeight(264), style.Width(style.Fill), style.Padding(4), style.Gap(2)).Children(func() {
				watchUI(func() string {
					matches, query := a.slashMatches(tab)
					if key := query + "\x00" + tab.slashSearch; tab.agentSlashQuery != key {
						tab.agentSlashQuery, tab.agentSlashSel = key, 0
					}
					tab.agentSlashSel = clampMenuSel(tab.agentSlashSel, len(matches))
					return fmt.Sprintf("%d\x00%s\x00%s\x00%t", tab.agentSlashSel, tab.agentDraft, tab.agentSlashQuery, tab.agentMenuReveal)
				}, func(string) {
					matches, _ := a.slashMatches(tab)
					group := ""
					for i, cmd := range matches {
						if g := slashGroup(cmd.Name); g != group {
							group = g
							ui.Text(g).Style(style.FontSize(10.5), style.TextColor(p.Faint), style.Padding(6, 8, 2, 8))
						}
						row := ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Padding(4, 6), style.Radius(6), style.Align(style.Center)).Label(cmd.Name)
						switch {
						case i == tab.agentSlashSel:
							row.Style(style.Background(p.Selection))
						default:
							row.Style(style.Hover(style.Background(p.Hover)))
						}
						row.Children(func() {
							ui.Text("/"+cmd.Name).Style(style.FontSize(12), style.TextColor(p.Ink), style.NoShrink(true))
							ui.Text(cmd.Description).Style(style.FontSize(11), style.TextColor(p.Faint), style.Grow(1), style.MaxLines(1), style.Ellipsis("…"))
						})
						if i == tab.agentSlashSel && tab.agentMenuReveal {
							row.ScrollIntoView(ui.ScrollIntoViewOptions{})
						}
						row.OnClick(func() {
							a.agentPickSlash(tab, cmd)
						})
					}
				})
			})
		})
	}, ui.Placement{Side: ui.SideTop, Align: style.Start, Offset: 6})
	ui.Watch(open.Get, func(shown, _ bool) {
		if shown {
			return
		}
		tab.agentMenuEsc = tab.agentDraft
	})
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

func (a *App) agentMentionMenu(tab *Tab, anchor ui.Element) {
	matches, at := a.mentionMatches(tab)
	if len(matches) == 0 {
		return
	}
	if key := tab.agentDraft[at+1:] + "\x00" + tab.mentionSearch; tab.agentMentionQuery != key {
		tab.agentMentionQuery, tab.agentMentionSel = key, 0
		tab.mentionDirs = nil
	}
	tab.agentMentionSel = clampMenuSel(tab.agentMentionSel, len(matches))
	p := a.palette
	open := ui.NewSignal(true)
	ui.PopoverBase(anchor, open, func(panel ui.Element) {
		panel.Style(style.Width(480), style.Padding(4), style.Radius(8), style.Background(p.Surface), style.BorderWidth(1), style.BorderColor(p.Edge), style.Shadow(style.BoxShadow{X: 0, Y: 18, Blur: 48, Spread: 0, Color: style.RGBA(0, 0, 0, 0.28)}), style.Overflow(style.Clip))
		ui.Column().Style(style.Width(style.Fill), style.Gap(2)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Padding(4, 6), style.Radius(6), style.Background(p.Chip), style.Align(style.Center)).Children(func() {
				if svg := Chrome("search"); svg != nil {
					ui.Icon(svg).Style(style.Width(12), style.Height(12), style.TextColor(p.Faint))
				}
				in := ui.TextInputBase(bindUI(&tab.mentionSearch))
				in.
					Placeholder(t("搜索文件…", "Search files…")).Style(style.Grow(1), style.FontSize(12), style.MinHeight(28), style.Padding(4, 8), style.PlaceholderColor(p.Faint)).
					Label(t("搜索文件", "Search files"))
				in.OnTextKey(func(k ui.TextKey) bool { return a.agentMenuKey(tab, k) })
			})
			ui.ScrollView().Style(style.MaxHeight(264), style.Width(style.Fill), style.Padding(4), style.Gap(2)).Children(func() {
				watchUI(func() string {
					matches, at := a.mentionMatches(tab)
					if len(matches) == 0 {
						return ""
					}
					if key := tab.agentDraft[at+1:] + "\x00" + tab.mentionSearch; tab.agentMentionQuery != key {
						tab.agentMentionQuery, tab.agentMentionSel = key, 0
						tab.mentionDirs = nil
					}
					tab.agentMentionSel = clampMenuSel(tab.agentMentionSel, len(matches))
					return fmt.Sprintf("%d\x00%s\x00%s\x00%t\x00%v", tab.agentMentionSel, tab.agentDraft, tab.agentMentionQuery, tab.agentMenuReveal, tab.mentionDirs)
				}, func(string) {
					matches, at := a.mentionMatches(tab)
					if len(matches) == 0 {
						return
					}
					filtering := tab.mentionSearch != "" || tab.agentDraft[at+1:] != ""
					var draw func(nodes []*mentionNode, depth int)
					draw = func(nodes []*mentionNode, depth int) {
						for _, n := range nodes {
							indent := 6 + float32(depth)*14
							if n.dir {
								openDir := filtering || tab.mentionDirs[n.rel]
								row := ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Padding(4, 6), style.PaddingStart(indent), style.Radius(6), style.Align(style.Center)).Label(n.name)
								row.Style(style.Hover(style.Background(p.Hover)))
								row.Children(func() {
									chev := "chevron-right"
									if openDir {
										chev = "chevron-down"
									}
									if svg := Chrome(chev); svg != nil {
										ui.Icon(svg).Style(style.Width(10), style.Height(10), style.TextColor(p.Faint))
									}
									if svg := FileIcon(n.name, true, openDir, p.Dark); svg != nil {
										ui.Image(svg).Style(style.Width(14), style.Height(14))
									}
									ui.Text(n.name).Style(style.FontSize(12), style.TextColor(p.Ink), style.Grow(1), style.SingleLine(true), style.Ellipsis("…"))
								})
								row.OnClick(func() {
									if tab.mentionDirs == nil {
										tab.mentionDirs = map[string]bool{}
									}
									tab.mentionDirs[n.rel] = !openDir
								})
								if openDir {
									draw(n.kids, depth+1)
								}
								continue
							}
							row := ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Padding(4, 6), style.PaddingStart(indent), style.Radius(6), style.Align(style.Center)).Label(n.rel)
							switch {
							case matches[tab.agentMentionSel] == n.rel:
								row.Style(style.Background(p.Selection))
							default:
								row.Style(style.Hover(style.Background(p.Hover)))
							}
							row.Children(func() {
								if svg := FileIcon(n.name, false, false, p.Dark); svg != nil {
									ui.Image(svg).Style(style.Width(14), style.Height(14))
								}
								ui.Text(n.name).Style(style.FontSize(12), style.TextColor(p.Ink), style.Grow(1), style.SingleLine(true), style.Ellipsis("…"))
							})
							if matches[tab.agentMentionSel] == n.rel && tab.agentMenuReveal {
								row.ScrollIntoView(ui.ScrollIntoViewOptions{})
							}
							row.OnClick(func() {
								a.agentPickMention(tab, n.rel, at)
							})
						}
					}
					draw(mentionTree(matches), 0)
				})
			})
		})
	}, ui.Placement{Side: ui.SideTop, Align: style.Start, Offset: 6})
	ui.Watch(open.Get, func(shown, _ bool) {
		if shown {
			return
		}
		tab.agentMenuEsc = tab.agentDraft
	})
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

func (a *App) compactComposerMenu(tab *Tab) {
	label := t("添加附件", "Add attachments")
	if tab != nil {
		label = t("添加文件或图片", "Add files or images")
	}
	button := ui.ButtonBase().Style(style.Width(28), style.Height(28), style.NoShrink(true), style.Radius(7), style.Hover(style.Background(a.palette.Hover))).Label(label).Tooltip(t("附件与润色", "Attachments and rewrite"))
	button.Children(func() {
		ui.Icon(Chrome("plus")).Style(style.Width(14), style.Height(14), style.TextColor(a.palette.Muted))
	})
	button.PopoverMenuButton(func(m *ui.Menu) {
		m.Item(label).OnClick(func() {
			if tab != nil {
				a.agentPickFiles(tab)
			} else {
				a.pickAttachments()
			}
		})
		m.Item(t("让 AI 改写提示词", "Rewrite prompt with AI")).Disabled(a.rewriteBusy).OnClick(func() {
			if tab == nil || tab.cover {
				a.rewriteDraft()
			} else if strings.TrimSpace(tab.agentDraft) != "" {
				a.rewriteAgentDraft(tab)
			}
		})
	})
}

func (a *App) agentAttachButton(tab *Tab) {
	p := a.palette
	button := ui.ButtonBase().Style(style.Width(28), style.Height(28), style.Radius(8), style.NoShrink(true)).
		Label(t("添加文件或图片", "Add files or images"))
	button.Style(style.Hover(style.Background(p.Hover)))
	button.Children(func() {
		if svg := Chrome("plus"); svg != nil {
			ui.Icon(svg).Style(style.Width(15), style.Height(15), style.TextColor(p.Muted))
		}
	})
	button.OnClick(func() {
		a.agentPickFiles(tab)
	})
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
func (a *App) pastedTextChip(key, text string, remove func()) {
	p := a.palette
	label := t("粘贴的文本", "Pasted text") + " · " + pastedSize(len(text))
	chip := ui.Row().Key(key).Style(style.Gap(5), style.Height(24), style.Padding(0, 7), style.Radius(7), style.Align(style.Center), style.Background(p.Chip)).Tooltip(pastedPreview(text))
	chip.Style(style.Hover(style.Background(p.ChipHover)))
	chip.Children(func() {
		if svg := Chrome("note"); svg != nil {
			ui.Icon(svg).Style(style.Width(12), style.Height(12), style.TextColor(p.Faint))
		}
		ui.Text(label).Style(style.FontSize(10.5), style.TextColor(p.Muted), style.MaxWidth(180), style.SingleLine(true), style.Ellipsis("…"))
		close := ui.Row().Style(style.Width(14), style.Height(14), style.Radius(7), style.NoShrink(true)).Label(t("移除", "Remove"))
		close.Style(style.Hover(style.Background(p.Hover)))
		close.Children(func() {
			if svg := Chrome("x"); svg != nil {
				ui.Icon(svg).Style(style.Width(9), style.Height(9), style.TextColor(p.Faint))
			}
		})
		close.OnClick(func() {
			remove()
		})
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
func (a *App) agentPaste(tab *Tab, text string) bool {
	if a.takeLongPaste(tab, text) {
		return true
	}
	if png, err := ui.Current().Clipboard().Data(transfer.PNG).Read(transfer.PNG); err == nil && len(png) > 0 {
		a.agentAddImageBytes(tab, png)
		return true
	}
	files, _ := ui.Current().Clipboard().Data(transfer.FileList, transfer.URIList).Files()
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
func (a *App) homePaste(text string) bool {
	if a.takeLongPaste(nil, text) {
		return true
	}
	if png, err := ui.Current().Clipboard().Data(transfer.PNG).Read(transfer.PNG); err == nil && len(png) > 0 && len(png) <= 8<<20 {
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
	return a.pasteClipboardAttachments(text)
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

func (a *App) agentActiveNextHint(tab *Tab) string {
	if tab == nil || tab.cover || tab.agentRequest != nil || tab.agentElicit != nil {
		return ""
	}
	switch tab.agentStatus {
	case acpservice.StatusRunning, acpservice.StatusStarting, acpservice.StatusNeedsInput, acpservice.StatusDormant:
		return ""
	}
	hint := strings.TrimSpace(tab.agentNextHint)
	if hint == "" || tab.agentDismissedNextHint == hint {
		return ""
	}
	return hint
}

// agentComposerKey handles bare Enter to send (Shift+Enter inserts a newline)
// and Up/Down prompt history recall when the draft is empty or browsing history.
func (a *App) agentComposerKey(tab *Tab, k ui.TextKey) bool {
	if tab == nil {
		return false
	}
	if k.Mods == 0 && k.Key == ui.KeyEnter {
		hasContent := strings.TrimSpace(tab.agentDraft) != "" || len(tab.agentAttachments) > 0 || tab.agentSlashCmd != "" || len(tab.agentPasted) > 0
		if !hasContent {
			return false
		}
		if tab.cover {
			a.sendCover(tab)
		} else {
			a.agentSend(tab)
		}
		return true
	}
	if k.Mods == 0 && (k.Key == ui.KeyUp || k.Key == ui.KeyDown) && len(tab.agentPromptHistory) > 0 {
		// Only hijack arrows when the draft is empty or already recalling a
		// previous history entry, so multi-line editing stays natural.
		browsing := tab.agentDraft == "" || (tab.agentHistoryIdx >= 0 && tab.agentHistoryIdx < len(tab.agentPromptHistory) && tab.agentDraft == tab.agentPromptHistory[tab.agentHistoryIdx])
		if !browsing {
			return false
		}
		if k.Key == ui.KeyUp {
			if tab.agentHistoryIdx <= 0 {
				tab.agentHistoryIdx = 0
			} else if tab.agentHistoryIdx > len(tab.agentPromptHistory) {
				tab.agentHistoryIdx = len(tab.agentPromptHistory) - 1
			} else {
				tab.agentHistoryIdx--
			}
			tab.agentDraft = tab.agentPromptHistory[tab.agentHistoryIdx]
			return true
		}
		if k.Key == ui.KeyDown && tab.agentHistoryIdx < len(tab.agentPromptHistory) {
			tab.agentHistoryIdx++
			if tab.agentHistoryIdx >= len(tab.agentPromptHistory) {
				tab.agentDraft = ""
			} else {
				tab.agentDraft = tab.agentPromptHistory[tab.agentHistoryIdx]
			}
			return true
		}
	}
	return false
}

// agentApprovePrimary selects the primary allow option (preferring allow_once).
func (a *App) agentApprovePrimary(tab *Tab) {
	if tab == nil || tab.agentRequest == nil {
		return
	}
	opts := tab.agentRequest.Request.Options
	for _, o := range opts {
		if o.Kind == "allow_once" {
			a.agentApprove(tab, o.OptionID)
			return
		}
	}
	for _, o := range opts {
		if strings.HasPrefix(o.Kind, "allow") {
			a.agentApprove(tab, o.OptionID)
			return
		}
	}
	if len(opts) > 0 {
		a.agentApprove(tab, opts[0].OptionID)
	}
}

// agentApproveAlways chooses the agent's allow_always option when offered.
func (a *App) agentApproveAlways(tab *Tab) {
	if tab == nil || tab.agentRequest == nil {
		return
	}
	for _, o := range tab.agentRequest.Request.Options {
		if o.Kind == "allow_always" {
			a.agentApprove(tab, o.OptionID)
			return
		}
	}
}

// agentComposerApprovalBar docks the pending approval right above the composer
// with keyboard shortcuts (⌘↵ allow, ⌘⌫ reject), queue count (1/N), and an
// inline preview of commands, touched locations, or pending file diffs.
func (a *App) agentComposerApprovalBar(tab *Tab) {
	watchUI(func() string {
		return fmt.Sprintf("%p|%v|%d", tab.agentRequest, tab.agentRequest != nil, tab.agentRequestPending)
	}, func(string) { a.agentComposerApprovalBarView(tab) })
}

func (a *App) agentComposerApprovalBarView(tab *Tab) {
	if tab.agentRequest == nil {
		return
	}
	p := a.palette
	req := tab.agentRequest.Request
	pending := max(1, tab.agentRequestPending)
	diffs := acp.ExtractDiffs(req.ToolCall.Content)

	ui.Column().Style(style.Width(style.Fill), style.MaxWidth(agentColumnWidth), style.Padding(8, 12), style.Radius(agentCardRadius), style.Gap(6), style.Background(mixColor(p.Surface, p.Amber, 0.08)), style.BorderWidth(1), style.BorderColor(p.Amber)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
			if svg := Chrome("lock"); svg != nil {
				ui.Icon(svg).Style(style.Width(12), style.Height(12), style.TextColor(p.Amber))
			}
			heading := t("需要确认", "Approval needed")
			if pending > 1 {
				heading = fmt.Sprintf(t("需要确认 (1/%d)", "Approval needed (1/%d)"), pending)
			}
			ui.Text(heading).Style(style.FontSize(11.5), style.FontWeight(style.Bold), style.TextColor(p.Amber), style.NoShrink(true))
			ui.Text(req.ToolCall.Title).Style(style.FontSize(12), style.TextColor(p.Ink), style.Grow(1), style.SingleLine(true), style.Ellipsis("…")).Tooltip(req.ToolCall.Title)
			if req.ToolCall.Kind != "" {
				ui.Text(toolKindLabel(req.ToolCall.Kind)).Style(style.FontSize(10), style.TextColor(p.Faint), style.NoShrink(true))
			}
		})
		if cmd := requestCommand(req); cmd != "" {
			ui.Text("$ "+cmd).Style(style.Font(homeMonoFont), style.FontSize(11), style.TextColor(p.Muted), style.MaxLines(3), style.Ellipsis("…")).Tooltip(cmd)
		}
		if len(req.ToolCall.Locations) > 0 && len(diffs) == 0 {
			ui.Row().Style(style.Width(style.Fill), style.Wrap(true), style.Gap(4)).Children(func() {
				for _, loc := range req.ToolCall.Locations {
					if loc.Path != "" {
						a.agentFileChip(tab, shortPath(loc.Path), loc.Path, true)
					}
				}
			})
		}
		if len(diffs) > 0 {
			for _, d := range diffs {
				a.agentInlineDiffPreview(tab, d, 6)
			}
		}
		ui.Row().Style(style.Width(style.Fill), style.Wrap(true), style.Gap(6), style.Align(style.Center)).Children(func() {
			primaryShown := false
			rejectShown := false
			for _, option := range req.Options {
				kind := strings.ToLower(strings.TrimSpace(option.Kind))
				primary := strings.HasPrefix(kind, "allow") && !primaryShown
				always := kind == "allow_always"
				reject := isRejectPermissionKind(kind)
				label := permissionOptionLabel(option)
				if primary {
					primaryShown = true
					a.agentApprovalActionButton(label, "⌘⏎", true, func() {
						a.agentApprove(tab, option.OptionID)
					})
				} else if always {
					a.agentApprovalActionButton(label, "⇧⌘⏎", false, func() {
						a.agentApprove(tab, option.OptionID)
					})
				} else if reject {
					shortcut := ""
					if !rejectShown {
						shortcut = "⌘⌫"
					}
					rejectShown = true
					a.agentApprovalActionButton(label, shortcut, false, func() {
						a.agentApprove(tab, option.OptionID)
					})
				} else {
					a.agentApprovalActionButton(label, "", false, func() {
						a.agentApprove(tab, option.OptionID)
					})
				}
			}
			if !rejectShown {
				a.agentApprovalActionButton(t("拒绝", "Reject"), "⌘⌫", false, func() {
					a.agentApprove(tab, "")
				})
			}
		})
	})
}

func (a *App) agentApprovalActionButton(label, shortcut string, primary bool, onClick func()) {
	p := a.palette
	btn := ui.ButtonBase().Style(style.Height(26), style.Padding(0, 10), style.Gap(6), style.Radius(7)).Label(label)
	if primary {
		btn.Style(style.Background(p.Brand))
	} else {
		btn.Style(style.Background(p.Surface), style.BorderWidth(1), style.BorderColor(p.Hairline))
		btn.Style(style.Hover(style.Background(p.ChipHover)))
	}
	btn.Children(func() {
		ink := p.Ink
		keyInk := p.Faint
		if primary {
			ink = style.RGB(255, 255, 255)
			keyInk = style.RGBA(255, 255, 255, 0.72)
		}
		ui.Text(label).Style(style.FontSize(11), style.FontWeight(500), style.TextColor(ink))
		if shortcut != "" {
			ui.Text(shortcut).Style(style.FontSize(10), style.TextColor(keyInk))
		}
	})
	btn.OnClick(func() {
		onClick()
	})
}

// agentComposerElicitBar draws an interactive question card above the composer
// when an ACP agent sends session/request_elicitation.
func (a *App) agentComposerElicitBar(tab *Tab) {
	watchUI(func() string {
		return fmt.Sprintf("%p|%v|%d", tab.agentElicit, tab.agentElicit != nil, tab.agentElicitPending)
	}, func(string) { a.agentComposerElicitBarView(tab) })
}

func (a *App) agentComposerElicitBarView(tab *Tab) {
	if tab.agentElicit == nil {
		return
	}
	p := a.palette
	req := tab.agentElicit.Request
	if tab.agentElicitDraft == nil {
		tab.agentElicitDraft = map[string]string{}
	}
	fields := parseElicitFields(req.RequestedSchema)

	ui.Column().Style(style.Width(style.Fill), style.MaxWidth(agentColumnWidth), style.Padding(10, 12), style.Radius(agentCardRadius), style.Gap(8), style.Background(mixColor(p.Surface, p.Brand, 0.07)), style.BorderWidth(1), style.BorderColor(p.Brand)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
			if svg := Chrome("sparkles"); svg != nil {
				ui.Icon(svg).Style(style.Width(12), style.Height(12), style.TextColor(p.Brand))
			}
			title := t("Agent 需要你补充信息", "Agent needs your input")
			if tab.agentElicitPending > 1 {
				title = fmt.Sprintf(t("Agent 需要你补充信息 (1/%d)", "Agent needs your input (1/%d)"), tab.agentElicitPending)
			}
			ui.Text(title).Style(style.FontSize(11.5), style.FontWeight(style.Bold), style.TextColor(p.Brand))
		})
		if req.Message != "" {
			ui.Text(req.Message).Style(style.FontSize(12.5), style.TextColor(p.Ink))
		}
		if len(fields) == 0 {
			val := tab.agentElicitDraft["answer"]
			answer := ui.NewSignal(val)
			ui.Watch(answer.Get, func(next, _ string) { tab.agentElicitDraft["answer"] = next })
			ui.TextInputBase(answer).
				Placeholder(t("输入你的回复…", "Type your answer…")).Key("elicit-free").Style(style.Width(style.Fill), style.FontSize(12), style.Padding(6, 8), style.Radius(6), style.Background(p.Surface), style.BorderWidth(1), style.BorderColor(p.Hairline), style.PlaceholderColor(p.Faint))
			tab.agentElicitDraft["answer"] = val
		} else {
			for _, f := range fields {
				cur := tab.agentElicitDraft[f.Key]
				ui.Column().Style(style.Width(style.Fill), style.Gap(4)).Children(func() {
					label := f.Title
					if label == "" {
						label = f.Key
					}
					ui.Text(label).Style(style.FontSize(11), style.FontWeight(500), style.TextColor(p.Muted))
					if len(f.Enum) > 0 {
						watchUI(func() string { return tab.agentElicitDraft[f.Key] }, func(cur string) {
							ui.Row().Style(style.Width(style.Fill), style.Wrap(true), style.Gap(6)).Children(func() {
								for _, opt := range f.Enum {
									selected := cur == opt
									chip := ui.ButtonBase().Style(style.Height(26), style.Padding(0, 10), style.Radius(7)).Label(opt)
									if selected {
										chip.Style(style.Background(p.Brand))
									} else {
										chip.Style(style.Hover(style.Background(p.ChipHover)))
										chip.Style(style.Background(p.Chip))
									}
									chip.Children(func() {
										ink := p.Ink
										if selected {
											ink = style.RGB(255, 255, 255)
										}
										ui.Text(opt).Style(style.FontSize(11.5), style.TextColor(ink))
									})
									chip.OnClick(func() {
										tab.agentElicitDraft[f.Key] = opt
									})
								}
							})
						})
					} else {
						answer := ui.NewSignal(cur)
						ui.Watch(answer.Get, func(next, _ string) { tab.agentElicitDraft[f.Key] = next })
						ui.TextInputBase(answer).
							Placeholder(f.Description).Key("elicit-"+f.Key).Style(style.Width(style.Fill), style.FontSize(12), style.Padding(6, 8), style.Radius(6), style.Background(p.Surface), style.BorderWidth(1), style.BorderColor(p.Hairline), style.PlaceholderColor(p.Faint))
					}
				})
				tab.agentElicitDraft[f.Key] = cur
			}
		}
		ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
			submit := ui.Button(t("提交回复", "Submit")).Style(style.FontSize(11), style.Background(p.Brand), style.TextColor(style.RGB(255, 255, 255)))
			submit.OnClick(func() {
				content := map[string]any{}
				for k, v := range tab.agentElicitDraft {
					content[k] = v
				}
				a.agentElicitAnswer(tab, "accept", content)
			})
			ui.Button(t("跳过", "Decline")).Style(style.FontSize(11)).OnClick(func() {
				a.agentElicitAnswer(tab, "decline", nil)
			})
		})
	})
}

type elicitField struct {
	Key         string
	Title       string
	Description string
	Enum        []string
}

func parseElicitFields(raw json.RawMessage) []elicitField {
	if len(raw) == 0 {
		return nil
	}
	var schema struct {
		Properties map[string]struct {
			Title       string   `json:"title"`
			Description string   `json:"description"`
			Enum        []string `json:"enum"`
		} `json:"properties"`
	}
	if json.Unmarshal(raw, &schema) != nil || len(schema.Properties) == 0 {
		return nil
	}
	keys := make([]string, 0, len(schema.Properties))
	for k := range schema.Properties {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]elicitField, 0, len(keys))
	for _, k := range keys {
		prop := schema.Properties[k]
		out = append(out, elicitField{Key: k, Title: prop.Title, Description: prop.Description, Enum: prop.Enum})
	}
	return out
}

// agentComposerQueueBar lists follow-up prompts waiting for the current turn to
// finish right above the composer, with one-click immediate send (steer),
// re-edit, cancel, and clear-all controls.
func (a *App) agentComposerQueueBar(tab *Tab) {
	watchUI(func() string { return fmt.Sprint(tab.agentQueue) }, func(string) { a.agentComposerQueueBarView(tab) })
}

func (a *App) agentComposerQueueBarView(tab *Tab) {
	if len(tab.agentQueue) == 0 {
		return
	}
	p := a.palette
	ui.Column().Style(style.Width(style.Fill), style.MaxWidth(agentColumnWidth), style.Padding(8, 10), style.Radius(12), style.Gap(6), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.Hairline)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
			if svg := Chrome("list"); svg != nil {
				ui.Icon(svg).Style(style.Width(12), style.Height(12), style.TextColor(p.Brand), style.NoShrink(true))
			}
			ui.Textf(t("跟进队列 · %d 条待发送", "Queued follow-ups · %d"), len(tab.agentQueue)).
				Style(style.FontSize(11), style.FontWeight(style.Bold), style.TextColor(p.Ink), style.NoShrink(true))
			ui.Text(t("本轮结束后依次发送", "Sends automatically in order")).
				Style(style.FontSize(10), style.TextColor(p.Faint), style.Grow(1), style.SingleLine(true), style.Ellipsis("…"))
			if len(tab.agentQueue) > 1 {
				clearBtn := ui.ButtonBase().Style(style.Height(20), style.Padding(0, 7), style.Radius(5)).
					Label(t("全部取消", "Clear all")).Tooltip(t("清空所有排队消息", "Remove all queued messages"))
				clearBtn.Style(style.Hover(style.Background(p.Hover)))
				clearBtn.Children(func() {
					ui.Text(t("全部取消", "Clear all")).Style(style.FontSize(10), style.TextColor(p.Muted))
				})
				clearBtn.OnClick(func() {
					a.agentQueueClear(tab)
				})
			}
		})
		renderRows := func() {
			for idx, item := range tab.agentQueue {
				item := item
				preview := strings.ReplaceAll(strings.TrimSpace(item.Text), "\n", " ")
				if preview == "" && len(item.Attachments) > 0 {
					preview = fmt.Sprintf(t("[%d 个附件]", "[%d attachments]"), len(item.Attachments))
				}
				row := ui.Row().Key(fmt.Sprintf("q:%d", item.ID)).Style(style.Width(style.Fill), style.Gap(6), style.Padding(4, 6), style.Radius(8), style.Background(p.Surface), style.BorderWidth(1), style.BorderColor(p.Hairline), style.Align(style.Center))
				row.Children(func() {
					ui.Box().Style(style.Width(18), style.Height(18), style.Radius(5), style.Background(p.Chip), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true)).Children(func() {
						ui.Textf("%d", idx+1).Style(style.Font(homeMonoFont), style.FontSize(9.5), style.FontWeight(style.Bold), style.TextColor(p.Muted))
					})
					ui.Text(preview).Style(style.FontSize(11.5), style.TextColor(p.Ink), style.Grow(1), style.SingleLine(true), style.Ellipsis("…")).Tooltip(item.Text)
					if len(item.Attachments) > 0 && strings.TrimSpace(item.Text) != "" {
						ui.Row().Style(style.Height(18), style.Padding(0, 5), style.Radius(4), style.Background(p.Chip), style.Align(style.Center), style.NoShrink(true)).Children(func() {
							ui.Textf(t("%d 附件", "%d files"), len(item.Attachments)).Style(style.FontSize(9.5), style.TextColor(p.Muted))
						})
					}
					nowBtn := ui.ButtonBase().Style(style.Height(22), style.Padding(0, 7), style.Radius(6), style.Background(hexaAlpha(p.Brand, 0.12)), style.NoShrink(true)).
						Label(t("立即发送", "Send now")).Tooltip(t("打断当前轮次并立即发送这条消息", "Interrupt current turn and send now"))
					nowBtn.Style(style.Hover(style.Background(hexaAlpha(p.Brand, 0.20))))
					nowBtn.Children(func() {
						ui.Text(t("立即发送", "Send now")).Style(style.FontSize(10), style.FontWeight(500), style.TextColor(p.Brand))
					})
					nowBtn.OnClick(func() {
						a.agentQueuePromote(tab, item.ID)
					})
					editBtn := ui.ButtonBase().Style(style.Height(22), style.Padding(0, 7), style.Radius(6), style.NoShrink(true)).
						Label(t("重新编辑", "Edit")).Tooltip(t("放回输入框重新编辑", "Move back to composer to edit"))
					editBtn.Style(style.Hover(style.Background(p.Hover)))
					editBtn.Children(func() {
						ui.Text(t("编辑", "Edit")).Style(style.FontSize(10), style.TextColor(p.Muted))
					})
					editBtn.OnClick(func() {
						a.agentQueueEdit(tab, item)
					})
					delBtn := ui.ButtonBase().Style(style.Height(22), style.Padding(0, 6), style.Radius(6), style.NoShrink(true)).
						Label(t("取消", "Cancel")).Tooltip(t("取消这条排队消息", "Cancel queued message"))
					delColor := p.Muted
					{
						delBtn.Style(style.Hover(style.Background(hexaAlpha(p.Red, 0.12))))
					}
					delBtn.Children(func() {
						ui.Text(t("取消", "Cancel")).Style(style.FontSize(10), style.TextColor(delColor))
					})
					delBtn.OnClick(func() {
						a.agentQueueRemove(tab, item.ID)
					})
				})
			}
		}
		if len(tab.agentQueue) > 4 {
			ui.ScrollView().Style(style.Width(style.Fill), style.MaxHeight(156), style.Gap(4)).Children(renderRows)
		} else {
			ui.Column().Style(style.Width(style.Fill), style.Gap(4)).Children(renderRows)
		}
	})
}

// agentRewriteButton exposes AI prompt rewriting inside active ACP conversations.
func (a *App) agentRewriteButton(tk homeTokens, tab *Tab) {
	button := ui.ButtonBase().Style(style.Width(28), style.Height(28), style.Radius(8), style.NoShrink(true)).
		Label(t("让 AI 改写提示词", "Rewrite prompt with AI")).
		Tooltip(t("让 AI 润色输入框里的提示词", "Have AI polish the prompt in the composer"))
	button.Style(style.Hover(style.Background(tk.Hover)))
	button.Children(func() {
		if svg := Chrome("sparkles"); svg != nil {
			ui.Icon(svg).Style(style.Width(14), style.Height(14), style.TextColor(tk.Muted))
		}
	})
	button.OnClick(func() {
		if !a.rewriteBusy && tab != nil && strings.TrimSpace(tab.agentDraft) != "" {
			a.rewriteAgentDraft(tab)
		}
	})
}

func (a *App) rewriteAgentDraft(tab *Tab) {
	// Reuse the existing AI rewrite pipeline by routing through tab.agentDraft.
	orig := a.draft
	a.setDraft(tab.agentDraft)
	a.rewriteDraft()
	// If rewrite completed synchronously or asynchronously, sync back when done.
	go func() {
		deadline := time.Now().Add(30 * time.Second)
		for time.Now().Before(deadline) {
			time.Sleep(150 * time.Millisecond)
			done := false
			a.post(func() {
				if !a.rewriteBusy {
					if strings.TrimSpace(a.draft) != "" && a.draft != orig {
						tab.agentDraft = a.draft
					}
					a.setDraft(orig)
					done = true
				}
			})
			if done {
				return
			}
		}
	}()
}

// setDraft also updates the mounted composer when an action replaces its text.
func (a *App) setDraft(text string) {
	a.draft = text
	if a.draftSignal != nil {
		a.draftSignal.Set(text)
	}
}
