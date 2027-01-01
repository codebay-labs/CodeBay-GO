package hostrouter

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// Machine host settings keys shared with the app and channel layers.
const (
	// SettingMachineHosts lists SSH hosts configured as project machines.
	SettingMachineHosts = "projectMachineHosts"
	// SettingDisabledMachineHosts lists SSH hosts whose automatic connections
	// are disabled.
	SettingDisabledMachineHosts = "projectDisabledMachineHosts"
)

// HostSources is the raw host inventory gathered from the daemon's stores.
// HostRouter combines these with the sets accumulated from internal use.
type HostSources struct {
	// Settings carries the raw settings values map (projectMachineHosts and
	// projectDisabledMachineHosts).
	Settings map[string]any
	// ProjectRemotes are the Remote fields of configured projects.
	ProjectRemotes []string
	// ChannelRemotes are the Remote fields of channel members.
	ChannelRemotes []string
}

// ValidateHost normalizes and validates one SSH host target. It accepts
// host, user@host and user@host:port forms and rejects values that could be
// interpreted as SSH options or shell metacharacters. The returned string is
// the trimmed canonical target.
func ValidateHost(host string) (string, error) {
	trimmed := strings.TrimSpace(host)
	if trimmed == "" {
		return "", fmt.Errorf("host is required")
	}
	h, port := launch.SplitSSHPort(trimmed)
	if h == "" || strings.HasPrefix(h, "-") || strings.HasPrefix(h, "@") ||
		strings.HasSuffix(h, "@") || strings.Count(h, "@") > 1 ||
		strings.ContainsAny(h, "/:\x00;|&$`'\"\\<>(){}[]*?!") {
		return "", fmt.Errorf("invalid host %q", trimmed)
	}
	for _, r := range h {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return "", fmt.Errorf("invalid host %q", trimmed)
		}
	}
	if port != "" {
		p, err := strconv.Atoi(port)
		if err != nil || p < 1 || p > 65535 {
			return "", fmt.Errorf("invalid port in host %q", trimmed)
		}
	}
	return trimmed, nil
}

// KnownHostSet uses explicitly registered project machines as authority.
// An older installation without this setting retains its project-based inventory;
// member/profile references are never registrations. Disabled orphan entries
// are ignored once an explicit inventory exists.
func KnownHostSet(src HostSources) (known, disabled []string) {
	knownSet := map[string]bool{}
	disabledSet := map[string]bool{}
	add := func(dst map[string]bool, raw string) {
		h, err := ValidateHost(raw)
		if err != nil {
			return
		}
		dst[h] = true
	}
	for _, h := range settingHostList(src.Settings, SettingMachineHosts) {
		add(knownSet, h)
	}
	_, explicit := src.Settings[SettingMachineHosts]
	if !explicit {
		for _, h := range src.ProjectRemotes {
			add(knownSet, h)
		}
	}
	for _, h := range settingHostList(src.Settings, SettingDisabledMachineHosts) {
		h, err := ValidateHost(h)
		if err != nil {
			continue
		}
		if !explicit || knownSet[h] {
			disabledSet[h] = true
			knownSet[h] = true
		}
	}
	return sortedKeys(knownSet), sortedKeys(disabledSet)
}

func settingHostList(values map[string]any, key string) []string {
	if values == nil {
		return nil
	}
	raw, ok := values[key]
	if !ok || raw == nil {
		return nil
	}
	var out []string
	switch v := raw.(type) {
	case []string:
		out = append(out, v...)
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// MeshHosts only includes machines explicitly elected by the desktop.
// Legacy project references cannot grant access to collaboration history.
func MeshHosts(values map[string]any) []string {
	allowed := map[string]bool{}
	for _, h := range settingHostList(values, SettingMachineHosts) {
		allowed[h] = true
	}
	for _, h := range settingHostList(values, SettingDisabledMachineHosts) {
		delete(allowed, h)
	}
	wanted := map[string]bool{}
	for _, h := range settingHostList(values, protocol.SettingMeshHosts) {
		if v, err := ValidateHost(h); err == nil && allowed[v] {
			wanted[v] = true
		}
	}
	return sortedKeys(wanted)
}
