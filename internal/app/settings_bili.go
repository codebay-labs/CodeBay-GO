package app

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acpservice"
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

// biliEngineForHost reports the configured long-context engine for host.
// An absent setting keeps the legacy billion-context path so hosts that
// already enabled members are not silently switched.
func (a *App) biliEngineForHost(host string) string {
	if e := acpservice.ContextEngineFromValues(a.settingsValuesForHost(strings.TrimSpace(host))); e != "" {
		return e
	}
	return acpservice.ContextEngineBillion
}

// biliHostReady reports whether host can run long-context sessions. The
// built-in engine needs no external installation.
func (a *App) biliHostReady(host string) bool {
	if a.biliBuiltinSelected(host) {
		return true
	}
	st := a.biliHostStateFor(host)
	return st.loaded && st.status.Ready
}

func (a *App) biliBuiltinSelected(host string) bool {
	return acpservice.ContextEngineFromValues(a.settingsValuesForHost(strings.TrimSpace(host))) == acpservice.ContextEngineBuiltin
}

// hostHasEnabledBiliMember reports whether any channel already has an enabled
// member with long-context enabled on host.
func (a *App) hostHasEnabledBiliMember(host string) (bool, error) {
	st := a.channels
	if st == nil || st.store == nil {
		return false, fmt.Errorf("%s", t("频道数据尚未加载，无法确认已有超长上下文成员", "Channels data is not loaded, so existing long-context members cannot be checked"))
	}
	chans, err := st.store.ListChannels()
	if err != nil {
		return false, err
	}
	host = strings.TrimSpace(host)
	for _, ch := range chans {
		members, err := st.store.ListMembers(ch.ID)
		if err != nil {
			return false, err
		}
		for _, m := range members {
			if m.Enabled && m.BillionContext && strings.TrimSpace(m.Remote) == host {
				return true, nil
			}
		}
	}
	return false, nil
}

// ensureContextEngineDefault picks the built-in engine for a fresh host when
// it is about to enable its first long-context member. Hosts that already have
// enabled members with no explicit setting keep the legacy engine. It fails
// closed when settings are not loaded or cannot be written so callers stop the
// enable action instead of silently using the legacy engine.
func (a *App) ensureContextEngineDefault(host string) error {
	host = strings.TrimSpace(host)
	values := a.settingsValuesForHost(host)
	if values == nil {
		if host != "" {
			return fmt.Errorf("%s", t("尚未读取到远端机器的设置，无法确定上下文引擎；请先刷新机器设置后重试。", "Remote machine settings are not loaded, so the context engine cannot be determined; refresh the machine settings and retry."))
		}
		return fmt.Errorf("%s", t("本机设置尚未加载，无法确定上下文引擎；请先刷新设置后重试。", "Local settings are not loaded, so the context engine cannot be determined; refresh settings and retry."))
	}
	if acpservice.ContextEngineFromValues(values) != "" {
		return nil
	}
	has, err := a.hostHasEnabledBiliMember(host)
	if err != nil {
		return err
	}
	if has {
		return nil
	}
	patch := settingsPatch([]string{"contextEngine"}, acpservice.ContextEngineBuiltin)
	if host != "" {
		if _, err := a.patchRemoteSettings(host, patch); err != nil {
			return fmt.Errorf("%s: %w", t("写入远端机器设置失败，未启用超长上下文", "Failed to write remote machine settings; long context was not enabled"), err)
		}
		return nil
	}
	if a.settingsStore == nil {
		return fmt.Errorf("%s", t("本机设置存储不可用，无法确定上下文引擎", "Local settings storage is unavailable, so the context engine cannot be determined"))
	}
	doc, err := a.settingsStore.Patch(patch)
	if err != nil {
		return fmt.Errorf("%s: %w", t("写入本机设置失败，未启用超长上下文", "Failed to write local settings; long context was not enabled"), err)
	}
	a.settingsValues = doc.Values
	currentRemoteSettings = doc.Values
	if a.settingsWin != nil {
		a.settingsWin.Invalidate()
	}
	return nil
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

	engine := a.biliEngineForHost(host)
	builtin := engine == acpservice.ContextEngineBuiltin
	a.settingsCard(func() {
		ui.Column().Style(s.Padding(12, 14), s.Gap(10)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Text(t("上下文引擎", "Context Engine")).Style(s.FontSize(11.5), s.FontWeight(500), s.TextColor(p.Ink), s.NoShrink(true))
				ui.Spacer()
				a.settingsSegmented([]settingsChoice{
					{t("内置引擎", "Built-in"), acpservice.ContextEngineBuiltin},
					{t("billion-context", "billion-context"), acpservice.ContextEngineBillion},
				}, engine, func(value string) {
					a.settingsWrite(settingsPatch([]string{"contextEngine"}, value), writeErr)
				})
			})
			ui.Text(t("内置引擎无需安装外部组件；billion-context 需要 Node.js 与对应安装包。切换后仅新会话使用新引擎，已有会话保持原引擎，不删除历史或压缩引用。", "Built-in needs no external components; billion-context requires Node.js and the package. Switching applies to new sessions only; existing sessions keep their engine and no history or compression references are deleted.")).
				Style(s.FontSize(10.5), s.TextColor(p.Faint), s.MaxLines(4))
			if acpservice.ContextEngineFromValues(a.settingsValuesForHost(host)) == "" {
				ui.Text(t("尚未配置：该机器已有启用成员时继续使用 billion-context。没有启用成员时，首次开启将选择内置引擎。", "Not configured yet: hosts with enabled members keep billion-context. The first activation on an empty host selects the built-in engine.")).
					Style(s.FontSize(10.5), s.TextColor(p.Amber), s.MaxLines(3))
			}
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
					ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
						title := t("超长上下文引擎 (billion-context)", "Long Context Engine (billion-context)")
						if builtin {
							title = t("超长上下文引擎 (内置)", "Long Context Engine (Built-in)")
						}
						ui.Text(title).
							Style(s.FontSize(12.5), s.FontWeight(s.Bold), s.TextColor(p.Ink), s.SingleLine(true))
						switch {
						case builtin:
							a.settingsPill(t("内置可用", "Built-in ready"), "green")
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
					case builtin:
						ui.Text(t("已选择内置引擎：无需 Node.js 或 billion-context。切换只影响新会话，已有会话继续原引擎，历史与压缩引用不会删除；已有 bill 压缩内容暂无法无损迁移。", "Built-in engine selected: no Node.js or billion-context needed. Switching affects new sessions only; existing sessions keep their original engine, history and compression refs are not deleted, and existing bill summaries cannot be migrated losslessly yet.")).
							Style(s.FontSize(11), s.TextColor(p.Muted), s.MaxLines(4))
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
				case builtin:
					// Built-in engine needs no installation controls.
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
			if !builtin {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
					ui.Text(t("超长上下文能力由开源项目 billion-context 提供（MIT + Attribution）", "Long-context folding is powered by billion-context (MIT + Attribution)")).
						Style(s.FontSize(10.5), s.TextColor(p.Faint), s.Grow(1), s.MinWidth(0), s.MaxLines(2))
					a.settingsSmallButton("GitHub ↗", "plain").Tooltip(biliRepoURL).OnClick(func() {
						a.openExternal(biliRepoURL)
					})
				})
			}
		})
	})
}
