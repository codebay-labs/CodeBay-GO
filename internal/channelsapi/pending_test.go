package channelsapi

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
)

func TestProjectPendingPermission(t *testing.T) {
	expires := time.UnixMilli(1700000000123)
	input := acpservice.PendingInput{
		RequestID: 7,
		Expires:   expires,
		Permission: &acp.PermissionRequest{
			ToolCall: acp.ToolCall{
				Title:    "Run command",
				Kind:     "execute",
				Content:  json.RawMessage(`{"command":"ls"}`),
				RawInput: json.RawMessage(`{"command":"` + strings.Repeat("x", 6000) + `"}`),
				Locations: []acp.ToolLocation{
					{Path: "/tmp/demo/file.go"},
				},
			},
			Options: []acp.PermissionOption{
				{OptionID: "allow_once", Name: "Allow once", Kind: "allow_once"},
				{OptionID: "allow_always", Name: "Always allow", Kind: "allow_always"},
				{OptionID: "reject_once", Name: "Reject", Kind: "reject_once"},
			},
		},
	}
	view := projectPendingInput("g1", "t1", "m1", input)
	if view.Kind != "permission" || view.ChannelID != "g1" || view.TopicID != "t1" || view.MemberID != "m1" {
		t.Fatalf("view = %+v", view)
	}
	if view.RequestID != 7 || view.ExpiresAt != expires.UnixMilli() || view.Title != "Run command" || view.ToolKind != "execute" {
		t.Fatalf("metadata = %+v", view)
	}
	if len(view.Detail) > pendingDetailMaxBytes+4 || !strings.HasPrefix(view.Detail, `{"command"`) {
		t.Fatalf("detail clipped badly: %d", len(view.Detail))
	}
	if len(view.Locations) != 1 || view.Locations[0] != "/tmp/demo/file.go" {
		t.Fatalf("locations = %+v", view.Locations)
	}
	if len(view.Options) != 3 || view.Options[1].ID != "allow_always" || view.Options[1].Kind != "allow_always" {
		t.Fatalf("options = %+v", view.Options)
	}
}

func TestProjectPendingPermissionDefaults(t *testing.T) {
	input := acpservice.PendingInput{
		RequestID:  2,
		Permission: &acp.PermissionRequest{ToolCall: acp.ToolCall{}},
	}
	view := projectPendingInput("g1", "t1", "m1", input)
	if view.Title != "工具调用" {
		t.Fatalf("title = %q", view.Title)
	}
	if len(view.Options) != 2 || view.Options[0].ID != "allow_once" || view.Options[1].ID != "reject_once" {
		t.Fatalf("default options = %+v", view.Options)
	}
}

func TestProjectElicitFieldsSchema(t *testing.T) {
	schema := json.RawMessage(`{
		"properties": {
			"answer": {"type": "string", "title": "Answer", "description": "Tell us"},
			"confirm": {"type": "boolean", "title": "Confirm"},
			"labels": {"type": "array", "title": "Labels", "items": {"type": "string", "enum": ["a", "b"]}}
		},
		"required": ["answer", "labels"]
	}`)
	fields := projectElicitFields(schema)
	if len(fields) != 3 {
		t.Fatalf("fields = %+v", fields)
	}
	if fields[0].Name != "answer" || fields[0].Title != "Answer" || !fields[0].Required || len(fields[0].Options) != 0 {
		t.Fatalf("answer field = %+v", fields[0])
	}
	if fields[1].Name != "confirm" || len(fields[1].Options) != 2 || fields[1].Options[0] != "true" || fields[1].Options[1] != "false" {
		t.Fatalf("confirm field = %+v", fields[1])
	}
	if fields[2].Name != "labels" || !fields[2].Multi || !fields[2].Required || len(fields[2].Options) != 2 || fields[2].Options[0] != "a" {
		t.Fatalf("labels field = %+v", fields[2])
	}

	view := projectPendingInput("g1", "t1", "m1", acpservice.PendingInput{
		RequestID: 9,
		Question: &acp.ElicitationRequest{
			Message:         "Need input",
			RequestedSchema: schema,
		},
	})
	if view.Kind != "elicit" || view.Title != "Need input" || len(view.Fields) != 3 || view.RequestID != 9 {
		t.Fatalf("elicit view = %+v", view)
	}
}

func TestProjectElicitFieldsLegacyAndInvalid(t *testing.T) {
	legacy := json.RawMessage(`{"properties":{"choice":{"title":"Choice","description":"Pick","enum":["one","two"]}}}`)
	fields := projectElicitFields(legacy)
	if len(fields) != 1 || fields[0].Name != "choice" || fields[0].Type != "string" || len(fields[0].Options) != 2 {
		t.Fatalf("legacy fields = %+v", fields)
	}

	for name, raw := range map[string]json.RawMessage{
		"empty":         nil,
		"not json":      json.RawMessage(`{`),
		"no props":      json.RawMessage(`{"properties":{}}`),
		"bad type":      json.RawMessage(`{"properties":{"x":{"type":"number"}}}`),
		"array no enum": json.RawMessage(`{"properties":{"x":{"type":"array","items":{"type":"string"}}}}`),
	} {
		if fields := projectElicitFields(raw); fields != nil {
			t.Fatalf("%s fields = %+v, want nil", name, fields)
		}
	}

	tooMany := map[string]any{"properties": map[string]any{}}
	props := tooMany["properties"].(map[string]any)
	for i := 0; i < pendingMaxFields+1; i++ {
		props[string(rune('a'+i))] = map[string]any{"type": "string"}
	}
	raw, _ := json.Marshal(tooMany)
	if fields := projectElicitFields(raw); fields != nil {
		t.Fatalf("too many fields = %+v", fields)
	}
}
