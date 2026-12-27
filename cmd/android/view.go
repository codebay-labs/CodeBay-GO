package main

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/mobile"

	"github.com/codebay-labs/codebay-go/internal/mobilechat"
)

var (
	vFill  = s.Of(s.Width(s.Fill), s.Height(s.Fill))
	vPage  = s.Of(s.Padding(16), s.Gap(12))
	vMuted = s.Of(s.FontSize(13), s.TextColor(s.Palette.TextMuted))
	vError = s.Of(s.FontSize(13), s.TextColor(s.Palette.Danger))
	vH1    = s.Of(s.FontSize(20), s.FontWeight(s.Bold))
)

// t picks the string for the current interface language.
func t(zh bool, zhS, enS string) string {
	if zh {
		return zhS
	}
	return enS
}

// isZhLocale treats Chinese tags and an unknown locale as Chinese.
func isZhLocale(locale string) bool {
	l := strings.ToLower(strings.TrimSpace(locale))
	if l == "" {
		return true
	}
	return strings.HasPrefix(l, "zh")
}

// vRow builds a mobile list row that is clickable when fn is set.
func vRow(o mobile.RowOptions, fn func()) ui.Element {
	r := mobile.ListRow(o)
	if fn != nil {
		r.OnClick(fn).Focusable()
	}
	return r
}

// View is the root view: one router stack with a phone-friendly single
// column per page.
func (a *app) View() {
	c := ui.Current()
	a.ui = c
	a.zh = isZhLocale(c.Locale())
	ui.OnCleanup(func() { a.Close() })
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Palette.Background)).Children(func() {
		// On phones the system stack draws its own bar; elsewhere we show
		// a back button so navigation still works.
		ui.Show(func() bool { return !a.router.InSystemStack() && a.router.CanGoBack() }, func() {
			ui.Row().Style(s.Width(s.Fill), s.Padding(4, 8), s.Align(s.Center), s.Background(s.Palette.Surface)).Children(func() {
				ui.Button(func() string { return "‹ " + t(a.zh, "返回", "Back") }).OnClick(func() { a.router.Back() })
			})
		})
		a.router.View(func(r *ui.Route) {
			switch {
			case r.Match("/"):
				r.Title("CodeBay Chat")
				a.connectView()
			case r.Match("/scan"):
				r.Title(t(a.zh, "扫码配对", "Scan to pair"))
				a.scanView(r)
			case r.Match("/groups"):
				r.Title(t(a.zh, "群聊", "Groups"))
				a.groupsView()
			case r.Match("/g/{group}/topics"):
				groupID := r.Param("group")
				title := groupID
				if g, ok := a.manager.Group(groupID); ok && g.Name != "" {
					title = g.Name
				}
				r.Title(title + " · " + t(a.zh, "话题", "Topics"))
				a.topicsView(groupID, title)
			case r.Match("/g/{group}/new-topic"):
				r.Title(t(a.zh, "新建话题", "New topic"))
				a.newTopicView(r.Param("group"))
			case r.Match("/g/{group}/t/{topic}"):
				groupID, topicID := r.Param("group"), r.Param("topic")
				r.Title(a.chatTitle(groupID, topicID))
				a.chatView(r, groupID, topicID)
			}
		})
	})
}

func (a *app) chatTitle(groupID, topicID string) string {
	title := topicID
	if tp, ok := a.manager.Topic(groupID, topicID); ok && tp.Title != "" {
		title = tp.Title
	}
	if g, ok := a.manager.Group(groupID); ok && g.Name != "" {
		return g.Name + " · " + title
	}
	return title
}

// --- connect / scan -------------------------------------------------------

func (a *app) connectView() {
	ui.ScrollView().Style(vFill).TrackScroll(a.scroll("connect")).Children(func() {
		ui.Column().Style(s.Padding(20), s.Gap(14)).Children(func() {
			ui.Text("CodeBay Chat").Style(vH1)
			ui.Text(t(a.zh,
				"在电脑端打开 CodeBay 聊天桥接的配对窗口，然后点击下方按钮扫描窗口中的一次性二维码。扫码成功并允许使用相机后会自动进入群聊列表。",
				"Open the pairing window of the CodeBay chat bridge on your computer, then scan its one-time QR code. After allowing camera access you will enter your groups automatically.")).Style(vMuted)
			ui.PrimaryButton(t(a.zh, "扫码配对", "Scan to pair")).
				Style(s.AlignSelf(s.Start)).
				OnClick(a.openScan)
			ui.Text(t(a.zh,
				"仅支持扫描配对二维码，不支持手动输入地址或令牌；连接只通过 Tailscale 网络，不使用系统代理，不跟随重定向。",
				"Pairing is only possible by scanning the QR code; there is no manual address or token entry. Traffic stays on Tailscale, with no system proxy and no redirects.")).Style(vMuted)
		})
	})
}

