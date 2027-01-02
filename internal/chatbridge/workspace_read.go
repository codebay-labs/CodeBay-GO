package chatbridge

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

const (
	maxSearchQueryBytes       = 256
	maxSearchTopics           = 20
	maxSearchHits             = 40
	maxSearchSnippetBytes     = 320
	maxContextSideLimit       = 25
	maxContextBudgetBytes     = 900 << 10
	maxContextPartSteps       = 4
	maxArtifactsList          = 100
	maxArtifactUploadBytes    = 700 << 10
	maxArtifactImageBytes     = 650 << 10
	maxArtifactTextChunkLines = 200
	maxArtifactTextChunkBytes = 128 << 10
	maxArtifactNameBytes      = 200
	maxSnapshotsList          = 100
	maxSnapshotDiffBytes      = 700 << 10
)

var (
	errWorkspaceForbidden = errors.New("shared files are disabled")
	errTopicResolved      = errors.New("topic is resolved")
	errUploadTooLarge     = errors.New("file exceeds 700KB limit")
)

// SearchHit is one bounded message match from channels.workspace.search.
type SearchHit struct {
	TopicID    string `json:"topic_id"`
	TopicTitle string `json:"topic_title"`
	MessageID  int64  `json:"message_id"`
	Sender     string `json:"sender"`
	Snippet    string `json:"snippet"`
}

// WorkspaceSearchResponse wraps search matches across a topic or group.
type WorkspaceSearchResponse struct {
	Query    string      `json:"query"`
	TopicID  string      `json:"topic_id,omitempty"`
	Disabled bool        `json:"disabled,omitempty"`
	Hits     []SearchHit `json:"hits"`
}

// MessageContextResponse returns messages centered around a searched target ID.
type MessageContextResponse struct {
	TargetID    int64     `json:"target_id"`
	TargetFound bool      `json:"target_found"`
	Messages    []Message `json:"messages"`
	HasMore     bool      `json:"has_more"`
	HasNewer    bool      `json:"has_newer"`
}

// WorkspaceStats summarizes compact topic collaboration metrics.
type WorkspaceStats struct {
	Goal         string `json:"goal,omitempty"`
	Mode         string `json:"mode,omitempty"`
	Running      int    `json:"running"`
	Tools        int    `json:"tools"`
	Tokens       uint64 `json:"tokens"`
	Millis       int64  `json:"millis"`
	PendingNotes int    `json:"pending_notes"`
}

// ArtifactItem is the snake_case mobile view of one channels.Artifact row.
type ArtifactItem struct {
	SourceOnly  bool   `json:"source_only"`
	SourceNode  int    `json:"source_node"`
	ID          int64  `json:"id"`
	MessageID   int64  `json:"message_id"`
	Version     int    `json:"version"`
	Size        int    `json:"size"`
	Author      string `json:"author"`
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Digest      string `json:"digest,omitempty"`
	Mime        string `json:"mime"`
	Description string `json:"description,omitempty"`
}

// WorkspaceArtifactsResponse returns topic stats, upload eligibility, and artifacts.
type WorkspaceArtifactsResponse struct {
	Stats              WorkspaceStats `json:"stats"`
	SharedFilesEnabled bool           `json:"shared_files_enabled"`
	TopicResolved      bool           `json:"topic_resolved"`
	MaxUploadBytes     int            `json:"max_upload_bytes"`
	Artifacts          []ArtifactItem `json:"artifacts"`
}

// SnapshotItem is the mobile summary of one recorded turn workspace checkpoint.
type SnapshotItem struct {
	MessageID    int64  `json:"message_id"`
	MemberID     string `json:"member_id,omitempty"`
	MemberName   string `json:"member_name,omitempty"`
	MemberHandle string `json:"member_handle,omitempty"`
	Remote       string `json:"remote,omitempty"`
	WorkDir      string `json:"work_dir,omitempty"`
	HasAfter     bool   `json:"has_after"`
	BeforeShort  string `json:"before_short,omitempty"`
	AfterShort   string `json:"after_short,omitempty"`
	CreatedAt    int64  `json:"created_at,omitempty"`
}

// SnapshotListResponse lists turn snapshots for one topic.
type SnapshotListResponse struct {
	Snapshots []SnapshotItem `json:"snapshots"`
}

// SnapshotDiffResponse returns a bounded, read-only unified diff and stats.
type SnapshotDiffResponse struct {
	MessageID    int64  `json:"message_id"`
	ToCurrent    bool   `json:"to_current"`
	Patch        string `json:"patch"`
	Truncated    bool   `json:"truncated,omitempty"`
	TotalBytes   int    `json:"total_bytes"`
	FilesChanged int    `json:"files_changed"`
	Additions    int    `json:"additions"`
	Deletions    int    `json:"deletions"`
}

