package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/dshembed"
	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/projects"
)

// dshEmbedHost is the embedded-view host this app talks to: the CodeBay-owned
// DSH profile host. The manager is the production implementation; tests hold a
// fake so starting a conversation never spawns a process.
type dshEmbedHost interface {
	Ensure(ctx context.Context) (dshembed.Endpoint, error)
	StartSession(ctx context.Context, cwd, prompt string) (string, error)
	SessionURL(sessionID string) string
	Stop() error
	Available() bool
}

// dshEmbedded reports whether DSH sessions open in the embedded view. The
// choice lives on the DSH agent's own settings entry, next to its executable
// and session directory overrides; it defaults to off, so a session clicks
// through to the terminal as it always did.
func (a *App) dshEmbedded() bool {
	entry := settingsAgentEntry(a.settingsValues, string(launch.DeepSeek))
	if value, ok := entry["embeddedView"].(bool); ok {
		return value
	}
	// A settings file written before the switch moved under the agent keeps its
	// choice until the next write: the row then records it in the entry above.
	return settingsBool(a.settingsValues, false, "dshEmbeddedView")
}

// dshEmbedManager is the app's one embed host: a DSH profile this app owns,
// started on demand and stopped when the app quits.
func (a *App) dshEmbedManager() dshEmbedHost {
	a.dshEmbedMu.Lock()
	defer a.dshEmbedMu.Unlock()
	if a.dshEmbed == nil {
		a.dshEmbed = dshembed.New(dshembed.Options{Profile: "codebay"})
	}
	return a.dshEmbed
}

// stopDSHEmbed ends the embed host, if this run started one.
func (a *App) stopDSHEmbed() {
	a.dshEmbedMu.Lock()
	manager := a.dshEmbed
	a.dshEmbedMu.Unlock()
	if manager != nil {
		_ = manager.Stop()
	}
}

// openWebSession shows a DSH conversation in an embedded view. The tab mounts
// at once with a loading card, and the web view joins it once the host answers.
func (a *App) openWebSession(p projects.Project, s agentsession.AgentSession) {
	if tab := a.runningWebTabForSession(p.ID, s.ID); tab != nil {
		a.switchProject(tab.ProjectID)
		a.setActiveRun(tab.ID)
		a.ensureWebView(tab)
		return
	}
	title := s.Title
	if title == "" {
		title = t("DeepSeek 会话", "DeepSeek session")
	}
	tab := a.runs.OpenWeb(p.ID, p.Path, s.ID, title)
	a.dropBlankTabs()
	a.switchProject(p.ID)
	a.setActiveRun(tab.ID)
	a.err = ""
	a.ensureWebView(tab)
}

// openNewWebSession starts a conversation for the blank page's composer: the
// host creates the Session and admits the first prompt, and the tab that is
// already mounted shows the conversation once the host answers. A session
// started this way never spawns a terminal.
func (a *App) openNewWebSession(p projects.Project, directory, prompt string) {
	tab := a.runs.OpenWeb(p.ID, p.Path, "", fallback("", prompt, "DeepSeek"))
	a.dropBlankTabs()
	a.switchProject(p.ID)
	a.setActiveRun(tab.ID)
	a.err = ""
	tab.webLoading = true
	// The prompt is kept on the tab: a failed host call retries from the error
	// card, and a terminal fallback replays the same request.
	tab.Prompt = prompt
	a.startNewWebSession(tab, directory, prompt)
}

// startNewWebSession asks the host for a Session and its first prompt, then
// lets the tab show it. It runs off the main thread because the first host
// boot can take a couple of seconds.
func (a *App) startNewWebSession(tab *Tab, directory, prompt string) {
	workdir := directory
	if workdir == "" {
		workdir = tab.WorkspacePath
	}
	manager := a.dshEmbedManager()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		sessionID, err := manager.StartSession(ctx, workdir, prompt)
		a.post(func() {
			a.finishNewWebSession(tab, sessionID, err)
		})
	}()
}

