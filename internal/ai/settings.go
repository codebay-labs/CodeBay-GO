// Package ai asks an OpenAI-compatible server to write prose for CodeBay, from the
// settings and key to the prompts and the project context they carry.
package ai

import (
	"encoding/json"
	"errors"
	"math"
	"net/url"
	"strings"
)

// Defaults and limits mirror CodeBayCore.AISettings, so both sides read the same
// ai object of settings.json.
const (
	DefaultBaseURL     = "https://api.openai.com/v1"
	DefaultTemperature = 0.3
	DefaultMaxTokens   = 1024
	MinTemperature     = 0.0
	MaxTemperature     = 1.0
	MinMaxTokens       = 256
	MaxMaxTokens       = 8192
)

// Settings names the server a request goes to and the model it asks for. The key
// is not a field here: it lives in a file, read by KeyStore.
type Settings struct {
	// BaseURL is a base, not a full endpoint: chat/completions is appended.
	BaseURL     string  `json:"baseURL"`
	Model       string  `json:"model"`
	Temperature float64 `json:"temperature"`
	MaxTokens   int     `json:"maxTokens"`
}

// DefaultSettings is what a settings document without an ai object means.
func DefaultSettings() Settings {
	return Settings{
		BaseURL:     DefaultBaseURL,
		Temperature: DefaultTemperature,
		MaxTokens:   DefaultMaxTokens,
	}
}

// UnmarshalJSON decodes over the defaults, so an absent or null field keeps its
// default; a field of the wrong type stays an error.
func (s *Settings) UnmarshalJSON(data []byte) error {
	decoded := DefaultSettings()
	// The alias drops this method, which the decoder would otherwise call again.
	type plain Settings
	if err := json.Unmarshal(data, (*plain)(&decoded)); err != nil {
		return err
	}
	*s = decoded
	return nil
}

// ChatCompletionsURL builds the endpoint, forgiving whitespace, a trailing slash
// and a missing version segment; a server with its own version keeps it.
func (s Settings) ChatCompletionsURL() (string, error) {
	base := strings.TrimRight(strings.TrimSpace(s.BaseURL), "/")
	if base == "" {
		return "", ErrNotConfigured
	}
	if !strings.HasSuffix(base, "/v1") && !strings.HasSuffix(base, "/v2") {
		base += "/v1"
	}
	parsed, err := url.Parse(base + "/chat/completions")
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return "", ErrInvalidURL
	}
	return parsed.String(), nil
}

// IsConfigured reports whether a request can be built at all; a missing key is a
// separate failure.
func (s Settings) IsConfigured() bool {
	if strings.TrimSpace(s.Model) == "" {
		return false
	}
	_, err := s.ChatCompletionsURL()
	return err == nil
}

// ResolvedTemperature is the setting inside 0..1; a non-finite value falls back
// to the default rather than poisoning the JSON body.
func (s Settings) ResolvedTemperature() float64 {
	if math.IsNaN(s.Temperature) || math.IsInf(s.Temperature, 0) {
		return DefaultTemperature
	}
	return math.Min(math.Max(s.Temperature, MinTemperature), MaxTemperature)
}

// ResolvedMaxTokens is the setting inside 256..8192.
func (s Settings) ResolvedMaxTokens() int {
	return min(max(s.MaxTokens, MinMaxTokens), MaxMaxTokens)
}

var (
	// ErrNotConfigured reports that no usable server or model was set.
	ErrNotConfigured = errors.New("ai: server and model are not configured")
	// ErrInvalidURL reports a base URL that cannot carry an http(s) request.
	ErrInvalidURL = errors.New("ai: base URL is not a usable http(s) URL")
)
