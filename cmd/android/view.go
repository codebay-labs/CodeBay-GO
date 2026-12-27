package main

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/mobile"

	"github.com/codebay-labs/codebay-go/internal/mobilechat"
)

var (
	vFill   = s.Of(s.Width(s.Fill), s.Height(s.Fill))
	vPage   = s.Of(s.Padding(16), s.Gap(12))
	vMuted  = s.Of(s.FontSize(13), s.TextColor(s.Palette.TextMuted))
	vError  = s.Of(s.FontSize(13), s.TextColor(s.Palette.Danger))
	vH1     = s.Of(s.FontSize(22), s.FontWeight(s.Bold))
	vCard   = s.Of(s.Padding(12), s.Radius(12), s.Gap(6), s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border))
	vChip   = s.Of(s.Padding(5, 12), s.Radius(16), s.FontSize(13), s.FontWeight(s.Medium))
	vAccent = s.Of(s.Background(s.LightDark(s.RGBA(232, 241, 255, 1), s.RGBA(30, 58, 102, 1))), s.TextColor(s.Palette.Accent))
	vPlain  = s.Of(s.Background(s.Palette.Surface), s.TextColor(s.Palette.TextMuted))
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

// firstRune returns the first character of s for a round avatar.
func firstRune(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "·"
	}
	r := []rune(s)
	return string(r[0])
}

func avatarBox(label string, size float32, accent bool) ui.Element {
	bg := s.Palette.Surface
	fg := s.Palette.Text
	if accent {
		bg = s.Palette.Accent
		fg = s.Palette.AccentText
	}
	return ui.Box().Style(s.Of(
		s.Width(size), s.Height(size), s.Radius(size/2), s.NoShrink(true),
		s.Background(bg), s.Align(s.Center), s.Justify(s.Center),
	)).Children(func() {
		ui.Text(firstRune(label)).Style(s.Of(s.FontSize(size*0.42), s.FontWeight(s.Bold), s.TextColor(fg)))
	})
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
				r.Title(t(a.zh, "消息", "Messages"))
				a.groupsView()
			case r.Match("/contacts"):
				r.Title(t(a.zh, "通讯录", "Contacts"))
				a.contactsView()
			case r.Match("/me"):
				r.Title(t(a.zh, "我的", "Me"))
				a.meView()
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
			case r.Match("/dm/{dm}/t/{topic}"):
				dmID, topicID := r.Param("dm"), r.Param("topic")
				r.Title(a.chatTitle(dmID, topicID))
				a.chatView(r, dmID, topicID)
			}
		})
	})
}

func (a *app) chatTitle(groupID, topicID string) string {
	title := topicID
	if tp, ok := a.manager.Topic(groupID, topicID); ok && tp.Title != "" {
		title = tp.Title
	}
	if dm, ok := a.manager.DM(groupID); ok {
		name := dm.Title
		if name == "" {
			name = dm.Peer.Name
		}
		if name == "" {
			name = "@" + dm.Peer.Handle
		}
		return name + " · " + t(a.zh, "私聊", "DM")
	}
	if g, ok := a.manager.Group(groupID); ok && g.Name != "" {
		return g.Name + " · " + title
	}
	return title
}

// --- shared navigation ----------------------------------------------------

func (a *app) switchTab(path string) {
	a.router.Reset(path)
}

func (a *app) tabItem(label, path, active string) ui.Element {
	return ui.Box().Style(func() s.Attr {
		st := s.Of(s.Grow(1), s.Padding(8, 4), s.Radius(10), s.Align(s.Center), s.Justify(s.Center))
		if active == path {
			return s.Of(st, vAccent)
		}
		return s.Of(st, vPlain)
	}()).OnClick(func() { a.switchTab(path) }).Children(func() {
		ui.Text(label).Style(func() s.Attr {
			if active == path {
				return s.Of(s.FontSize(12), s.FontWeight(s.Bold), s.TextColor(s.Palette.Accent))
			}
			return s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
		}())
	})
}

func (a *app) bottomBar(active string) {
	ui.Row().Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(6, 8), s.Gap(4),
		s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border)).Children(func() {
		a.tabItem(t(a.zh, "消息", "Messages"), "/groups", active)
		a.tabItem(t(a.zh, "通讯录", "Contacts"), "/contacts", active)
		a.tabItem(t(a.zh, "我的", "Me"), "/me", active)
	})
}

