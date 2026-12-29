package channelsapi

import (
	"context"
	"encoding/json"
	"slices"
	"sort"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/channels"
)

const (
	pendingTitleMaxBytes   = 1024
	pendingDetailMaxBytes  = 4096
	pendingOptionMaxBytes  = 256
	pendingFieldMaxBytes   = 1024
	pendingMaxInputs       = 100
	pendingMaxFields       = 10
	pendingMaxOptions      = 20
	pendingMaxLocations    = 10
	pendingFieldNameBytes  = 128
	pendingFieldTitleBytes = 256
	pendingOptionKindBytes = 64
	pendingToolKindBytes   = 128
)

// PendingOptionView is one permission choice the phone can submit.
type PendingOptionView struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind,omitempty"`
}

// PendingFieldView is one projected elicitation schema property.
type PendingFieldView struct {
	Name        string   `json:"name"`
	Title       string   `json:"title"`
	Description string   `json:"description,omitempty"`
	Type        string   `json:"type"`
	Required    bool     `json:"required,omitempty"`
	Options     []string `json:"options,omitempty"`
	Multi       bool     `json:"multi,omitempty"`
}

// PendingInputView is the mobile-safe projection of one pending approval or
// agent question. It never includes the session timeline or raw schema.
type PendingInputView struct {
	ChannelID string              `json:"channel_id"`
	TopicID   string              `json:"topic_id"`
	MemberID  string              `json:"member_id"`
	Kind      string              `json:"kind"`
	RequestID int64               `json:"request_id"`
	ExpiresAt int64               `json:"expires_at,omitempty"`
	Title     string              `json:"title"`
	Detail    string              `json:"detail,omitempty"`
	ToolKind  string              `json:"tool_kind,omitempty"`
	Locations []string            `json:"locations,omitempty"`
	Options   []PendingOptionView `json:"options,omitempty"`
	Fields    []PendingFieldView  `json:"fields,omitempty"`
}

type pendingInputsResponse struct {
	Inputs []PendingInputView `json:"inputs"`
}

// pendingInputs lists the actionable approval/question heads across channel
// sessions without shipping the full session timeline.
func (s *Service) pendingInputs(context.Context, json.RawMessage) (any, error) {
	list, err := s.store.ListChannels()
	if err != nil {
		return nil, err
	}
	out := make([]PendingInputView, 0)
	for _, ch := range list {
		for _, top := range ch.Topics {
			for _, m := range ch.Members {
				key := channels.SessionKey(ch.ID, top.ID, m.ID)
				for _, p := range s.pendingInputsForKey(key) {
					out = append(out, projectPendingInput(ch.ID, top.ID, m.ID, p))
					if len(out) >= pendingMaxInputs {
						return pendingInputsResponse{Inputs: out}, nil
					}
				}
			}
		}
	}
	return pendingInputsResponse{Inputs: out}, nil
}

func (s *Service) pendingInputsForKey(key string) []acpservice.PendingInput {
	if s.driver == nil {
		if s.agents == nil {
			return nil
		}
		return s.agents.PendingInputs(key)
	}
	return combinedInputService{svc: s}.PendingInputs(key)
}

func projectPendingInput(channelID, topicID, memberID string, p acpservice.PendingInput) PendingInputView {
	view := PendingInputView{
		ChannelID: channelID,
		TopicID:   topicID,
		MemberID:  memberID,
		RequestID: p.RequestID,
	}
	if !p.Expires.IsZero() {
		view.ExpiresAt = p.Expires.UnixMilli()
	}
	if p.Permission != nil {
		view.Kind = "permission"
		view.Title = clipMobileText(strings.TrimSpace(p.Permission.ToolCall.Title), pendingTitleMaxBytes, false)
		if view.Title == "" {
			view.Title = "工具调用"
		}
		view.ToolKind = clipMobileText(strings.TrimSpace(p.Permission.ToolCall.Kind), pendingToolKindBytes, false)
		detail := strings.TrimSpace(string(p.Permission.ToolCall.RawInput))
		if detail == "" || detail == "null" {
			detail = strings.TrimSpace(string(p.Permission.ToolCall.Content))
		}
		if detail != "" && detail != "null" {
			view.Detail = clipMobileText(detail, pendingDetailMaxBytes, false)
		}
		for _, loc := range p.Permission.ToolCall.Locations {
			path := clipMobileText(strings.TrimSpace(loc.Path), pendingFieldMaxBytes, false)
			if path == "" {
				continue
			}
			view.Locations = append(view.Locations, path)
			if len(view.Locations) >= pendingMaxLocations {
				break
			}
		}
		for _, opt := range p.Permission.Options {
			id := clipMobileText(strings.TrimSpace(opt.OptionID), pendingOptionMaxBytes, false)
			if id == "" {
				continue
			}
			view.Options = append(view.Options, PendingOptionView{
				ID:   id,
				Name: clipMobileText(strings.TrimSpace(opt.Name), pendingOptionMaxBytes, false),
				Kind: clipMobileText(strings.TrimSpace(opt.Kind), pendingOptionKindBytes, false),
			})
			if len(view.Options) >= pendingMaxOptions {
				break
			}
		}
		if len(view.Options) == 0 {
			view.Options = []PendingOptionView{
				{ID: "allow_once", Name: "允许一次", Kind: "allow_once"},
				{ID: "reject_once", Name: "拒绝", Kind: "reject_once"},
			}
		}
		return view
	}
	if p.Question != nil {
		view.Kind = "elicit"
		view.Title = clipMobileText(strings.TrimSpace(p.Question.Message), pendingTitleMaxBytes, false)
		if view.Title == "" {
			view.Title = "需要你的回答"
		}
		view.Fields = projectElicitFields(p.Question.RequestedSchema)
	}
	return view
}

