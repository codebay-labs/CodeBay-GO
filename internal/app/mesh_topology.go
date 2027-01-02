package app

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const meshRefreshInterval = 5 * time.Second

// All Mesh entry points reveal the one Projects page. Flipping the page flag
// alone is insufficient when Crew, Studio or the separate Settings window is active.
func (a *App) openMeshTopology() {
	if a.settingsOpen {
		a.closeSettings()
		a.showWindow()
	}
	st := a.uiSt()
	st.machineMeshPage = true
	if !a.projectModeActive() {
		a.openStudioManager()
	}

	st.meshRequestEpoch++
	st.meshTopologyBusy = false
	st.meshTopology = nil
	st.meshTopologyErr = ""
	a.resetScrollState("mesh-topology")
	a.fetchMeshTopology()
	a.refreshModel()
}

func (a *App) fetchMeshTopology() {
	st := a.uiSt()
	if st.meshTopologyBusy {
		return
	}
	fn := a.rpcFunc()
	if fn == nil {
		st.meshTopology = nil
		st.meshTopologyErr = t("后台服务不可用", "Daemon unavailable")
		st.meshRequestAt = time.Now()
		return
	}
	st.meshTopologyBusy = true
	st.meshRequestAt = time.Now()
	epoch := st.meshRequestEpoch
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		var value protocol.MeshTopology
		err := fn(ctx, protocol.MethodMeshTopology, map[string]any{}, &value)
		a.post(func() {
			st := a.uiSt()
			if st.meshRequestEpoch != epoch {
				return
			}
			st.meshTopologyBusy = false
			if err != nil {
				st.meshTopology = nil
				st.meshTopologyErr = t("无法读取组网状态，请确认后台服务已更新。", "Could not read mesh status. Check that the daemon is up to date.")
				return
			}
			st.meshTopology = &value
			st.meshTopologyErr = ""
		})
	}()
}

func (a *App) setMeshMembership(host string, on bool) {
	st := a.uiSt()
	if host == "" || st.meshActionHost != "" || a.isMachineDisabled(host) {
		return
	}
	st.meshActionHost = host
	st.meshActionErr = ""
	hosts := slices.Clone(settingsStringList(a.settingsValues, protocol.SettingMeshHosts))
	hosts = slices.DeleteFunc(hosts, func(v string) bool { return v == host })
	if on {
		hosts = append(hosts, host)
	}
	fn := a.rpcFunc()
	if fn == nil {
		st.meshActionHost = ""
		st.meshActionErr = t("后台服务不可用", "Daemon unavailable")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), localRPCTimeout)
		defer cancel()
		var result localSettingsResult
		err := fn(ctx, protocol.MethodSettingsPatch, map[string]any{"patch": map[string]any{protocol.SettingMeshHosts: stringListValue(hosts)}}, &result)
		a.post(func() {
			st := a.uiSt()
			st.meshActionHost = ""
			if err != nil {
				st.meshActionErr = t("未能保存组网设置：", "Could not save mesh settings: ") + err.Error()
				return
			}
			a.setSettingsValues(result.Settings)
			delete(st.meshStates, host)
			// Invalidate an older in-flight snapshot before asking for the
			// membership committed by the backend.
			st.meshRequestEpoch++
			st.meshTopologyBusy = false
			if st.machineMeshPage {
				a.fetchMeshTopology()
			}
		})
	}()
}