// --- connect / scan -------------------------------------------------------

func (a *app) connectView() {
	ui.ScrollView().Style(vFill).TrackScroll(a.scroll("connect")).Children(func() {
		ui.Column().Style(s.Padding(24), s.Gap(14), s.Grow(1), s.Justify(s.Center), s.Align(s.Center)).Children(func() {
			avatarBox("C", 64, true)
			ui.Text("CodeBay Chat").Style(s.Of(s.FontSize(24), s.FontWeight(s.Bold), s.AlignSelf(s.Center)))
			ui.Text(t(a.zh, "群聊、话题与私聊，随身在线。", "Groups, topics and direct messages, on the go.")).
				Style(s.Of(vMuted, s.AlignSelf(s.Center)))
			ui.Text(t(a.zh,
				"在电脑端打开 CodeBay 聊天桥接的配对窗口，然后点击下方按钮扫描窗口中的一次性二维码。扫码成功并允许使用相机后会自动进入消息列表。",
				"Open the pairing window of the CodeBay chat bridge on your computer, then scan its one-time QR code. After allowing camera access you will enter your conversations automatically.")).
				Style(s.Of(vMuted, s.Padding(0, 8), s.AlignSelf(s.Center)))
			ui.PrimaryButton(t(a.zh, "扫码配对", "Scan to pair")).OnClick(a.openScan)
			ui.Text(t(a.zh,
				"仅支持扫描配对二维码，不支持手动输入地址或令牌；连接只通过 Tailscale 网络，不使用系统代理，不跟随重定向。",
				"Pairing is only possible by scanning the QR code; there is no manual address or token entry. Traffic stays on Tailscale, with no system proxy and no redirects.")).
				Style(s.Of(vMuted, s.TextAlign(s.Center), s.Padding(0, 8)))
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

// --- home (消息) -----------------------------------------------------------

// verifyPill renders the machine-verify badge: PASS, FAIL, 验收中 or 待验收.
func (a *app) verifyPill(state string) ui.Element {
	label := t(a.zh, "待验收", "Pending")
	style := s.Of(s.FontSize(11), s.FontWeight(s.Medium), s.Padding(2, 7), s.Radius(8),
		s.Background(s.Palette.Background), s.TextColor(s.Palette.TextMuted))
	switch state {
	case "pass":
		label = "PASS"
		style = s.Of(style,
			s.Background(s.LightDark(s.RGBA(232, 247, 239, 1), s.RGBA(27, 68, 48, 1))),
			s.TextColor(s.Palette.Success))
	case "fail":
		label = "FAIL"
		style = s.Of(style,
			s.Background(s.LightDark(s.RGBA(254, 236, 236, 1), s.RGBA(76, 34, 34, 1))),
			s.TextColor(s.Palette.Danger))
	case "running":
		label = t(a.zh, "验收中", "Verifying")
		style = s.Of(style, vAccent)
	}
	return ui.Text(label).Style(style)
}

// topicFilterChip renders one verify-state filter with its count.
func (a *app) topicFilterChip(value, label string, count int) ui.Element {
	return ui.Box().Style(func() s.Attr {
		st := s.Of(vChip, s.Padding(4, 10), s.FontSize(12))
		if a.topicFilter.Get() == value {
			return s.Of(st, vAccent)
		}
		return s.Of(st, vPlain, s.BorderWidth(1), s.BorderColor(s.Palette.Border))
	}()).OnClick(func() { a.setTopicFilter(value) }).Children(func() {
		ui.Text(fmt.Sprintf("%s %d", label, count))
	})
}

func (a *app) filterChip(value, label string) ui.Element {
	active := func() bool { return a.homeFilter.Peek() == value }
	return ui.Box().Style(func() s.Attr {
		if active() {
			return s.Of(vChip, vAccent)
		}
		return s.Of(vChip, vPlain, s.BorderWidth(1), s.BorderColor(s.Palette.Border))
	}()).OnClick(func() {
		a.homeFilter.Set(value)
		a.refreshHome()
	}).Children(func() {
		ui.Text(label)
	})
}

func (a *app) groupsView() {
	ui.Column().Style(vFill).Children(func() {
		a.unauthorizedBanner()
		ui.ScrollView().Style(s.Grow(1)).TrackScroll(a.scroll("groups")).Children(func() {
			ui.Column().Style(vPage).Children(func() {
				ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8)).Children(func() {
					ui.Text(t(a.zh, "消息", "Messages")).Style(s.Grow(1), s.FontSize(24), s.FontWeight(s.Bold))
					ui.Button(t(a.zh, "刷新", "Refresh")).Disabled(a.groupsLoading).OnClick(func() {
						a.loadGroups()
						a.loadDMs()
						a.loadContacts()
					})
				})
				ui.Row().Style(s.Direction(s.Horizontal), s.Gap(6), s.Align(s.Center)).Children(func() {
					a.filterChip("all", t(a.zh, "全部", "All"))
					a.filterChip("group", t(a.zh, "群聊", "Groups"))
					a.filterChip("dm", t(a.zh, "私聊", "DMs"))
					a.filterChip("topic", t(a.zh, "话题", "Topics"))
				})
				ui.Text(t(a.zh, "群聊", "Groups")).Style(s.Of(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted)))
				ui.Show(func() bool { return a.groupsLoading.Get() && len(a.groups.Get()) == 0 }, func() {
					ui.Text(t(a.zh, "加载中…", "Loading…")).Style(vMuted)
				})
				ui.Show(func() bool { return a.groupsErr.Get() != "" }, func() {
					ui.Column().Style(s.Gap(8)).Children(func() {
						ui.Text(a.groupsErr).Style(vError)
						ui.Button(t(a.zh, "重试", "Retry")).OnClick(a.loadGroups)
					})
				})
				ui.Show(func() bool { return a.dmsErr.Get() != "" }, func() {
					ui.Text(a.dmsErr).Style(vError)
				})
				ui.Show(func() bool { return len(a.homeRows.Get()) > 0 }, func() {
					ui.Column().Style(vCard).Children(func() {
						ui.For(a.homeRows, func(row homeRow) string { return row.Key }, func(row homeRow) {
							a.homeRowView(row)
							ui.Divider()
						})
					})
				})
				ui.Show(func() bool {
					return !a.groupsLoading.Get() && a.groupsErr.Get() == "" &&
						len(a.homeRows.Get()) == 0 && a.unauthorizedBannerError() == ""
				}, func() {
					ui.Text(t(a.zh, "还没有可用的会话。", "No conversations yet.")).Style(vMuted)
				})
				ui.Button(t(a.zh, "断开连接", "Disconnect")).Style(s.AlignSelf(s.Start)).OnClick(a.disconnect)
			})
		})
		a.bottomBar("/groups")
	})
}

func (a *app) unauthorizedBannerError() string {
	if a.connState.Get() != stateUnauthorized {
		return ""
	}
	return "unauthorized"
}

func (a *app) homeRowView(row homeRow) {
	accent := row.Kind == "dm" || row.Kind == "topic"
	leading := func() { avatarBox(row.Title, 40, accent) }
	trailing := func() {
		ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4)).Children(func() {
			if row.Kind == "topic" {
				a.verifyPill(row.VerifyState)
			}
			ui.Text(row.Tag).Style(s.Of(s.FontSize(11), s.Padding(2, 7), s.Radius(8),
				s.Background(s.Palette.Background), s.TextColor(s.Palette.TextMuted)))
		})
	}
	o := mobile.RowOptions{
		Title:      row.Title,
		Subtitle:   row.Subtitle,
		Leading:    leading,
		Trailing:   trailing,
		Disclosure: true,
	}
	switch row.Kind {
	case "group":
		vRow(o, func() { a.openGroup(row.ID) })
	case "dm":
		o.Subtitle = "@" + strings.TrimPrefix(row.Subtitle, "@")
		vRow(o, func() { a.openDMConversation(mobilechat.DM{ID: row.ID, TopicID: row.TopicID}) })
	case "topic":
		vRow(o, func() { a.openTopic(row.ID, row.TopicID) })
	}
}