type elicitSchemaField struct {
	Type        string             `json:"type"`
	Title       string             `json:"title"`
	Description string             `json:"description"`
	Enum        []string           `json:"enum"`
	Items       *elicitSchemaField `json:"items"`
}

type elicitSchema struct {
	Properties map[string]elicitSchemaField `json:"properties"`
	Required   []string                     `json:"required"`
}

func projectElicitFields(raw json.RawMessage) []PendingFieldView {
	if len(raw) == 0 {
		return nil
	}
	var schema elicitSchema
	if json.Unmarshal(raw, &schema) == nil && len(schema.Properties) > 0 {
		if len(schema.Properties) > pendingMaxFields {
			return nil
		}
		names := make([]string, 0, len(schema.Properties))
		for name := range schema.Properties {
			names = append(names, name)
		}
		sort.Strings(names)
		out := make([]PendingFieldView, 0, len(names))
		for _, name := range names {
			p := schema.Properties[name]
			if p.Type == "array" {
				if p.Items == nil || len(p.Items.Enum) == 0 {
					return nil
				}
				p.Enum = p.Items.Enum
			} else if p.Type != "" && p.Type != "string" && p.Type != "boolean" {
				return nil
			}
			if p.Type == "boolean" {
				p.Enum = []string{"true", "false"}
			}
			fieldType := p.Type
			if fieldType == "" {
				fieldType = "string"
			}
			field := PendingFieldView{
				Name:        clipMobileText(name, pendingFieldNameBytes, false),
				Title:       clipMobileText(strings.TrimSpace(p.Title), pendingFieldTitleBytes, false),
				Description: clipMobileText(strings.TrimSpace(p.Description), pendingFieldMaxBytes, false),
				Type:        fieldType,
				Required:    slices.Contains(schema.Required, name),
				Multi:       p.Type == "array",
			}
			if field.Title == "" {
				field.Title = field.Name
			}
			for _, opt := range p.Enum {
				trimmed := clipMobileText(strings.TrimSpace(opt), pendingOptionMaxBytes, false)
				if trimmed == "" {
					continue
				}
				field.Options = append(field.Options, trimmed)
				if len(field.Options) >= pendingMaxOptions {
					break
				}
			}
			out = append(out, field)
		}
		if len(out) > 0 {
			return out
		}
	}
	// Older requests may carry a relaxed property map whose types are absent.
	var legacy struct {
		Properties map[string]struct {
			Title       string   `json:"title"`
			Description string   `json:"description"`
			Enum        []string `json:"enum"`
		} `json:"properties"`
	}
	if json.Unmarshal(raw, &legacy) != nil || len(legacy.Properties) == 0 || len(legacy.Properties) > pendingMaxFields {
		return nil
	}
	names := make([]string, 0, len(legacy.Properties))
	for name := range legacy.Properties {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]PendingFieldView, 0, len(names))
	for _, name := range names {
		p := legacy.Properties[name]
		field := PendingFieldView{
			Name:        clipMobileText(name, pendingFieldNameBytes, false),
			Title:       clipMobileText(strings.TrimSpace(p.Title), pendingFieldTitleBytes, false),
			Description: clipMobileText(strings.TrimSpace(p.Description), pendingFieldMaxBytes, false),
			Type:        "string",
		}
		if field.Title == "" {
			field.Title = field.Name
		}
		for _, opt := range p.Enum {
			trimmed := clipMobileText(strings.TrimSpace(opt), pendingOptionMaxBytes, false)
			if trimmed == "" {
				continue
			}
			field.Options = append(field.Options, trimmed)
			if len(field.Options) >= pendingMaxOptions {
				break
			}
		}
		out = append(out, field)
	}
	return out
}