func (a *App) meshTopologyPage(width float32) {
	p, st := a.palette, a.uiSt()
	ui.OnFrame(func(ui.Frame) bool {
		if !st.machineMeshPage || !a.projectModeActive() {
			return false
		}
		if !st.meshTopologyBusy && time.Since(st.meshRequestAt) >= meshRefreshInterval {
			a.fetchMeshTopology()
		}
		return true
	})
	ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Height(lightsRowHeight), style.Padding(0, 14), style.Gap(8), style.Align(style.Center)).DragWindow().Children(func() {
			a.desktopRevealControls()
			ui.Text(t("项目管理", "Projects")).Style(style.FontSize(listItemFont), style.TextColor(p.Muted))
			ui.Icon(Chrome("chevron-right")).Style(style.Width(10), style.Height(10), style.TextColor(p.Faint))
			ui.Text(t("工作空间组网", "Workspace mesh")).Style(style.FontSize(workspaceTitleFont), style.FontWeight(600), style.TextColor(p.Ink), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
			a.iconButton("smartphone", t("手机配对设置", "Phone pairing"), func() { a.openSettingsPage("pairing") })
			a.iconButton("refresh", t("刷新拓扑", "Refresh topology"), a.fetchMeshTopology)
		})
		ui.Box().Style(style.Width(style.Fill), style.Height(1), style.Background(p.DrawerDivider))
		ui.ScrollView().TrackScroll(a.scrollState("mesh-topology")).Key("mesh-topology-scroll").Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill), style.Padding(16), style.Gap(14)).Children(func() {
			type pageKey struct {
				topology                          *protocol.MeshTopology
				err, actionErr, actionHost, hosts string
			}
			watchUI(func() pageKey {
				var hosts strings.Builder
				for _, g := range a.machines() {
					fmt.Fprintf(&hosts, "%s|%s|%t|%t|%s;", g.host, a.machineDisplayName(g.host), a.meshRequested(g.host), a.isMachineDisabled(g.host), st.meshStates[g.host])
				}
				return pageKey{st.meshTopology, st.meshTopologyErr, st.meshActionErr, st.meshActionHost, hosts.String()}
			}, func(k pageKey) { a.meshTopologyContent(width, k.topology) })
		})
	})
	modalUI(&st.meshRemoveOpen, func() {
		panelForm(390).Children(func() {
			a.desktopDialogHeader(t("退出组网", "Leave mesh"), t("关闭", "Close"), func() { st.meshRemoveOpen = false })
			ui.Text(fmt.Sprintf(t("将 %s 移出工作空间？这不会删除远端历史。远端重新联网后才能确认撤销。", "Remove %s from this workspace? Its existing history is retained. Revocation reaches it when connectivity returns."), a.machineDisplayName(st.meshRemoveHost))).Style(style.FontSize(13), style.TextColor(p.Muted), style.Wrap(true))
			panelActions().Children(func() {
				dialogSecondaryButton(p, t("取消", "Cancel")).OnClick(func() { st.meshRemoveOpen = false })
				dangerButton(t("确认退出", "Confirm leave")).OnClick(func() { host := st.meshRemoveHost; st.meshRemoveOpen = false; a.setMeshMembership(host, false) })
			})
		})
	})
}

