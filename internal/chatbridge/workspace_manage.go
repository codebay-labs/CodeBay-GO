package chatbridge

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/verifyapi"
)

const (
	maxWorkspaceResponseBytes = 960 << 10
	maxGroupProjectBytes      = 256
	maxGroupInstructionsBytes = 16 << 10
	maxTopicDoneMeansBytes    = 4 << 10
	maxArchiveTitleBytes      = 256
	maxVerifyOutputBytes      = 64 << 10
	defaultVerifyTimeoutSec   = 15
	maxVerifyTimeoutSec       = 15
	maxProjectOptions         = 100
)

var (
	errRemoteVerifyOnly = errors.New("remote verify requires desktop")
	errNoVerifyCommand  = errors.New("topic has no verify command")
	errNoVerifyWorkDir  = errors.New("topic has no local workdir")
	errMainTopicLocked  = errors.New("main topic cannot be deleted")
	errDMFieldForbidden = errors.New("dm only supports pinned updates")
)

// GroupDetail is the public full group settings payload for phones.
type GroupDetail struct {
	ID            string       `json:"id"`
	Kind          string       `json:"kind"`
	Name          string       `json:"name"`
	Avatar        string       `json:"avatar,omitempty"`
	ProjectKey    string       `json:"project_key,omitempty"`
	Pinned        bool         `json:"pinned"`
	HiddenInAll   bool         `json:"hidden_in_all"`
	LeadMemberID  string       `json:"lead_member_id,omitempty"`
	MaxAutoHops   int          `json:"max_auto_hops"`
	IsolationMode string       `json:"isolation_mode"`
	CollabMode    string       `json:"collab_mode"`
	Instructions  string       `json:"instructions,omitempty"`
	Members       []MemberInfo `json:"members,omitempty"`
	Projects      []string     `json:"projects,omitempty"`
}

// TopicVerifyInfo summarizes a topic's last machine verification verdict.
type TopicVerifyInfo struct {
	State    string `json:"state,omitempty"`
	ExitCode int    `json:"exit_code,omitempty"`
	Output   string `json:"output,omitempty"`
	Remote   string `json:"remote,omitempty"`
	Command  string `json:"command,omitempty"`
	At       int64  `json:"at,omitempty"`
}

// TopicDetail is the public topic settings and read-only verify state for phones.
type TopicDetail struct {
	ID                   string          `json:"id"`
	GroupID              string          `json:"group_id"`
	Title                string          `json:"title"`
	Kind                 string          `json:"kind"`
	Status               string          `json:"status"`
	IsMain               bool            `json:"is_main"`
	DoneMeans            string          `json:"done_means,omitempty"`
	ReadOnly             bool            `json:"read_only"`
	VerifyCommand        string          `json:"verify_command,omitempty"`
	VerifyRemote         string          `json:"verify_remote,omitempty"`
	VerifyWorkDir        string          `json:"verify_workdir,omitempty"`
	CanVerify            bool            `json:"can_verify"`
	VerifyDisabledReason string          `json:"verify_disabled_reason,omitempty"`
	Verify               TopicVerifyInfo `json:"verify"`
	CreatedAt            int64           `json:"created_at,omitempty"`
	UpdatedAt            int64           `json:"updated_at,omitempty"`
}

// TopicVerifyResult reports the outcome of one local verify.run invocation.
type TopicVerifyResult struct {
	State      string `json:"state"`
	ExitCode   int    `json:"exit_code"`
	Output     string `json:"output,omitempty"`
	Truncated  bool   `json:"truncated,omitempty"`
	DurationMs int64  `json:"duration_ms"`
	TimedOut   bool   `json:"timed_out,omitempty"`
	Command    string `json:"command"`
	Cwd        string `json:"cwd"`
	At         int64  `json:"at"`
}

// TopicClearResult reports topic clear completion and optional archive metadata.
type TopicClearResult struct {
	OK           bool   `json:"ok"`
	ArchiveID    string `json:"archive_id,omitempty"`
	ArchiveTitle string `json:"archive_title,omitempty"`
}

type groupCreateRequest struct {
	Name          string `json:"name"`
	ProjectKey    string `json:"project_key"`
	Avatar        string `json:"avatar,omitempty"`
	Pinned        bool   `json:"pinned,omitempty"`
	MaxAutoHops   int    `json:"max_auto_hops,omitempty"`
	IsolationMode string `json:"isolation_mode,omitempty"`
	CollabMode    string `json:"collab_mode,omitempty"`
	Instructions  string `json:"instructions,omitempty"`
}