// scanView shows the camera preview and the pairing flow status for one
// single-column page. The camera is released as soon as a frame is accepted,
// permission is denied, the page is left, or the app leaves the foreground.
func (a *app) scanView(r *ui.Route) {
	ui.Effect(func() {
		active := r.Active()
		ui.AfterFrame(func() {
			if !active {
				a.cancelScan()
			}
		})
	})
	ui.OnCleanup(a.abortScan)
	ui.Column().Style(vFill).Children(func() {
		ui.Show(func() bool {
			return a.scanState.Get() == scanActive && a.scanner != nil
		}, func() {
			cam := a.scanner
			if cam == nil {
				return
			}
			ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(240), s.Background(s.RGBA(0, 0, 0, 1))).Children(func() {
				ui.WebView(cam.view).Style(vFill)
			})
		})
		ui.Show(func() bool { return a.scanState.Get() != scanActive }, func() {
			ui.ScrollView().Style(vFill).TrackScroll(a.scroll("scan")).Children(func() {
				ui.Column().Style(s.Padding(20), s.Gap(12)).Children(func() {
					ui.Show(func() bool { return a.scanState.Get() == scanRequesting }, func() {
						ui.Text(t(a.zh, "正在准备相机…", "Preparing the camera…")).Style(vMuted)
					})
					ui.Show(func() bool { return a.scanState.Get() == scanActive }, func() {
						ui.Text(t(a.zh, "正在取景…", "Camera preview active.")).Style(vMuted)
					})
					ui.Show(func() bool { return a.scanState.Get() == scanPairing }, func() {
						ui.Text(t(a.zh, "正在配对…", "Pairing…")).Style(vMuted)
					})
					ui.Show(func() bool { return a.scanState.Get() == scanDenied }, func() {
						ui.Text(t(a.zh,
							"需要相机权限才能扫码。请在系统设置中允许相机权限后重试。",
							"Camera permission is required to scan. Allow camera access in system settings and try again.")).Style(vError)
						ui.Row().Style(s.Direction(s.Horizontal), s.Gap(8), s.Align(s.Center)).Children(func() {
							ui.PrimaryButton(t(a.zh, "打开系统设置", "Open settings")).OnClick(a.openCameraSettings)
							ui.Button(t(a.zh, "重试", "Try again")).OnClick(a.beginScan)
						})
					})
					ui.Show(func() bool { return a.scanState.Get() == scanRestricted }, func() {
						ui.Text(t(a.zh,
							"系统限制了相机权限，无法扫码配对。",
							"Camera access is restricted by the system, so scanning is unavailable.")).Style(vError)
						ui.Button(t(a.zh, "重试", "Try again")).Style(s.AlignSelf(s.Start)).OnClick(a.beginScan)
					})
					ui.Show(func() bool { return a.scanState.Get() == scanUnavailable }, func() {
						ui.Text(func() string {
							if msg := a.pairErr.Get(); msg != "" {
								return msg
							}
							return t(a.zh, "无法使用相机，请检查系统相机权限后重试。", "Camera unavailable. Check the camera permission and try again.")
						}).Style(vError)
						ui.Button(t(a.zh, "重试", "Try again")).Style(s.AlignSelf(s.Start)).OnClick(a.beginScan)
					})
					ui.Show(func() bool { return a.scanState.Get() == scanFailed }, func() {
						ui.Text(func() string {
							if msg := a.pairErr.Get(); msg != "" {
								return msg
							}
							return t(a.zh, "配对失败，请在电脑端刷新二维码后重新扫码。", "Pairing failed. Refresh the QR code on desktop and scan again.")
						}).Style(vError)
						ui.PrimaryButton(t(a.zh, "重新扫码", "Scan again")).
							Style(s.AlignSelf(s.Start)).
							OnClick(a.beginScan)
					})
					ui.Show(func() bool { return a.scanState.Get() == scanIdle }, func() {
						ui.Text(t(a.zh,
							"点击下方按钮打开相机并扫描电脑端配对窗口中的二维码。",
							"Tap below to open the camera and scan the QR code in the desktop pairing window.")).Style(vMuted)
						ui.Show(func() bool { return a.pairErr.Get() != "" }, func() {
							ui.Text(a.pairErr).Style(vError)
						})
						ui.PrimaryButton(t(a.zh, "开始扫码", "Start scanning")).
							Style(s.AlignSelf(s.Start)).
							OnClick(a.beginScan)
					})
					ui.Show(func() bool {
						st := a.scanState.Get()
						return a.pairErr.Get() != "" && (st == scanDenied || st == scanRestricted)
					}, func() {
						ui.Text(a.pairErr).Style(vError)
					})
				})
			})
		})
		ui.Show(func() bool { return a.scanState.Get() == scanActive }, func() {
			ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(16), s.Gap(10), s.Background(s.Palette.Surface)).Children(func() {
				ui.Text(t(a.zh,
					"将电脑端配对窗口中的二维码放入取景框。",
					"Point the camera at the QR code in the desktop pairing window.")).Style(vMuted)
				ui.Button(t(a.zh, "取消扫码", "Cancel scan")).
					Style(s.AlignSelf(s.Start)).
					OnClick(a.cancelScan)
			})
		})
	})
}