func (a *app) groupSub(g mobilechat.Group) string { return groupSubtitle(a.zh, g) }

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

// --- contacts (通讯录) ------------------------------------------------------

func (a *app) contactsView() {
	ui.Column().Style(vFill).Children(func() {
		a.unauthorizedBanner()
		ui.ScrollView().Style(s.Grow(1)).TrackScroll(a.scroll("contacts")).Children(func() {
			ui.Column().Style(vPage).Children(func() {
				ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8)).Children(func() {
					ui.Text(t(a.zh, "通讯录", "Contacts")).Style(s.Grow(1), s.FontSize(24), s.FontWeight(s.Bold))
					ui.Button(t(a.zh, "刷新", "Refresh")).OnClick(func() {
						a.loadContacts()
						a.loadDMs()
					})
				})
				ui.Text(t(a.zh, "群组", "Groups")).Style(s.Of(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted)))
				ui.Show(func() bool { return len(a.groups.Get()) > 0 }, func() {
					ui.Column().Style(vCard).Children(func() {
						ui.For(a.groups, func(g mobilechat.Group) string { return g.ID }, func(g mobilechat.Group) {
							vRow(mobile.RowOptions{
								Title:      g.Name,
								Subtitle:   groupSubtitle(a.zh, g),
								Leading:    func() { avatarBox(g.Name, 40, true) },
								Disclosure: true,
							}, func() { a.openGroup(g.ID) })
							ui.Divider()
						})
					})
				})
				ui.Show(func() bool { return len(a.groups.Get()) == 0 }, func() {
					ui.Text(t(a.zh, "暂无可加入的群聊。", "No groups available.")).Style(vMuted)
				})
				ui.Text(t(a.zh, "成员", "Members")).Style(s.Of(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted)))
				ui.Show(func() bool { return a.contactsErr.Get() != "" }, func() {
					ui.Column().Style(s.Gap(8)).Children(func() {
						ui.Text(a.contactsErr).Style(vError)
						ui.Button(t(a.zh, "重试", "Retry")).Style(s.AlignSelf(s.Start)).OnClick(a.loadContacts)
					})
				})
				ui.Show(func() bool { return a.dmErr.Get() != "" }, func() {
					ui.Text(a.dmErr).Style(vError)
				})
				ui.Show(func() bool { return len(a.contacts.Get()) > 0 }, func() {
					ui.Column().Style(vCard).Children(func() {
						ui.For(a.contacts, func(c mobilechat.Contact) string { return c.Handle }, func(c mobilechat.Contact) {
							handle := c.Handle
							vRow(mobile.RowOptions{
								Title:      c.Name,
								Subtitle:   "@" + handle,
								Leading:    func() { avatarBox(c.Name, 40, false) },
								Disclosure: true,
							}, func() { a.openDM(handle) })
							ui.Divider()
						})
					})
				})
				ui.Show(func() bool {
					return len(a.contacts.Get()) == 0 && a.contactsErr.Get() == "" && a.dmOpening.Get() == ""
				}, func() {
					ui.Text(t(a.zh, "还没有可发起私聊的成员。", "No members to message yet.")).Style(vMuted)
				})
				ui.Show(func() bool { return a.dmOpening.Get() != "" }, func() {
					ui.Text(t(a.zh, "正在打开私聊…", "Opening direct message…")).Style(vMuted)
				})
			})
		})
		a.bottomBar("/contacts")
	})
}