type groupUpdateRequest struct {
	GroupID       string  `json:"group_id"`
	Name          *string `json:"name,omitempty"`
	ProjectKey    *string `json:"project_key,omitempty"`
	Avatar        *string `json:"avatar,omitempty"`
	Pinned        *bool   `json:"pinned,omitempty"`
	LeadMemberID  *string `json:"lead_member_id,omitempty"`
	MaxAutoHops   *int    `json:"max_auto_hops,omitempty"`
	IsolationMode *string `json:"isolation_mode,omitempty"`
	CollabMode    *string `json:"collab_mode,omitempty"`
	Instructions  *string `json:"instructions,omitempty"`
}

type groupIDRequest struct {
	GroupID string `json:"group_id"`
}

type topicCreateExtendedRequest struct {
	GroupID   string `json:"group_id"`
	Title     string `json:"title"`
	Kind      string `json:"kind,omitempty"`
	DoneMeans string `json:"done_means,omitempty"`
}

type topicUpdateRequest struct {
	GroupID   string  `json:"group_id"`
	TopicID   string  `json:"topic_id"`
	Title     *string `json:"title,omitempty"`
	Kind      *string `json:"kind,omitempty"`
	DoneMeans *string `json:"done_means,omitempty"`
	ReadOnly  *bool   `json:"read_only,omitempty"`
}

type topicClearRequest struct {
	GroupID string `json:"group_id"`
	TopicID string `json:"topic_id"`
	Backup  bool   `json:"backup,omitempty"`
	Title   string `json:"title,omitempty"`
}

type topicIDRequest struct {
	GroupID string `json:"group_id"`
	TopicID string `json:"topic_id"`
}

type topicVerifyRequest struct {
	GroupID    string `json:"group_id"`
	TopicID    string `json:"topic_id"`
	TimeoutSec int    `json:"timeout_sec,omitempty"`
}

type workspaceManageBackend interface {
	groupDetail(ctx context.Context, groupID string) (GroupDetail, error)
	createGroup(ctx context.Context, req groupCreateRequest) (GroupDetail, error)
	updateGroup(ctx context.Context, req groupUpdateRequest) (GroupDetail, error)
	deleteGroup(ctx context.Context, groupID string) error
	createTopicExtended(ctx context.Context, channelID, title, kind, doneMeans string) (TopicInfo, error)
	topicDetail(ctx context.Context, groupID, topicID string) (TopicDetail, error)
	updateTopic(ctx context.Context, req topicUpdateRequest) (TopicDetail, error)
	clearTopic(ctx context.Context, req topicClearRequest) (TopicClearResult, error)
	deleteTopic(ctx context.Context, groupID, topicID string) error
	verifyTopic(ctx context.Context, groupID, topicID string, timeoutSec int) (TopicVerifyResult, error)
}

func (s *Server) workspaceManageBackend(w http.ResponseWriter) (workspaceManageBackend, bool) {
	b, ok := s.backend.(workspaceManageBackend)
	if !ok {
		writeBackendError(w, ErrUnavailable)
		return nil, false
	}
	return b, true
}

func normalizeCollabModeInput(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "normal":
		return "normal", true
	case "once":
		return "once", true
	case "direct":
		return "direct", true
	default:
		return "", false
	}
}

func normalizeIsolationInput(raw string) (channels.IsolationMode, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "auto":
		return channels.IsolationAuto, true
	case "worktree":
		return channels.IsolationWorktree, true
	case "shared":
		return channels.IsolationShared, true
	default:
		return "", false
	}
}

func publicIsolationMode(m channels.IsolationMode) string {
	switch channels.NormalizeIsolationMode(m) {
	case channels.IsolationWorktree:
		return "worktree"
	case channels.IsolationShared:
		return "shared"
	default:
		return "auto"
	}
}

func publicCollabMode(ch channels.Channel) string {
	mode := ch.RelayMode("")
	if mode == "" {
		return "normal"
	}
	return mode
}

func normalizeTopicKindInput(raw string) (channels.TopicKind, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "general":
		return channels.TopicGeneral, true
	case "feature":
		return channels.TopicFeature, true
	case "bug":
		return channels.TopicBug, true
	case "investigate":
		return channels.TopicInvestigate, true
	default:
		return "", false
	}
}

