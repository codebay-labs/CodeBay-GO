package channelsapi

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

const (
	mobilePageBudget       = 900 << 10
	mobileMaxTools         = 20
	mobileFinishedTools    = 3
	mobileMaxImages        = 4
	mobileImageBudget      = 420 << 10
	mobileCommandLimit     = 4 << 10
	mobileOutputLimit      = 8 << 10
	mobileDetailLimit      = 2 << 10
	mobilePhaseLimit       = 512
	mobileProgressLimit    = 2048
	mobileReceiptLimit     = 8
	mobileImageMaxSide     = 960
	mobileImageQuality     = 70
	mobileImageFallbackMax = 640
)

// A continuation pins the message and its revision so edits cannot mix chunks.
func mobileTextPart(m channels.Message, offset int, revision string, budgets ...int) (map[string]any, error) {
	if offset < 0 || offset >= len(m.Text) || !utf8.RuneStart(m.Text[offset]) {
		return nil, fmt.Errorf("invalid text offset")
	}
	version := fmt.Sprintf("%x", sha256.Sum256([]byte(m.Text)))
	if offset != 0 && version != revision {
		return nil, fmt.Errorf("message changed")
	}
	// Even escaped control characters occupy at most six JSON bytes per byte.
	limit := 128 << 10
	if len(budgets) > 0 {
		limit = min(limit, budgets[0]/6)
	}
	end := offset + min(limit, len(m.Text)-offset)
	for end < len(m.Text) && !utf8.RuneStart(m.Text[end]) {
		end--
	}
	part := map[string]any{"id": m.ID, "text": m.Text[offset:end]}
	if end < len(m.Text) {
		part["next_part"] = fmt.Sprintf("%d:%d:%s", m.ID, end, version)
	}
	return part, nil
}

func clipMobileText(raw string, limit int, tail bool) string {
	if raw == "" || limit <= 0 {
		return ""
	}
	s := strings.ToValidUTF8(raw, "")
	if len(s) <= limit {
		return s
	}
	if tail {
		start := len(s) - limit
		for start < len(s) && !utf8.RuneStart(s[start]) {
			start++
		}
		return "…" + s[start:]
	}
	end := limit
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end] + "…"
}

func mobileToolName(tool channels.ToolSummary) string {
	return strings.TrimSpace(clipMobileText(tool.Name, 2048, false))
}

func mobileToolRow(tool channels.ToolSummary) (map[string]any, bool) {
	name := mobileToolName(tool)
	if name == "" {
		return nil, false
	}
	row := map[string]any{"name": name}
	if v := strings.TrimSpace(tool.Kind); v != "" {
		row["kind"] = clipMobileText(v, 64, false)
	}
	if v := strings.TrimSpace(tool.Status); v != "" {
		row["status"] = clipMobileText(v, 64, false)
	}
	if v := strings.TrimSpace(tool.Detail); v != "" {
		row["detail"] = clipMobileText(v, mobileDetailLimit, false)
	}
	if v := strings.TrimSpace(tool.Command); v != "" {
		row["command"] = clipMobileText(v, mobileCommandLimit, false)
	}
	if v := strings.TrimSpace(tool.Output); v != "" {
		row["output"] = clipMobileText(v, mobileOutputLimit, true)
	}
	if tool.PhaseIdx > 0 {
		row["phase_idx"] = tool.PhaseIdx
	}
	if v := strings.TrimSpace(tool.Phase); v != "" {
		row["phase"] = clipMobileText(v, mobilePhaseLimit, false)
	}
	if tool.StartedMs > 0 {
		row["started_ms"] = tool.StartedMs
	}
	if tool.EndedMs > 0 {
		row["ended_ms"] = tool.EndedMs
	}
	if tool.SavedTokens > 0 {
		row["saved_tokens"] = tool.SavedTokens
	}
	return row, true
}

