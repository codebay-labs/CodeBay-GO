package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/lsp"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// lspInstallTimeout is one install command's whole budget. npm and pip are
// allowed to be slow; a stuck registry should not pin the app forever.
const lspInstallTimeout = 10 * time.Minute

// maybePromptLSPInstall opens the install dialog the first time a language
// server is found missing. The prompt is once per spec per run: a refused
// install must not come back every time the file is focused.
func (a *App) maybePromptLSPInstall(tab *readerTab, spec *lsp.ServerSpec) {
	if tab == nil || spec == nil || tab != a.readerActive || a.lspInstallBusy || a.lspInstallOpen {
		return
	}
	if lsp.InstallHint(spec) == "" {
		return
	}
	if a.lspInstallPrompted == nil {
		a.lspInstallPrompted = map[string]bool{}
	}
	if a.lspInstallPrompted[spec.ID] {
		return
	}
	a.lspInstallPrompted[spec.ID] = true
	a.openLSPInstall(tab, spec)
}

// openLSPInstall prepares the dialog for a tab whose server is missing. It
// does not start anything: the user still has to agree.
func (a *App) openLSPInstall(tab *readerTab, spec *lsp.ServerSpec) {
	if spec == nil || lsp.InstallHint(spec) == "" {
		return
	}
	if a.lspInstallBusy {
		// One install at a time. The dialog is gone by now, so the header
		// button answers with the running job instead of doing nothing.
		a.status = a.lspInstallStatus
		return
	}
	a.lspInstallSpec = spec
	a.lspInstallTab = tab
	a.lspInstallCommand = nil
	if argv, ok := a.lspInstallPlan(a.lspTabHost(tab), spec); ok {
		a.lspInstallCommand = argv
	}
	a.lspInstallOpen = true
	a.lspInstallStatus = ""
	a.lspInstallFailed = false
}

// lspInstallSpecFor is the spec the active tab's header can install right now,
// or nil when the tab is fine or its installer is not available.
func (a *App) lspInstallSpecFor(tab *readerTab) *lsp.ServerSpec {
	if tab == nil || !tab.lspMissing {
		return nil
	}
	abs := a.readerTabAbsPath(tab)
	if abs == "" {
		return nil
	}
	spec := lsp.SpecForPath(abs)
	if spec == nil {
		return nil
	}
	if lsp.InstallHint(spec) == "" {
		return nil
	}
	return spec
}

// openActiveLSPInstall opens the dialog from the header button.
func (a *App) openActiveLSPInstall() {
	tab := a.readerActive
	spec := a.lspInstallSpecFor(tab)
	if spec == nil {
		return
	}
	a.openLSPInstall(tab, spec)
}

// installLSP runs the agreed command off the UI thread. The OS process is the
// only thing that can download and write the tool; the app just waits.
func (a *App) installLSP() {
	if a.lspInstallBusy || a.lspInstallSpec == nil || len(a.lspInstallCommand) == 0 {
		return
	}
	spec, tab := a.lspInstallSpec, a.lspInstallTab

	a.lspInstallBusy = true
	a.lspInstallFailed = false
	// The download is a background job: the dialog closes at once and the
	// status bar reports the outcome, so the editor stays usable while npm or
	// brew spends minutes on the network.
	a.lspInstallOpen = false
	a.lspInstallStatus = t("正在后台安装 ", "Installing in the background: ") + spec.Name
	a.status = a.lspInstallStatus
	host := a.lspTabHost(tab)
	a.lspInstallHost = host
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var out protocol.LSPInstallParamsResult
		err := a.lspRPC(ctx, host, protocol.MethodLSPInstall, map[string]any{"spec_id": spec.ID}, &out)
		a.post(func() {
			if !a.lspInstallBusy || a.lspInstallSpec != spec {
				return
			}
			if err != nil {
				a.finishLSPInstall(tab, spec, err)
				return
			}
			out.Install.Host = host
			a.applyLSPInstallState(out.Install)
		})
	}()
}
func (a *App) finishLSPInstallEvent(_ string, err error) {
	a.finishLSPInstall(a.lspInstallTab, a.lspInstallSpec, err)
	a.syncLSPStates()
}

