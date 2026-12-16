package app

import (
	"os"

	"github.com/codebay-labs/codebay-go/internal/proxyconfig"
)

// proxyConfigFromSettings reads the app-wide proxy choice from settings values.
func proxyConfigFromSettings(values map[string]any) proxyconfig.Config {
	return proxyconfig.FromValues(values)
}

// proxyEnvironment builds the child-process environment for the current
// app-wide proxy choice. Local ACP agents inherit it so model CLIs that honor
// proxy variables reach the network the same way the app does.
func (a *App) proxyEnvironment() []string {
	return proxyconfig.Environ(os.Environ(), proxyConfigFromSettings(a.settingsValues))
}