func sanitizeGroupDetail(ch channels.Channel, projects []string, avatars map[string]string) GroupDetail {
	members := make([]MemberInfo, 0, len(ch.Members))
	for _, m := range ch.Members {
		name := strings.TrimSpace(m.DisplayName)
		if name == "" {
			name = strings.TrimSpace(m.Handle)
		}
		avatar := m.Avatar
		if avatar == "" && avatars != nil {
			avatar = avatars[m.ID]
		}
		members = append(members, MemberInfo{
			ProfileID: m.ProfileID,
			Avatar:    safeAvatar(avatar),
			ID:        m.ID,
			Handle:    strings.TrimSpace(m.Handle),
			Name:      name,
			Remote:    strings.TrimSpace(m.Remote),
			AgentKind: strings.TrimSpace(m.AgentKind),
			Model:     normalizeModel(m.Model),
			Enabled:   m.Enabled,
		})
	}
	return GroupDetail{
		ID:            ch.ID,
		Kind:          normalizeChannelKind(string(ch.Kind)),
		Name:          ch.Name,
		Avatar:        safeAvatar(ch.Avatar),
		ProjectKey:    strings.TrimSpace(ch.ProjectKey),
		Pinned:        ch.Pinned,
		HiddenInAll:   ch.HiddenInAll,
		LeadMemberID:  strings.TrimSpace(ch.LeadMemberID),
		MaxAutoHops:   ch.EffectiveMaxAutoHops(),
		IsolationMode: publicIsolationMode(ch.IsolationMode),
		CollabMode:    publicCollabMode(ch),
		Instructions:  strings.TrimSpace(ch.EffectiveInstructions()),
		Members:       members,
		Projects:      projects,
	}
}

func resolveLocalVerifyWorkDir(ch channels.Channel, top channels.Topic) string {
	if dir := strings.TrimSpace(top.VerifyWorkDir); dir != "" {
		return dir
	}
	for _, m := range ch.Members {
		if m.Enabled && m.Executes() && !ch.IsCoordinator(m) && strings.TrimSpace(m.Remote) == "" && strings.TrimSpace(m.WorkDir) != "" {
			return strings.TrimSpace(m.WorkDir)
		}
	}
	return ""
}

func sanitizeTopicDetail(ch channels.Channel, top channels.Topic) TopicDetail {
	verifyCmd := strings.TrimSpace(top.VerifyCommand)
	verifyRemote := strings.TrimSpace(top.VerifyRemote)
	verifyDir := strings.TrimSpace(top.VerifyWorkDir)
	canVerify := true
	disabledReason := ""
	switch {
	case verifyCmd == "":
		canVerify = false
		disabledReason = "no_command"
	case verifyRemote != "":
		canVerify = false
		disabledReason = "remote_desktop_only"
	case resolveLocalVerifyWorkDir(ch, top) == "":
		canVerify = false
		disabledReason = "no_workdir"
	}
	status := sanitizeTopicStatus(string(top.Status))
	if status == "" {
		status = "open"
	}
	var verifyAt int64
	if !top.Verify.At.IsZero() {
		verifyAt = top.Verify.At.UnixMilli()
	}
	var createdAt, updatedAt int64
	if !top.CreatedAt.IsZero() {
		createdAt = top.CreatedAt.UnixMilli()
	}
	if !top.UpdatedAt.IsZero() {
		updatedAt = top.UpdatedAt.UnixMilli()
	}
	verifyState := strings.ToLower(strings.TrimSpace(string(top.Verify.State)))
	switch verifyState {
	case "running", "pass", "fail", "error":
	default:
		verifyState = ""
	}
	return TopicDetail{
		ID:                   top.ID,
		GroupID:              ch.ID,
		Title:                top.Title,
		Kind:                 string(channels.NormalizeTopicKind(top.Kind)),
		Status:               status,
		IsMain:               top.IsMain,
		DoneMeans:            strings.TrimSpace(top.DoneMeans),
		ReadOnly:             top.ExecMode == "read_only",
		VerifyCommand:        verifyCmd,
		VerifyRemote:         verifyRemote,
		VerifyWorkDir:        verifyDir,
		CanVerify:            canVerify,
		VerifyDisabledReason: disabledReason,
		Verify: TopicVerifyInfo{
			State:    verifyState,
			ExitCode: top.Verify.ExitCode,
			Output:   clipChatText(top.Verify.Output, maxVerifyOutputBytes, true),
			Remote:   verifyRemote,
			Command:  strings.TrimSpace(top.Verify.Command),
			At:       verifyAt,
		},
		CreatedAt: createdAt,
		UpdatedAt: updatedAt,
	}
}

func (b *IPCBackend) rawChannel(ctx context.Context, groupID string) (channels.Channel, error) {
	var ch channels.Channel
	if err := b.call(ctx, protocol.MethodChannelsGet, map[string]string{"id": groupID}, &ch); err != nil {
		return channels.Channel{}, err
	}
	if ch.ID == "" || ch.ID != groupID {
		return channels.Channel{}, ErrNotFound
	}
	return ch, nil
}