// --- groups ---------------------------------------------------------------

func (a *app) groupsView() {
	ui.Column().Style(vFill).Children(func() {
		a.unauthorizedBanner()
		ui.ScrollView().Style(s.Grow(1)).TrackScroll(a.scroll("groups")).Children(func() {
			ui.Column().Style(vPage).Children(func() {
				ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8)).Children(func() {
					ui.Text(t(a.zh, "群聊", "Groups")).Style(s.Grow(1), s.FontSize(18), s.FontWeight(s.Bold))
					ui.Button(t(a.zh, "刷新", "Refresh")).Disabled(a.groupsLoading).OnClick(a.loadGroups)
				})
				ui.Show(func() bool { return a.groupsLoading.Get() && len(a.groups.Get()) == 0 }, func() {
					ui.Text(t(a.zh, "加载中…", "Loading…")).Style(vMuted)
				})
				ui.Show(func() bool { return a.groupsErr.Get() != "" }, func() {
					ui.Column().Style(s.Gap(8)).Children(func() {
						ui.Text(a.groupsErr).Style(vError)
						ui.Button(t(a.zh, "重试", "Retry")).OnClick(a.loadGroups)
					})
				})
				ui.For(a.groups, func(g mobilechat.Group) string { return g.ID }, func(g mobilechat.Group) {
					vRow(mobile.RowOptions{
						Title:      g.Name,
						Subtitle:   groupSubtitle(a.zh, g),
						Disclosure: true,
					}, func() { a.openGroup(g.ID) })
					ui.Divider()
				})
				ui.Show(func() bool {
					return !a.groupsLoading.Get() && a.groupsErr.Get() == "" && len(a.groups.Get()) == 0
				}, func() {
					ui.Text(t(a.zh, "还没有可用的群聊。", "No groups available.")).Style(vMuted)
				})
				ui.Button(t(a.zh, "断开连接", "Disconnect")).Style(s.AlignSelf(s.Start)).OnClick(a.disconnect)
			})
		})
	})
}

func groupSubtitle(zh bool, g mobilechat.Group) string {
	sub := t(zh, fmt.Sprintf("%d 位成员", len(g.Members)), fmt.Sprintf("%d members", len(g.Members)))
	if len(g.Members) == 0 {
		return sub
	}
	names := make([]string, 0, len(g.Members))
	for _, m := range g.Members {
		switch {
		case m.Name != "":
			names = append(names, m.Name)
		case m.Handle != "":
			names = append(names, m.Handle)
		}
	}
	if len(names) == 0 {
		return sub
	}
	return sub + " · " + strings.Join(names, ", ")
}

// --- topics ---------------------------------------------------------------

