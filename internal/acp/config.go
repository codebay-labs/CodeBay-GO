package acp

import (
	"encoding/json"
	"strings"
)

// ConfigValue is one selectable value of a session config option.
type ConfigValue struct {
	Value       string `json:"value"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// Group and GroupName are the provider bucket the agent grouped this value
	// under (DeepSeek Harness labels model values that way). Empty for agents
	// that send a flat list.
	Group     string `json:"group,omitempty"`
	GroupName string `json:"groupName,omitempty"`
}

// ConfigOption is one session setting the agent offers: a model picker, a
// thinking-effort selector, a permission mode, and so on. Category is the
// agent's own semantic label (model, thought_level, mode, …); the UI groups by
// it but never hard-codes an agent's option ids.
type ConfigOption struct {
	ID           string        `json:"id"`
	Name         string        `json:"name"`
	Description  string        `json:"description,omitempty"`
	Category     string        `json:"category,omitempty"`
	Type         string        `json:"type,omitempty"`
	CurrentValue string        `json:"currentValue"`
	Options      []ConfigValue `json:"options,omitempty"`
}

// ModeOption is one session mode (plan, code, …) an agent advertises.
type ModeOption struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// Cost is the cumulative money a session has spent.
type Cost struct {
	Amount   float64 `json:"amount"`
	Currency string  `json:"currency"`
}

// Usage is the context window a session reports.
type Usage struct {
	Used uint64 `json:"used"`
	Size uint64 `json:"size"`
	Cost *Cost  `json:"cost,omitempty"`
}

// Since reports what the session consumed between base and u: the growth of
// its context in tokens and the money spent. A nil base counts everything; a
// context that shrank (compaction) counts no tokens.
func (u *Usage) Since(base *Usage) (uint64, *Cost) {
	if u == nil {
		return 0, nil
	}
	tokens := u.Used
	if base != nil {
		tokens = 0
		if u.Used > base.Used {
			tokens = u.Used - base.Used
		}
	}
	var cost *Cost
	if u.Cost != nil {
		amount := u.Cost.Amount
		if base != nil && base.Cost != nil {
			amount -= base.Cost.Amount
		}
		if amount > 0 {
			cost = &Cost{Amount: amount, Currency: u.Cost.Currency}
		}
	}
	return tokens, cost
}

// SessionInfo is what session/new and session/load answer besides the id: the
// settings and modes the session starts with.
type SessionInfo struct {
	SessionID   string         `json:"sessionId"`
	Config      []ConfigOption `json:"-"`
	Modes       []ModeOption   `json:"-"`
	CurrentMode string         `json:"-"`
}

// rawSessionResult is the wire shape of a session open answer.
type rawSessionResult struct {
	SessionID     string          `json:"sessionId"`
	ConfigOptions json.RawMessage `json:"configOptions"`
	Modes         *struct {
		CurrentModeID  string       `json:"currentModeId"`
		AvailableModes []ModeOption `json:"availableModes"`
	} `json:"modes"`
}

func (r rawSessionResult) info() SessionInfo {
	info := SessionInfo{SessionID: r.SessionID, Config: ParseConfigOptions(r.ConfigOptions)}
	if r.Modes != nil {
		info.Modes = r.Modes.AvailableModes
		info.CurrentMode = r.Modes.CurrentModeID
	}
	return info
}

// ParseConfigOptions reads the configOptions array of a session result or a
// config_option_update. Select values may be a flat list or grouped; both
// flatten to one list. A boolean currentValue is normalized to "true"/"false".
func ParseConfigOptions(raw json.RawMessage) []ConfigOption {
	if len(raw) == 0 {
		return nil
	}
	var items []struct {
		ID           string          `json:"id"`
		Name         string          `json:"name"`
		Description  string          `json:"description"`
		Category     string          `json:"category"`
		Type         string          `json:"type"`
		CurrentValue json.RawMessage `json:"currentValue"`
		Options      json.RawMessage `json:"options"`
	}
	if json.Unmarshal(raw, &items) != nil {
		return nil
	}
	out := make([]ConfigOption, 0, len(items))
	for _, it := range items {
		opt := ConfigOption{
			ID: it.ID, Name: it.Name, Description: it.Description,
			Category: it.Category, Type: it.Type,
			CurrentValue: rawStringValue(it.CurrentValue),
			Options:      parseSelectValues(it.Options),
		}
		if opt.Type == "" {
			opt.Type = "select"
		}
		out = append(out, opt)
	}
	return out
}

// canonicalValue renders a config value as compact JSON, preserving its type.
// Agents disagree on the shape: OMP sends a plain string ("high"), DeepSeek
// Harness sends an array (["deepseek-official","deepseek-v4-flash"]). Keeping
// the canonical JSON lets the picker match a current value to its option and
// send the value back in the shape the agent expects.
func canonicalValue(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return string(raw)
	}
	out, err := json.Marshal(v)
	if err != nil {
		return string(raw)
	}
	return string(out)
}

// rawStringValue reads a currentValue of any shape into its canonical JSON.
func rawStringValue(raw json.RawMessage) string { return canonicalValue(raw) }

// HumanValue is a config value as a person reads it: a JSON string unquoted, an
// array joined, anything else its JSON text.
func HumanValue(value string) string {
	var s string
	if json.Unmarshal([]byte(value), &s) == nil {
		return s
	}
	var parts []string
	if json.Unmarshal([]byte(value), &parts) == nil {
		return strings.Join(parts, " / ")
	}
	return value
}

// selectValue is one option as the wire carries it, value of any shape.
type selectValue struct {
	Value       json.RawMessage `json:"value"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
}

