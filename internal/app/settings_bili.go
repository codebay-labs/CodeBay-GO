package app

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/bilicontext"
	"github.com/codebay-labs/codebay-go/internal/paths"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const biliRepoURL = "https://github.com/ranxianglei/billion-context"

type biliHostState struct {
	status     bilicontext.Status
	loaded     bool
	loading    bool
	installing bool
	progress   string
	err        string
}

func (a *App) biliHostStateFor(host string) *biliHostState {
	host = strings.TrimSpace(host)
	if a.biliHosts == nil {
		a.biliHosts = map[string]*biliHostState{}
	}
	st := a.biliHosts[host]
	if st == nil {
		st = &biliHostState{}
		a.biliHosts[host] = st
	}
	return st
}

func (a *App) biliHostReady(host string) bool {
	st := a.biliHostStateFor(host)
	return st.loaded && st.status.Ready
}

func (a *App) setBiliHostStatus(host string, status bilicontext.Status) {
	st := a.biliHostStateFor(host)
	changed := !st.loaded || st.status != status || st.err != ""
	st.status = status
	st.loaded = true
	st.loading = false
	st.err = ""
	if !changed {
		return
	}
	a.biliGen++
	if a.settingsWin != nil {
		a.settingsWin.Invalidate()
	}
	a.notifyChannelsUI()
}

func (a *App) ensureBiliStatus(host string, force bool) {
	host = strings.TrimSpace(host)
	st := a.biliHostStateFor(host)
	if st.installing || st.loading || (st.loaded && !force) {
		return
	}
	var cachedRemote *remoteBackend
	if host != "" {
		cachedRemote = a.remoteBackendFor(host)
		// Passive renders must never cold-connect SSH; selectAgentMachine and
		// fetchRemoteMemberAgents own remote discovery and populate bili status.
		if cachedRemote == nil && !force {
			return
		}
	}
	st.loading = true
	st.err = ""
	checkLocal := a.biliLocalCheck
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var status bilicontext.Status
		var err error
		if host == "" {
			if checkLocal != nil {
				status = checkLocal(ctx)
			} else {
				status = bilicontext.NewManager(filepath.Join(paths.DataDir(), "bili")).Status(ctx)
			}
		} else {
			b := cachedRemote
			if b == nil {
				b, err = a.ensureRemoteBackend(host)
			}
			if err == nil {
				err = b.transport.rpc(ctx, protocol.MethodBiliStatus, nil, &status)
			}
		}
		a.post(func() {
			cur := a.biliHostStateFor(host)
			cur.loading = false
			changed := false
			if err != nil {
				if cur.err != err.Error() {
					cur.err = err.Error()
					changed = true
				}
			} else {
				if !cur.loaded || cur.status != status || cur.err != "" {
					changed = true
				}
				cur.status = status
				cur.loaded = true
				cur.err = ""
			}
			if changed {
				a.biliGen++
				if a.settingsWin != nil {
					a.settingsWin.Invalidate()
				}
				a.notifyChannelsUI()
			}
		})
	}()
}