// --- me (我的) --------------------------------------------------------------

func (a *app) meView() {
	ui.Column().Style(vFill).Children(func() {
		a.unauthorizedBanner()
		ui.ScrollView().Style(s.Grow(1)).TrackScroll(a.scroll("me")).Children(func() {
			ui.Column().Style(vPage).Children(func() {
				ui.Text(t(a.zh, "我的", "Me")).Style(vH1)
				ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(12)).Children(func() {
					avatarBox("C", 56, true)
					ui.Column().Style(s.Gap(2)).Children(func() {
						ui.Text("CodeBay Chat").Style(s.Of(s.FontSize(17), s.FontWeight(s.Bold)))
						ui.Text(t(a.zh, "Tailscale 内网 · 扫码配对会话", "Tailscale network · QR paired session")).Style(vMuted)
					})
				})
				ui.Column().Style(vCard).Children(func() {
					ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8)).Children(func() {
						ui.Text(t(a.zh, "连接状态", "Connection")).Style(vMuted, s.Grow(1))
						ui.Text(func() string {
							if a.connected.Peek() {
								return t(a.zh, "已连接", "Connected")
							}
							return t(a.zh, "未连接", "Not connected")
						}).Style(s.Of(s.FontSize(13), s.FontWeight(s.Bold), s.TextColor(s.Palette.Success)))
					})
					ui.Text(t(a.zh,
						"会话令牌只保存在本机进程内存；退出连接、桥接重启或切换设备后需要重新扫码。",
						"The session token lives only in process memory; disconnecting, restarting the bridge or switching devices requires scanning again.")).Style(vMuted)
				})
				ui.Row().Style(s.Direction(s.Horizontal), s.Gap(10)).Children(func() {
					a.statCard(t(a.zh, "群聊", "Groups"), len(a.groups.Get()))
					a.statCard(t(a.zh, "私聊", "DMs"), len(a.dms.Get()))
					a.statCard(t(a.zh, "成员", "Members"), len(a.contacts.Get()))
				})
				ui.Button(t(a.zh, "刷新通讯录", "Refresh directory")).Style(s.AlignSelf(s.Start)).OnClick(func() {
					a.loadDMs()
					a.loadContacts()
				})
				ui.Button(t(a.zh, "断开连接", "Disconnect")).Style(s.AlignSelf(s.Start)).OnClick(a.disconnect)
			})
		})
		a.bottomBar("/me")
	})
}