// finishNewWebSession applies the host's answer to the tab that was waiting.
func (a *App) finishNewWebSession(tab *Tab, sessionID string, err error) {
	tab.webLoading = false
	if sessionID == "" {
		if err != nil {
			tab.webErr = err.Error()
		} else {
			tab.webErr = t("宿主没有返回会话", "The host returned no session")
		}
		return
	}
	tab.webErr = ""
	tab.SessionID = sessionID
	if err != nil {
		// The conversation exists but its first message did not land: show it
		// and say why, rather than dropping the Session.
		a.err = err.Error()
	}
	a.ensureWebView(tab)
}

// retryNewWebSession retries the host call for a tab that never learned its
// Session, so the error card does not open an empty page.
func (a *App) retryNewWebSession(tab *Tab) {
	if tab == nil || !tab.IsWeb() || tab.SessionID != "" || tab.Prompt == "" {
		return
	}
	tab.webErr = ""
	tab.webLoading = true
	a.startNewWebSession(tab, "", tab.Prompt)
}

// runningWebTabForSession finds the embedded tab already showing a session.
func (a *App) runningWebTabForSession(projectID, sessionID string) *Tab {
	if sessionID == "" {
		return nil
	}
	for _, tab := range a.runs.List() {
		if !tab.IsWeb() || tab.SessionID != sessionID || !tabOnSurface(tab, "main") {
			continue
		}
		if projectID != "" && tab.ProjectID != projectID {
			continue
		}
		return tab
	}
	return nil
}

// ensureWebView starts the host and makes the tab's web view, once. The host
// boot is slow enough to matter, so it runs off the main thread and repaints
// the tab when it lands.
func (a *App) ensureWebView(tab *Tab) {
	if tab == nil || !tab.IsWeb() || tab.webView != nil || tab.webLoading {
		return
	}
	tab.webLoading = true
	tab.webErr = ""
	manager := a.dshEmbedManager()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		endpoint, err := manager.Ensure(ctx)
		if err != nil {
			a.post(func() {
				tab.webLoading = false
				tab.webErr = err.Error()
			})
			return
		}
		a.post(func() {
			view, err := a.newWebView(tab, endpoint)
			tab.webLoading = false
			if err != nil {
				tab.webErr = err.Error()
				return
			}
			tab.webView = view
			tab.URL = a.webURL(manager, endpoint, tab)
		})
	}()
}

// newWebView makes the tab's own web view. Its website data store is its own,
// so two embedded sessions never share client state, and the host's auth
// cookie is planted there before the page loads: the token URL never reaches
// the page's history.
func (a *App) newWebView(tab *Tab, endpoint dshembed.Endpoint) (*mygo.WebView, error) {
	if a.win == nil {
		return nil, errors.New(t("嵌入视图需要窗口", "the embedded view needs a window"))
	}
	session := mygo.NewSession("dsh-embed-" + tab.ID)
	if endpoint.Cookie != nil {
		if err := session.Cookies.Set(mygo.Cookie{
			Name:     endpoint.Cookie.Name,
			Value:    endpoint.Cookie.Value,
			Domain:   "127.0.0.1",
			Path:     "/",
			HTTPOnly: true,
			SameSite: mygo.CookieSameSiteStrict,
		}); err != nil {
			return nil, err
		}
	}
	return a.win.NewWebView(mygo.WebViewOptions{
		URL: a.webURL(a.dshEmbedManager(), endpoint, tab),
		Page: mygo.PageOptions{
			Session: session,
		},
		BackgroundColor: webBackground(a.palette.Dark),
	})
}

// webURL is the page an embedded tab loads: the session and the embed flag the
// plugin keys on, with the appearance so the page never paints the wrong
// ground first.
func (a *App) webURL(manager dshEmbedHost, endpoint dshembed.Endpoint, tab *Tab) string {
	page := manager.SessionURL(tab.SessionID)
	if a.palette.Dark {
		return page + "&theme=dark"
	}
	return page + "&theme=light"
}