func (b *IPCBackend) listProjectNames(ctx context.Context) []string {
	var projRes struct {
		Projects []struct {
			Name string `json:"name"`
		} `json:"projects"`
	}
	if err := b.call(ctx, protocol.MethodProjectsList, struct{}{}, &projRes); err != nil {
		return nil
	}
	if b.MeshProjects != nil {
		names, err := b.MeshProjects()
		if err == nil {
			for _, name := range names {
				projRes.Projects = append(projRes.Projects, struct {
					Name string `json:"name"`
				}{name})
			}
		}
	}
	seen := make(map[string]bool, len(projRes.Projects))
	out := make([]string, 0, min(len(projRes.Projects), maxProjectOptions))
	for _, pr := range projRes.Projects {
		name := strings.TrimSpace(pr.Name)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
		if len(out) >= maxProjectOptions {
			break
		}
	}
	return out
}

func (b *IPCBackend) groupDetail(ctx context.Context, groupID string) (GroupDetail, error) {
	ch, err := b.rawChannel(ctx, groupID)
	if err != nil {
		return GroupDetail{}, err
	}
	projects := b.listProjectNames(ctx)
	avatars := b.mobileAvatarMap(ctx)
	return sanitizeGroupDetail(ch, projects, avatars), nil
}

func (b *IPCBackend) createGroup(ctx context.Context, req groupCreateRequest) (GroupDetail, error) {
	collabMode, _ := normalizeCollabModeInput(req.CollabMode)
	isoMode, _ := normalizeIsolationInput(req.IsolationMode)
	maxHops := req.MaxAutoHops
	if maxHops <= 0 {
		maxHops = channels.DefaultMaxAutoHops
	}
	payload := channels.Channel{
		Kind:          channels.ChannelGroup,
		Name:          strings.TrimSpace(req.Name),
		ProjectKey:    strings.TrimSpace(req.ProjectKey),
		Avatar:        strings.TrimSpace(req.Avatar),
		Pinned:        req.Pinned,
		MaxAutoHops:   maxHops,
		IsolationMode: isoMode,
		Collaboration: channels.Collaboration{
			Mode:         collabMode,
			Instructions: strings.TrimSpace(req.Instructions),
		},
	}
	var created channels.Channel
	if err := b.call(ctx, protocol.MethodChannelsCreate, payload, &created); err != nil {
		return GroupDetail{}, err
	}
	if created.ID == "" {
		return GroupDetail{}, ErrUpstream
	}
	return sanitizeGroupDetail(created, b.listProjectNames(ctx), nil), nil
}

func (b *IPCBackend) updateGroup(ctx context.Context, req groupUpdateRequest) (GroupDetail, error) {
	// Fetch the full channel first so channels.update never wipes routes,
	// capability flags, quota settings, or DM profile bindings.
	ch, err := b.rawChannel(ctx, req.GroupID)
	if err != nil {
		return GroupDetail{}, err
	}
	if ch.IsDM() {
		hasNonPin := req.Name != nil || req.ProjectKey != nil || req.Avatar != nil ||
			req.LeadMemberID != nil || req.MaxAutoHops != nil || req.IsolationMode != nil ||
			req.CollabMode != nil || req.Instructions != nil
		if hasNonPin || req.Pinned == nil {
			return GroupDetail{}, errDMFieldForbidden
		}
		ch.Pinned = *req.Pinned
	} else {
		if req.Name != nil {
			ch.Name = strings.TrimSpace(*req.Name)
		}
		if req.ProjectKey != nil {
			ch.ProjectKey = strings.TrimSpace(*req.ProjectKey)
		}
		if req.Avatar != nil {
			ch.Avatar = strings.TrimSpace(*req.Avatar)
		}
		if req.Pinned != nil {
			ch.Pinned = *req.Pinned
		}
		if req.LeadMemberID != nil {
			lead := strings.TrimSpace(*req.LeadMemberID)
			if lead != "" {
				if _, ok := ch.MemberByID(lead); !ok {
					return GroupDetail{}, ErrInvalid
				}
			}
			ch.LeadMemberID = lead
		}
		if req.MaxAutoHops != nil {
			ch.MaxAutoHops = *req.MaxAutoHops
		}
		if req.IsolationMode != nil {
			iso, ok := normalizeIsolationInput(*req.IsolationMode)
			if !ok {
				return GroupDetail{}, ErrInvalid
			}
			ch.IsolationMode = iso
		}
		if req.CollabMode != nil {
			mode, ok := normalizeCollabModeInput(*req.CollabMode)
			if !ok {
				return GroupDetail{}, ErrInvalid
			}
			ch.Collaboration.Mode = mode
		}
		if req.Instructions != nil {
			ch.Collaboration.Instructions = strings.TrimSpace(*req.Instructions)
			ch.Description = ""
		}
	}
	var updated channels.Channel
	if err := b.call(ctx, protocol.MethodChannelsUpdate, ch, &updated); err != nil {
		return GroupDetail{}, err
	}
	if updated.ID == "" {
		updated = ch
	}
	return sanitizeGroupDetail(updated, b.listProjectNames(ctx), b.mobileAvatarMap(ctx)), nil
}