// mobileTools returns the newest valid tool rows plus the total valid count so
// streaming messages show real progress while keeping every row bounded.
func mobileTools(tools []channels.ToolSummary, window int) ([]map[string]any, int) {
	if len(tools) == 0 {
		return nil, 0
	}
	total := 0
	for _, tool := range tools {
		if mobileToolName(tool) != "" {
			total++
		}
	}
	if total == 0 {
		return nil, 0
	}
	out := make([]map[string]any, 0, min(total, window))
	for i := len(tools) - 1; i >= 0 && len(out) < window; i-- {
		row, ok := mobileToolRow(tools[i])
		if !ok {
			continue
		}
		out = append(out, row)
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, total
}

// mobileToolPage selects the valid-tool window [start,before); before <= 0
// requests the newest window.
func mobileToolPage(tools []channels.ToolSummary, before, limit int) ([]map[string]any, int, int) {
	if limit <= 0 || limit > mobileMaxTools {
		limit = mobileMaxTools
	}
	valid := make([]channels.ToolSummary, 0, len(tools))
	for _, tool := range tools {
		if mobileToolName(tool) != "" {
			valid = append(valid, tool)
		}
	}
	total := len(valid)
	if total == 0 {
		return []map[string]any{}, 0, 0
	}
	if before <= 0 || before > total {
		before = total
	}
	start := max(0, before-limit)
	out := make([]map[string]any, 0, before-start)
	for _, tool := range valid[start:before] {
		row, ok := mobileToolRow(tool)
		if !ok {
			continue
		}
		out = append(out, row)
	}
	return out, total, start
}

type mobileImage struct {
	MimeType string `json:"mime_type"`
	Data     string `json:"data"`
}

var (
	mobileImageMu    sync.Mutex
	mobileImageCache = map[string]mobileImage{}
	mobileImageOrder []string
)

func cacheMobileImage(key string, value mobileImage) {
	mobileImageMu.Lock()
	defer mobileImageMu.Unlock()
	if _, ok := mobileImageCache[key]; !ok {
		mobileImageOrder = append(mobileImageOrder, key)
	}
	mobileImageCache[key] = value
	for len(mobileImageOrder) > 64 {
		oldest := mobileImageOrder[0]
		mobileImageOrder = mobileImageOrder[1:]
		delete(mobileImageCache, oldest)
	}
}

func lookupMobileImage(key string) (mobileImage, bool) {
	mobileImageMu.Lock()
	defer mobileImageMu.Unlock()
	value, ok := mobileImageCache[key]
	return value, ok
}

func encodeMobileImage(data []byte, mime string, maxSide, quality int) (mobileImage, bool) {
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return mobileImage{}, false
	}
	bounds := src.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	if w <= 0 || h <= 0 {
		return mobileImage{}, false
	}
	scale := 1.0
	if side := max(w, h); side > maxSide {
		scale = float64(maxSide) / float64(side)
	}
	dw, dh := max(1, int(float64(w)*scale)), max(1, int(float64(h)*scale))
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	draw.Draw(dst, dst.Bounds(), &image.Uniform{C: color.White}, image.Point{}, draw.Src)
	for y := 0; y < dh; y++ {
		sy := bounds.Min.Y + int(float64(y)/scale)
		if sy >= bounds.Max.Y {
			sy = bounds.Max.Y - 1
		}
		for x := 0; x < dw; x++ {
			sx := bounds.Min.X + int(float64(x)/scale)
			if sx >= bounds.Max.X {
				sx = bounds.Max.X - 1
			}
			dst.Set(x, y, color.NRGBAModel.Convert(src.At(sx, sy)).(color.NRGBA))
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: quality}); err != nil {
		return mobileImage{}, false
	}
	return mobileImage{MimeType: "image/jpeg", Data: base64.StdEncoding.EncodeToString(buf.Bytes())}, true
}

