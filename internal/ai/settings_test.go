package ai

import (
	"encoding/json"
	"math"
	"testing"
)

func TestSettingsDefaultsEveryMissingField(t *testing.T) {
	var settings Settings
	if err := json.Unmarshal([]byte(`{"baseURL":"https://example.test/v1"}`), &settings); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if settings.BaseURL != "https://example.test/v1" || settings.Model != "" ||
		settings.Temperature != DefaultTemperature || settings.MaxTokens != DefaultMaxTokens {
		t.Errorf("settings = %+v", settings)
	}

	raw := `{"baseURL":null,"model":null,"temperature":null,"maxTokens":null}`
	var nulled Settings
	if err := json.Unmarshal([]byte(raw), &nulled); err != nil {
		t.Fatalf("decode nulls: %v", err)
	}
	if nulled != DefaultSettings() {
		t.Errorf("nulls decoded to %+v", nulled)
	}

	var typed Settings
	if err := json.Unmarshal([]byte(`{"maxTokens":"lots"}`), &typed); err == nil {
		t.Error("a string maxTokens decoded without an error")
	}
}

func TestChatCompletionsURL(t *testing.T) {
	cases := map[string]string{
		"https://api.openai.com":         "https://api.openai.com/v1/chat/completions",
		"https://api.deepseek.com/v1":    "https://api.deepseek.com/v1/chat/completions",
		"https://gateway.test/v2":        "https://gateway.test/v2/chat/completions",
		"  http://localhost:11434/v1/  ": "http://localhost:11434/v1/chat/completions",
		"https://gw.test/openai/v3":      "https://gw.test/openai/v3/v1/chat/completions",
	}
	for baseURL, want := range cases {
		got, err := (Settings{BaseURL: baseURL, Model: "m"}).ChatCompletionsURL()
		if err != nil {
			t.Fatalf("%q: %v", baseURL, err)
		}
		if got != want {
			t.Errorf("%q = %q, want %q", baseURL, got, want)
		}
	}
	for _, baseURL := range []string{"   ", "api.openai.com", "ftp://example.test"} {
		if got, err := (Settings{BaseURL: baseURL, Model: "m"}).ChatCompletionsURL(); err == nil {
			t.Errorf("%q built %q", baseURL, got)
		}
	}
}

func TestResolvedValuesAreHeldToTheirRanges(t *testing.T) {
	if (Settings{BaseURL: "https://api.openai.com/v1"}).IsConfigured() {
		t.Error("a settings without a model is configured")
	}
	if !(Settings{BaseURL: "https://api.openai.com/v1", Model: "gpt-4o-mini"}).IsConfigured() {
		t.Error("a complete settings is not configured")
	}
	for temperature, want := range map[float64]float64{5: MaxTemperature, -5: MinTemperature} {
		if got := (Settings{Temperature: temperature}).ResolvedTemperature(); got != want {
			t.Errorf("temperature %v = %v, want %v", temperature, got, want)
		}
	}
	if got := (Settings{Temperature: math.NaN()}).ResolvedTemperature(); got != DefaultTemperature {
		t.Errorf("NaN temperature = %v", got)
	}
	for maxTokens, want := range map[int]int{1: MinMaxTokens, 999999: MaxMaxTokens} {
		if got := (Settings{MaxTokens: maxTokens}).ResolvedMaxTokens(); got != want {
			t.Errorf("max tokens %d = %d, want %d", maxTokens, got, want)
		}
	}
}