func (b *IPCBackend) deleteGroup(ctx context.Context, groupID string) error {
	if _, err := b.rawChannel(ctx, groupID); err != nil {
		return err
	}
	return b.call(ctx, protocol.MethodChannelsDelete, map[string]string{"id": groupID}, nil)
}

func (b *IPCBackend) createTopicExtended(ctx context.Context, channelID, title, kind, doneMeans string) (TopicInfo, error) {
	normKind, ok := normalizeTopicKindInput(kind)
	if !ok {
		return TopicInfo{}, ErrInvalid
	}
	var wire wireTopic
	params := map[string]string{
		"channel_id": channelID,
		"title":      title,
		"kind":       string(normKind),
		"done_means": strings.TrimSpace(doneMeans),
	}
	if err := b.call(ctx, protocol.MethodChannelsTopicCreate, params, &wire); err != nil {
		return TopicInfo{}, err
	}
	return sanitizeTopic(wire), nil
}

func (b *IPCBackend) topicDetail(ctx context.Context, groupID, topicID string) (TopicDetail, error) {
	ch, err := b.rawChannel(ctx, groupID)
	if err != nil {
		return TopicDetail{}, err
	}
	top, ok := ch.TopicByID(topicID)
	if !ok {
		return TopicDetail{}, ErrNotFound
	}
	return sanitizeTopicDetail(ch, top), nil
}

func (b *IPCBackend) updateTopic(ctx context.Context, req topicUpdateRequest) (TopicDetail, error) {
	ch, err := b.rawChannel(ctx, req.GroupID)
	if err != nil {
		return TopicDetail{}, err
	}
	top, ok := ch.TopicByID(req.TopicID)
	if !ok {
		return TopicDetail{}, ErrNotFound
	}
	// Never accept verify_command, verify_remote, or verify_workdir from phones;
	// preserve all desktop-owned fields verbatim.
	if req.Title != nil {
		top.Title = strings.TrimSpace(*req.Title)
	}
	if req.Kind != nil {
		normKind, ok := normalizeTopicKindInput(*req.Kind)
		if !ok {
			return TopicDetail{}, ErrInvalid
		}
		top.Kind = normKind
	}
	if req.DoneMeans != nil {
		top.DoneMeans = strings.TrimSpace(*req.DoneMeans)
	}
	if req.ReadOnly != nil {
		if *req.ReadOnly {
			top.ExecMode = "read_only"
		} else {
			top.ExecMode = ""
		}
	}
	var updated channels.Topic
	if err := b.call(ctx, protocol.MethodChannelsTopicUpdate, top, &updated); err != nil {
		return TopicDetail{}, err
	}
	if updated.ID == "" {
		updated = top
	}
	return sanitizeTopicDetail(ch, updated), nil
}

func (b *IPCBackend) clearTopic(ctx context.Context, req topicClearRequest) (TopicClearResult, error) {
	ch, err := b.rawChannel(ctx, req.GroupID)
	if err != nil {
		return TopicClearResult{}, err
	}
	if _, ok := ch.TopicByID(req.TopicID); !ok {
		return TopicClearResult{}, ErrNotFound
	}
	params := map[string]any{
		"channel_id": req.GroupID,
		"topic_id":   req.TopicID,
	}
	if req.Backup {
		params["backup"] = true
		if title := strings.TrimSpace(req.Title); title != "" {
			params["title"] = title
		}
	}
	var raw struct {
		OK      bool `json:"ok"`
		Archive *struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		} `json:"archive"`
	}
	if err := b.call(ctx, protocol.MethodChannelsTopicClear, params, &raw); err != nil {
		return TopicClearResult{}, err
	}
	res := TopicClearResult{OK: true}
	if raw.Archive != nil {
		res.ArchiveID = raw.Archive.ID
		res.ArchiveTitle = raw.Archive.Title
	}
	return res, nil
}

func (b *IPCBackend) deleteTopic(ctx context.Context, groupID, topicID string) error {
	ch, err := b.rawChannel(ctx, groupID)
	if err != nil {
		return err
	}
	if ch.IsDM() {
		return errMainTopicLocked
	}
	top, ok := ch.TopicByID(topicID)
	if !ok {
		return ErrNotFound
	}
	if top.IsMain {
		return errMainTopicLocked
	}
	return b.call(ctx, protocol.MethodChannelsTopicDelete, map[string]string{"topic_id": topicID}, nil)
}