func (a *app) topicsView(groupID, title string) {
	ui.Column().Style(vFill).Children(func() {
		a.unauthorizedBanner()
		ui.ScrollView().Style(s.Grow(1)).TrackScroll(a.scroll("topics:" + groupID)).Children(func() {
			ui.Column().Style(vPage).Children(func() {
				ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8)).Children(func() {
					ui.Text(title).Style(s.Grow(1), s.FontSize(18), s.FontWeight(s.Bold))
					ui.Button(t(a.zh, "刷新", "Refresh")).Disabled(a.topicsLoading).OnClick(func() { a.loadTopics(groupID) })
				})
				ui.PrimaryButton(t(a.zh, "新建话题", "New topic")).Style(s.AlignSelf(s.Start)).OnClick(func() { a.openNewTopic(groupID) })
				ui.Show(func() bool { return a.topicsLoading.Get() && len(a.topics.Get()) == 0 }, func() {
					ui.Text(t(a.zh, "加载中…", "Loading…")).Style(vMuted)
				})
				ui.Show(func() bool { return a.topicsErr.Get() != "" }, func() {
					ui.Column().Style(s.Gap(8)).Children(func() {
						ui.Text(a.topicsErr).Style(vError)
						ui.Button(t(a.zh, "重试", "Retry")).OnClick(func() { a.loadTopics(groupID) })
					})
				})
				ui.For(a.topics, func(tp mobilechat.Topic) string { return tp.ID }, func(tp mobilechat.Topic) {
					vRow(mobile.RowOptions{
						Title:      tp.Title,
						Disclosure: true,
					}, func() { a.openTopic(groupID, tp.ID) })
					ui.Divider()
				})
				ui.Show(func() bool {
					return !a.topicsLoading.Get() && a.topicsErr.Get() == "" && len(a.topics.Get()) == 0
				}, func() {
					ui.Text(t(a.zh, "还没有话题，新建一个开始对话。", "No topics yet. Create one to start.")).Style(vMuted)
				})
			})
		})
	})
}

func (a *app) newTopicView(groupID string) {
	ui.ScrollView().Style(vFill).TrackScroll(a.scroll("new-topic:" + groupID)).Children(func() {
		ui.Column().Style(s.Padding(20), s.Gap(12)).Children(func() {
			ui.Text(t(a.zh, "新建话题", "New topic")).Style(vH1)
			ui.Text(t(a.zh, "话题标题（最多 200 字）", "Topic title (up to 200 characters)")).Style(vMuted)
			ui.TextInput(a.newTopicTitle).
				Placeholder(t(a.zh, "例如：发布计划", "e.g. Release plan")).
				ReturnKey(ui.ReturnGo).
				OnSubmit(func() { a.createTopic(groupID) }).
				Label(t(a.zh, "话题标题", "Topic title"))
			ui.Show(func() bool { return a.newTopicErr.Get() != "" }, func() {
				ui.Text(a.newTopicErr).Style(vError)
			})
			ui.PrimaryButton(func() string {
				if a.newTopicCreating.Get() {
					return t(a.zh, "创建中…", "Creating…")
				}
				return t(a.zh, "创建", "Create")
			}).Disabled(a.newTopicCreating).Style(s.AlignSelf(s.Start)).OnClick(func() { a.createTopic(groupID) })
		})
	})
}

// --- chat -----------------------------------------------------------------

func (a *app) chatView(r *ui.Route, groupID, topicID string) {
	vm := a.chatFor(groupID, topicID)
	// Polling only runs while this page is the active route and the app is
	// in the foreground.
	ui.Effect(func() {
		active := r.Active()
		ui.AfterFrame(func() {
			if active {
				a.enterChat(vm)
			} else {
				a.leaveChat(vm)
			}
		})
	})
	ui.OnCleanup(func() { a.leaveChat(vm) })

	ui.Column().Style(vFill).Children(func() {
		a.chatBanner()
		ui.ScrollView().Style(s.Grow(1)).TrackScroll(vm.scroll).Children(func() {
			ui.Column().Style(s.Padding(12), s.Gap(10)).Children(func() {
				ui.Show(func() bool { return vm.loaded.Get() && len(vm.msgs.Get()) > 0 }, func() {
					ui.Column().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
						ui.Show(func() bool { return vm.hasMore.Get() }, func() {
							ui.Button(func() string {
								if vm.older.Get() {
									return t(a.zh, "加载中…", "Loading…")
								}
								return t(a.zh, "加载更早消息", "Load older")
							}).Disabled(vm.older).OnClick(func() { a.loadOlder(vm) })
						})
						ui.Show(func() bool { return !vm.hasMore.Get() }, func() {
							ui.Text(t(a.zh, "没有更早的消息了", "No older messages")).Style(vMuted)
						})
						ui.Show(func() bool { return vm.olderE.Get() != "" }, func() {
							ui.Column().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
								ui.Text(vm.olderE).Style(vError)
								ui.Button(t(a.zh, "重试加载", "Retry loading")).OnClick(func() { a.loadOlder(vm) })
							})
						})
					})
				})
				ui.Show(func() bool { return !vm.loaded.Get() && vm.olderE.Get() == "" }, func() {
					ui.Text(t(a.zh, "正在加载消息…", "Loading messages…")).Style(s.Of(s.FontSize(13), s.TextColor(s.Palette.TextMuted), s.AlignSelf(s.Center)))
				})
				ui.Show(func() bool { return vm.loaded.Get() && len(vm.msgs.Get()) == 0 }, func() {
					ui.Text(t(a.zh, "还没有消息，发一条开始对话。", "No messages yet. Send one to start.")).Style(s.Of(s.FontSize(13), s.TextColor(s.Palette.TextMuted), s.AlignSelf(s.Center), s.Padding(24, 12)))
				})
				ui.For(vm.msgs, func(m mobilechat.Message) int64 { return m.ID }, func(m mobilechat.Message) {
					a.messageRow(m)
				})
			})
		})
		a.composer(groupID, vm)
	})
}