func (a *app) statCard(label string, n int) ui.Element {
	return ui.Column().Style(s.Of(s.Grow(1), s.Padding(12), s.Radius(12), s.Align(s.Center), s.Gap(2),
		s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border))).Children(func() {
		ui.Text(fmt.Sprintf("%d", n)).Style(s.Of(s.FontSize(20), s.FontWeight(s.Bold)))
		ui.Text(label).Style(vMuted)
	})
}

// --- topics ---------------------------------------------------------------

func (a *app) topicsView(groupID, title string) {
	ui.Column().Style(vFill).Children(func() {
		a.unauthorizedBanner()
		ui.ScrollView().Style(s.Grow(1)).TrackScroll(a.scroll("topics:" + groupID)).Children(func() {
			ui.Column().Style(vPage).Children(func() {
				ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(10)).Children(func() {
					avatarBox(title, 44, true)
					ui.Column().Style(s.Grow(1), s.Gap(2)).Children(func() {
						ui.Text(title).Style(s.Of(s.FontSize(19), s.FontWeight(s.Bold)))
						if g, ok := a.manager.Group(groupID); ok {
							ui.Text(groupSubtitle(a.zh, g)).Style(vMuted)
						}
					})
					ui.Button(t(a.zh, "刷新", "Refresh")).Disabled(a.topicsLoading).OnClick(func() { a.loadTopics(groupID) })
				})
				ui.Row().Style(s.Direction(s.Horizontal), s.Gap(6), s.Align(s.Center)).Children(func() {
					ui.Button(t(a.zh, "聊天", "Chat")).Style(s.Padding(4, 12), s.Radius(14)).OnClick(func() {
						if tps := a.topics.Get(); len(tps) > 0 {
							a.openTopic(groupID, tps[0].ID)
						}
					})
					ui.Text(func() string {
						return t(a.zh, fmt.Sprintf("话题 %d", len(a.topics.Get())), fmt.Sprintf("Topics %d", len(a.topics.Get())))
					}).Style(s.Of(s.Padding(4, 12), s.Radius(14), s.Background(s.Palette.Surface), s.FontWeight(s.Bold)))
				})
				ui.PrimaryButton(t(a.zh, "新建话题", "New topic")).Style(s.AlignSelf(s.Start)).OnClick(func() { a.openNewTopic(groupID) })
				ui.Row().Style(s.Direction(s.Horizontal), s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Overflow(s.ScrollX)).Children(func() {
					all, pass, running, fail := topicCounts(a.topics.Get())
					a.topicFilterChip("all", t(a.zh, "全部", "All"), all)
					a.topicFilterChip("pass", "PASS", pass)
					a.topicFilterChip("running", t(a.zh, "验收中", "Verifying"), running)
					a.topicFilterChip("fail", "FAIL", fail)
				})
				ui.Show(func() bool { return a.topicsLoading.Get() && len(a.topics.Get()) == 0 }, func() {
					ui.Text(t(a.zh, "加载中…", "Loading…")).Style(vMuted)
				})
				ui.Show(func() bool { return a.topicsErr.Get() != "" }, func() {
					ui.Column().Style(s.Gap(8)).Children(func() {
						ui.Text(a.topicsErr).Style(vError)
						ui.Button(t(a.zh, "重试", "Retry")).OnClick(func() { a.loadTopics(groupID) })
					})
				})
				ui.Show(func() bool { return len(a.topicsFiltered.Get()) > 0 }, func() {
					ui.Column().Style(vCard).Children(func() {
						ui.For(a.topicsFiltered, func(tp mobilechat.Topic) string { return tp.ID }, func(tp mobilechat.Topic) {
							state := topicVerifyState(tp)
							vRow(mobile.RowOptions{
								Title:      tp.Title,
								Subtitle:   t(a.zh, "群内话题 · 点击进入讨论", "Topic · open discussion"),
								Leading:    func() { avatarBox("#", 36, false) },
								Trailing:   func() { a.verifyPill(state) },
								Disclosure: true,
							}, func() { a.openTopic(groupID, tp.ID) })
							ui.Divider()
						})
					})
				})
				ui.Show(func() bool {
					return len(a.topics.Get()) > 0 && len(a.topicsFiltered.Get()) == 0
				}, func() {
					ui.Column().Style(s.Gap(8)).Children(func() {
						ui.Text(t(a.zh, "没有符合筛选条件的话题。", "No topics match this filter.")).Style(vMuted)
						ui.Button(t(a.zh, "查看全部", "Show all")).Style(s.AlignSelf(s.Start)).OnClick(func() { a.setTopicFilter("all") })
					})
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
			groupName := groupID
			if g, ok := a.manager.Group(groupID); ok && g.Name != "" {
				groupName = g.Name
			}
			ui.Text(t(a.zh, "发布到群聊“"+groupName+"”，群内成员都可以看到这个话题。", "Post to \""+groupName+"\"; every group member can see this topic.")).Style(vMuted)
			ui.Column().Style(vCard).Children(func() {
				ui.Text(t(a.zh, "话题标题（最多 200 字）", "Topic title (up to 200 characters)")).Style(vMuted)
				ui.TextInput(a.newTopicTitle).
					Placeholder(t(a.zh, "例如：发布计划", "e.g. Release plan")).
					ReturnKey(ui.ReturnGo).
					OnSubmit(func() { a.createTopic(groupID) }).
					Label(t(a.zh, "话题标题", "Topic title"))
			})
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
		a.topicMetaBar(groupID, topicID)
		ui.ScrollView().Style(s.Grow(1)).TrackScroll(vm.scroll).Children(func() {
			ui.Column().Style(s.Padding(12), s.Gap(12)).Children(func() {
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
					a.messageRow(groupID, topicID, m)
				})
			})
		})
		a.composer(groupID, vm)
		mobile.Sheet(a.verifyOpen, mobile.SheetOptions{Detents: []float32{0.92}, Label: t(a.zh, "验收详情", "Verify details")}, a.verifySheet)
	})
}

// topicMetaBar shows the completion criteria and machine-verify conclusion
// above the conversation. It is hidden for topics without any verify metadata.
func (a *app) topicMetaBar(groupID, topicID string) {
	tp, ok := a.manager.Topic(groupID, topicID)
	if !ok || !topicHasMeta(tp) {
		return
	}
	goal := doneMeansText(tp.DoneMeans)
	ui.Row().Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(8, 12), s.Gap(8), s.Align(s.Center),
		s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border)).Children(func() {
		text := t(a.zh, "完成标准：", "Done means: ")
		if goal == "" {
			text = t(a.zh, "验收状态", "Verification")
		} else {
			text += goal
		}
		ui.Text(text).Style(s.Grow(1), s.FontSize(12), s.TextColor(s.Palette.TextMuted))
		a.verifyPill(topicVerifyState(tp))
		ui.Button(t(a.zh, "验收详情", "Verify details")).
			Style(s.Padding(2, 8), s.FontSize(12), s.Radius(8)).
			OnClick(func() { a.openVerify(groupID, topicID) })
	})
}

// verifySheet is the sanitized verify-details panel. It shows only the
// conclusion, the configured/sanitized command and timestamp; raw logs,
// outputs, remote hosts and workdirs are never part of the /v1 contract.
func (a *app) verifySheet() {
	tp, ok := a.manager.Topic(a.verifyGroup, a.verifyTopic)
	if !ok {
		tp = mobilechat.Topic{ID: a.verifyTopic}
	}
	groupName := a.verifyGroup
	if g, ok := a.manager.Group(a.verifyGroup); ok && g.Name != "" {
		groupName = g.Name
	}
	state := topicVerifyState(tp)
	headline := t(a.zh, "待验收 · 尚未运行", "Pending · not run yet")
	switch state {
	case "pass":
		headline = t(a.zh, "PASS · 验收通过", "PASS · Verified")
	case "fail":
		headline = t(a.zh, "FAIL · 验收未通过", "FAIL · Not verified")
	case "running":
		headline = t(a.zh, "验收中 · 正在验收", "Verifying · in progress")
	}
	goal := doneMeansText(tp.DoneMeans)
	ui.Column().Style(s.Grow(1), s.Padding(16), s.Gap(12)).Children(func() {
		ui.ScrollView().Style(s.Grow(1)).TrackScroll(a.scroll("verify-sheet")).Children(func() {
			ui.Column().Style(s.Gap(12)).Children(func() {
				ui.Column().Style(s.Gap(4)).Children(func() {
					ui.Text(t(a.zh, "验收详情", "Verify details")).Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted))
					ui.Text(headline).Style(s.FontSize(19), s.FontWeight(s.Bold))
					ui.Text(tp.Title + " · " + groupName).Style(vMuted)
				})
				ui.Column().Style(vCard).Children(func() {
					ui.Text(t(a.zh, "完成标准", "Done means")).Style(vMuted)
					if goal != "" {
						ui.Text(goal).Style(s.FontSize(14))
					} else {
						ui.Text(t(a.zh, "未设置完成标准。", "No completion criteria set.")).Style(vMuted)
					}
				})
				ui.Column().Style(vCard).Children(func() {
					ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8)).Children(func() {
						ui.Text(t(a.zh, "机器验收", "Machine verify")).Style(s.Grow(1), s.FontSize(14), s.FontWeight(s.Medium))
						a.verifyPill(state)
					})
					command := strings.TrimSpace(tp.Verify.Command)
					if command != "" {
						ui.Text(command).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
					} else {
						ui.Text(t(a.zh, "尚未配置机器验收命令。", "No machine verify command configured.")).Style(vMuted)
					}
					if tp.Verify.At != "" {
						if ts := formatMsgTime(tp.Verify.At); ts != "" {
							ui.Text(t(a.zh, "最近验收：", "Last verified: ") + ts).Style(vMuted)
						}
					}
				})
				ui.Text(t(a.zh,
					"仅展示脱敏后的验收结论与命令，不包含原始日志与输出。",
					"Only the sanitized verdict and command are shown; raw logs and output are never included.")).
					Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
			})
		})
		ui.Button(t(a.zh, "返回话题讨论", "Back to discussion")).OnClick(a.closeVerify)
		ui.Button(t(a.zh, "关闭", "Close")).OnClick(a.closeVerify)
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

