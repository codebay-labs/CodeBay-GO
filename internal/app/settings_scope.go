package app

import (
	"context"
	"fmt"
	"time"

	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// settingsDocument is the shape settings.get and settings.patch return.
type settingsDocument struct {
	Settings map[string]any `json:"settings"`
}

// cacheSettings stores the settings a remote daemon returned. A failed load
// keeps the previous values so an agent page does not flash defaults.
func (b *remoteBackend) cacheSettings(values map[string]any, err error) {
	b.settingsMu.Lock()
	defer b.settingsMu.Unlock()
	if values != nil {
		b.settings = values
	}
	b.settingsErr = err
}

// cachedSettings is the per-host settings scope.
func (b *remoteBackend) cachedSettings() (map[string]any, error) {
	b.settingsMu.RLock()
	defer b.settingsMu.RUnlock()
	return b.settings, b.settingsErr
}

// loadRemoteSettings fetches the settings that belong to this server. A failure
// is not fatal: the connection still works, the Agent page shows the error.
func (a *App) loadRemoteSettings(host string, b *remoteBackend) {
	if b == nil || b.transport == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var doc settingsDocument
	if err := b.transport.rpc(ctx, protocol.MethodSettingsGet, nil, &doc); err != nil {
		b.cacheSettings(nil, err)
		a.logRemote(host, "settings load failed: %v", err)
		return
	}
	b.cacheSettings(doc.Settings, nil)
	a.invalidateMainWindow()
	a.logRemote(host, "settings loaded")
}

// patchRemoteSettings writes one RFC 7386 patch to the server and refreshes the
// cache from the returned document.
func (a *App) patchRemoteSettings(host string, patch map[string]any) (map[string]any, error) {
	b := a.remoteBackendFor(host)
	if b == nil {
		return nil, fmt.Errorf("远端 %s 尚未连接", host)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var doc settingsDocument
	if err := b.transport.rpc(ctx, protocol.MethodSettingsPatch, map[string]any{"patch": patch}, &doc); err != nil {
		return nil, err
	}
	b.cacheSettings(doc.Settings, nil)
	a.invalidateMainWindow()
	return doc.Settings, nil
}

// activeRemoteHost is the server scope the visible project belongs to.
func (a *App) activeRemoteHost() string {
	if a.activeProject == "" {
		return ""
	}
	p, ok := a.project(a.activeProject)
	if !ok {
		return ""
	}
	return p.Remote
}

// settingsValuesForHost returns local settings for an empty host and the
// cached remote settings otherwise. A not-yet-loaded host returns nil, which
// callers treat as "use defaults".
func (a *App) settingsValuesForHost(host string) map[string]any {
	if host == "" {
		return a.settingsValues
	}
	b := a.remoteBackendFor(host)
	if b == nil {
		return nil
	}
	values, _ := b.cachedSettings()
	return values
}

// settingsScopeReady reports whether a host's Agent scope is usable. A local
// project is ready once settings loaded; a remote one waits for its backend's
// cached settings, so a cover never guesses an agent before the server answers.
func (a *App) settingsScopeReady(host string) bool {
	if host == "" {
		return a.settingsValues != nil
	}
	b := a.remoteBackendFor(host)
	if b == nil {
		return false
	}
	values, _ := b.cachedSettings()
	return values != nil
}

// agentSettingsValues is the Agent settings scope of the active project.
func (a *App) agentSettingsValues() map[string]any {
	return a.settingsValuesForHost(a.activeRemoteHost())
}

// agentSettingsScope reports the active Agent settings scope for the settings
// page: the host, its values, a read error and whether the scope is usable.
func (a *App) agentSettingsScope() (host string, values map[string]any, errText string, ready, pending bool) {
	host = a.activeRemoteHost()
	if host == "" {
		return "", a.settingsValues, "", true, false
	}
	b := a.remoteBackendFor(host)
	if b == nil {
		connecting, lastErr := a.remoteConnection(host)
		switch {
		case lastErr != "":
			return host, nil, lastErr, false, false
		case connecting:
			return host, nil, "正在连接远端…", false, true
		default:
			return host, nil, "远端尚未连接，打开项目后重试", false, true
		}
	}
	values, err := b.cachedSettings()
	if err != nil {
		return host, values, err.Error(), false, false
	}
	if values == nil {
		return host, nil, "正在读取远端设置…", false, true
	}
	return host, values, "", true, false
}

// reloadRemoteSettings retries the settings fetch for one host.
func (a *App) reloadRemoteSettings(host string) {
	b := a.remoteBackendFor(host)
	if b == nil {
		a.kickRemoteConnect(host)
		return
	}
	a.loadRemoteSettings(host, b)
	a.invalidateMainWindow()
}

// agentSettingsFrom reads one agent's launch overrides out of a settings tree.
func agentSettingsFrom(values map[string]any, kind string) launch.Settings {
	entry := settingsAgentEntry(values, kind)
	out := launch.Settings{
		ExecutablePath: settingsString(entry, "executablePath"),
		SessionsRoot:   settingsString(entry, "sessionsDirectoryOverride"),
	}
	raw, _ := entry["extraArguments"].([]any)
	for _, item := range raw {
		if s, ok := item.(string); ok && s != "" {
			out.ExtraArguments = append(out.ExtraArguments, s)
		}
	}
	return out
}

// agentEnabledIn reports whether a settings tree leaves an agent on.
func agentEnabledIn(values map[string]any, kind string) bool {
	entry := settingsAgentEntry(values, kind)
	if _, set := entry["isEnabled"]; set {
		return settingsBool(entry, false, "isEnabled")
	}
	if settingsString(entry, "executablePath") != "" || settingsString(entry, "sessionsDirectoryOverride") != "" {
		return true
	}
	extra, _ := entry["extraArguments"].([]any)
	return len(extra) > 0
}

// nestedSettingsPatch turns a settings path into an RFC 7386 patch.
func nestedSettingsPatch(path []string, value any) map[string]any {
	if len(path) == 0 {
		return map[string]any{}
	}
	head := path[0]
	rest := path[1:]
	if len(rest) == 0 {
		return map[string]any{head: value}
	}
	return map[string]any{head: nestedSettingsPatch(rest, value)}
}

// saveAgentSetting writes a settings path to the active Agent scope: local
// settings for a local project, the server's settings for a remote project.
func (a *App) saveAgentSetting(path []string, value any) error {
	host := a.activeRemoteHost()
	if host == "" {
		return a.saveSetting(path, value)
	}
	_, err := a.patchRemoteSettings(host, nestedSettingsPatch(path, value))
	return err
}