func mobileImageRecord(img acp.Image, maxSide, quality int) (mobileImage, bool) {
	mime := strings.ToLower(strings.TrimSpace(img.MimeType))
	switch mime {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
	default:
		return mobileImage{}, false
	}
	data, err := base64.StdEncoding.DecodeString(img.Data)
	if err != nil || len(data) == 0 || len(data) > 8<<20 {
		return mobileImage{}, false
	}
	key := fmt.Sprintf("%s:%d:%d:%x", mime, maxSide, quality, sha256.Sum256(data))
	if cached, ok := lookupMobileImage(key); ok {
		return cached, true
	}
	var result mobileImage
	if mime == "image/gif" {
		if len(data) > 160<<10 {
			return mobileImage{}, false
		}
		result = mobileImage{MimeType: mime, Data: base64.StdEncoding.EncodeToString(data)}
	} else if cfg, _, err := image.DecodeConfig(bytes.NewReader(data)); err == nil &&
		max(cfg.Width, cfg.Height) <= maxSide && len(data) <= 160<<10 {
		result = mobileImage{MimeType: mime, Data: base64.StdEncoding.EncodeToString(data)}
	} else if encoded, ok := encodeMobileImage(data, mime, maxSide, quality); ok {
		result = encoded
	} else if len(data) <= 160<<10 {
		result = mobileImage{MimeType: mime, Data: base64.StdEncoding.EncodeToString(data)}
	} else {
		return mobileImage{}, false
	}
	cacheMobileImage(key, result)
	return result, true
}