func (a *app) messageRow(groupID, topicID string, m mobilechat.Message) {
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
	bubble := s.Of(s.MaxWidth(s.Percent(82)), s.Gap(4), s.Padding(9, 12), s.Radius(12))
	nameStyle := s.Of(s.FontSize(12), s.FontWeight(s.Bold))
	var textColor s.Attr
	if user {
		bubble = s.Of(bubble, s.Background(s.Palette.Accent))
		nameStyle = s.Of(nameStyle, s.TextColor(s.Palette.AccentText))
		textColor = s.TextColor(s.Palette.AccentText)
	} else {
		bubble = s.Of(bubble, s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border))
		nameStyle = s.Of(nameStyle, s.TextColor(s.Palette.TextMuted))
		textColor = s.TextColor(s.Palette.Text)
	}
	row := ui.Row().Style(s.Width(s.Fill), s.Direction(s.Horizontal), s.Gap(8), s.Align(s.Start))
	if user {
		row = ui.Row().Style(s.Width(s.Fill), s.Direction(s.Horizontal), s.Justify(s.End))
	}
	meta := messageMeta(m)
	row.Children(func() {
		if !user {
			avatarBox(sender, 32, false)
		}
		ui.Column().Style(s.MaxWidth(s.Percent(84)), s.Gap(3)).Children(func() {
			if !user {
				ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6)).Children(func() {
					ui.Text(sender).Style(nameStyle)
					if meta != "" {
						ui.Text(meta).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
					}
				})
			}
			ui.Column().Style(bubble).Children(func() {
				ui.Text(m.Text).Style(textColor)
				ui.Row().Style(s.Direction(s.Horizontal), s.Gap(6), s.Align(s.Center)).Children(func() {
					a.statusBadge(m, user)
				})
			})
			a.toolsBlock(m)
			if tp, ok := a.anchoredTopic(groupID, topicID, m.ID); ok {
				ui.Button(t(a.zh, "关联话题：", "Thread: ")+tp.Title).
					Style(s.AlignSelf(s.Start), s.Padding(3, 8), s.FontSize(12), s.Radius(8),
						s.Background(s.Palette.Background), s.TextColor(s.Palette.Accent)).
					OnClick(func() { a.openTopic(groupID, tp.ID) })
			}
		})
	})
}