func (a *App) meshTopologyContent(width float32, top *protocol.MeshTopology) {
	p, st := a.palette, a.uiSt()
	ui.Column().Style(style.Width(style.Fill), style.Gap(7)).Children(func() {
		ui.Text(t("一个工作空间，多台机器", "One workspace, multiple machines")).Style(style.FontSize(20), style.FontWeight(650), style.TextColor(p.Ink))
		ui.Text(t("各节点独立保存协作数据，通过直连或 Relay 同步；项目代码不会自动同步。", "Invite servers over SSH. Each node stores collaboration data independently and syncs via direct links or Relay. Project source files are not synchronized.")).Style(style.FontSize(13), style.TextColor(p.Muted), style.Wrap(true))
		ui.Text(t("新增空节点默认同步最近 7 天；既有副本不裁剪，快照不可用时完整回填。", "New empty nodes sync the last 7 days by default. Existing replicas are not trimmed; unavailable snapshots fall back to full replay.")).Style(style.FontSize(12), style.TextColor(p.Muted), style.Wrap(true))
	})
	if top == nil {
		msg := t("正在读取后台的真实组网状态…", "Reading mesh state from the daemon…")
		if st.meshTopologyErr != "" {
			msg = st.meshTopologyErr
		}
		ui.Row().Style(panelCardStyle(p), style.Width(style.Fill), style.Padding(12)).Children(func() { ui.Text(msg).Style(style.FontSize(13), style.TextColor(p.Muted), style.Wrap(true)) })
	} else {
		a.meshTopologyGraph(width, top)
	}
	ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
		ui.Text(t("成员管理", "Members")).Style(style.FontSize(sectionTitleFont), style.FontWeight(600), style.TextColor(p.Ink), style.Grow(1))
		ui.Text(t("旧机器不会自动共享历史", "Existing machines do not automatically share history")).Style(style.FontSize(metaFont), style.TextColor(p.Muted))
	})
	ui.Text(t("加入后，该服务器会共享工作空间的会话、附件及适用的手机授权。仅点击加入组网后才开始。", "Joining shares workspace conversations, attachments and applicable phone grants. It only begins after selecting Join mesh.")).Style(style.FontSize(metaFont), style.TextColor(p.Muted), style.Wrap(true))
	if st.meshActionErr != "" {
		ui.Text(st.meshActionErr).Style(style.FontSize(13), style.TextColor(p.Red), style.Wrap(true))
	}
	nodes := map[string]protocol.MeshTopologyNode{}
	if top != nil {
		for _, node := range top.Nodes {
			if node.Host != "" {
				nodes[node.Host] = node
			}
		}
	}
	ui.Column().Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
		for _, g := range a.machines() {
			if g.host == "" {
				continue
			}
			a.meshMembershipRow(g.host, nodes[g.host], top != nil)
			delete(nodes, g.host)
		}
		// A removed inventory machine may still have a retired identity.
		if top != nil {
			for _, node := range top.Nodes {
				if node.Host != "" && nodes[node.Host].Retired {
					a.meshMembershipRow(node.Host, node, true)
				}
			}
		}
		if len(a.machines()) == 1 && len(nodes) == 0 {
			ui.Row().Style(style.Width(style.Fill), panelCardStyle(p), style.Padding(12), style.Align(style.Center), style.Gap(8)).Children(func() {
				ui.Text(t("还没有服务器。添加机器后可直接加入 Mesh。", "No servers yet. Add a machine to join Mesh.")).Style(style.Grow(1), style.MinWidth(0), style.FontSize(13), style.TextColor(p.Muted), style.Wrap(true))
				ui.Button(t("添加机器", "Add machine")).OnClick(a.openAddMachineDialog)
			})
		}
	})
	ui.Column().Style(style.Width(style.Fill), panelCardStyle(p), style.Padding(14), style.Gap(8)).Children(func() {
		ui.Text(t("离线与故障切换", "Offline & failover")).Style(style.FontSize(sectionTitleFont), style.FontWeight(600), style.TextColor(p.Ink))
		ui.Text(t("桌面离线时，已验证直连或 Relay 的节点可以继续同步；仅 SSH 的节点没有独立同步保证。已配对手机可切换到已授权节点。", "When the desktop is offline, nodes with verified direct or Relay links can keep syncing. SSH-only nodes have no independent sync guarantee. Paired phones can switch to authorized nodes.")).Style(style.FontSize(13), style.TextColor(p.Muted), style.Wrap(true))
		ui.Text(t("新增授权由桌面签发；撤销会随组网传播。完全隔离的节点只能在恢复连接后确认撤销。远端自启动未确认时，重启服务器后可能需要重新连接。", "New grants are issued by the desktop; revocations propagate through Mesh. An isolated node can only confirm revocation when connectivity returns. If remote autostart is unconfirmed, a server reboot may require reconnection.")).Style(style.FontSize(13), style.TextColor(p.Muted), style.Wrap(true))
	})
}

// The diagram is observational, not an inferred full mesh: all known edges
// are local-to-peer, because the daemon only reports its own recent requests.
// Keep members on the perimeter; the local node is not a forwarding hub.
type meshPoint struct{ x, y float32 }