func (b *IPCBackend) verifyTopic(ctx context.Context, groupID, topicID string, timeoutSec int) (TopicVerifyResult, error) {
	ch, err := b.rawChannel(ctx, groupID)
	if err != nil {
		return TopicVerifyResult{}, err
	}
	top, ok := ch.TopicByID(topicID)
	if !ok {
		return TopicVerifyResult{}, ErrNotFound
	}
	command := strings.TrimSpace(top.VerifyCommand)
	if command == "" {
		return TopicVerifyResult{}, errNoVerifyCommand
	}
	if strings.TrimSpace(top.VerifyRemote) != "" {
		return TopicVerifyResult{}, errRemoteVerifyOnly
	}
	cwd := resolveLocalVerifyWorkDir(ch, top)
	if cwd == "" {
		return TopicVerifyResult{}, errNoVerifyWorkDir
	}
	if timeoutSec <= 0 {
		timeoutSec = defaultVerifyTimeoutSec
	}
	if timeoutSec > maxVerifyTimeoutSec {
		timeoutSec = maxVerifyTimeoutSec
	}
	shallow := *b
	minTimeout := time.Duration(timeoutSec+3) * time.Second
	if shallow.Timeout <= 0 || shallow.Timeout == DefaultUpstreamTimeout {
		if minTimeout > shallow.Timeout {
			shallow.Timeout = minTimeout
		}
	}
	var out verifyapi.Result
	err = shallow.call(ctx, protocol.MethodVerifyRun, map[string]any{
		"command":     command,
		"cwd":         cwd,
		"timeout_sec": timeoutSec,
	}, &out)
	if err != nil {
		return TopicVerifyResult{}, err
	}
	state := "fail"
	switch {
	case out.TimedOut:
		state = "error"
	case out.ExitCode == 0:
		state = "pass"
	}
	return TopicVerifyResult{
		State:      state,
		ExitCode:   out.ExitCode,
		Output:     clipChatText(out.Output, maxVerifyOutputBytes, true),
		Truncated:  out.Truncated,
		DurationMs: max(0, out.DurationMs),
		TimedOut:   out.TimedOut,
		Command:    command,
		Cwd:        cwd,
		At:         time.Now().UnixMilli(),
	}, nil
}

func writeWorkspaceManageError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errRemoteVerifyOnly):
		writeError(w, http.StatusBadRequest, "remote verify requires desktop")
	case errors.Is(err, errNoVerifyCommand):
		writeError(w, http.StatusBadRequest, "topic has no verify command")
	case errors.Is(err, errNoVerifyWorkDir):
		writeError(w, http.StatusBadRequest, "topic has no local workdir")
	case errors.Is(err, errMainTopicLocked):
		writeError(w, http.StatusBadRequest, "main topic cannot be deleted")
	case errors.Is(err, errDMFieldForbidden):
		writeError(w, http.StatusBadRequest, "dm only supports pinned updates")
	default:
		writeBackendError(w, err)
	}
}

func (s *Server) handleGroupDetail(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, "GET")
		return
	}
	q, err := parseQuery(r.URL.RawQuery, mobileQueryFields("mobile.groups.detail"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	groupID := q["group_id"]
	if !validID(groupID) {
		writeError(w, http.StatusBadRequest, "invalid group_id")
		return
	}
	backend, ok := s.workspaceManageBackend(w)
	if !ok {
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	detail, err := backend.groupDetail(ctx, groupID)
	if err != nil {
		writeWorkspaceManageError(w, err)
		return
	}
	writeBoundedJSON(w, http.StatusOK, detail, maxWorkspaceResponseBytes)
}

func (s *Server) handleCreateGroup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	if r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "unexpected query")
		return
	}
	var req groupCreateRequest
	if !s.decodeMemberJSON(w, r, &req) {
		return
	}
	if !validTextField(req.Name, maxFieldNameBytes, false, false) ||
		!validTextField(req.ProjectKey, maxGroupProjectBytes, false, false) ||
		!validTextField(req.Instructions, maxGroupInstructionsBytes, true, true) {
		writeError(w, http.StatusBadRequest, "invalid request")
		return
	}
	if !validAvatarInput(req.Avatar) {
		writeError(w, http.StatusBadRequest, "invalid avatar")
		return
	}
	if req.MaxAutoHops < 0 || req.MaxAutoHops > channels.MaxAutoHopsLimit {
		writeError(w, http.StatusBadRequest, "invalid max_auto_hops")
		return
	}
	if _, ok := normalizeCollabModeInput(req.CollabMode); !ok {
		writeError(w, http.StatusBadRequest, "invalid collab_mode")
		return
	}
	if _, ok := normalizeIsolationInput(req.IsolationMode); !ok {
		writeError(w, http.StatusBadRequest, "invalid isolation_mode")
		return
	}
	backend, ok := s.workspaceManageBackend(w)
	if !ok {
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	detail, err := backend.createGroup(ctx, req)
	if err != nil {
		writeWorkspaceManageError(w, err)
		return
	}
	writeBoundedJSON(w, http.StatusOK, detail, maxWorkspaceResponseBytes)
}