// chatBanner shows refresh state in the conversation: offline, paused,
// refreshing, or an expired token that needs reconnecting.
func (a *app) chatBanner() {
	ui.Show(func() bool {
		switch a.connState.Get() {
		case stateOffline, stateUnauthorized, statePaused, stateConnecting:
			return true
		}
		return false
	}, func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(8, 12), s.Gap(8), s.Align(s.Center), s.Background(s.Palette.Surface)).Children(func() {
			ui.Text(func() string {
				switch a.connState.Get() {
				case stateConnecting:
					return t(a.zh, "正在刷新…", "Refreshing…")
				case statePaused:
					return t(a.zh, "已暂停刷新，回到前台后自动恢复", "Refreshing paused in background")
				case stateUnauthorized:
					if msg := a.connErr.Get(); msg != "" {
						return msg
					}
					return t(a.zh, "令牌无效或已过期，请重新连接", "Access token rejected; connect again")
				default:
					if msg := a.connErr.Get(); msg != "" {
						return t(a.zh, "连接中断：", "Disconnected: ") + msg
					}
					return t(a.zh, "连接中断，正在重连…", "Disconnected; retrying…")
				}
			}).Style(s.Grow(1), s.FontSize(13), s.TextColor(s.Palette.Danger))
			ui.Show(func() bool { return a.connState.Get() == stateOffline }, func() {
				ui.Button(t(a.zh, "重试", "Retry")).OnClick(a.retryConnection)
			})
			ui.Show(func() bool { return a.connState.Get() == stateUnauthorized }, func() {
				ui.Button(t(a.zh, "重新连接", "Reconnect")).OnClick(a.disconnect)
			})
		})
	})
}

// unauthorizedBanner offers reconnecting when a request failed with 401.
func (a *app) unauthorizedBanner() {
	ui.Show(func() bool { return a.connState.Get() == stateUnauthorized }, func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(8, 12), s.Gap(8), s.Align(s.Center), s.Background(s.Palette.Surface)).Children(func() {
			ui.Text(func() string {
				if msg := a.connErr.Get(); msg != "" {
					return msg
				}
				return t(a.zh, "令牌无效或已过期，请重新连接", "Access token rejected; connect again")
			}).Style(s.Grow(1), s.FontSize(13), s.TextColor(s.Palette.Danger))
			ui.Button(t(a.zh, "重新连接", "Reconnect")).OnClick(a.disconnect)
		})
	})
}

func (a *app) messageRow(m mobilechat.Message) {
	if m.Kind == mobilechat.KindSystem {
		ui.Column().Style(s.Width(s.Fill), s.Align(s.Center), s.Padding(2, 12)).Children(func() {
			ui.Text(m.Text).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
		})
		return
	}
	user := m.Kind == mobilechat.KindUser
	sender := m.Sender
	if sender == "" {
		if user {
			sender = t(a.zh, "我", "Me")
		} else {
			sender = t(a.zh, "成员", "Member")
		}
	}
	bubble := s.Of(s.MaxWidth(s.Percent(85)), s.Gap(4), s.Padding(8, 12), s.Radius(12))
	nameStyle := s.Of(s.FontSize(12), s.FontWeight(s.Bold))
	var textColor s.Attr
	if user {
		bubble = s.Of(bubble, s.AlignSelf(s.End), s.Background(s.Palette.Accent))
		nameStyle = s.Of(nameStyle, s.TextColor(s.Palette.AccentText))
		textColor = s.TextColor(s.Palette.AccentText)
	} else {
		bubble = s.Of(bubble, s.AlignSelf(s.Start), s.Background(s.Palette.Surface))
		nameStyle = s.Of(nameStyle, s.TextColor(s.Palette.TextMuted))
		textColor = s.TextColor(s.Palette.Text)
	}
	ui.Column().Style(s.Width(s.Fill)).Children(func() {
		ui.Column().Style(bubble).Children(func() {
			ui.Row().Style(s.Direction(s.Horizontal), s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Text(sender).Style(nameStyle)
				a.statusBadge(m, user)
			})
			ui.Text(m.Text).Style(textColor)
		})
	})
}

