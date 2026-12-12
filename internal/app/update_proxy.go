package app

import (
	"net/http"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"

	"github.com/codebay-labs/codebay-go/internal/updateproxy"
)

// Replaced by tests so headless suites can observe updater wiring without a
// running mygo event loop or registered updater plugin.
var (
	setUpdaterHTTPClient = func(c *http.Client) { mygo.Updater.SetHTTPClient(c) }
	checkForUpdatesFunc  = updater.CheckForUpdates
)

// updateProxyConfig reads the updates settings group, defaulting to automatic
// China mirror rotation with direct fallback.
func updateProxyConfig(values map[string]any) updateproxy.Config {
	source := settingsString(values, "updates", "source")
	if source == "" {
		source = updateproxy.SourceAuto
	}
	return updateproxy.Config{
		Source:      source,
		CustomProxy: settingsString(values, "updates", "customProxy"),
	}
}

// updateSourceChoices lists the choices shown in General Settings.
func updateSourceChoices() []settingsChoice {
	out := make([]settingsChoice, 0, len(updateproxy.BuiltinMirrors)+3)
	out = append(out,
		settingsChoice{t("自动（国内镜像优先）", "Auto (China Mirrors First)"), updateproxy.SourceAuto},
		settingsChoice{t("直连 GitHub", "Direct GitHub"), updateproxy.SourceDirect},
	)
	for _, m := range updateproxy.BuiltinMirrors {
		out = append(out, settingsChoice{m.Label, m.ID})
	}
	out = append(out, settingsChoice{t("自定义代理", "Custom Proxy"), updateproxy.SourceCustom})
	return out
}

// applyUpdateProxy installs the HTTP client that matches the current updates
// setting. Unchanged configs are skipped so an active transport keeps its
// remembered working mirror across unrelated settings edits.
func (a *App) applyUpdateProxy() {
	cfg := updateProxyConfig(a.settingsValues)
	if a.updateProxySet && a.updateProxyLast == cfg {
		return
	}
	a.updateProxySet = true
	a.updateProxyLast = cfg
	client, err := updateproxy.NewClient(cfg)
	if err != nil {
		// While the user is editing an incomplete custom URL, fall back to
		// mygo's default direct client; the form shows a validation note.
		setUpdaterHTTPClient(nil)
		return
	}
	setUpdaterHTTPClient(client)
}

// checkForUpdates ensures the latest proxy setting is active before opening
// the native updater window.
func (a *App) checkForUpdates() {
	a.applyUpdateProxy()
	checkForUpdatesFunc()
}