// finishLSPInstall reports the command's result and, on success, lets the
// normal discovery start the server again without reopening the file.
func (a *App) finishLSPInstall(tab *readerTab, spec *lsp.ServerSpec, err error) {
	a.lspInstallBusy = false
	if err != nil {
		a.lspInstallFailed = true
		a.lspInstallStatus = t("安装失败：", "Install failed: ") + err.Error()
		// The dialog is gone by now, so the file header keeps the reason and
		// the status bar (plus a notification) says the install failed.
		a.lspInstallOpen = false
		a.notify(t("语言服务安装失败", "Language server install failed"), a.lspInstallStatus, "")
		if tab != nil && a.readerTabOpen(tab) {
			tab.lspHint = a.lspInstallStatus
			tab.lspMissing = true
			if a.readerActive == tab {
				a.lspHint = tab.lspHint
			}
		}
		a.status = a.lspInstallStatus
		return
	}
	if tab == nil || !a.readerTabOpen(tab) {
		a.lspInstallOpen = false
		a.lspInstallSpec = nil
		a.lspInstallCommand = nil
		a.lspInstallTab = nil
		a.lspInstallStatus = ""
		a.lspInstallFailed = false
		a.status = t("语言服务已安装。", "Language server installed.")
		a.notify(t("语言服务已安装", "Language server installed"), spec.Name, "")
		a.retryReaderLSP()
		if a.settingsShown && a.settingsWin != nil {
			a.settingsWin.Invalidate()
		}
		return
	}
	a.lspInstallOpen = false
	a.lspInstallFailed = false
	a.lspInstallStatus = ""
	tab.lspHint = ""
	tab.lspMissing = false
	if a.readerActive == tab {
		a.lspHint = ""
	}
	a.status = t("语言服务已安装。", "Language server installed.")
	a.notify(t("语言服务已安装", "Language server installed"), spec.Name, "")
	a.ensureReaderLSP(tab)
}

// OpenLSPInstallForRender shows the consent window in the headless renderer.
func (a *App) OpenLSPInstallForRender() {
	a.lspInstallSpec = &lsp.ServerSpec{ID: "gopls", Name: "gopls"}
	a.lspInstallCommand = []string{"go", "install", "golang.org/x/tools/gopls@latest"}
	a.lspInstallOpen = true
	a.lspInstallBusy = false
	a.lspInstallStatus = ""
	a.lspInstallFailed = false
}

// OpenLSPManualInstallForRender shows the hint-only dialog in the renderer:
// Dart ships no single package-manager command, so it is the manual case.
func (a *App) OpenLSPManualInstallForRender() {
	spec := lsp.SpecForPath("main.dart")
	if spec == nil {
		return
	}
	a.lspInstallSpec = spec
	a.lspInstallTab = nil
	a.lspInstallCommand = nil
	a.lspInstallOpen = true
	a.lspInstallBusy = false
	a.lspInstallStatus = ""
	a.lspInstallFailed = false
}

// CloseLSPInstallForRender clears the window the renderer opened.
func (a *App) CloseLSPInstallForRender() {
	a.lspInstallOpen = false
	a.lspInstallSpec = nil
	a.lspInstallCommand = nil
	a.lspInstallTab = nil
	a.lspInstallStatus = ""
	a.lspInstallFailed = false
}

// lspInstallDialog is the consent and progress window for one install.
func (a *App) lspInstallDialog() {
	watchUI(func() string {
		return fmt.Sprintf("%t|%p|%t|%t|%s|%d", a.lspInstallOpen, a.lspInstallSpec, a.lspInstallBusy, a.lspInstallFailed, a.lspInstallStatus, len(a.lspInstallCommand))
	}, func(string) { a.lspInstallDialogView() })
}