type artifactUploadRequest struct {
	GroupID string `json:"group_id"`
	TopicID string `json:"topic_id"`
	Name    string `json:"name"`
	Data    string `json:"data"`
}

type wireArtifact struct {
	SourceOnly  bool   `json:"SourceOnly"`
	SourceNode  int    `json:"SourceNode"`
	ID          int64  `json:"ID"`
	Message     int64  `json:"Message"`
	Version     int    `json:"Version"`
	Size        int    `json:"Size"`
	Author      string `json:"Author"`
	Name        string `json:"Name"`
	Kind        string `json:"Kind"`
	Digest      string `json:"Digest"`
	Mime        string `json:"Mime"`
	Description string `json:"Description"`
}

type wireWorkspaceGet struct {
	Workspace struct {
		Goal    string `json:"Goal"`
		Mode    string `json:"Mode"`
		Running int    `json:"Running"`
		Tools   int    `json:"Tools"`
		Tokens  uint64 `json:"Tokens"`
		Millis  int64  `json:"Millis"`
		Notes   []struct {
			Kind string `json:"Kind"`
		} `json:"Notes"`
	} `json:"workspace"`
}

type workspaceReadBackend interface {
	searchWorkspace(ctx context.Context, groupID, topicID, query string) (WorkspaceSearchResponse, error)
	messageContext(ctx context.Context, groupID, topicID string, messageID int64) (MessageContextResponse, error)
	workspaceArtifacts(ctx context.Context, groupID, topicID string) (WorkspaceArtifactsResponse, error)
	readArtifactPreview(ctx context.Context, groupID, topicID string, artifactID int64, version, offset int) (FilePreview, error)
	publishArtifactFile(ctx context.Context, groupID, topicID, name string, data []byte) error
	listSnapshots(ctx context.Context, groupID, topicID string) (SnapshotListResponse, error)
	snapshotDiff(ctx context.Context, groupID, topicID string, messageID int64, toCurrent bool) (SnapshotDiffResponse, error)
}

func (s *Server) workspaceReadBackend(w http.ResponseWriter) (workspaceReadBackend, bool) {
	b, ok := s.backend.(workspaceReadBackend)
	if !ok {
		writeBackendError(w, ErrUnavailable)
		return nil, false
	}
	return b, true
}

func writeWorkspaceReadError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errWorkspaceForbidden):
		writeError(w, http.StatusForbidden, "shared files are disabled")
	case errors.Is(err, errTopicResolved):
		writeError(w, http.StatusBadRequest, "topic is resolved")
	case errors.Is(err, errUploadTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, "file exceeds 700KB limit")
	default:
		writeBackendError(w, err)
	}
}

