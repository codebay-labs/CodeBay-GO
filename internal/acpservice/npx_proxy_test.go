package acpservice

import (
	"reflect"
	"strings"
	"testing"
)

func TestBuiltinNPXRegistryIsolation(t *testing.T) {
	const proxy = "http://127.0.0.1:9999"
	base := []string{"PATH=test"}
	env := []string{"HTTPS_PROXY=" + proxy, "https_proxy=" + proxy, "NO_PROXY=localhost,127.0.0.1", "NPM_CONFIG_NOPROXY=existing.example,localhost", "npm_config_registry=https://user:password@mirror.example:443/npm/"}
	orig := append([]string(nil), env...)
	got := builtinNPXEnv(env, base, proxy)
	if !reflect.DeepEqual(env, orig) {
		t.Fatal("input mutated")
	}
	want := "localhost,127.0.0.1,existing.example,registry.npmjs.org,registry.npmmirror.com,mirror.example"
	if lookupEnv(got, "npm_config_noproxy") != want || lookupEnv(got, "NPM_CONFIG_NOPROXY") != "" {
		t.Fatal("unexpected npm exclusions")
	}
	for _, key := range []string{"HTTPS_PROXY", "https_proxy", "NO_PROXY", "npm_config_registry"} {
		if lookupEnv(got, key) != lookupEnv(env, key) {
			t.Fatalf("%s changed", key)
		}
	}
	if !reflect.DeepEqual(got, builtinNPXEnv(got, base, proxy)) {
		t.Fatal("reapplying changed exclusions")
	}
	for _, other := range []string{"", "http://127.0.0.1:5555"} {
		if !reflect.DeepEqual(env, builtinNPXEnv(env, base, other)) {
			t.Fatal("unrelated proxy modified")
		}
	}
}
func TestBuiltinNPXExistingProxy(t *testing.T) {
	const model = "http://127.0.0.1:9999"
	env := []string{"HTTPS_PROXY=" + model}
	original := []string{"HTTPS_PROXY=http://proxy.example:8000", "http_proxy=http://proxy.example:8080"}
	got := builtinNPXEnv(env, original, model)
	if lookupEnv(got, "npm_config_https_proxy") != "http://proxy.example:8000" || lookupEnv(got, "npm_config_proxy") != "http://proxy.example:8080" {
		t.Fatal("lost original proxies")
	}
	for _, key := range []string{"NPM_CONFIG_HTTPS_PROXY", "npm_config_proxy"} {
		explicit := append(env, key+"=http://proxy.example:9999")
		if !reflect.DeepEqual(explicit, builtinNPXEnv(explicit, original, model)) {
			t.Fatal("overrode npm proxy")
		}
	}
	bad := builtinNPXEnv(append(env, "npm_config_registry=https://*.example/"), []string{"PATH=test"}, model)
	if strings.Contains(lookupEnv(bad, "npm_config_noproxy"), "*") {
		t.Fatal("wildcard added")
	}
}
