// Package completion predicts the code the developer is about to write: a
// fill-in-the-middle continuation at the caret, and the next edit implied by the
// edits just made.
package completion

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"time"
)

// Mode names the prediction a trigger runs.
type Mode string

// The modes a setting can choose, and what the router picks between.
const (
	ModeAuto Mode = "auto"
	ModeFIM  Mode = "fim"
	ModeNES  Mode = "nes"
)

// Config is the completion object of settings.json: every knob the design makes
// configurable, at the values it defaults them to.
type Config struct {
	Enabled     bool          `json:"enabled"`
	Mode        string        `json:"mode"`
	Model       string        `json:"model"`
	ChatURL     string        `json:"chatURL"`
	FIMURL      string        `json:"fimURL"`
	Temperature float64       `json:"temperature"`
	FIM         FIMConfig     `json:"fim"`
	NES         NESConfig     `json:"nes"`
	Sched       SchedConfig   `json:"sched"`
	Privacy     PrivacyConfig `json:"privacy"`
}

// FIMConfig is the fill-in-the-middle half: how long a request waits for typing
// to stop, how much text it carries, and how long an answer may be.
type FIMConfig struct {
	DebounceMS      int `json:"debounceMs"`
	TimeoutMS       int `json:"timeoutMs"`
	PrefixLines     int `json:"prefixLines"`
	PrefixChars     int `json:"prefixChars"`
	SuffixLines     int `json:"suffixLines"`
	SuffixChars     int `json:"suffixChars"`
	MaxTokensSingle int `json:"maxTokensSingle"`
	MaxTokensMulti  int `json:"maxTokensMulti"`
}

// NESConfig is the next-edit half: the region a prediction may rewrite, the
// context around it, the edit history it learns intent from, and the guard that
// rejects a rewrite instead of a small edit.
type NESConfig struct {
	DebounceMS        int `json:"debounceMs"`
	TimeoutMS         int `json:"timeoutMs"`
	RegionUp          int `json:"regionUp"`
	RegionDown        int `json:"regionDown"`
	ContextBefore     int `json:"contextBefore"`
	ContextAfter      int `json:"contextAfter"`
	HistoryMaxEdits   int `json:"historyMaxEdits"`
	HistoryMaxChars   int `json:"historyMaxChars"`
	InputBudgetTokens int `json:"inputBudgetTokens"`
	MaxChangedLines   int `json:"maxChangedLines"`
}

// SchedConfig bounds how many predictions run, what is remembered, and when the
// feature gives up on a failing server.
type SchedConfig struct {
	MaxConcurrent       int `json:"maxConcurrent"`
	CacheSize           int `json:"cacheSize"`
	BreakerFailures     int `json:"breakerFailures"`
	BreakerPauseSeconds int `json:"breakerPauseSeconds"`
}

// PrivacyConfig decides what never leaves the machine.
type PrivacyConfig struct {
	MaxFileBytes int64    `json:"maxFileBytes"`
	ExcludeGlobs []string `json:"excludeGlobs"`
	LogSource    bool     `json:"logSource"`
}

// DefaultConfig is the design's own configuration, used for any key a settings
// file leaves out.
func DefaultConfig() Config {
	return Config{
		Enabled:     true,
		Mode:        string(ModeAuto),
		Temperature: 0,
		FIM: FIMConfig{
			DebounceMS: 75,
			// A gateway that continues over chat answers in a second or two,
			// where DeepSeek's own completions endpoint takes a few hundred
			// milliseconds: a short deadline there only turns answers into
			// timeouts.
			TimeoutMS:       4000,
			PrefixLines:     120,
			PrefixChars:     3000,
			SuffixLines:     40,
			SuffixChars:     1000,
			MaxTokensSingle: 64,
			MaxTokensMulti:  256,
		},
		NES: NESConfig{
			DebounceMS:        120,
			TimeoutMS:         6000,
			RegionUp:          10,
			RegionDown:        12,
			ContextBefore:     60,
			ContextAfter:      30,
			HistoryMaxEdits:   6,
			HistoryMaxChars:   2400,
			InputBudgetTokens: 4000,
			MaxChangedLines:   15,
		},
		Sched: SchedConfig{
			MaxConcurrent:       4,
			CacheSize:           256,
			BreakerFailures:     3,
			BreakerPauseSeconds: 10,
		},
		Privacy: PrivacyConfig{
			MaxFileBytes: 400000,
			ExcludeGlobs: []string{"**/.env*", "**/*.pem", "**/*secret*", "**/id_rsa*"},
		},
	}
}

// UnmarshalJSON reads a settings object over the defaults, so a file names only
// what it changes.
func (c *Config) UnmarshalJSON(data []byte) error {
	decoded := DefaultConfig()
	type plain Config
	if err := json.Unmarshal(data, (*plain)(&decoded)); err != nil {
		return err
	}
	*c = decoded
	return nil
}

// ResolvedMode is the configured mode, auto when the setting names nothing else.
func (c Config) ResolvedMode() Mode {
	switch Mode(strings.ToLower(strings.TrimSpace(c.Mode))) {
	case ModeFIM:
		return ModeFIM
	case ModeNES:
		return ModeNES
	}
	return ModeAuto
}

// FIMDelay is how long typing must stop before a continuation is asked for.
func (c Config) FIMDelay() time.Duration { return millis(c.FIM.DebounceMS) }

// NESDelay is how long editing must stop before a next edit is asked for.
func (c Config) NESDelay() time.Duration { return millis(c.NES.DebounceMS) }

// FIMTimeout bounds one continuation request.
func (c Config) FIMTimeout() time.Duration { return millis(c.FIM.TimeoutMS) }

// NESTimeout bounds one next-edit request.
func (c Config) NESTimeout() time.Duration { return millis(c.NES.TimeoutMS) }

// BreakerPause is how long a failing server is left alone.
func (c Config) BreakerPause() time.Duration {
	return time.Duration(c.Sched.BreakerPauseSeconds) * time.Second
}

// Excluded reports whether a file is too large or too sensitive to send.
func (c Config) Excluded(path string, size int64) bool {
	if c.Privacy.MaxFileBytes > 0 && size > c.Privacy.MaxFileBytes {
		return true
	}
	base := filepath.Base(path)
	for _, glob := range c.Privacy.ExcludeGlobs {
		name := strings.TrimPrefix(strings.TrimSpace(glob), "**/")
		if name == "" || strings.Contains(name, "**") {
			continue
		}
		if matched, _ := filepath.Match(name, base); matched {
			return true
		}
	}
	return false
}

// FIMEndpointFor is the completions endpoint that pairs with a chat base URL:
// DeepSeek's fill-in-the-middle lives under /beta, other servers under /v1.
func FIMEndpointFor(baseURL string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	for _, suffix := range []string{"/chat/completions", "/v1", "/beta"} {
		base = strings.TrimSuffix(base, suffix)
	}
	if !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
		return ""
	}
	if strings.Contains(base, "deepseek") {
		return base + "/beta/completions"
	}
	return base + "/v1/completions"
}

func millis(n int) time.Duration {
	if n < 0 {
		n = 0
	}
	return time.Duration(n) * time.Millisecond
}