func validArtifactFilename(raw string) (string, bool) {
	name := strings.TrimSpace(raw)
	if name == "" || len(name) > maxArtifactNameBytes || !utf8.ValidString(name) {
		return "", false
	}
	if strings.HasPrefix(name, ".") || strings.ContainsAny(name, `/\`) {
		return "", false
	}
	if strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return "", false
	}
	if filepath.Base(name) != name {
		return "", false
	}
	return name, true
}

func memberSenderCandidates(members []channels.Member) []string {
	seen := make(map[string]bool, len(members)*2)
	out := make([]string, 0, len(members)*2)
	add := func(s string) {
		v := strings.TrimSpace(s)
		if v == "" || seen[v] {
			return
		}
		seen[v] = true
		out = append(out, v)
	}
	for _, m := range members {
		add(m.DisplayName)
		add(m.Handle)
	}
	sort.Slice(out, func(i, j int) bool {
		return len(out[i]) > len(out[j])
	})
	return out
}

func parseSearchEntry(entry string, candidates []string) (int64, string, string, bool) {
	if !strings.HasPrefix(entry, "#") {
		return 0, "", "", false
	}
	rest := entry[1:]
	space := strings.IndexByte(rest, ' ')
	if space <= 0 {
		return 0, "", "", false
	}
	id, err := strconv.ParseInt(rest[:space], 10, 64)
	if err != nil || id <= 0 {
		return 0, "", "", false
	}
	afterID := rest[space+1:]
	sender := ""
	snippet := ""
	for _, cand := range candidates {
		if afterID == cand {
			sender = cand
			snippet = ""
			break
		}
		if strings.HasPrefix(afterID, cand+" ") {
			sender = cand
			snippet = afterID[len(cand)+1:]
			break
		}
	}
	if sender == "" {
		if idx := strings.IndexByte(afterID, ' '); idx >= 0 {
			sender = afterID[:idx]
			snippet = afterID[idx+1:]
		} else {
			sender = afterID
			snippet = ""
		}
	}
	collapsed := strings.Join(strings.Fields(snippet), " ")
	return id, strings.TrimSpace(sender), clipChatText(collapsed, maxSearchSnippetBytes, false), true
}

func parseSearchOutput(raw, query string, topicID, topicTitle string, candidates []string) []SearchHit {
	text := strings.TrimSpace(raw)
	if text == "" {
		return nil
	}
	var entries []string
	if strings.HasPrefix(strings.TrimSpace(query), "#") {
		entries = []string{text}
	} else {
		for _, line := range strings.Split(raw, "\n") {
			trimmed := strings.TrimSpace(line)
			if trimmed != "" {
				entries = append(entries, trimmed)
			}
		}
	}
	out := make([]SearchHit, 0, len(entries))
	for _, entry := range entries {
		id, sender, snippet, ok := parseSearchEntry(entry, candidates)
		if !ok {
			continue
		}
		out = append(out, SearchHit{
			TopicID:    topicID,
			TopicTitle: topicTitle,
			MessageID:  id,
			Sender:     sender,
			Snippet:    snippet,
		})
	}
	return out
}

func (b *IPCBackend) searchWorkspace(ctx context.Context, groupID, topicID, query string) (WorkspaceSearchResponse, error) {
	ch, err := b.rawChannel(ctx, groupID)
	if err != nil {
		return WorkspaceSearchResponse{}, err
	}
	if ch.Collaboration.DisableSharedChat {
		return WorkspaceSearchResponse{
			Query:    query,
			TopicID:  topicID,
			Disabled: true,
			Hits:     []SearchHit{},
		}, nil
	}
	var targets []channels.Topic
	if topicID != "" {
		top, ok := ch.TopicByID(topicID)
		if !ok {
			return WorkspaceSearchResponse{}, ErrNotFound
		}
		targets = []channels.Topic{top}
	} else {
		targets = append([]channels.Topic(nil), ch.Topics...)
		sort.Slice(targets, func(i, j int) bool {
			return targets[i].UpdatedAt.After(targets[j].UpdatedAt)
		})
		if len(targets) > maxSearchTopics {
			targets = targets[:maxSearchTopics]
		}
	}
	candidates := memberSenderCandidates(ch.Members)
	hits := []SearchHit{}
	for _, top := range targets {
		var res struct {
			Text string `json:"text"`
		}
		if err := b.call(ctx, protocol.MethodChannelsSearch, map[string]string{
			"topic_id": top.ID,
			"query":    query,
		}, &res); err != nil {
			return WorkspaceSearchResponse{}, err
		}
		hits = append(hits, parseSearchOutput(res.Text, query, top.ID, top.Title, candidates)...)
	}
	sort.Slice(hits, func(i, j int) bool {
		return hits[i].MessageID > hits[j].MessageID
	})
	if len(hits) > maxSearchHits {
		hits = hits[:maxSearchHits]
	}
	return WorkspaceSearchResponse{
		Query:   query,
		TopicID: topicID,
		Hits:    hits,
	}, nil
}

func (b *IPCBackend) expandContextParts(ctx context.Context, topicID string, page wireMessagePage) ([]Message, error) {
	out := make([]Message, 0, len(page.Messages))
	for _, wm := range page.Messages {
		sanitized := sanitizeMessage(wm)
		msg := Message{
			SenderID:          sanitized.SenderID,
			ID:                sanitized.ID,
			Sender:            sanitized.Sender,
			SenderRemote:      sanitized.SenderRemote,
			Kind:              sanitized.Kind,
			Text:              sanitized.Text,
			ProgressText:      sanitized.ProgressText,
			Status:            sanitized.Status,
			CreatedAt:         sanitized.CreatedAt,
			ToolNames:         sanitized.ToolNames,
			Tools:             sanitized.Tools,
			ToolCount:         sanitized.ToolCount,
			InputReceipts:     sanitized.InputReceipts,
			InputReceiptCount: sanitized.InputReceiptCount,
			ToolIssueCount:    sanitized.ToolIssueCount,
			Images:            sanitized.Images,
			Mentions:          sanitized.Mentions,
			TriggerID:         sanitized.TriggerID,
			DurationMs:        sanitized.DurationMs,
			WorkAction:        sanitized.WorkAction,
			DispatchMode:      sanitized.DispatchMode,
			Hop:               sanitized.Hop,
			Context:           sanitized.Context,
		}
		out = append(out, msg)
	}
	if page.NextPart != "" && len(out) == 1 {
		next := page.NextPart
		var sb strings.Builder
		sb.WriteString(out[0].Text)
		for step := 0; step < maxContextPartSteps && next != ""; step++ {
			part, err := b.messagePart(ctx, topicID, next)
			if err != nil {
				break
			}
			if part.ID != out[0].ID || part.Text == "" {
				break
			}
			sb.WriteString(part.Text)
			next = part.NextPart
		}
		out[0].Text = sb.String()
	}
	return out, nil
}

func absInt64Diff(a, b int64) uint64 {
	if a >= b {
		return uint64(a - b)
	}
	return uint64(b - a)
}

func (b *IPCBackend) messageContext(ctx context.Context, groupID, topicID string, messageID int64) (MessageContextResponse, error) {
	ch, err := b.rawChannel(ctx, groupID)
	if err != nil {
		return MessageContextResponse{}, err
	}
	if _, ok := ch.TopicByID(topicID); !ok {
		return MessageContextResponse{}, ErrNotFound
	}
	var bwd wireMessagePage
	if err := b.call(ctx, protocol.MethodChannelsMessagesPage, map[string]any{
		"topic_id": topicID,
		"anchor":   messageID,
		"mobile":   true,
		"forward":  false,
		"limit":    maxContextSideLimit,
	}, &bwd); err != nil {
		return MessageContextResponse{}, err
	}
	bwdMsgs, err := b.expandContextParts(ctx, topicID, bwd)
	if err != nil {
		return MessageContextResponse{}, err
	}

	var fwd wireMessagePage
	var fwdMsgs []Message
	hasNewer := false
	if messageID < 1<<62 {
		if err := b.call(ctx, protocol.MethodChannelsMessagesPage, map[string]any{
			"topic_id": topicID,
			"anchor":   messageID + 1,
			"mobile":   true,
			"forward":  true,
			"limit":    maxContextSideLimit + 1,
		}, &fwd); err != nil {
			return MessageContextResponse{}, err
		}
		fwdMsgs, err = b.expandContextParts(ctx, topicID, fwd)
		if err != nil {
			return MessageContextResponse{}, err
		}
		if len(fwdMsgs) > maxContextSideLimit {
			hasNewer = true
			fwdMsgs = fwdMsgs[:maxContextSideLimit]
		} else if fwd.Split {
			hasNewer = true
		}
	}

	mergedMap := make(map[int64]Message, len(bwdMsgs)+len(fwdMsgs))
	for _, m := range bwdMsgs {
		mergedMap[m.ID] = m
	}
	for _, m := range fwdMsgs {
		mergedMap[m.ID] = m
	}
	merged := make([]Message, 0, len(mergedMap))
	targetFound := false
	for _, m := range mergedMap {
		if m.ID == messageID {
			targetFound = true
		}
		merged = append(merged, m)
	}
	sort.Slice(merged, func(i, j int) bool {
		return merged[i].ID < merged[j].ID
	})

	resp := MessageContextResponse{
		TargetID:    messageID,
		TargetFound: targetFound,
		Messages:    merged,
		HasMore:     bwd.Older,
		HasNewer:    hasNewer,
	}
	for len(resp.Messages) > 1 {
		encoded, err := encodeJSONBytes(resp)
		if err != nil {
			return MessageContextResponse{}, ErrUpstream
		}
		if len(encoded) <= maxContextBudgetBytes {
			break
		}
		firstDist := absInt64Diff(resp.Messages[0].ID, messageID)
		lastDist := absInt64Diff(resp.Messages[len(resp.Messages)-1].ID, messageID)
		if resp.Messages[0].ID == messageID || (resp.Messages[len(resp.Messages)-1].ID != messageID && lastDist >= firstDist) {
			resp.Messages = resp.Messages[:len(resp.Messages)-1]
			resp.HasNewer = true
		} else {
			resp.Messages = resp.Messages[1:]
			resp.HasMore = true
		}
	}
	return resp, nil
}

func (b *IPCBackend) workspaceArtifacts(ctx context.Context, groupID, topicID string) (WorkspaceArtifactsResponse, error) {
	ch, err := b.rawChannel(ctx, groupID)
	if err != nil {
		return WorkspaceArtifactsResponse{}, err
	}
	top, ok := ch.TopicByID(topicID)
	if !ok {
		return WorkspaceArtifactsResponse{}, ErrNotFound
	}
	var wg wireWorkspaceGet
	_ = b.call(ctx, protocol.MethodChannelsWorkspaceGet, map[string]string{"topic_id": topicID}, &wg)
	pendingNotes := 0
	for _, n := range wg.Workspace.Notes {
		if n.Kind == "待决" || n.Kind == "阻塞" {
			pendingNotes++
		}
	}
	var rawArtifacts []wireArtifact
	if err := b.call(ctx, protocol.MethodChannelsArtifacts, map[string]any{
		"topic_id": topicID,
		"patches":  false,
	}, &rawArtifacts); err != nil {
		return WorkspaceArtifactsResponse{}, err
	}
	items := make([]ArtifactItem, 0, min(len(rawArtifacts), maxArtifactsList))
	for _, a := range rawArtifacts {
		if len(items) >= maxArtifactsList {
			break
		}
		items = append(items, ArtifactItem{
			SourceOnly: a.SourceOnly, SourceNode: a.SourceNode,
			ID:          a.ID,
			MessageID:   a.Message,
			Version:     a.Version,
			Size:        a.Size,
			Author:      a.Author,
			Name:        a.Name,
			Kind:        a.Kind,
			Digest:      a.Digest,
			Mime:        a.Mime,
			Description: clipChatText(a.Description, maxSearchSnippetBytes, false),
		})
	}
	return WorkspaceArtifactsResponse{
		Stats: WorkspaceStats{
			Goal:         clipChatText(strings.TrimSpace(wg.Workspace.Goal), maxSearchSnippetBytes, false),
			Mode:         wg.Workspace.Mode,
			Running:      wg.Workspace.Running,
			Tools:        wg.Workspace.Tools,
			Tokens:       wg.Workspace.Tokens,
			Millis:       wg.Workspace.Millis,
			PendingNotes: pendingNotes,
		},
		SharedFilesEnabled: ch.Collaboration.SharedFilesEnabled(),
		TopicResolved:      top.Status == channels.TopicResolved,
		MaxUploadBytes:     maxArtifactUploadBytes,
		Artifacts:          items,
	}, nil
}

func isPreviewImageMime(mime string) bool {
	base := strings.ToLower(strings.TrimSpace(strings.Split(mime, ";")[0]))
	switch base {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
		return true
	default:
		return false
	}
}

func buildArtifactPreview(art wireArtifact, data []byte, offset int) FilePreview {
	mimeBase := strings.ToLower(strings.TrimSpace(strings.Split(art.Mime, ";")[0]))
	if mimeBase == "" {
		mimeBase = "application/octet-stream"
	}
	sizeBytes := int64(len(data))
	if int64(art.Size) > sizeBytes {
		sizeBytes = int64(art.Size)
	}
	base := FilePreview{
		Path:     art.Name,
		Name:     art.Name,
		MimeType: mimeBase,
		Bytes:    sizeBytes,
	}
	if isPreviewImageMime(mimeBase) {
		if len(data) <= maxArtifactImageBytes {
			base.Kind = "image"
			base.Data = base64.StdEncoding.EncodeToString(data)
			return base
		}
		base.Kind = "binary"
		base.Truncated = true
		return base
	}
	if utf8.Valid(data) && !bytes.ContainsRune(data, 0) {
		base.Kind = "text"
		normalized := strings.ReplaceAll(string(data), "\r\n", "\n")
		lines := strings.Split(normalized, "\n")
		total := len(lines)
		start := offset
		if start < 1 {
			start = 1
		}
		if start > total {
			base.StartLine = total
			base.EndLine = total
			base.TotalLines = total
			return base
		}
		var sb strings.Builder
		end := start - 1
		for idx := start - 1; idx < total; idx++ {
			line := lines[idx]
			if idx > start-1 && (idx-start+1 >= maxArtifactTextChunkLines || sb.Len()+len(line)+1 > maxArtifactTextChunkBytes) {
				break
			}
			if sb.Len() > 0 {
				sb.WriteByte('\n')
			}
			if len(line) > maxArtifactTextChunkBytes {
				sb.WriteString(clipChatText(line, maxArtifactTextChunkBytes, false))
				base.Truncated = true
			} else {
				sb.WriteString(line)
			}
			end = idx + 1
		}
		base.Text = sb.String()
		base.StartLine = start
		base.EndLine = end
		base.TotalLines = total
		if end < total {
			base.HasMore = true
			base.NextOffset = end + 1
			base.Truncated = true
		}
		return base
	}
	base.Kind = "binary"
	return base
}

func (b *IPCBackend) readArtifactPreview(ctx context.Context, groupID, topicID string, artifactID int64, version, offset int) (FilePreview, error) {
	ch, err := b.rawChannel(ctx, groupID)
	if err != nil {
		return FilePreview{}, err
	}
	if _, ok := ch.TopicByID(topicID); !ok {
		return FilePreview{}, ErrNotFound
	}
	var res struct {
		Artifact wireArtifact `json:"artifact"`
		Data     []byte       `json:"data"`
	}
	params := map[string]any{
		"topic_id": topicID,
		"id":       artifactID,
	}
	if version > 0 {
		params["version"] = version
	}
	if err := b.call(ctx, protocol.MethodChannelsReadArtifact, params, &res); err != nil {
		return FilePreview{}, err
	}
	if res.Artifact.Name == "" {
		return FilePreview{}, ErrNotFound
	}
	return buildArtifactPreview(res.Artifact, res.Data, offset), nil
}

func (b *IPCBackend) publishArtifactFile(ctx context.Context, groupID, topicID, name string, data []byte) error {
	ch, err := b.rawChannel(ctx, groupID)
	if err != nil {
		return err
	}
	top, ok := ch.TopicByID(topicID)
	if !ok {
		return ErrNotFound
	}
	if !ch.Collaboration.SharedFilesEnabled() {
		return errWorkspaceForbidden
	}
	if top.Status == channels.TopicResolved {
		return errTopicResolved
	}
	if len(data) == 0 {
		return ErrInvalid
	}
	if len(data) > maxArtifactUploadBytes {
		return errUploadTooLarge
	}
	return b.call(ctx, protocol.MethodChannelsPublishFile, map[string]any{
		"topic_id": topicID,
		"name":     name,
		"data":     data,
	}, nil)
}

func shortHash(h string) string {
	s := strings.TrimSpace(h)
	if len(s) > 8 {
		return s[:8]
	}
	return s
}

func (b *IPCBackend) listSnapshots(ctx context.Context, groupID, topicID string) (SnapshotListResponse, error) {
	ch, err := b.rawChannel(ctx, groupID)
	if err != nil {
		return SnapshotListResponse{}, err
	}
	if _, ok := ch.TopicByID(topicID); !ok {
		return SnapshotListResponse{}, ErrNotFound
	}
	memByID := make(map[string]channels.Member, len(ch.Members))
	for _, m := range ch.Members {
		memByID[m.ID] = m
	}
	var res struct {
		Snapshots []channels.TurnSnapshot `json:"snapshots"`
	}
	if err := b.call(ctx, protocol.MethodChannelsSnapshotList, map[string]string{
		"topic_id": topicID,
	}, &res); err != nil {
		return SnapshotListResponse{}, err
	}
	snaps := res.Snapshots
	sort.Slice(snaps, func(i, j int) bool {
		return snaps[i].MessageID > snaps[j].MessageID
	})
	items := make([]SnapshotItem, 0, min(len(snaps), maxSnapshotsList))
	for _, sn := range snaps {
		if len(items) >= maxSnapshotsList {
			break
		}
		mem := memByID[sn.MemberID]
		var createdAt int64
		if !sn.CreatedAt.IsZero() {
			createdAt = sn.CreatedAt.UnixMilli()
		}
		items = append(items, SnapshotItem{
			MessageID:    sn.MessageID,
			MemberID:     sn.MemberID,
			MemberName:   mem.Label(),
			MemberHandle: strings.TrimSpace(mem.Handle),
			Remote:       strings.TrimSpace(sn.Remote),
			WorkDir:      strings.TrimSpace(sn.WorkDir),
			HasAfter:     strings.TrimSpace(sn.AfterTree) != "",
			BeforeShort:  shortHash(sn.BeforeTree),
			AfterShort:   shortHash(sn.AfterTree),
			CreatedAt:    createdAt,
		})
	}
	return SnapshotListResponse{Snapshots: items}, nil
}

func computeDiffStats(patch string) (filesChanged, additions, deletions int) {
	lines := strings.Split(patch, "\n")
	seenDiffGit := false
	for _, line := range lines {
		switch {
		case strings.HasPrefix(line, "diff --git "):
			seenDiffGit = true
			filesChanged++
		case strings.HasPrefix(line, "+++ "):
			if !seenDiffGit {
				filesChanged++
			}
		case strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++ "):
			additions++
		case strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "--- "):
			deletions++
		}
	}
	return filesChanged, additions, deletions
}

func truncateDiffAtNewline(patch string, limit int) (string, bool) {
	s := strings.ToValidUTF8(patch, "")
	if len(s) <= limit {
		return s, false
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	if nl := strings.LastIndexByte(s[:cut], '\n'); nl > 0 {
		cut = nl
	}
	return s[:cut], true
}

func (b *IPCBackend) snapshotDiff(ctx context.Context, groupID, topicID string, messageID int64, toCurrent bool) (SnapshotDiffResponse, error) {
	ch, err := b.rawChannel(ctx, groupID)
	if err != nil {
		return SnapshotDiffResponse{}, err
	}
	if _, ok := ch.TopicByID(topicID); !ok {
		return SnapshotDiffResponse{}, ErrNotFound
	}
	// Confirm messageID belongs to this topic before reading its diff.
	var listRes struct {
		Snapshots []channels.TurnSnapshot `json:"snapshots"`
	}
	if err := b.call(ctx, protocol.MethodChannelsSnapshotList, map[string]string{
		"topic_id": topicID,
	}, &listRes); err != nil {
		return SnapshotDiffResponse{}, err
	}
	owned := false
	for _, sn := range listRes.Snapshots {
		if sn.MessageID == messageID {
			owned = true
			break
		}
	}
	if !owned {
		return SnapshotDiffResponse{}, ErrNotFound
	}
	var diffRes struct {
		MessageID int64  `json:"message_id"`
		Patch     string `json:"patch"`
	}
	if err := b.call(ctx, protocol.MethodChannelsSnapshotDiff, map[string]any{
		"message_id": messageID,
		"to_current": toCurrent,
	}, &diffRes); err != nil {
		return SnapshotDiffResponse{}, err
	}
	filesChanged, additions, deletions := computeDiffStats(diffRes.Patch)
	totalBytes := len(diffRes.Patch)
	patch, truncated := truncateDiffAtNewline(diffRes.Patch, maxSnapshotDiffBytes)
	return SnapshotDiffResponse{
		MessageID:    messageID,
		ToCurrent:    toCurrent,
		Patch:        patch,
		Truncated:    truncated,
		TotalBytes:   totalBytes,
		FilesChanged: filesChanged,
		Additions:    additions,
		Deletions:    deletions,
	}, nil
}

func (s *Server) handleWorkspaceSearch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, "GET")
		return
	}
	q, err := parseQuery(r.URL.RawQuery, mobileQueryFields("mobile.workspace.search"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	groupID := q["group_id"]
	topicID := q["topic_id"]
	query := strings.TrimSpace(q["q"])
	if !validID(groupID) || (topicID != "" && !validID(topicID)) {
		writeError(w, http.StatusBadRequest, "invalid group_id or topic_id")
		return
	}
	if !validTextField(query, maxSearchQueryBytes, false, false) {
		writeError(w, http.StatusBadRequest, "invalid q")
		return
	}
	backend, ok := s.workspaceReadBackend(w)
	if !ok {
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	res, err := backend.searchWorkspace(ctx, groupID, topicID, query)
	if err != nil {
		writeWorkspaceReadError(w, err)
		return
	}
	writeBoundedJSON(w, http.StatusOK, res, maxWorkspaceResponseBytes)
}

func (s *Server) handleMessageContext(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, "GET")
		return
	}
	q, err := parseQuery(r.URL.RawQuery, mobileQueryFields("mobile.messages.context"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	groupID, topicID := q["group_id"], q["topic_id"]
	if !validID(groupID) || !validID(topicID) {
		writeError(w, http.StatusBadRequest, "invalid group_id or topic_id")
		return
	}
	messageID, err := parsePositiveInt64(q["message_id"])
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid message_id")
		return
	}
	backend, ok := s.workspaceReadBackend(w)
	if !ok {
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	res, err := backend.messageContext(ctx, groupID, topicID, messageID)
	if err != nil {
		writeWorkspaceReadError(w, err)
		return
	}
	writeBoundedJSON(w, http.StatusOK, res, maxWorkspaceResponseBytes)
}

func (s *Server) handleWorkspaceArtifacts(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, "GET")
		return
	}
	q, err := parseQuery(r.URL.RawQuery, mobileQueryFields("mobile.workspace.artifacts"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	groupID, topicID := q["group_id"], q["topic_id"]
	if !validID(groupID) || !validID(topicID) {
		writeError(w, http.StatusBadRequest, "invalid group_id or topic_id")
		return
	}
	backend, ok := s.workspaceReadBackend(w)
	if !ok {
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	res, err := backend.workspaceArtifacts(ctx, groupID, topicID)
	if err != nil {
		writeWorkspaceReadError(w, err)
		return
	}
	if r.URL.Path == "/workspace/artifacts" {
		res.MaxUploadBytes = blobLimit
	}
	writeBoundedJSON(w, http.StatusOK, res, maxWorkspaceResponseBytes)
}

func (s *Server) handleWorkspaceArtifactRead(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, "GET")
		return
	}
	q, err := parseQuery(r.URL.RawQuery, map[string]bool{
		"group_id": true,
		"topic_id": true,
		"id":       true,
		"version":  true,
		"offset":   true,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	groupID, topicID := q["group_id"], q["topic_id"]
	if !validID(groupID) || !validID(topicID) {
		writeError(w, http.StatusBadRequest, "invalid group_id or topic_id")
		return
	}
	artifactID, err := parsePositiveInt64(q["id"])
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid id")
		return
	}
	version := 0
	if raw, ok := q["version"]; ok {
		n, err := parsePositiveInt64(raw)
		if err != nil || n > maxFilePreviewLine {
			writeError(w, http.StatusBadRequest, "invalid version")
			return
		}
		version = int(n)
	}
	offset := 0
	if raw, ok := q["offset"]; ok {
		n, err := parsePositiveInt64(raw)
		if err != nil || n > maxFilePreviewLine {
			writeError(w, http.StatusBadRequest, "invalid offset")
			return
		}
		offset = int(n)
	}
	backend, ok := s.workspaceReadBackend(w)
	if !ok {
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	preview, err := backend.readArtifactPreview(ctx, groupID, topicID, artifactID, version, offset)
	if err != nil {
		writeWorkspaceReadError(w, err)
		return
	}
	s.writeFilePreview(w, preview)
}

func (s *Server) handleWorkspaceArtifactUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	if r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "unexpected query")
		return
	}
	var req artifactUploadRequest
	if !s.decodeMemberJSON(w, r, &req) {
		return
	}
	if !validID(req.GroupID) || !validID(req.TopicID) {
		writeError(w, http.StatusBadRequest, "invalid group_id or topic_id")
		return
	}
	name, ok := validArtifactFilename(req.Name)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid name")
		return
	}
	if req.Data == "" {
		writeError(w, http.StatusBadRequest, "invalid data")
		return
	}
	decoded, err := base64.StdEncoding.DecodeString(req.Data)
	if err != nil || len(decoded) == 0 {
		writeError(w, http.StatusBadRequest, "invalid data")
		return
	}
	if len(decoded) > maxArtifactUploadBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "file exceeds 700KB limit")
		return
	}
	backend, ok := s.workspaceReadBackend(w)
	if !ok {
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	if err := backend.publishArtifactFile(ctx, req.GroupID, req.TopicID, name, decoded); err != nil {
		writeWorkspaceReadError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, okResponse{OK: true})
}

func (s *Server) handleWorkspaceSnapshots(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, "GET")
		return
	}
	q, err := parseQuery(r.URL.RawQuery, mobileQueryFields("mobile.workspace.snapshots"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	groupID, topicID := q["group_id"], q["topic_id"]
	if !validID(groupID) || !validID(topicID) {
		writeError(w, http.StatusBadRequest, "invalid group_id or topic_id")
		return
	}
	backend, ok := s.workspaceReadBackend(w)
	if !ok {
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	res, err := backend.listSnapshots(ctx, groupID, topicID)
	if err != nil {
		writeWorkspaceReadError(w, err)
		return
	}
	writeBoundedJSON(w, http.StatusOK, res, maxWorkspaceResponseBytes)
}

func (s *Server) handleWorkspaceSnapshotDiff(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, "GET")
		return
	}
	q, err := parseQuery(r.URL.RawQuery, mobileQueryFields("mobile.workspace.snapshot.diff"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	groupID, topicID := q["group_id"], q["topic_id"]
	if !validID(groupID) || !validID(topicID) {
		writeError(w, http.StatusBadRequest, "invalid group_id or topic_id")
		return
	}
	messageID, err := parsePositiveInt64(q["message_id"])
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid message_id")
		return
	}
	toCurrent := false
	if raw, ok := q["to_current"]; ok {
		switch raw {
		case "1", "true":
			toCurrent = true
		case "0", "false", "":
			toCurrent = false
		default:
			writeError(w, http.StatusBadRequest, "invalid to_current")
			return
		}
	}
	backend, ok := s.workspaceReadBackend(w)
	if !ok {
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	res, err := backend.snapshotDiff(ctx, groupID, topicID, messageID, toCurrent)
	if err != nil {
		writeWorkspaceReadError(w, err)
		return
	}
	writeBoundedJSON(w, http.StatusOK, res, maxWorkspaceResponseBytes)
}