// syncWebTheme pushes the app's appearance to every embedded page. A web page
// cannot see the native palette and DSH keeps a theme preference of its own, so
// while a session is embedded the app decides; the plugin's setTheme is the
// receiving end. The last scheme is remembered, so a frame that changed nothing
// costs one comparison.
func (a *App) syncWebTheme() {
	dark := a.palette.Dark
	if a.webThemeKnown && a.webThemeDark == dark {
		return
	}
	a.webThemeKnown, a.webThemeDark = true, dark
	scheme := "light"
	if dark {
		scheme = "dark"
	}
	script := fmt.Sprintf("window.__CODEBAY_DSH__ && window.__CODEBAY_DSH__.setTheme(%q)", scheme)
	for _, tab := range a.runs.List() {
		if !tab.IsWeb() || tab.webView == nil || tab.webView.IsDestroyed() {
			continue
		}
		tab.webView.SetBackgroundColor(webBackground(dark))
		go func(view *mygo.WebView) {
			_, _ = view.Page().Eval(script)
		}(tab.webView)
	}
}

// webBackground is the color the web view shows before its page paints: the
// page's own ground, so a dark window never flashes white.
func webBackground(dark bool) string {
	if dark {
		return "#0F0F11"
	}
	return "#FDFDFE"
}

// webTabView is the middle column for an embedded session: the web view when
// it is up, a loading card while the host starts, and an error card with the
// terminal fallback when it cannot start.
func (a *App) webTabView(c *ui.Context, tab *Tab) {
	p := a.palette
	if tab.webView != nil && !tab.webView.IsDestroyed() {
		ui.Column(c).Grow(1).MinHeight(0).Children(func() {
			ui.WebView(c, tab.webView).Grow(1)
		})
		return
	}
	ui.Scroll(c).Grow(1).Children(func() {
		ui.Column(c).FillWidth().Padding(48, 32).Center().Gap(10).Children(func() {
			if tab.webErr == "" {
				ui.Text(c, t("正在打开嵌入视图…", "Opening the embedded view…")).
					FontSize(15).TextColor(p.Muted)
				ui.Text(c, t("第一次打开会先准备好 DSH 的 profile，可能需要几秒。",
					"The first open prepares the DSH profile first, which can take a few seconds.")).
					FontSize(11.5).TextColor(p.Faint).MaxLines(2)
				return
			}
			ui.Text(c, t("嵌入视图打不开", "The embedded view did not open")).
				FontSize(18).Bold().TextColor(p.Ink)
			ui.Text(c, tab.webErr).FontSize(11.5).TextColor(p.Muted).MaxLines(4)
			ui.Row(c).Gap(8).Children(func() {
				if ui.Button(c, t("重试", "Retry")).Clicked() {
					if tab.SessionID == "" && tab.Prompt != "" {
						a.retryNewWebSession(tab)
					} else {
						a.ensureWebView(tab)
					}
				}
				if ui.Button(c, t("在终端打开", "Open in Terminal")).Clicked() {
					a.fallbackToTerminal(tab)
				}
				if ui.Button(c, t("关闭标签", "Close tab")).Clicked() {
					a.requestClose(tab)
				}
			})
			ui.Text(c, t("也可以在设置里关掉「DSH 会话嵌入视图」，会话就回到终端。",
				"Turning off the embedded view in Settings brings sessions back to the terminal.")).
				FontSize(11).TextColor(p.Faint).MaxLines(2)
		})
	})
}

// fallbackToTerminal replaces a broken embedded tab with the terminal session
// it stands for: the same conversation, opened the old way.
func (a *App) fallbackToTerminal(tab *Tab) {
	project, ok := a.project(tab.ProjectID)
	if !ok {
		a.err = t("找不到会话所属的项目", "The session's project is gone")
		return
	}
	// A composer launch that never reached the host has no Session to resume:
	// the terminal request replays the original prompt instead.
	if tab.SessionID == "" && strings.TrimSpace(tab.Prompt) != "" {
		prompt := tab.Prompt
		a.runs.Close(tab.ID)
		agent, err := a.launchAgent(string(launch.DeepSeek))
		if err != nil {
			a.err = err.Error()
			return
		}
		spec, err := launch.New(a.launchRequest(agent, project, tab.WorkspacePath), prompt)
		if err != nil {
			a.err = err.Error()
			return
		}
		a.startTab(project, spec, string(agent.Kind), agent.Name, "", prompt)
		return
	}
	session := agentsession.AgentSession{
		ID:    tab.SessionID,
		Title: tab.Title,
		Agent: agentsession.AgentKind(launch.DeepSeek),
	}
	a.runs.Close(tab.ID)
	a.startTerminalSession(project, session)
}