func (s *Server) handleUpdateGroup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	if r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "unexpected query")
		return
	}
	var req groupUpdateRequest
	if !s.decodeMemberJSON(w, r, &req) {
		return
	}
	if !validID(req.GroupID) {
		writeError(w, http.StatusBadRequest, "invalid group_id")
		return
	}
	if req.Name != nil && !validTextField(*req.Name, maxFieldNameBytes, false, false) {
		writeError(w, http.StatusBadRequest, "invalid name")
		return
	}
	if req.ProjectKey != nil && !validTextField(*req.ProjectKey, maxGroupProjectBytes, false, false) {
		writeError(w, http.StatusBadRequest, "invalid project_key")
		return
	}
	if req.Avatar != nil && !validAvatarInput(*req.Avatar) {
		writeError(w, http.StatusBadRequest, "invalid avatar")
		return
	}
	if req.LeadMemberID != nil && *req.LeadMemberID != "" && !validID(*req.LeadMemberID) {
		writeError(w, http.StatusBadRequest, "invalid lead_member_id")
		return
	}
	if req.MaxAutoHops != nil && (*req.MaxAutoHops < 1 || *req.MaxAutoHops > channels.MaxAutoHopsLimit) {
		writeError(w, http.StatusBadRequest, "invalid max_auto_hops")
		return
	}
	if req.IsolationMode != nil {
		if _, ok := normalizeIsolationInput(*req.IsolationMode); !ok {
			writeError(w, http.StatusBadRequest, "invalid isolation_mode")
			return
		}
	}
	if req.CollabMode != nil {
		if _, ok := normalizeCollabModeInput(*req.CollabMode); !ok {
			writeError(w, http.StatusBadRequest, "invalid collab_mode")
			return
		}
	}
	if req.Instructions != nil && !validTextField(*req.Instructions, maxGroupInstructionsBytes, true, true) {
		writeError(w, http.StatusBadRequest, "invalid instructions")
		return
	}
	backend, ok := s.workspaceManageBackend(w)
	if !ok {
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	detail, err := backend.updateGroup(ctx, req)
	if err != nil {
		writeWorkspaceManageError(w, err)
		return
	}
	writeBoundedJSON(w, http.StatusOK, detail, maxWorkspaceResponseBytes)
}

func (s *Server) handleDeleteGroup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	if r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "unexpected query")
		return
	}
	var req groupIDRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	if !validID(req.GroupID) {
		writeError(w, http.StatusBadRequest, "invalid group_id")
		return
	}
	backend, ok := s.workspaceManageBackend(w)
	if !ok {
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	if err := backend.deleteGroup(ctx, req.GroupID); err != nil {
		writeWorkspaceManageError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, okResponse{OK: true})
}

