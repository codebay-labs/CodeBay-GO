package app

import (
	"context"
	"time"

	"github.com/codebay-labs/codebay-go/internal/bilicontext"
	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type agentEditorState struct {
	host     string
	installs map[string]string
	loading  bool
	failure  string
}

func (a *App) editAgentValues() map[string]any {
	return a.settingsValuesForHost(a.agentEditor.host)
}

func (a *App) openAgentSettingsFor(host string) {
	a.settingsPage = settingsPageIndex("agents")
	a.settingsJSONOpen = false
	a.settingsSearch = ""
	a.selectAgentMachine(host)
	a.showSettings()
}

func (a *App) selectAgentMachine(host string) {
	a.agentDetail, a.agentQuery, a.agentFilter = "", "", ""
	a.agentEditor = agentEditorState{host: host}
	a.agentInstallGen++
	if host == "" {
		a.ensureBiliStatus("", false)
		return
	}
	a.agentEditor.loading = true
	gen := a.agentInstallGen
	go func() {
		b, err := a.ensureRemoteBackend(host)
		var out struct {
			Installed map[string]string   `json:"installed"`
			Bili      *bilicontext.Status `json:"bili,omitempty"`
		}
		if err == nil {
			values, loadErr := b.cachedSettings()
			if loadErr != nil || values == nil {
				a.loadRemoteSettings(host, b)
				values, loadErr = b.cachedSettings()
			}
			err = loadErr
			if err == nil {
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				params := map[string]any{"agents": scanAgentSettings(values)}
				err = b.transport.rpc(ctx, protocol.MethodAgentsList, params, &out)
			}
		}
		a.post(func() {
			if gen != a.agentInstallGen {
				return
			}
			a.agentEditor.loading = false
			if err != nil {
				a.agentEditor.failure = err.Error()
			}
			a.agentEditor.installs = out.Installed
			if out.Bili != nil {
				a.setBiliHostStatus(host, *out.Bili)
			} else if err == nil {
				a.ensureBiliStatus(host, false)
			}
			a.agentInstallGen++
			if a.settingsWin != nil {
				a.settingsWin.Invalidate()
			}
		})
	}()
}

func (a *App) editorVersion(kind string) string {
	if a.agentEditor.host != "" {
		return ""
	}
	return agentVersion(kind)
}

func (a *App) editorInstalls() map[string]string {
	if a.agentEditor.host != "" {
		return a.agentEditor.installs
	}
	return settingsAgentInstalls(a.editAgentValues())
}

func agentDefaultChoices(values map[string]any) []settingsChoice {
	var choices []settingsChoice
	for _, kind := range enabledKindsIn(values) {
		if agent, err := launch.Builtin(launch.Kind(kind)); err == nil {
			choices = append(choices, settingsChoice{agent.Name, kind})
		}
	}
	return choices
}

func (a *App) agentMachineSelector(writeErr *string) bool {
	e := a.agentEditor
	p := a.settingsPalette()
	label := t("切换机器", "Switch machine")
	value := (projectMachine{host: e.host}).title()
	icon := "machine-local"
	if e.host != "" {
		icon = "machine-remote"
	}
	selectHost := func(host string) {
		*writeErr = ""
		a.selectAgentMachine(host)
	}
	a.settingsCard(func() {
		ui.Column().Style(s.Gap(6), s.Padding(12, 14)).Children(func() {
			const machineWidth = 270
			row := ui.Row().Label(label).Tooltip(label+" · "+value).Style(
				s.Height(30), s.Width(machineWidth), s.Gap(7), s.Padding(0, 10), s.Align(s.Center),
				s.Radius(8), s.Background(p.PopoverGround), s.BorderWidth(1), s.BorderColor(p.Edge),
				s.Hover(s.BorderColor(p.Ring)),
			)
			row.Children(func() {
				ui.Icon(Chrome(icon)).Style(s.Width(14), s.Height(14), s.TextColor(p.Brand), s.NoShrink(true))
				ui.Text(value).Style(s.FontSize(12), s.FontWeight(500), s.TextColor(p.Ink), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
				ui.Icon(Chrome("chevron-down")).Style(s.Width(10), s.Height(10), s.TextColor(p.Muted), s.NoShrink(true))
			})
			row.PopoverMenuButton(func(m *ui.Menu) {
				machines := a.machines()
				hasCurrent := e.host == ""
				for _, machine := range machines {
					if machine.host == e.host {
						hasCurrent = true
					}
					m.Item(machine.title()).Checked(machine.host == e.host).OnClick(func() {
						if machine.host != e.host {
							selectHost(machine.host)
						}
					})
				}
				if !hasCurrent {
					m.Item(e.host).Checked(true).OnClick(func() {})
				}
			}, ui.PopoverMenuButtonOptions{Panel: s.Of(s.Width(machineWidth), s.Background(p.PopoverGround), s.Radius(8))})
			ui.Text(t("此处的设置适用于这台机器上的所有项目。", "These settings apply to all projects on this machine.")).Style(s.FontSize(10.5), s.TextColor(p.Faint), s.MaxLines(2))
		})
	})
	if e.loading {
		ui.Text(t("正在连接并检测远端 Agent…", "Connecting and detecting remote agents…")).Style(s.FontSize(12), s.TextColor(p.Muted))
		return false
	}
	_, _, msg, ready, _ := a.agentSettingsScope()
	if !ready || e.failure != "" {
		if e.failure != "" {
			msg = e.failure
		}
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(msg).Style(s.FontSize(12), s.TextColor(p.Red), s.Grow(1), s.MinWidth(0), s.MaxLines(3))
			a.settingsSmallButton(t("重试", "Retry"), "plain").OnClick(func() { selectHost(e.host) })
		})
		if !ready {
			return false
		}
	}
	return true
}

func (a *App) commandMissingLabel() string {
	if a.agentEditor.failure != "" {
		return t("安装状态未知", "Installation unknown")
	}
	return t("未找到该命令", "Command not found")
}