func meshGraphPositions(n int, w float32) (points []meshPoint, height, cardW float32) {
	cardW = min(float32(174), max(float32(135), (w-86)/3))
	if n == 0 {
		return nil, 140, cardW
	}
	points = make([]meshPoint, n)
	// Wider peer sets use an overview with all peers visible, not a fake
	// fully-connected graph. Keeping everyone in one column fits narrow panes.
	if w < 410 {
		cardW = min(float32(220), w-24)
		height = float32(n)*124 + 16
		for i := range points {
			points[i] = meshPoint{w / 2, 68 + float32(i)*124}
		}
		return
	}
	if n == 1 {
		return []meshPoint{{w / 2, 90}}, 180, cardW
	}
	if n == 2 {
		radius := min(float32(245), (w-cardW-40)/2)
		return []meshPoint{{w/2 - radius, 100}, {w/2 + radius, 100}}, 200, cardW
	}
	if n <= 6 && w >= 520 {
		height = 330
		if n >= 5 {
			height = 410
		}
		rx, ry := min(float32(300), (w-cardW-32)/2), (height-112-32)/2
		for i := range points {
			angle := math.Pi + float64(i)*2*math.Pi/float64(n)
			points[i] = meshPoint{w/2 + rx*float32(math.Cos(angle)), height/2 + ry*float32(math.Sin(angle))}
		}
		return
	}
	height = float32(n-1)*124 + 16
	points[0] = meshPoint{cardW/2 + 24, height / 2}
	for i := 1; i < n; i++ {
		points[i] = meshPoint{w - cardW/2 - 24, 68 + float32(i-1)*124}
	}
	return
}

func meshDrawLink(painter *ui.Painter, from, to meshPoint, color style.Color, relay bool) {
	if !relay {
		painter.StrokePath(new(ui.Path).MoveTo(from.x, from.y).LineTo(to.x, to.y), 2, color)
		return
	}
	dx, dy := to.x-from.x, to.y-from.y
	distance := float32(math.Hypot(float64(dx), float64(dy)))
	if distance == 0 {
		return
	}
	for start := float32(0); start < distance; start += 12 {
		end := min(start+7, distance)
		painter.StrokePath(new(ui.Path).MoveTo(from.x+dx*start/distance, from.y+dy*start/distance).LineTo(from.x+dx*end/distance, from.y+dy*end/distance), 2, color)
	}
}

func meshObservedLinks(nodes []protocol.MeshTopologyNode, active bool) []int {
	if !active || len(nodes) == 0 || !nodes[0].Local || nodes[0].Retired {
		return nil
	}
	var links []int
	for i, n := range nodes {
		if i > 0 && !n.Local && !n.Retired && (n.ObservedRoute == "direct" || n.ObservedRoute == "relay") {
			links = append(links, i)
		}
	}
	return links
}