func (s selectValue) configValue() ConfigValue {
	return ConfigValue{Value: canonicalValue(s.Value), Name: s.Name, Description: s.Description}
}

// parseSelectValues flattens a flat or grouped option list.
func parseSelectValues(raw json.RawMessage) []ConfigValue {
	if len(raw) == 0 {
		return nil
	}
	var flat []selectValue
	if json.Unmarshal(raw, &flat) == nil && len(flat) > 0 && len(flat[0].Value) > 0 {
		out := make([]ConfigValue, 0, len(flat))
		for _, v := range flat {
			out = append(out, v.configValue())
		}
		return out
	}
	var groups []struct {
		Group   string        `json:"group"`
		Name    string        `json:"name"`
		Options []selectValue `json:"options"`
	}
	if json.Unmarshal(raw, &groups) == nil {
		var out []ConfigValue
		for _, g := range groups {
			for _, v := range g.Options {
				value := v.configValue()
				value.Group = g.Group
				value.GroupName = g.Name
				out = append(out, value)
			}
		}
		return out
	}
	return nil
}

// MergeConfigOptions folds a fresh advertisement into the current set: an
// option the agent still offers keeps its place and takes the new current
// value; one it dropped goes; a new one is appended.
func MergeConfigOptions(current, fresh []ConfigOption) []ConfigOption {
	if len(fresh) == 0 {
		return current
	}
	byID := make(map[string]ConfigOption, len(fresh))
	for _, o := range fresh {
		byID[o.ID] = o
	}
	out := make([]ConfigOption, 0, len(fresh))
	seen := map[string]bool{}
	for _, o := range current {
		if n, ok := byID[o.ID]; ok {
			out = append(out, n)
			seen[o.ID] = true
		}
	}
	for _, o := range fresh {
		if !seen[o.ID] {
			out = append(out, o)
		}
	}
	return out
}

// FindConfig returns the option of a category, if the session offers one.
func FindConfig(options []ConfigOption, category string) (ConfigOption, bool) {
	for _, o := range options {
		if o.Category == category {
			return o, true
		}
	}
	// Some providers only send the canonical option ID.
	if category == "mode" || category == "model" || category == "thought_level" {
		for _, o := range options {
			if o.Category == "" && o.ID == category {
				return o, true
			}
		}
	}
	return ConfigOption{}, false
}

// TurnContext records the window at the end of a reply, before any maintenance.
// It is independent of the incremental token count charged to the turn.
type TurnContext struct {
	// Keep raw ACP usage intact for accounting. The proxy reports the
	// final model request, whose input already includes cached tokens.
	Managed       bool   `json:"managed,omitempty"`
	ProxyInput    uint64 `json:"proxy_input,omitempty"`
	ProxyOutput   uint64 `json:"proxy_output,omitempty"`
	BuiltinHealth string `json:"builtin_health,omitempty"`
	BuiltinReason string `json:"builtin_reason,omitempty"`
	ProxyUsage    string `json:"proxy_usage,omitempty"`
	FoldedItems   int    `json:"folded_items,omitempty"`
	SavedTokens   int    `json:"saved_tokens,omitempty"`
	StorageBytes  int64  `json:"storage_bytes,omitempty"`
	Used          uint64 `json:"used"`
	Size          uint64 `json:"size"`
	Compact       string `json:"compact,omitempty"`
	AfterUsed     uint64 `json:"after_used,omitempty"`
	AfterSize     uint64 `json:"after_size,omitempty"`
}

// WindowUsed is the occupied window, independent of cumulative turn costs.
func (u TurnContext) WindowUsed() uint64 {
	if u.ProxyUsage == "measured" || (u.ProxyUsage == "" && u.ProxyInput > 0) {
		return u.ProxyInput + u.ProxyOutput
	}
	return u.Used
}