func (a *App) lspInstallDialogView() {
	c := ui.Current()
	if !a.lspInstallOpen {
		return
	}
	p := a.palette
	spec := a.lspInstallSpec
	modalUI(&a.lspInstallOpen, func() {
		panelForm(480).Children(func() {
			title := t("安装语言服务", "Install language server")
			if spec != nil {
				title = fmt.Sprintf(t("安装 %s", "Install %s"), spec.Name)
			}
			a.desktopDialogHeader(title, t("关闭", "Close"), func() { a.lspInstallOpen = false })
			if spec != nil {
				ui.Textf(t("当前文件需要 %s，但它还没有安装。", "This file needs %s, but it is not installed."),
					spec.Name).Style(s.FontSize(12), s.TextColor(p.Muted), s.MaxLines(2))
			}
			if len(a.lspInstallCommand) > 0 {
				ui.Text(t("将运行以下命令：", "This will run:")).Style(s.FontSize(metaFont), s.TextColor(p.Faint))
				command := strings.Join(a.lspInstallCommand, " ")
				ui.Column().Style(
					s.Width(s.Fill), s.Padding(8, 10),
					s.Radius(panelControlRadius), s.Background(p.DrawerWell),
					s.BorderWidth(1), s.BorderColor(p.DrawerWellEdge),
				).Children(func() {
					ui.Text(command).Style(s.Font(homeMonoFont), s.FontSize(actionFont), s.TextColor(p.Ink), s.MaxLines(2), s.Ellipsis("…")).Tooltip(command).Selectable()
				})
			}
			if a.lspInstallStatus != "" {
				color := p.Muted
				if a.lspInstallFailed {
					color = p.Red
				}
				ui.Text(a.lspInstallStatus).Style(s.FontSize(11), s.TextColor(color), s.MaxLines(4))
			}
			if len(a.lspInstallCommand) == 0 && spec != nil {
				// No unattended installer: the dialog explains the manual step
				// and the button below copies it out.
				ui.Text(t("安装方法：", "Install with: ")+lsp.InstallHint(spec)).
					Style(s.FontSize(11), s.TextColor(p.Muted), s.MaxLines(3))
			}
			panelActions().Children(func() {
				dialogSecondaryButton(p, t("稍后", "Later")).OnClick(func() {
					a.lspInstallOpen = false
				})
				if len(a.lspInstallCommand) == 0 {
					dialogPrimaryButton(t("复制安装方法", "Copy Instructions")).OnClick(func() {
						c.WriteClipboard(lsp.InstallHint(spec))
						a.status = t("安装方法已复制。", "The install instructions are on the clipboard.")
						a.lspInstallOpen = false
					})
					return
				}
				label := t("安装", "Install")
				if a.lspInstallFailed {
					label = t("重试", "Retry")
				}
				dialogPrimaryButton(label).OnClick(func() {
					a.installLSP()
				})
			})
		})
	})
	if !a.lspInstallOpen && !a.lspInstallBusy {
		a.lspInstallSpec = nil
		a.lspInstallCommand = nil
		a.lspInstallTab = nil
		a.lspInstallStatus = ""
		a.lspInstallFailed = false
	}
}

func (a *App) lspInstallPlan(host string, spec *lsp.ServerSpec) ([]string, bool) {
	if spec == nil {
		return nil, false
	}
	if info := a.lspServerInfo(host, spec.ID); info != nil {
		return info.InstallCommand, len(info.InstallCommand) > 0
	}
	// Display configured commands while the first inventory is in flight.
	// The daemon resolves the installer again before starting it.
	for current := spec; current != nil; current = current.Fallback {
		if len(current.InstallCommand) > 0 {
			return current.InstallCommand, true
		}
	}
	return nil, false
}
