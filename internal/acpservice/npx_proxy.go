package acpservice

import (
	"net/url"
	"os"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/contextlaunch"
)

// The model CONNECT proxy rejects registry hosts. Override npm's own
// settings only, leaving HTTP(S)_PROXY intact for the adapter it launches.
// Run after mirror selection so a custom registry is covered too.
func builtinNPXEnv(env, original []string, modelProxy string) []string {
	if modelProxy == "" || lookupEnv(env, "HTTPS_PROXY") != modelProxy {
		return env
	}
	if len(original) == 0 {
		original = os.Environ()
	}
	get := func(entries []string, key string) string {
		for i := len(entries) - 1; i >= 0; i-- {
			if k, v, ok := strings.Cut(entries[i], "="); ok && strings.EqualFold(k, key) {
				return strings.TrimSpace(v)
			}
		}
		return ""
	}
	if get(env, "npm_config_https_proxy") != "" || get(env, "npm_config_proxy") != "" {
		return env
	}
	// Keep a pre-existing outbound proxy for npm, including on hosts where
	// the registry cannot be reached directly.
	https, http := get(original, "https_proxy"), get(original, "http_proxy")
	if https != "" || http != "" {
		if https == "" {
			https = http
		}
		if http == "" {
			http = https
		}
		return append(append([]string(nil), env...), "npm_config_https_proxy="+https, "npm_config_proxy="+http)
	}
	var hosts []string
	seen := map[string]bool{}
	add := func(v string) {
		for _, host := range strings.Split(v, ",") {
			host = strings.TrimSpace(host)
			if key := strings.ToLower(host); host != "" && !seen[key] {
				hosts = append(hosts, host)
				seen[key] = true
			}
		}
	}
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		if strings.EqualFold(k, "npm_config_noproxy") {
			add(v)
			continue
		}
		if strings.EqualFold(k, "no_proxy") {
			add(v)
		}
		out = append(out, kv)
	}
	for _, raw := range []string{contextlaunch.DefaultOfficialNPMReg, contextlaunch.DefaultChinaNPMReg, get(env, "npm_config_registry")} {
		u, err := url.Parse(raw)
		if err == nil && (u.Scheme == "https" || u.Scheme == "http") && !strings.ContainsAny(u.Hostname(), ",*") {
			add(strings.ToLower(u.Hostname()))
		}
	}
	return append(out, "npm_config_noproxy="+strings.Join(hosts, ","))
}