func (a *App) meshTopologyGraph(width float32, top *protocol.MeshTopology) {
	p := a.palette
	nodes := make([]protocol.MeshTopologyNode, 0, len(top.Nodes))
	for _, n := range top.Nodes {
		if !n.Retired && n.Local {
			nodes = append(nodes, n)
		}
	}
	for _, n := range top.Nodes {
		if !n.Retired && !n.Local {
			nodes = append(nodes, n)
		}
	}
	links := meshObservedLinks(nodes, top.Active)
	ui.Column().Style(style.Width(style.Fill), panelCardStyle(p), style.Padding(16), style.Gap(13)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8)).Children(func() {
			ui.Row().Style(style.Width(32), style.Height(32), style.Radius(9), style.Align(style.Center), style.Justify(style.Center), style.Background(hexaAlpha(p.Brand, .12))).Children(func() {
				ui.Icon(Chrome("git-branch")).Style(style.Width(17), style.Height(17), style.TextColor(p.Brand))
			})
			ui.Column().Style(style.Grow(1), style.Gap(2)).Children(func() {
				ui.Text(t("组网拓扑", "Mesh topology")).Style(style.FontSize(15), style.FontWeight(650), style.TextColor(p.Ink))
				ui.Text(t("工作空间 Mesh · 自主节点", "Workspace Mesh · Autonomous nodes")).Style(style.FontSize(metaFont), style.TextColor(p.Muted))
			})
			status, color := t("尚未创建", "Not created"), p.Muted
			if top.Active {
				status, color = t("已创建", "Active"), p.Green
			}
			ui.Row().Style(style.Padding(5, 9), style.Radius(6), style.Background(hexaAlpha(color, .1)), style.Gap(5), style.Align(style.Center)).Children(func() {
				ui.Box().Style(style.Width(6), style.Height(6), style.Radius(3), style.Background(color))
				ui.Text(status).Style(style.FontSize(metaFont), style.TextColor(color))
			})
		})
		if top.Active {
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(12)).Children(func() {
				a.meshMetric(t("成员节点", "Members"), len(nodes), p.Ink)
				ui.Box().Style(style.Width(1), style.Height(30), style.Background(p.Hairline))
				a.meshMetric(t("近期可达", "Reachable"), top.Online, p.Green)
				ui.Box().Style(style.Width(1), style.Height(30), style.Background(p.Hairline))
				a.meshMetric(t("完整历史副本", "Full-history copies"), top.Copies, p.Ink)
			})
		}
		graphW := max(float32(126), min(float32(880), width-78))
		points, h, cardW := meshGraphPositions(len(nodes), graphW)
		ui.Column().Style(style.Width(style.Fill), style.Radius(12), style.Background(p.Canvas), style.BorderWidth(1), style.BorderColor(p.Hairline), style.Align(style.Center), style.Overflow(style.Clip)).Children(func() {
			ui.Box().Key("mesh-graph").Style(style.Width(graphW), style.Height(h), style.NoShrink(true)).Draw(func(canvas *ui.Painter, r ui.Rect) {
				// A restrained dot grid is a background only; never a link.
				for x := float32(12); x < r.W; x += 22 {
					for y := float32(12); y < r.H; y += 22 {
						canvas.Fill(ui.Rect{X: r.X + x - .8, Y: r.Y + y - .8, W: 1.6, H: 1.6}, hexaAlpha(p.Faint, .18), .8)
					}
				}
				if graphW < 410 {
					return
				} // labels still show observations in narrow mode
				for _, i := range links {
					from, to := points[0], points[i]
					from.x += r.X
					from.y += r.Y
					to.x += r.X
					to.y += r.Y
					color := hexaAlpha(p.Green, .77)
					relay := nodes[i].ObservedRoute == "relay"
					if relay {
						color = hexaAlpha(p.Brand, .80)
					}
					meshDrawLink(canvas, from, to, color, relay)
				}
			}).Children(func() {
				// Inline edge labels for the common two-node case. No label
				// and no edge are invented when a route has not been observed.
				if len(nodes) == 2 && len(links) == 1 && graphW >= 410 {
					label, color := t("直连", "Direct"), p.Green
					if nodes[1].ObservedRoute == "relay" {
						label, color = t("Relay 中继", "Relay"), p.Brand
					}
					ui.Row().Style(style.Position(style.Absolute), style.Left(graphW/2-46), style.Top(h/2-12), style.Width(92), style.Height(24), style.Radius(12), style.Justify(style.Center), style.Align(style.Center), style.Background(p.Surface), style.BorderWidth(1), style.BorderColor(hexaAlpha(color, .35))).Children(func() { ui.Text(label).Style(style.FontSize(10.5), style.FontWeight(600), style.TextColor(color)) })
				}
				for i, n := range nodes {
					point := points[i]
					ui.Column().Key(fmt.Sprintf("mesh-node:%d", n.Slot)).Style(style.Position(style.Absolute), style.Left(point.x-cardW/2), style.Top(point.y-56), style.Width(cardW), style.Height(112)).Children(func() { a.meshNodeCard(n, top.Active) })
				}
				if len(nodes) == 0 {
					ui.Text(t("暂无组网成员", "No mesh members")).Style(style.FontSize(13), style.TextColor(p.Muted))
				}
			})
		})
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(13), style.Wrap(true)).Children(func() {
			a.meshRouteLegend(t("直连", "Direct"), p.Green, false)
			a.meshRouteLegend(t("Relay 中继", "Relay"), p.Brand, true)
			ui.Row().Style(style.Align(style.Center), style.Gap(5)).Children(func() {
				ui.Box().Style(style.Width(8), style.Height(8), style.Radius(4), style.BorderWidth(1), style.BorderColor(p.Muted))
				ui.Text(t("未观测到线路", "Unobserved route")).Style(style.FontSize(metaFont), style.TextColor(p.Muted))
			})
			ui.Spacer()
			if top.ObservedAt > 0 {
				ui.Text(fmt.Sprintf(t("更新于 %s", "Updated at %s"), time.UnixMilli(top.ObservedAt).Local().Format("15:04:05"))).Style(style.FontSize(metaFont), style.TextColor(p.Faint))
			}
		})
		ui.Text(t("仅显示本机最近 10 秒实际成功的同步线路；未探测到的链路不会绘制。本机不是中心转发节点。", "Only successful routes observed locally in the last 10 seconds are drawn. This machine is not a central forwarding hub.")).Style(style.FontSize(metaFont), style.TextColor(p.Muted), style.Wrap(true))
	})
}

