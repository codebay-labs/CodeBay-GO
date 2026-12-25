package app

import (
	"fmt"
	"slices"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/channels"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Keep visual order local and independent of the hub's routing order.
func (a *App) orderedMembers(ch channels.Channel) ([]channels.Member, bool) {
	prefs, _ := settingsValue(a.settingsValues, "ui", "channelRoster", ch.ID).(map[string]any)
	ids := settingsStringList(prefs, "order")
	ranks := make(map[string]int, len(ids))
	for i, id := range ids {
		ranks[id] = i
	}
	grouped := settingsBool(prefs, false, "grouped")
	list := slices.Clone(ch.Members)
	slices.SortStableFunc(list, func(l, r channels.Member) int {
		if grouped && l.Enabled != r.Enabled {
			if l.Enabled {
				return -1
			}
			return 1
		}
		x, ok := ranks[l.ID]
		if !ok {
			x = len(ids)
		}
		y, ok := ranks[r.ID]
		if !ok {
			y = len(ids)
		}
		return x - y
	})
	return list, grouped
}

func (a *App) saveRosterPreference(chID, key string, value any) {
	if err := a.saveSetting([]string{"ui", "channelRoster", chID, key}, value); err != nil {
		a.err = err.Error()
		return
	}
	a.notifyChannelsUI()
}

func (a *App) disconnectedMemberHosts(members []channels.Member) []string {
	var hosts []string
	seen := map[string]bool{}
	for _, m := range members {
		host := strings.TrimSpace(m.Remote)
		if host == "" || !m.Enabled || seen[host] {
			continue
		}
		seen[host] = true
		if a.remoteBackendFor(host) != nil {
			continue
		}
		if busy, _ := a.remoteConnection(host); !busy {
			hosts = append(hosts, host)
		}
	}
	return hosts
}

func (a *App) channelRosterMenu(ch channels.Channel) {
	st := &a.channels.dock
	if st.sorting {
		a.headerButton("check", t("完成排序", "Finish sorting"), true, func() { st.sorting = false })
		return
	}
	a.headerButton("ellipsis", t("管理成员", "Manage members"), false, nil).PopoverMenuButton(func(menu *ui.Menu) {
		_, grouped := a.orderedMembers(ch)
		menu.Item(t("调整成员顺序", "Reorder members")).Disabled(len(ch.Members) < 2).OnClick(func() { st.sorting = true })
		menu.Item(t("按启用状态分组", "Group by enabled status")).Checked(grouped).OnClick(func() { a.saveRosterPreference(ch.ID, "grouped", !grouped) })
		menu.Item(t("恢复添加顺序", "Restore original order")).OnClick(func() { a.saveRosterPreference(ch.ID, "order", nil) })
		menu.Separator()
		hosts := a.disconnectedMemberHosts(ch.Members)
		menu.Item(fmt.Sprintf(t("批量连接离线机器（%d）", "Connect offline machines (%d)"), len(hosts))).Disabled(len(hosts) == 0).OnClick(func() {
			for _, host := range hosts {
				a.triggerChannelRemoteAction(host)
			}
		})
	}, ui.PopoverMenuButtonOptions{
		Placement: ui.Placement{Side: ui.SideBottom, Align: s.End},
	})
}

func (a *App) channelRoster(ch channels.Channel, top channels.Topic) {
	list, grouped := a.orderedMembers(ch)
	p := a.channelDockPalette()
	if a.channels.dock.sorting {
		ui.Text(t("拖动成员调整顺序，或使用上下箭头。", "Drag members or use the arrows to reorder.")).Style(s.FontSize(metaFont), s.TextColor(p.Muted))
	}
	for len(list) > 0 {
		n := len(list)
		if grouped {
			n = 1
			for n < len(list) && list[n].Enabled == list[0].Enabled {
				n++
			}
			title := t("已停用", "Disabled")
			if list[0].Enabled {
				title = t("已启用", "Enabled")
			}
			ui.Textf("%s · %d", title, n).Style(s.Padding(6, 2, 2, 2), s.FontSize(metaFont), s.TextColor(p.Muted))
		}
		if a.channels.dock.sorting {
			a.memberSortRows(ch, list[:n])
		} else {
			for _, m := range list[:n] {
				a.channelMemberRow(ch, top, m, false)
			}
		}
		list = list[n:]
	}
}

func (a *App) memberSortRows(ch channels.Channel, members []channels.Member) {
	p := a.palette
	rows := make([]ui.Element, len(members))
	target := ui.NewSignal(-1)
	move := func(from, to int) {
		if to < 0 || to >= len(rows) || to == from {
			return
		}
		all, _ := a.orderedMembers(ch)
		ids := make([]string, len(all))
		for i, m := range all {
			ids[i] = m.ID
		}
		src, dst := slices.Index(ids, members[from].ID), slices.Index(ids, members[to].ID)
		if src < 0 || dst < 0 {
			return
		}
		id := ids[src]
		ids = slices.Insert(slices.Delete(ids, src, src+1), dst, id)
		a.saveRosterPreference(ch.ID, "order", stringListValue(ids))
	}
	for i, m := range members {
		row := ui.Row().Key("sort:"+m.ID).Style(s.Width(s.Fill), s.Height(40), s.Align(s.Center), s.Gap(5), s.Padding(0, 4), s.Radius(7), s.Background(func() s.Color {
			if target.Get() == i {
				return p.SelectedRow
			}
			return s.Transparent
		}))
		rows[i] = row
		row.Children(func() {
			handle := ui.Row().Label(t("拖动排序 ", "Drag to reorder ")+m.Label()).Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Gap(7), s.Align(s.Center))
			handle.Children(func() {
				ui.Icon(Chrome("list")).Style(s.Width(15), s.Height(15), s.TextColor(p.Muted))
				a.memberMark(m, 24, p.Ink)
				ui.Text(m.Label()).Style(s.FontSize(12), s.TextColor(p.Ink), s.SingleLine(true), s.MinWidth(0), s.Ellipsis("…"))
			})
			dragging := false
			handle.OnPointer(func(e ui.PointerEvent) {
				switch e.Kind {
				case ui.PointerPress:
					dragging = e.Button == 0
				case ui.PointerMove, ui.PointerRelease:
					if !dragging {
						return
					}
					dest := -1
					for j, r := range rows {
						b := r.Bounds()
						if e.Window.Y >= b.Y && e.Window.Y <= b.Y+b.H && e.Window.X >= b.X && e.Window.X <= b.X+b.W {
							dest = j
							break
						}
					}
					if e.Kind == ui.PointerRelease {
						dragging = false
						target.Set(-1)
						move(i, dest)
					} else {
						target.Set(dest)
					}
				default:
					dragging = false
					target.Set(-1)
				}
			})
			if i > 0 {
				a.headerButton("arrow-up", t("上移 ", "Move up ")+m.Label(), false, func() { move(i, i-1) })
			}
			if i+1 < len(rows) {
				a.headerButton("arrow-down", t("下移 ", "Move down ")+m.Label(), false, func() { move(i, i+1) })
			}
		})
	}
}
