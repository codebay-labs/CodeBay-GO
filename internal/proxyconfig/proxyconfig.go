// Package proxyconfig owns the app-wide network proxy choice: follow the
// system, connect directly, or use a custom HTTP/SOCKS proxy. It serves the
// shared HTTP transport used by AI and quota requests, the environment for
// local agent processes, and the settings tree reader.
package proxyconfig

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/egoist/mygo/netproxy"
)

// Proxy modes stored under settings proxy.mode.
const (
	ModeSystem = "system"
	ModeDirect = "direct"
	ModeCustom = "custom"
)

// Config is the user's proxy choice as settings.json stores it.
type Config struct {
	Mode string
	URL  string
}

// Normalize trims the fields and maps an unknown or empty mode to system.
func Normalize(cfg Config) Config {
	mode := strings.ToLower(strings.TrimSpace(cfg.Mode))
	switch mode {
	case ModeDirect, ModeCustom:
	default:
		mode = ModeSystem
	}
	return Config{Mode: mode, URL: strings.TrimSpace(cfg.URL)}
}

// FromValues reads the proxy block of a settings tree.
func FromValues(values map[string]any) Config {
	proxy, _ := values["proxy"].(map[string]any)
	mode, _ := proxy["mode"].(string)
	rawURL, _ := proxy["url"].(string)
	return Normalize(Config{Mode: mode, URL: rawURL})
}

// ParseURL validates and normalizes a custom proxy URL. Empty input is an
// error: custom mode requires an explicit address.
func ParseURL(raw string) (*url.URL, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, errors.New("proxy URL is required")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("invalid proxy URL: %w", err)
	}
	u.Scheme = strings.ToLower(u.Scheme)
	if u.Scheme == "socks" {
		u.Scheme = "socks5"
	}
	switch u.Scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return nil, errors.New("proxy URL must use http://, https:// or socks5://")
	}
	if u.Host == "" || u.Hostname() == "" {
		return nil, errors.New("proxy URL must include a host")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("proxy URL must not include a query or fragment")
	}
	if u.Path != "" && u.Path != "/" {
		return nil, errors.New("proxy URL must not include a path")
	}
	u.Path = ""
	u.RawPath = ""
	return u, nil
}

// Validate reports whether cfg can be activated. System and direct always can;
// custom needs a usable proxy URL.
func Validate(cfg Config) error {
	cfg = Normalize(cfg)
	if cfg.Mode != ModeCustom {
		return nil
	}
	_, err := ParseURL(cfg.URL)
	return err
}

type state struct {
	mode  string
	proxy *url.URL
}

var current atomic.Pointer[state]

func active() *state {
	if s := current.Load(); s != nil {
		return s
	}
	return &state{mode: ModeSystem}
}

// Configure activates cfg for all requests that go through Transport. An
// invalid custom config returns an error and leaves the last working choice in
// place, so typing a partial URL never breaks networking.
func Configure(cfg Config) error {
	cfg = Normalize(cfg)
	next := &state{mode: cfg.Mode}
	if cfg.Mode == ModeCustom {
		u, err := ParseURL(cfg.URL)
		if err != nil {
			return err
		}
		next.proxy = u
	}
	current.Store(next)
	return nil
}

// Proxy returns the proxy for req under the current configuration.
func Proxy(req *http.Request) (*url.URL, error) {
	if req == nil || req.URL == nil {
		return nil, nil
	}
	st := active()
	switch st.mode {
	case ModeDirect:
		return nil, nil
	case ModeCustom:
		if isLoopback(req.URL.Hostname()) {
			return nil, nil
		}
		u := *st.proxy
		return &u, nil
	default:
		return netproxy.Proxy(req)
	}
}

func isLoopback(host string) bool {
	host = strings.ToLower(host)
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

var (
	transportOnce sync.Once
	shared        *http.Transport
)

// Transport returns the shared HTTP transport whose proxy follows Configure.
// Clone it only if a caller needs to change other transport settings.
func Transport() *http.Transport {
	transportOnce.Do(func() {
		shared = netproxy.Transport().Clone()
		shared.Proxy = Proxy
	})
	return shared
}

var proxyEnvNames = map[string]bool{
	"HTTP_PROXY": true, "HTTPS_PROXY": true, "ALL_PROXY": true, "NO_PROXY": true,
}

// Environ returns the environment for a local child process under cfg. System
// leaves the inherited environment untouched; direct removes inherited proxy
// variables; custom replaces them with the chosen proxy and a loopback bypass.
func Environ(base []string, cfg Config) []string {
	cfg = Normalize(cfg)
	if cfg.Mode == ModeSystem {
		return append([]string(nil), base...)
	}
	out := make([]string, 0, len(base))
	for _, line := range base {
		name, _, ok := strings.Cut(line, "=")
		if ok && proxyEnvNames[strings.ToUpper(name)] {
			continue
		}
		out = append(out, line)
	}
	if cfg.Mode == ModeDirect {
		return out
	}
	u, err := ParseURL(cfg.URL)
	if err != nil {
		// Keep the inherited environment as the runtime transport keeps the
		// previous working choice while the URL is incomplete.
		return append([]string(nil), base...)
	}
	proxy := u.String()
	bypass := "localhost,127.0.0.1,::1"
	out = append(out,
		"HTTP_PROXY="+proxy, "http_proxy="+proxy,
		"HTTPS_PROXY="+proxy, "https_proxy="+proxy,
		"ALL_PROXY="+proxy, "all_proxy="+proxy,
		"NO_PROXY="+bypass, "no_proxy="+bypass,
	)
	return out
}
