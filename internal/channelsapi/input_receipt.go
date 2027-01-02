package channelsapi

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/snapshot"
)

func channelInputTool(kind string, raw json.RawMessage) (channels.ToolSummary, bool) {
	var tool channels.ToolSummary
	var id int64
	switch kind {
	case protocol.EventAgentRequest:
		var req acpservice.RequestEvent
		if json.Unmarshal(raw, &req) != nil || req.RequestID <= 0 {
			return tool, false
		}
		id = req.RequestID
		tool.Kind, tool.Name = "channel_permission", req.Request.ToolCall.Title
	case protocol.EventAgentElicit:
		var req acpservice.ElicitEvent
		if json.Unmarshal(raw, &req) != nil || req.RequestID <= 0 {
			return tool, false
		}
		id = req.RequestID
		tool.Kind, tool.Name = "channel_question", req.Request.Message
	case protocol.EventChannelInputClosed:
		var req acpservice.ChannelInputClosedEvent
		if json.Unmarshal(raw, &req) != nil || req.RequestID <= 0 {
			return tool, false
		}
		id = req.RequestID
		tool.Status = "closed"
		switch req.Outcome {
		case "allow_once", "allow_always", "reject_once", "reject_always", "selected", "answered", "decline", "cancel", "cancelled":
			tool.Status = req.Outcome
		}
		if tool.Status == "answered" && snapshot.SafeAuditSummary(req.Selection) {
			tool.Output = clipMobileText(strings.TrimSpace(req.Selection), 1024, false)
		}
		tool.EndedMs = time.Now().UnixMilli()
	default:
		return tool, false
	}
	if kind != protocol.EventChannelInputClosed {
		if !snapshot.SafeAuditSummary(tool.Name) {
			tool.Name = ""
		}
		tool.Name = clipMobileText(strings.TrimSpace(tool.Name), 1024, false)
		if tool.Name == "" {
			tool.Name = tool.Kind
		}
		tool.Status = "pending"
		tool.StartedMs = time.Now().UnixMilli()
	}
	tool.CallID = fmt.Sprintf("channel-input:%d", id)
	return tool, true
}

func (s *Service) inputReceipts(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		ChannelID  string `json:"channel_id"`
		TopicID    string `json:"topic_id"`
		BeforeID   int64  `json:"before_id"`
		BeforeTool int    `json:"before_tool"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if p.BeforeID < 0 || p.BeforeTool < 0 || p.BeforeTool > 0 && p.BeforeID == 0 {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "invalid input receipt cursor")
	}
	return s.store.InputReceipts(ctx, p.ChannelID, p.TopicID, p.BeforeID, p.BeforeTool)
}