// messageMeta formats the sender handle and message time as a compact label.
func messageMeta(m mobilechat.Message) string {
	parts := make([]string, 0, 2)
	if h := strings.TrimSpace(m.SenderHandle); h != "" {
		parts = append(parts, "@"+h)
	}
	if ts := formatMsgTime(m.CreatedAt); ts != "" {
		parts = append(parts, ts)
	}
	return strings.Join(parts, " · ")
}

// formatMsgTime formats an RFC3339 timestamp in local time as HH:MM, or
// returns "" when the value is absent or malformed.
func formatMsgTime(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	tm, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return ""
	}
	return tm.Local().Format("15:04")
}

// formatDuration renders a millisecond duration compactly.
func formatDuration(ms int64) string {
	if ms <= 0 {
		return ""
	}
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	return fmt.Sprintf("%.1fs", float64(ms)/1000)
}

// toolsBlock renders a collapsible tool-call summary under a message bubble.
func (a *app) toolsBlock(m mobilechat.Message) {
	if len(m.Tools) == 0 {
		return
	}
	total := m.DurationMs
	if total <= 0 {
		for _, tl := range m.Tools {
			total += tl.DurationMs
		}
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
		ui.Button(func() string {
			arrow := "▸"
			if a.toolsExpanded(m.ID) {
				arrow = "▾"
			}
			label := fmt.Sprintf("%s %s", arrow, t(a.zh,
				fmt.Sprintf("已调用 %d 项工具", len(m.Tools)),
				fmt.Sprintf("%d tool calls", len(m.Tools))))
			if d := formatDuration(total); d != "" {
				label += " · " + d
			}
			return label
		}).Style(s.AlignSelf(s.Start), s.Padding(3, 8), s.FontSize(12), s.Radius(8),
			s.Background(s.Palette.Background), s.TextColor(s.Palette.TextMuted)).
			OnClick(func() { a.toggleTools(m.ID) })
		ui.Show(func() bool { return a.toolsExpanded(m.ID) }, func() {
			ui.Column().Style(s.Padding(8, 10), s.Radius(10), s.Gap(4),
				s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border)).Children(func() {
				for _, tl := range m.Tools {
					parts := []string{tl.Name}
					if tl.Kind != "" {
						parts = append(parts, tl.Kind)
					}
					if tl.Status != "" {
						parts = append(parts, tl.Status)
					}
					if d := formatDuration(tl.DurationMs); d != "" {
						parts = append(parts, d)
					}
					ui.Text("· "+strings.Join(parts, " · ")).
						Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
				}
			})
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