func (s *Server) handleCreateTopicWithOptions(w http.ResponseWriter, r *http.Request) {
	if _, err := parseQuery(r.URL.RawQuery, map[string]bool{}); err != nil {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	var req topicCreateExtendedRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	if !validID(req.GroupID) {
		writeError(w, http.StatusBadRequest, "invalid group_id")
		return
	}
	title := strings.TrimSpace(req.Title)
	if title == "" || !utf8.ValidString(title) || len(title) > s.maxTitleBytes ||
		strings.IndexFunc(title, unicode.IsControl) >= 0 {
		writeError(w, http.StatusBadRequest, "invalid title")
		return
	}
	if req.Kind != "" {
		if _, ok := normalizeTopicKindInput(req.Kind); !ok {
			writeError(w, http.StatusBadRequest, "invalid kind")
			return
		}
	}
	if !validTextField(req.DoneMeans, maxTopicDoneMeansBytes, true, true) {
		writeError(w, http.StatusBadRequest, "invalid done_means")
		return
	}
	ch, err := s.callGetChannel(r, req.GroupID)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	if strings.EqualFold(ch.Kind, "dm") || ch.ID != req.GroupID {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	var topic TopicInfo
	if req.Kind == "" && strings.TrimSpace(req.DoneMeans) == "" {
		topic, err = s.callCreateTopic(r, req.GroupID, title)
	} else {
		backend, ok := s.workspaceManageBackend(w)
		if !ok {
			return
		}
		ctx, cancel := s.upstreamContext(r)
		defer cancel()
		topic, err = backend.createTopicExtended(ctx, req.GroupID, title, req.Kind, req.DoneMeans)
	}
	if err != nil {
		writeWorkspaceManageError(w, err)
		return
	}
	if topic.ID == "" {
		writeError(w, http.StatusBadGateway, "upstream error")
		return
	}
	if topic.Title == "" {
		topic.Title = title
	}
	writeJSON(w, http.StatusOK, Topic{
		ID:          topic.ID,
		Title:       topic.Title,
		Kind:        topic.Kind,
		Status:      topic.Status,
		IsMain:      topic.IsMain,
		ParentMsgID: topic.ParentMsgID,
		DoneMeans:   topic.DoneMeans,
		VerifyState: topic.VerifyState,
		CreatedAt:   topic.CreatedAt,
		UpdatedAt:   topic.UpdatedAt,
	})
}

func (s *Server) handleTopicDetail(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, "GET")
		return
	}
	q, err := parseQuery(r.URL.RawQuery, mobileQueryFields("mobile.topics.detail"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	groupID, topicID := q["group_id"], q["topic_id"]
	if !validID(groupID) || !validID(topicID) {
		writeError(w, http.StatusBadRequest, "invalid group_id or topic_id")
		return
	}
	backend, ok := s.workspaceManageBackend(w)
	if !ok {
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	detail, err := backend.topicDetail(ctx, groupID, topicID)
	if err != nil {
		writeWorkspaceManageError(w, err)
		return
	}
	writeBoundedJSON(w, http.StatusOK, detail, maxWorkspaceResponseBytes)
}

func (s *Server) handleUpdateTopic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	if r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "unexpected query")
		return
	}
	var req topicUpdateRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	if !validID(req.GroupID) || !validID(req.TopicID) {
		writeError(w, http.StatusBadRequest, "invalid group_id or topic_id")
		return
	}
	if req.Title != nil {
		title := strings.TrimSpace(*req.Title)
		if title == "" || !utf8.ValidString(title) || len(title) > s.maxTitleBytes ||
			strings.IndexFunc(title, unicode.IsControl) >= 0 {
			writeError(w, http.StatusBadRequest, "invalid title")
			return
		}
	}
	if req.Kind != nil {
		if _, ok := normalizeTopicKindInput(*req.Kind); !ok {
			writeError(w, http.StatusBadRequest, "invalid kind")
			return
		}
	}
	if req.DoneMeans != nil && !validTextField(*req.DoneMeans, maxTopicDoneMeansBytes, true, true) {
		writeError(w, http.StatusBadRequest, "invalid done_means")
		return
	}
	backend, ok := s.workspaceManageBackend(w)
	if !ok {
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	detail, err := backend.updateTopic(ctx, req)
	if err != nil {
		writeWorkspaceManageError(w, err)
		return
	}
	writeBoundedJSON(w, http.StatusOK, detail, maxWorkspaceResponseBytes)
}

func (s *Server) handleClearTopic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	if r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "unexpected query")
		return
	}
	var req topicClearRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	if !validID(req.GroupID) || !validID(req.TopicID) {
		writeError(w, http.StatusBadRequest, "invalid group_id or topic_id")
		return
	}
	if !validTextField(req.Title, maxArchiveTitleBytes, true, false) {
		writeError(w, http.StatusBadRequest, "invalid title")
		return
	}
	backend, ok := s.workspaceManageBackend(w)
	if !ok {
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	res, err := backend.clearTopic(ctx, req)
	if err != nil {
		writeWorkspaceManageError(w, err)
		return
	}
	writeBoundedJSON(w, http.StatusOK, res, maxWorkspaceResponseBytes)
}

func (s *Server) handleDeleteTopic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	if r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "unexpected query")
		return
	}
	var req topicIDRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	if !validID(req.GroupID) || !validID(req.TopicID) {
		writeError(w, http.StatusBadRequest, "invalid group_id or topic_id")
		return
	}
	backend, ok := s.workspaceManageBackend(w)
	if !ok {
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	if err := backend.deleteTopic(ctx, req.GroupID, req.TopicID); err != nil {
		writeWorkspaceManageError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, okResponse{OK: true})
}

func (s *Server) handleVerifyTopic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	if r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "unexpected query")
		return
	}
	var req topicVerifyRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	if !validID(req.GroupID) || !validID(req.TopicID) {
		writeError(w, http.StatusBadRequest, "invalid group_id or topic_id")
		return
	}
	if req.TimeoutSec < 0 || req.TimeoutSec > maxVerifyTimeoutSec {
		writeError(w, http.StatusBadRequest, "invalid timeout_sec")
		return
	}
	timeoutSec := req.TimeoutSec
	if timeoutSec == 0 {
		timeoutSec = defaultVerifyTimeoutSec
	}
	backend, ok := s.workspaceManageBackend(w)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(timeoutSec+5)*time.Second)
	defer cancel()
	res, err := backend.verifyTopic(ctx, req.GroupID, req.TopicID, timeoutSec)
	if err != nil {
		writeWorkspaceManageError(w, err)
		return
	}
	writeBoundedJSON(w, http.StatusOK, res, maxWorkspaceResponseBytes)
}