func mobileImages(images []acp.Image) []map[string]any {
	if len(images) == 0 {
		return nil
	}
	out := make([]map[string]any, 0, min(len(images), mobileMaxImages))
	total := 0
	for _, img := range images {
		if len(out) >= mobileMaxImages {
			break
		}
		rec, ok := mobileImageRecord(img, mobileImageMaxSide, mobileImageQuality)
		if !ok {
			continue
		}
		if total+len(rec.Data) > mobileImageBudget {
			if len(out) > 0 {
				continue
			}
			rec, ok = mobileImageRecord(img, mobileImageFallbackMax, 55)
			if !ok || len(rec.Data) > mobileImageBudget {
				continue
			}
		}
		total += len(rec.Data)
		out = append(out, map[string]any{"mime_type": rec.MimeType, "data": rec.Data})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func mobileContext(ctx *acp.TurnContext) map[string]any {
	if ctx == nil || ctx.Size == 0 {
		return nil
	}
	out := map[string]any{"used": ctx.Used, "size": ctx.Size}
	if ctx.Managed {
		out["managed"] = true
	}
	if ctx.ProxyInput > 0 {
		out["proxy_input"] = ctx.ProxyInput
	}
	if ctx.ProxyOutput > 0 {
		out["proxy_output"] = ctx.ProxyOutput
	}
	switch ctx.BuiltinHealth {
	case "ok", "observe", "budget", "storage", "tools", "missing":
		out["builtin_health"] = ctx.BuiltinHealth
		out["folded_items"] = ctx.FoldedItems
		out["saved_tokens"] = ctx.SavedTokens
		out["storage_bytes"] = ctx.StorageBytes
	}
	switch ctx.BuiltinReason {
	case "unknown_window", "unsupported_request", "unparsable_request", "recovery_tools_unavailable", "reserve_exceeds_window", "storage_unavailable", "over_budget", "plan_conflict", "no_main_request", "unknown":
		out["builtin_reason"] = ctx.BuiltinReason
	}
	switch ctx.ProxyUsage {
	case "measured", "no_main_request", "missing_sample", "store_unavailable", "unknown":
		out["proxy_usage"] = ctx.ProxyUsage
	}
	if ctx.Compact != "" {
		out["compact"] = ctx.Compact
	}
	if ctx.AfterUsed > 0 {
		out["after_used"] = ctx.AfterUsed
	}
	if ctx.AfterSize > 0 {
		out["after_size"] = ctx.AfterSize
	}
	return out
}

func mobileMentions(handles []string) []string {
	if len(handles) == 0 {
		return nil
	}
	out := make([]string, 0, min(len(handles), 32))
	for _, handle := range handles {
		handle = strings.TrimSpace(handle)
		if handle == "" || len(handle) > 200 || !utf8.ValidString(handle) {
			continue
		}
		out = append(out, handle)
		if len(out) == 32 {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func mobileMessageFields(m channels.Message) map[string]any {
	fields := map[string]any{
		"id": m.ID, "sender_type": m.SenderType, "sender_id": m.SenderID,
		"sender_name": m.SenderName, "sender_handle": m.SenderHandle, "sender_remote": m.SenderRemote,
		"text": m.Text, "status": m.Status, "created_at": m.CreatedAt,
	}
	if m.Source != "" {
		fields["source"] = m.Source
	}
	if m.Status == channels.MessageStreaming && strings.TrimSpace(m.Text) == "" {
		if progress := channels.LatestTurnNarration(m.Tools); progress != "" {
			fields["progress_text"] = clipMobileText(progress, mobileProgressLimit, false)
		}
	}
	// Preserve actual input receipts and issue counts independently of the
	// recent ordinary tool window. Older receipts stay available by paging.
	var receipts []map[string]any
	receiptCount, issueCount := 0, 0
	for i := len(m.Tools) - 1; i >= 0; i-- {
		tool := m.Tools[i]
		if channels.IsChannelInputTool(tool) {
			receiptCount++
			if len(receipts) < mobileReceiptLimit {
				if row, ok := mobileToolRow(tool); ok {
					receipts = append(receipts, row)
				}
			}
		} else if status := strings.ToLower(strings.TrimSpace(tool.Status)); status == "failed" || status == "error" {
			issueCount++
		}
	}
	if receiptCount > 0 {
		for i, j := 0, len(receipts)-1; i < j; i, j = i+1, j-1 {
			receipts[i], receipts[j] = receipts[j], receipts[i]
		}
		fields["input_receipt_count"] = receiptCount
		if len(receipts) > 0 {
			fields["input_receipts"] = receipts
		}
	}
	if issueCount > 0 {
		fields["tool_issue_count"] = issueCount
	}
	// A completed turn only needs a small recent tool window on the
	// timeline. The full audited history remains available through tools paging.
	window := mobileMaxTools
	if m.Status == channels.MessageDone {
		window = mobileFinishedTools
	}
	if tools, total := mobileTools(m.Tools, window); total > 0 {
		fields["tools"] = tools
		fields["tool_count"] = total
	}
	if images := mobileImages(m.Images); len(images) > 0 {
		fields["images"] = images
	}
	if mentions := mobileMentions(m.Mentions); len(mentions) > 0 {
		fields["mentions"] = mentions
	}
	if m.TriggerID > 0 {
		fields["trigger_id"] = m.TriggerID
	}
	if m.DurationMs > 0 {
		fields["duration_ms"] = m.DurationMs
	}
	if m.Hop > 0 {
		fields["hop"] = m.Hop
	}
	if m.Source == "channel_mcp" && m.Status == channels.MessageDone && len(m.Tools) == 0 && len(m.Images) == 0 {
		if v := strings.TrimSpace(m.WorkAction); v != "" {
			fields["work_action"] = v
		}
		if v := strings.TrimSpace(m.DispatchMode); v != "" {
			fields["dispatch_mode"] = v
		}
	}
	if ctx := mobileContext(m.Context); len(ctx) > 0 {
		fields["context"] = ctx
	}
	return fields
}

// Project before IPC encoding. The normal timeline includes full tool logs,
// images and work history, which can exceed the frame limit in one turn.
func mobilePage(msgs []channels.Message, older bool) (map[string]any, error) {
	return projectPage(msgs, older, false, false, true, 0)
}

func pageBudget(compact bool, maxBytes int) int {
	budget := desktopPageBudget
	if compact {
		budget = mobilePageBudget
	}
	if maxBytes > 0 {
		budget = min(budget, maxBytes-1024)
	}
	return budget
}

func projectPage(msgs []channels.Message, older, newer, forward, compact bool, maxBytes int) (map[string]any, error) {
	budget := pageBudget(compact, maxBytes)
	if budget < 4096 {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "max_bytes too small")
	}
	if !compact {
		kept, trimmed := boundDesktopMessages(msgs, forward, budget)
		out := map[string]any{"messages": kept, "older": older || trimmed && !forward, "newer": newer || trimmed && forward}
		if (forward && newer || !forward && older || trimmed) && len(kept) > 0 {
			if forward {
				out["next_cursor"] = kept[len(kept)-1].ID + 1
			} else {
				out["next_cursor"] = kept[0].ID - 1
			}
		}
		return out, nil
	}
	rows := make([]json.RawMessage, 0, len(msgs))
	var nextPart string
	var split bool
	size := 0
	for k := range msgs {
		i := len(msgs) - 1 - k
		if forward {
			i = k
		}
		m := msgs[i]
		fields := mobileMessageFields(m)
		row, err := json.Marshal(fields)
		if err != nil {
			return nil, err
		}
		// Leave room for the HTTP envelope and keep the newest contiguous suffix.
		if size+len(row) > budget {
			if len(rows) > 0 {
				split = true
				break
			}
			// Drop optional previews before splitting text. Text-free image rows
			// must still be usable with a small requested budget.
			for _, key := range []string{"images", "context", "tools", "mentions", "progress_text", "input_receipts"} {
				if len(row) <= budget {
					break
				}
				delete(fields, key)
				row, err = json.Marshal(fields)
				if err != nil {
					return nil, err
				}
			}
			if len(row) <= budget {
				rows = append(rows, row)
				split = len(msgs) > 1
				break
			}
			if m.Text == "" {
				return nil, protocol.Errorf(protocol.CodePayloadTooLarge, "message metadata exceeds budget")
			}
			part, err := mobileTextPart(m, 0, "", budget/2)
			if err != nil {
				return nil, err
			}
			fields["text"] = part["text"]
			nextPart, _ = part["next_part"].(string)
			row, err = json.Marshal(fields)
			if err != nil || len(row) > budget {
				return nil, fmt.Errorf("oversized message metadata")
			}
			rows = append(rows, row)
			split = len(msgs) > 1
			break
		}
		size += len(row) + 1
		rows = append(rows, row)
	}
	for i, j := 0, len(rows)-1; !forward && i < j; i, j = i+1, j-1 {
		rows[i], rows[j] = rows[j], rows[i]
	}
	out := map[string]any{"messages": rows, "older": older || split && !forward, "newer": newer || split && forward, "split": split, "next_part": nextPart}
	if (forward && newer || !forward && older || split) && len(rows) > 0 {
		if forward {
			out["next_cursor"] = msgs[len(rows)-1].ID + 1
		} else {
			out["next_cursor"] = msgs[len(msgs)-len(rows)].ID - 1
		}
	}
	return out, nil
}

// Keep local avatars out of the generic member JSON used in agent prompts.
func mobileChannels(list []channels.Channel) []map[string]any {
	out := make([]map[string]any, 0, len(list))
	for _, ch := range list {
		members := make([]map[string]any, 0, len(ch.Members))
		for _, m := range ch.Members {
			profile := m.ProfileID
			if profile == "" && ch.IsDM() {
				profile = ch.DMProfileID
			}
			members = append(members, map[string]any{
				"profile_id": profile,
				"id":         m.ID, "avatar": m.Avatar, "handle": m.Handle, "display_name": m.DisplayName,
				"remote": m.Remote, "agent_kind": m.AgentKind, "model": m.Model, "enabled": m.Enabled,
			})
		}
		topics := make([]map[string]any, 0, len(ch.Topics))
		main, _ := ch.MainTopic()
		for _, t := range ch.Topics {
			status := t.Status
			if status == "" {
				status = channels.TopicOpen
			}
			row := map[string]any{
				"id": t.ID, "title": t.Title, "is_main": t.ID == main.ID, "parent_msg_id": t.ParentMsgID,
				"kind": string(channels.NormalizeTopicKind(t.Kind)), "status": string(status),
				"done_means": t.DoneMeans, "verify": map[string]any{"state": t.Verify.State},
				"created_at": t.CreatedAt.UnixMilli(),
			}
			if !t.UpdatedAt.IsZero() {
				row["updated_at"] = t.UpdatedAt.UnixMilli()
			}
			topics = append(topics, row)
		}
		out = append(out, map[string]any{
			"id": ch.ID, "name": ch.Name, "avatar": ch.Avatar, "kind": ch.Kind,
			"pinned": ch.Pinned, "members": members, "topics": topics,
			"hidden_in_all": ch.HiddenInAll,
			"created_at":    ch.CreatedAt.UnixMilli(),
			"updated_at":    ch.UpdatedAt.UnixMilli(),
		})
	}
	return out
}