func (a *App) installBiliOnHost(host string) {
	host = strings.TrimSpace(host)
	st := a.biliHostStateFor(host)
	if st.installing {
		return
	}
	st.installing = true
	st.loading = false
	st.err = ""
	st.progress = t("正在安装 Node.js 与 billion-context…", "Installing Node.js and billion-context…")
	a.biliGen++
	if a.settingsWin != nil {
		a.settingsWin.Invalidate()
	}

	installLocal := a.biliLocalInst
	var proxyEnv []string
	if host == "" {
		proxyEnv = a.proxyEnvironment()
	}
	mirror := bilicontext.MirrorConfigFromValues(a.settingsValuesForHost(host))
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		var status bilicontext.Status
		var err error
		if host == "" {
			onProgress := func(msg string) {
				a.post(func() {
					cur := a.biliHostStateFor(host)
					if cur.installing {
						cur.progress = msg
						a.biliGen++
						if a.settingsWin != nil {
							a.settingsWin.Invalidate()
						}
					}
				})
			}
			if installLocal != nil {
				status, err = installLocal(ctx, proxyEnv, onProgress)
			} else {
				status, err = bilicontext.NewManager(filepath.Join(paths.DataDir(), "bili")).InstallWithOptions(ctx, bilicontext.InstallOptions{
					Env:    proxyEnv,
					Mirror: mirror,
				}, onProgress)
			}
		} else {
			var b *remoteBackend
			b, err = a.ensureRemoteBackend(host)
			if err == nil {
				var resp struct {
					Status bilicontext.Status `json:"status"`
					Logs   []string           `json:"logs"`
				}
				err = b.transport.rpc(ctx, protocol.MethodBiliInstall, map[string]any{"mirror": mirror}, &resp)
				if err == nil {
					status = resp.Status
				}
			}
		}
		a.post(func() {
			cur := a.biliHostStateFor(host)
			cur.installing = false
			cur.progress = ""
			if err != nil {
				cur.err = err.Error()
			} else {
				cur.status = status
				cur.loaded = true
				cur.err = ""
			}
			a.biliGen++
			if a.settingsWin != nil {
				a.settingsWin.Invalidate()
			}
			a.notifyChannelsUI()
		})
	}()
}

func (a *App) biliVersionSummary(status bilicontext.Status) string {
	var parts []string
	if status.NodeInstalled {
		if status.NodeVersion != "" {
			parts = append(parts, "Node "+status.NodeVersion)
		} else {
			parts = append(parts, "Node >= 22")
		}
	}
	if status.BiliInstalled {
		if status.BiliVersion != "" {
			parts = append(parts, "billion-context "+status.BiliVersion)
		} else {
			parts = append(parts, "billion-context")
		}
	}
	return strings.Join(parts, " · ")
}

func (a *App) biliMissingSummary(status bilicontext.Status) string {
	var missing []string
	if !status.NodeInstalled {
		missing = append(missing, "Node.js >= 22")
	}
	if !status.BiliInstalled {
		missing = append(missing, "billion-context")
	}
	if len(missing) == 0 {
		return t("未检测到运行环境，点击安装即可自动部署。", "Runtime not detected; click install to deploy automatically.")
	}
	return fmt.Sprintf(t("缺少 %s。点击安装将自动部署到该机器的托管目录（无需 sudo）。", "Missing %s. Install deploys automatically to this machine's managed directory (no sudo)."), strings.Join(missing, "、"))
}