func (a *App) meshRouteLegend(label string, color style.Color, relay bool) {
	ui.Row().Style(style.Align(style.Center), style.Gap(5)).Children(func() {
		ui.Box().Style(style.Width(24), style.Height(10)).Draw(func(canvas *ui.Painter, r ui.Rect) {
			meshDrawLink(canvas, meshPoint{r.X, r.Y + r.H/2}, meshPoint{r.X + r.W, r.Y + r.H/2}, color, relay)
		})
		ui.Text(label).Style(style.FontSize(metaFont), style.TextColor(a.palette.Muted))
	})
}

func (a *App) meshMetric(label string, value int, color style.Color) {
	p := a.palette
	ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Padding(6, 9), style.Gap(3)).Children(func() {
		ui.Text(fmt.Sprint(value)).Style(style.FontSize(23), style.FontWeight(650), style.TextColor(color))
		ui.Text(label).Style(style.FontSize(metaFont), style.TextColor(p.Muted), style.Wrap(true))
	})
}

func (a *App) meshNodeCard(n protocol.MeshTopologyNode, active bool) {
	p := a.palette
	name, icon := a.machineDisplayName(n.Host), "machine-remote"
	if n.Local {
		icon = "machine-local"
	} else if n.Host == "" {
		name = fmt.Sprintf(t("节点 %d", "Node %d"), n.Slot)
	}
	path, color := meshObservedRoute(n, p)
	if n.ObservedRoute == "relay" {
		color = p.Brand
	}
	if n.Local {
		path, color = t("本地工作空间", "Local workspace"), p.Muted
		if active {
			path, color = t("本机 · 独立副本", "This device · Independent replica"), p.Green
		}
	}
	border := p.Hairline
	if n.Local {
		border = hexaAlpha(p.Brand, .50)
	}
	ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(p.Surface), style.BorderWidth(1), style.BorderColor(border), style.Radius(11), style.Padding(10), style.Gap(6), style.Overflow(style.Clip)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Gap(7), style.Align(style.Center)).Children(func() {
			ui.Row().Style(style.Width(30), style.Height(30), style.Radius(8), style.Justify(style.Center), style.Align(style.Center), style.Background(hexaAlpha(color, .11))).Children(func() { ui.Icon(Chrome(icon)).Style(style.Width(17), style.Height(17), style.TextColor(color)) })
			ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
				ui.Text(name).Style(style.FontSize(13), style.FontWeight(600), style.TextColor(p.Ink), style.SingleLine(true), style.Ellipsis("…")).Tooltip(name)
				if n.Slot > 0 {
					ui.Text(fmt.Sprintf(t("节点 #%d", "Node #%d"), n.Slot)).Style(style.FontSize(10), style.TextColor(p.Faint))
				}
			})
		})
		ui.Row().Style(style.Align(style.Center), style.Gap(5), style.Width(style.Fill)).Children(func() {
			ui.Box().Style(style.Width(6), style.Height(6), style.Radius(3), style.Background(color), style.NoShrink(true))
			ui.Text(path).Style(style.FontSize(10.5), style.FontWeight(600), style.TextColor(color), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…")).Tooltip(path)
		})
		if n.HistoryKnown {
			ui.Text(meshHistoryLabel(n)).Style(style.FontSize(10), style.TextColor(p.Muted), style.SingleLine(true), style.Ellipsis("…")).Tooltip(meshHistoryLabel(n))
		}
		if !n.Local && len(n.PhoneRoutes) > 0 {
			routes := make([]string, 0, len(n.PhoneRoutes))
			for _, route := range n.PhoneRoutes {
				switch route {
				case "relay":
					routes = append(routes, "Relay")
				case "tailscale":
					routes = append(routes, "Tailscale")
				case "lan":
					routes = append(routes, t("局域网", "LAN"))
				}
			}
			phone := t("手机：", "Phone: ") + strings.Join(routes, " / ")
			ui.Text(phone).Style(style.FontSize(10), style.TextColor(p.Muted), style.SingleLine(true), style.Ellipsis("…")).Tooltip(t("已报告手机授权线路：", "Advertised phone routes: ") + strings.Join(routes, " / "))
		}
	})
}

