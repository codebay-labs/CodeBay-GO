package acpservice

import (
	"encoding/json"
	"slices"
	"sort"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/acp"
)

// ChannelInputClosedEvent records only the outcome of a real request. Arbitrary
// free-form answers, tool arguments and credentials never enter this receipt.
type ChannelInputClosedEvent struct {
	ID             string `json:"id"`
	ChannelAttempt string `json:"channel_attempt,omitempty"`
	RequestID      int64  `json:"request_id"`
	Outcome        string `json:"outcome,omitempty"`
	Selection      string `json:"selection,omitempty"`
}

func PermissionInputClosed(id, attempt string, requestID int64, req acp.PermissionRequest, option string) ChannelInputClosedEvent {
	out := ChannelInputClosedEvent{ID: id, ChannelAttempt: attempt, RequestID: requestID, Outcome: "closed"}
	if option == "" {
		out.Outcome = "cancelled"
		return out
	}
	for _, opt := range req.Options {
		if opt.OptionID != option {
			continue
		}
		switch opt.Kind {
		case "allow_once", "allow_always", "reject_once", "reject_always":
			out.Outcome = opt.Kind
		default:
			out.Outcome = "selected"
		}
		return out
	}
	if len(req.Options) == 0 && option == "allow_once" {
		out.Outcome = option
	}
	return out
}

func ElicitationInputClosed(id, attempt string, requestID int64, req acp.ElicitationRequest, ans acp.ElicitationAnswer) ChannelInputClosedEvent {
	out := ChannelInputClosedEvent{ID: id, ChannelAttempt: attempt, RequestID: requestID, Outcome: "closed"}
	switch ans.Action {
	case "decline", "cancel":
		out.Outcome = ans.Action
	case "accept":
		out.Outcome = "answered"
		// Keep only validated literal choices from the agent's schema; text
		// fields often request tokens or secrets and must not be persisted.
		var schema struct {
			Properties map[string]struct {
				Type  string   `json:"type"`
				Enum  []string `json:"enum"`
				Items *struct {
					Enum []string `json:"enum"`
				} `json:"items"`
			} `json:"properties"`
		}
		if json.Unmarshal(req.RequestedSchema, &schema) != nil {
			return out
		}
		var keys []string
		for k := range ans.Content {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var choices []string
		for _, k := range keys {
			f, ok := schema.Properties[k]
			if !ok {
				continue
			}
			switch v := ans.Content[k].(type) {
			case string:
				if slices.Contains(f.Enum, v) {
					choices = append(choices, v)
				}
			case bool:
				if f.Type == "boolean" {
					if v {
						choices = append(choices, "true")
					} else {
						choices = append(choices, "false")
					}
				}
			case []string:
				if f.Items != nil {
					for _, val := range v {
						if slices.Contains(f.Items.Enum, val) {
							choices = append(choices, val)
						}
					}
				}
			case []any:
				if f.Items != nil {
					for _, item := range v {
						if val, ok := item.(string); ok && slices.Contains(f.Items.Enum, val) {
							choices = append(choices, val)
						}
					}
				}
			}
		}
		if len(choices) > 0 {
			rs := []rune(strings.Join(choices, ", "))
			if len(rs) > 240 {
				rs = rs[:240]
			}
			out.Selection = string(rs)
		}
	}
	return out
}