func (a *App) settingsBiliCard(writeErr *string) {
	host := strings.TrimSpace(a.agentEditor.host)
	a.ensureBiliStatus(host, false)
	st := a.biliHostStateFor(host)
	p := a.settingsPalette()
	mirror := bilicontext.MirrorConfigFromValues(a.editAgentValues())

	a.settingsCard(func() {
		ui.Column().Style(s.Padding(12, 14), s.Gap(10)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
					ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
						ui.Text(t("超长上下文引擎 (billion-context)", "Long Context Engine (billion-context)")).
							Style(s.FontSize(12.5), s.FontWeight(s.Bold), s.TextColor(p.Ink), s.SingleLine(true))
						switch {
						case st.installing:
							a.settingsPill(t("安装中…", "Installing…"), "amber")
						case st.loading && !st.loaded:
							a.settingsPill(t("检测中…", "Checking…"), "muted")
						case st.loaded && st.status.Ready:
							a.settingsPill(t("已安装", "Installed"), "green")
						default:
							a.settingsPill(t("未安装", "Not installed"), "amber")
						}
					})
					switch {
					case st.installing:
						msg := st.progress
						if msg == "" {
							msg = t("正在安装 Node.js 与 billion-context…", "Installing Node.js and billion-context…")
						}
						ui.Text(msg).Style(s.FontSize(11), s.TextColor(p.Muted), s.MaxLines(2)).Tooltip(msg)
					case st.loaded && st.status.Ready:
						summary := a.biliVersionSummary(st.status)
						if summary != "" {
							ui.Text(summary).Style(s.FontSize(11), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"))
						}
						ui.Text(t("已就绪：该机器上的群成员可在成员设置中开启超长上下文。", "Ready: channel members on this machine can enable Billion Context.")).
							Style(s.FontSize(10.5), s.TextColor(p.Faint), s.MaxLines(2))
					case st.loading && !st.loaded:
						ui.Text(t("正在检测该机器上的 Node.js 与 billion-context…", "Checking Node.js and billion-context on this machine…")).
							Style(s.FontSize(11), s.TextColor(p.Muted))
					default:
						ui.Text(a.biliMissingSummary(st.status)).
							Style(s.FontSize(10.5), s.TextColor(p.Faint), s.MaxLines(2))
					}
				})
				switch {
				case st.installing:
					// Busy installing: omit duplicate action buttons.
				case st.loaded && st.status.Ready:
					a.settingsSmallButton(t("检测状态", "Recheck"), "plain").OnClick(func() {
						a.ensureBiliStatus(host, true)
					})
				default:
					label := t("安装到本机", "Install locally")
					if host != "" {
						label = t("安装到远端机器", "Install on remote")
					}
					if st.err != "" {
						label = t("重试安装", "Retry install")
					}
					a.settingsSmallButton(label, "accent").OnClick(func() {
						a.installBiliOnHost(host)
					})
				}
			})
			if st.err != "" {
				ui.Text(st.err).Style(s.FontSize(11), s.TextColor(p.Red), s.MaxLines(3)).Tooltip(st.err)
			}
			ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(p.Hairline))
			ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
					ui.Text(t("Node / npm 镜像源", "Node / npm Mirror")).Style(s.FontSize(11.5), s.FontWeight(500), s.TextColor(p.Ink), s.NoShrink(true))
					ui.Spacer()
					a.settingsSegmented([]settingsChoice{
						{t("自动", "Auto"), bilicontext.MirrorAuto},
						{t("国内镜像", "China (npmmirror)"), bilicontext.MirrorCN},
						{t("官方源", "Official"), bilicontext.MirrorOfficial},
						{t("自定义", "Custom"), bilicontext.MirrorCustom},
					}, mirror.Mode, func(value string) {
						a.settingsWrite(settingsPatch([]string{"packageMirror", "mode"}, value), writeErr)
					})
				})
				if mirror.Mode == bilicontext.MirrorCustom {
					npmVal := mirror.NPMRegistry
					nodeVal := mirror.NodeMirror
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
						ui.Text("npm Registry").Style(s.FontSize(11), s.TextColor(p.Muted), s.MinWidth(96))
						a.settingsInput(&npmVal, bilicontext.DefaultChinaNPMReg, 0).Style(s.Grow(1), s.MinWidth(0)).OnChange(func() {
							a.persistSettings(settingsPatch([]string{"packageMirror", "npmRegistry"}, strings.TrimSpace(npmVal)), writeErr)
						})
					})
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
						ui.Text(t("Node 镜像（可选）", "Node mirror (optional)")).Style(s.FontSize(11), s.TextColor(p.Muted), s.MinWidth(96))
						a.settingsInput(&nodeVal, "https://npmmirror.com/mirrors/node", 0).Style(s.Grow(1), s.MinWidth(0)).OnChange(func() {
							a.persistSettings(settingsPatch([]string{"packageMirror", "nodeMirror"}, strings.TrimSpace(nodeVal)), writeErr)
						})
					})
				}
				ui.Text(t("同时用于本机器安装 billion-context 与 npx 启动的 Agent。", "Used on this machine for installing billion-context and running npx-based agents.")).
					Style(s.FontSize(10.5), s.TextColor(p.Faint), s.MaxLines(2))
			})
			ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(p.Hairline))
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Text(t("超长上下文能力由开源项目 billion-context 提供（MIT + Attribution）", "Long-context folding is powered by billion-context (MIT + Attribution)")).
					Style(s.FontSize(10.5), s.TextColor(p.Faint), s.Grow(1), s.MinWidth(0), s.MaxLines(2))
				a.settingsSmallButton("GitHub ↗", "plain").Tooltip(biliRepoURL).OnClick(func() {
					a.openExternal(biliRepoURL)
				})
			})
		})
	})
}
