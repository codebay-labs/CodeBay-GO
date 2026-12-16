package proxyconfig

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func init() {
	// Tests must not leak a proxy choice into other packages.
	_ = Configure(Config{Mode: ModeSystem})
}

func TestParseURL(t *testing.T) {
	tst := []struct {
		raw     string
		want    string
		wantErr bool
	}{
		{"http://127.0.0.1:7890", "http://127.0.0.1:7890", false},
		{" https://proxy.example.com:8443/ ", "https://proxy.example.com:8443", false},
		{"socks://127.0.0.1:1080", "socks5://127.0.0.1:1080", false},
		{"socks5h://user:pass@127.0.0.1:1080", "socks5h://user:pass@127.0.0.1:1080", false},
		{"", "", true},
		{"127.0.0.1:7890", "", true},
		{"ftp://127.0.0.1:21", "", true},
		{"http://", "", true},
		{"http://127.0.0.1:7890/path", "", true},
		{"http://127.0.0.1:7890?x=1", "", true},
	}
	for _, tc := range tst {
		got, err := ParseURL(tc.raw)
		if tc.wantErr {
			if err == nil {
				t.Fatalf("ParseURL(%q) expected error, got %v", tc.raw, got)
			}
			continue
		}
		if err != nil {
			t.Fatalf("ParseURL(%q): %v", tc.raw, err)
		}
		if got.String() != tc.want {
			t.Fatalf("ParseURL(%q) = %q, want %q", tc.raw, got.String(), tc.want)
		}
	}
}

func TestValidate(t *testing.T) {
	if err := Validate(Config{}); err != nil {
		t.Fatalf("empty config should normalize to system: %v", err)
	}
	if err := Validate(Config{Mode: ModeDirect}); err != nil {
		t.Fatalf("direct should validate: %v", err)
	}
	if err := Validate(Config{Mode: ModeCustom, URL: "not a url"}); err == nil {
		t.Fatal("invalid custom proxy should fail validation")
	}
	if err := Validate(Config{Mode: ModeCustom, URL: "http://127.0.0.1:7890"}); err != nil {
		t.Fatalf("valid custom proxy rejected: %v", err)
	}
}

func proxyFor(t *testing.T, raw string) *url.URL {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, raw, nil)
	if err != nil {
		t.Fatalf("new request %s: %v", raw, err)
	}
	got, err := Transport().Proxy(req)
	if err != nil {
		t.Fatalf("Proxy(%s): %v", raw, err)
	}
	return got
}

func TestConfigureSwitchesTransportProxy(t *testing.T) {
	defer func() { _ = Configure(Config{Mode: ModeSystem}) }()

	if err := Configure(Config{Mode: ModeCustom, URL: "http://127.0.0.1:7890"}); err != nil {
		t.Fatalf("Configure custom: %v", err)
	}
	if got := proxyFor(t, "https://api.openai.com/v1"); got == nil || got.String() != "http://127.0.0.1:7890" {
		t.Fatalf("custom proxy = %v, want http://127.0.0.1:7890", got)
	}
	if got := proxyFor(t, "http://localhost:8080/health"); got != nil {
		t.Fatalf("loopback should bypass custom proxy, got %v", got)
	}

	if err := Configure(Config{Mode: ModeDirect}); err != nil {
		t.Fatalf("Configure direct: %v", err)
	}
	if got := proxyFor(t, "https://api.openai.com/v1"); got != nil {
		t.Fatalf("direct proxy = %v, want nil", got)
	}

	if err := Configure(Config{Mode: ModeCustom, URL: "http://127.0.0.1:7891"}); err != nil {
		t.Fatalf("Configure custom 2: %v", err)
	}
	if err := Configure(Config{Mode: ModeCustom, URL: "bad url"}); err == nil {
		t.Fatal("invalid custom configure should fail")
	}
	if got := proxyFor(t, "https://api.openai.com/v1"); got == nil || got.String() != "http://127.0.0.1:7891" {
		t.Fatalf("invalid config should keep previous proxy, got %v", got)
	}
}

func TestFromValues(t *testing.T) {
	values := map[string]any{
		"proxy": map[string]any{"mode": " CUSTOM ", "url": " http://127.0.0.1:7890 "},
	}
	cfg := FromValues(values)
	if cfg.Mode != ModeCustom || cfg.URL != "http://127.0.0.1:7890" {
		t.Fatalf("FromValues = %+v", cfg)
	}
	if got := FromValues(map[string]any{}); got.Mode != ModeSystem {
		t.Fatalf("missing proxy section should default to system, got %+v", got)
	}
}

func TestEnviron(t *testing.T) {
	base := []string{
		"PATH=/usr/bin",
		"HTTP_PROXY=http://old:1",
		"https_proxy=http://old:2",
		"ALL_PROXY=socks5://old:3",
		"NO_PROXY=example.com",
		"OTHER=1",
	}

	sys := Environ(base, Config{Mode: ModeSystem})
	if strings.Join(sys, ",") != strings.Join(base, ",") {
		t.Fatalf("system environ changed: %v", sys)
	}

	direct := Environ(base, Config{Mode: ModeDirect})
	joined := strings.Join(direct, ",")
	if joined != "PATH=/usr/bin,OTHER=1" {
		t.Fatalf("direct environ = %v", direct)
	}

	custom := Environ(base, Config{Mode: ModeCustom, URL: "http://127.0.0.1:7890"})
	joined = strings.Join(custom, ",")
	for _, want := range []string{
		"PATH=/usr/bin",
		"OTHER=1",
		"HTTP_PROXY=http://127.0.0.1:7890",
		"http_proxy=http://127.0.0.1:7890",
		"HTTPS_PROXY=http://127.0.0.1:7890",
		"https_proxy=http://127.0.0.1:7890",
		"ALL_PROXY=http://127.0.0.1:7890",
		"all_proxy=http://127.0.0.1:7890",
		"NO_PROXY=localhost,127.0.0.1,::1",
		"no_proxy=localhost,127.0.0.1,::1",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("custom environ missing %q: %v", want, custom)
		}
	}
	if strings.Contains(joined, "old:1") || strings.Contains(joined, "old:2") || strings.Contains(joined, "old:3") || strings.Contains(joined, "example.com") {
		t.Fatalf("custom environ kept inherited proxy vars: %v", custom)
	}

	invalid := Environ(base, Config{Mode: ModeCustom, URL: "bad"})
	if strings.Join(invalid, ",") != strings.Join(base, ",") {
		t.Fatalf("invalid custom environ should fall back to base, got %v", invalid)
	}
}