func meshHistoryLabel(n protocol.MeshTopologyNode) string {
	if !n.HistoryReady {
		return t("正在回填历史 · 尚未就绪", "History syncing · Not ready")
	}
	if n.HistoryComplete {
		return t("完整日志正文", "Full journal bodies")
	}
	if n.HistorySince > 0 {
		day := time.UnixMilli(n.HistorySince).Local().Format("2006-01-02")
		return fmt.Sprintf(t("近期历史 · 自 %s", "Recent history · Since %s"), day)
	}
	return t("近期历史覆盖", "Recent history coverage")
}

func meshObservedRoute(n protocol.MeshTopologyNode, p Palette) (string, style.Color) {
	switch n.ObservedRoute {
	case "direct":
		return t("本机观测：直连", "Observed: direct"), p.Green
	case "relay":
		return t("本机观测：Relay", "Observed: Relay"), p.Green
	}
	if !n.DirectConfigured && !n.RelayConfigured {
		return t("仅 SSH · 无独立线路", "SSH only · No independent route"), p.Muted
	}
	return t("独立线路待验证", "Independent route unverified"), p.Muted
}

func (a *App) meshMembershipRow(host string, node protocol.MeshTopologyNode, known bool) {
	a.meshMembershipRowWithLeave(host, node, known, func() {
		st := a.uiSt()
		st.meshRemoveHost = host
		st.meshRemoveOpen = true
	})
}

func (a *App) meshMembershipRowWithLeave(host string, node protocol.MeshTopologyNode, known bool, onLeave func()) {
	p, st := a.palette, a.uiSt()
	requested := a.meshRequested(host)
	disabled := a.isMachineDisabled(host) || a.machineUnavailable(host)
	name := a.machineDisplayName(host)
	status := t("未加入", "Not joined")
	if !known {
		status = t("状态待确认", "Status unconfirmed")
	}
	if node.Retired {
		status = t("已退休身份 · 历史保留", "Retired identity · history retained")
	}
	if requested && !disabled {
		status = meshStateText(st.meshStates[host])
		if node.State != "" {
			status = meshStateText(node.State)
		}
	}
	if disabled {
		status = t("机器已停用/移除", "Machine disabled or removed")
	}
	ui.Row().Style(style.Width(style.Fill), panelCardStyle(p), style.Padding(10, 12), style.Align(style.Center), style.Gap(8)).Children(func() {
		ui.Icon(Chrome("machine-remote")).Style(style.Width(17), style.Height(17), style.TextColor(p.Muted))
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(3)).Children(func() {
			ui.Text(name).Style(style.FontSize(13), style.FontWeight(600), style.TextColor(p.Ink), style.SingleLine(true), style.Ellipsis("…")).Tooltip(host)
			ui.Text(status).Style(style.FontSize(metaFont), style.TextColor(p.Muted), style.Wrap(true))
		})
		if disabled {
			return
		}
		if requested {
			ui.Button(t("退出组网", "Leave mesh")).Disabled(st.meshActionHost != "").OnClick(onLeave)
		} else {
			ui.Button(t("加入组网", "Join mesh")).Disabled(st.meshActionHost != "").OnClick(func() { a.setMeshMembership(host, true) })
		}
	})
}
