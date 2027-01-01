package contextlaunch

import (
	"reflect"
	"testing"
)

func TestPrepareBuiltinAntigravityExplicitGatewayBases(t *testing.T) {
	var calls [][2]string
	target := BuiltinTarget{BindURL: func(upstream, protocol string) (string, error) {
		calls = append(calls, [2]string{upstream, protocol})
		return "http://127.0.0.1:9999/" + protocol + "/" + upstream, nil
	}}
	env := []string{"HOME=" + t.TempDir(), "CLOUD_CODE_URL=https://cloud.example", "GOOGLE_GEMINI_BASE_URL=http://127.0.0.1:3425", "AGY_LLM_GATEWAY_URL=https://gateway.example/v1", "GEMINI_API_KEY=fixture", "AGY_LLM_GATEWAY_API_KEY=fixture", "NO_PROXY=example.test"}
	got, err := PrepareBuiltinAgent(t.TempDir(), "fixture", "antigravity", t.TempDir(), []string{"agy", "acp"}, env, target)
	if err != nil || got.Direct {
		t.Fatalf("launch error=%v direct=%t", err, got.Direct)
	}
	want := [][2]string{{"https://cloud.example", "google"}, {"http://127.0.0.1:3425", "google"}, {"https://gateway.example/v1", "auto"}}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("binds %v want %v", calls, want)
	}
	out, _ := envToMap(got.Env)
	for k, v := range map[string]string{"CLOUD_CODE_URL": "http://127.0.0.1:9999/google/https://cloud.example", "GOOGLE_GEMINI_BASE_URL": "http://127.0.0.1:9999/google/http://127.0.0.1:3425", "AGY_LLM_GATEWAY_URL": "http://127.0.0.1:9999/auto/https://gateway.example/v1", "GEMINI_API_KEY": "fixture", "AGY_LLM_GATEWAY_API_KEY": "fixture"} {
		if out[k] != v {
			t.Fatalf("unexpected env %s", k)
		}
	}
}