func (a *app) statusBadge(m mobilechat.Message, onAccent bool) {
	switch m.Status {
	case mobilechat.StatusRunning:
		col := s.Palette.Accent
		if onAccent {
			// On the accent bubble, use the bubble's text color.
			col = s.Palette.AccentText
		}
		ui.Text(t(a.zh, "回复中…", "Replying…")).Style(s.Of(s.FontSize(12), s.TextColor(col)))
	case mobilechat.StatusFailed:
		ui.Text(t(a.zh, "失败", "Failed")).Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.Danger)))
	case mobilechat.StatusCanceled:
		ui.Text(t(a.zh, "已取消", "Canceled")).Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted)))
	}
}

func (a *app) composer(groupID string, vm *chatVM) {
	members := a.manager.Members(groupID)
	ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(8, 12), s.Gap(8), s.Background(s.Palette.Surface)).Children(func() {
		if len(members) > 0 {
			ui.Row().Style(s.Direction(s.Horizontal), s.Width(s.Fill), s.Gap(6), s.Overflow(s.ScrollX), s.NoShrink(true)).Children(func() {
				for _, m := range members {
					handle := m.Handle
					if handle == "" {
						continue
					}
					ui.Button("@"+handle).
						Style(s.Padding(4, 10), s.FontSize(13), s.Radius(14), s.NoShrink(true), s.Background(s.Palette.Background), s.TextColor(s.Palette.Accent)).
						OnClick(func() { a.insertMention(vm, handle) })
				}
			})
		}
		ui.Show(func() bool { return vm.sendE.Get() != "" }, func() {
			ui.Text(vm.sendE).Style(vError)
		})
		ui.Row().Style(s.Direction(s.Horizontal), s.Width(s.Fill), s.Gap(8), s.Align(s.End)).Children(func() {
			ui.TextArea(vm.draft).
				Lines(1, 6).
				Placeholder(t(a.zh, "输入消息", "Type a message")).
				OnChange(func() {
					vm.chat.SetDraft(vm.draft.Peek())
					if vm.chat.SendErr != nil {
						vm.chat.ClearSendError()
						vm.sendE.Set("")
					}
				}).
				TextRanges(func() []ui.TextRange { return mentionRanges(vm.draft.Get(), s.Palette.Accent) }).
				Label(t(a.zh, "消息", "Message")).
				Style(s.Grow(1), s.MinHeight(40), s.MaxHeight(120))
			ui.PrimaryButton(func() string {
				if vm.sending.Get() {
					return t(a.zh, "发送中…", "Sending…")
				}
				return t(a.zh, "发送", "Send")
			}).Disabled(vm.sending).OnClick(func() { a.send(vm) })
		})
	})
}

var mentionRE = regexp.MustCompile(`(?:^|[\s　])@[A-Za-z0-9_.-]+`)

// mentionRanges highlights @handle tokens in the draft, in rune offsets.
func mentionRanges(text string, col s.Color) []ui.TextRange {
	if text == "" || !strings.Contains(text, "@") {
		return nil
	}
	var out []ui.TextRange
	for _, loc := range mentionRE.FindAllStringIndex(text, -1) {
		at := strings.IndexByte(text[loc[0]:loc[1]], '@')
		if at < 0 {
			continue
		}
		startByte := loc[0] + at
		start := utf8.RuneCountInString(text[:startByte])
		end := start + utf8.RuneCountInString(text[startByte:loc[1]])
		out = append(out, ui.TextRange{
			Start:    start,
			End:      end,
			Color:    col,
			Weight:   s.Bold,
			Radius:   4,
			PaddingX: 2,
		})
	}
	return out
}
