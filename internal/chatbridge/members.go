package chatbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

const (
	maxMemberResponseBytes = 960 << 10
	maxFieldNameBytes      = 256
	maxFieldWorkDirBytes   = 2048
	maxFieldRoleBytes      = 4096
	maxFieldPersonaBytes   = 16 << 10
	maxFieldSkills         = 200
	maxFieldSkillBytes     = 200
	maxFieldValueBytes     = 512
	maxSuffixBytes         = 128
)

// MemberDetail is the public full member shape exposed to authenticated phones.
type MemberDetail struct {
	ID               string          `json:"id"`
	GroupID          string          `json:"group_id"`
	GroupName        string          `json:"group_name,omitempty"`
	GroupKind        string          `json:"group_kind,omitempty"`
	ProfileID        string          `json:"profile_id,omitempty"`
	ProfileOverrides map[string]bool `json:"profile_overrides,omitempty"`
	Avatar           string          `json:"avatar,omitempty"`
	Handle           string          `json:"handle"`
	Name             string          `json:"name"`
	AgentKind        string          `json:"agent_kind"`
	Model            string          `json:"model,omitempty"`
	ThoughtLevel     string          `json:"thought_level,omitempty"`
	PermissionMode   string          `json:"permission_mode,omitempty"`
	Kind             string          `json:"kind"`
	RoleKind         string          `json:"role_kind,omitempty"`
	Remote           string          `json:"remote,omitempty"`
	WorkDir          string          `json:"work_dir"`
	Role             string          `json:"role,omitempty"`
	Persona          string          `json:"persona,omitempty"`
	SkillMode        string          `json:"skill_mode,omitempty"`
	Skills           []string        `json:"skills,omitempty"`
	AutoApprove      bool            `json:"auto_approve,omitempty"`
	CompactPercent   int             `json:"compact_percent,omitempty"`
	BillionContext   bool            `json:"billion_context,omitempty"`
	Enabled          bool            `json:"enabled"`
	ConfigVersion    int             `json:"config_version,omitempty"`
	CreatedAt        int64           `json:"created_at,omitempty"`
	UpdatedAt        int64           `json:"updated_at,omitempty"`
}

// ProfileDetail is the public global bot profile shape exposed to phones.
type ProfileDetail struct {
	ID             string   `json:"id"`
	Handle         string   `json:"handle"`
	Name           string   `json:"name"`
	Avatar         string   `json:"avatar,omitempty"`
	AgentKind      string   `json:"agent_kind"`
	Model          string   `json:"model,omitempty"`
	ThoughtLevel   string   `json:"thought_level,omitempty"`
	PermissionMode string   `json:"permission_mode,omitempty"`
	Kind           string   `json:"kind"`
	RoleKind       string   `json:"role_kind,omitempty"`
	Remote         string   `json:"remote,omitempty"`
	WorkDir        string   `json:"work_dir,omitempty"`
	Role           string   `json:"role,omitempty"`
	Persona        string   `json:"persona,omitempty"`
	SkillMode      string   `json:"skill_mode,omitempty"`
	Skills         []string `json:"skills,omitempty"`
	AutoApprove    bool     `json:"auto_approve,omitempty"`
	CompactPercent int      `json:"compact_percent,omitempty"`
	BillionContext bool     `json:"billion_context,omitempty"`
	CreatedAt      int64    `json:"created_at,omitempty"`
	UpdatedAt      int64    `json:"updated_at,omitempty"`
}

type wireFullMember struct {
	ID               string          `json:"id"`
	ChannelID        string          `json:"channel_id"`
	Handle           string          `json:"handle"`
	DisplayName      string          `json:"display_name"`
	Avatar           string          `json:"avatar"`
	AgentKind        string          `json:"agent_kind"`
	Model            string          `json:"model"`
	ThoughtLevel     string          `json:"thought_level"`
	PermissionMode   string          `json:"permission_mode"`
	Kind             string          `json:"kind"`
	RoleKind         string          `json:"role_kind"`
	Remote           string          `json:"remote"`
	WorkDir          string          `json:"work_dir"`
	Role             string          `json:"role"`
	Persona          string          `json:"persona"`
	SkillMode        string          `json:"skill_mode"`
	Skills           []string        `json:"skills"`
	ProfileID        string          `json:"profile_id"`
	ProfileOverrides map[string]bool `json:"profile_overrides"`
	AutoApprove      bool            `json:"auto_approve"`
	CompactPercent   int             `json:"compact_percent"`
	BillionContext   bool            `json:"billion_context"`
	Enabled          bool            `json:"enabled"`
	ConfigVersion    int             `json:"config_version"`
	CreatedAt        wireMillis      `json:"created_at"`
	UpdatedAt        wireMillis      `json:"updated_at"`
}

type wireFullChannel struct {
	ID          string           `json:"id"`
	Kind        string           `json:"kind"`
	DMProfileID string           `json:"dm_profile_id"`
	Name        string           `json:"name"`
	Members     []wireFullMember `json:"members"`
	Topics      []wireTopic      `json:"topics"`
}

type wireProfile struct {
	ID             string     `json:"id"`
	Handle         string     `json:"handle"`
	Name           string     `json:"name"`
	Avatar         string     `json:"avatar"`
	AgentKind      string     `json:"agent_kind"`
	Model          string     `json:"model"`
	ThoughtLevel   string     `json:"thought_level"`
	PermissionMode string     `json:"permission_mode"`
	Kind           string     `json:"kind"`
	RoleKind       string     `json:"role_kind"`
	Remote         string     `json:"remote"`
	WorkDir        string     `json:"work_dir"`
	Role           string     `json:"role"`
	Persona        string     `json:"persona"`
	SkillMode      string     `json:"skill_mode"`
	Skills         []string   `json:"skills"`
	AutoApprove    bool       `json:"auto_approve"`
	CompactPercent int        `json:"compact_percent"`
	BillionContext bool       `json:"billion_context"`
	CreatedAt      wireMillis `json:"created_at"`
	UpdatedAt      wireMillis `json:"updated_at"`
}

type memberWriteResult struct {
	Member          MemberDetail `json:"member"`
	EndpointChanged bool         `json:"endpoint_changed"`
}

type profileSyncResult struct {
	Profile ProfileDetail `json:"profile"`
	Count   int           `json:"count"`
}

type profilePromoteResult struct {
	Profile ProfileDetail `json:"profile"`
	Member  MemberDetail  `json:"member"`
}

type memberBackend interface {
	listMembers(ctx context.Context, groupID string) ([]MemberDetail, error)
	addMember(ctx context.Context, req memberAddRequest) (MemberDetail, error)
	updateMember(ctx context.Context, req memberUpdateRequest) (memberWriteResult, error)
	deleteMember(ctx context.Context, groupID, memberID string) error
	setMemberEnabled(ctx context.Context, groupID, memberID string, enabled bool) error
	resetMember(ctx context.Context, req memberResetRequest) error
	copyMember(ctx context.Context, req memberCopyRequest) (MemberDetail, error)
	listProfiles(ctx context.Context) ([]ProfileDetail, error)
	saveProfile(ctx context.Context, req profileSaveRequest) (ProfileDetail, error)
	deleteProfile(ctx context.Context, id string) error
	duplicateProfile(ctx context.Context, id, suffix string) (ProfileDetail, error)
	promoteMember(ctx context.Context, req profilePromoteRequest) (profilePromoteResult, error)
	syncProfile(ctx context.Context, req profileSaveRequest) (profileSyncResult, error)
	unlinkProfile(ctx context.Context, id string) (int, error)
}

type memberAddRequest struct {
	GroupID        string   `json:"group_id"`
	ProfileID      string   `json:"profile_id,omitempty"`
	Handle         string   `json:"handle,omitempty"`
	Name           string   `json:"name,omitempty"`
	Avatar         string   `json:"avatar,omitempty"`
	AgentKind      string   `json:"agent_kind"`
	Model          string   `json:"model,omitempty"`
	ThoughtLevel   string   `json:"thought_level,omitempty"`
	PermissionMode string   `json:"permission_mode,omitempty"`
	Kind           string   `json:"kind,omitempty"`
	RoleKind       string   `json:"role_kind,omitempty"`
	Remote         string   `json:"remote,omitempty"`
	WorkDir        string   `json:"work_dir"`
	Role           string   `json:"role,omitempty"`
	Persona        string   `json:"persona,omitempty"`
	SkillMode      string   `json:"skill_mode,omitempty"`
	Skills         []string `json:"skills,omitempty"`
	AutoApprove    bool     `json:"auto_approve,omitempty"`
	CompactPercent int      `json:"compact_percent,omitempty"`
	BillionContext bool     `json:"billion_context,omitempty"`
	Enabled        *bool    `json:"enabled,omitempty"`
}

type memberUpdateRequest struct {
	GroupID        string   `json:"group_id"`
	MemberID       string   `json:"member_id"`
	ProfileID      string   `json:"profile_id,omitempty"`
	Handle         string   `json:"handle,omitempty"`
	Name           string   `json:"name,omitempty"`
	Avatar         *string  `json:"avatar,omitempty"`
	AgentKind      string   `json:"agent_kind"`
	Model          string   `json:"model,omitempty"`
	ThoughtLevel   string   `json:"thought_level,omitempty"`
	PermissionMode string   `json:"permission_mode,omitempty"`
	Kind           string   `json:"kind,omitempty"`
	RoleKind       string   `json:"role_kind,omitempty"`
	Remote         string   `json:"remote,omitempty"`
	WorkDir        string   `json:"work_dir"`
	Role           string   `json:"role,omitempty"`
	Persona        string   `json:"persona,omitempty"`
	SkillMode      string   `json:"skill_mode,omitempty"`
	Skills         []string `json:"skills,omitempty"`
	AutoApprove    bool     `json:"auto_approve,omitempty"`
	CompactPercent int      `json:"compact_percent,omitempty"`
	BillionContext bool     `json:"billion_context,omitempty"`
	Enabled        *bool    `json:"enabled,omitempty"`
}

type memberDeleteRequest struct {
	GroupID  string `json:"group_id"`
	MemberID string `json:"member_id"`
}

type memberEnabledRequest struct {
	GroupID  string `json:"group_id"`
	MemberID string `json:"member_id"`
	Enabled  *bool  `json:"enabled"`
}

type memberResetRequest struct {
	GroupID   string `json:"group_id,omitempty"`
	MemberID  string `json:"member_id,omitempty"`
	TopicID   string `json:"topic_id,omitempty"`
	ProfileID string `json:"profile_id,omitempty"`
}

type memberCopyRequest struct {
	SourceGroupID  string `json:"source_group_id"`
	SourceMemberID string `json:"source_member_id"`
	TargetGroupID  string `json:"target_group_id"`
}

type profileSaveRequest struct {
	ID             string   `json:"id,omitempty"`
	Handle         string   `json:"handle,omitempty"`
	Name           string   `json:"name"`
	Avatar         *string  `json:"avatar,omitempty"`
	AgentKind      string   `json:"agent_kind"`
	Model          string   `json:"model,omitempty"`
	ThoughtLevel   string   `json:"thought_level,omitempty"`
	PermissionMode string   `json:"permission_mode,omitempty"`
	Kind           string   `json:"kind,omitempty"`
	RoleKind       string   `json:"role_kind,omitempty"`
	Remote         string   `json:"remote,omitempty"`
	WorkDir        string   `json:"work_dir,omitempty"`
	Role           string   `json:"role,omitempty"`
	Persona        string   `json:"persona,omitempty"`
	SkillMode      string   `json:"skill_mode,omitempty"`
	Skills         []string `json:"skills,omitempty"`
	AutoApprove    bool     `json:"auto_approve,omitempty"`
	CompactPercent int      `json:"compact_percent,omitempty"`
	BillionContext bool     `json:"billion_context,omitempty"`
}

type profileIDRequest struct {
	ID string `json:"id"`
}

type profileDuplicateRequest struct {
	ID     string `json:"id"`
	Suffix string `json:"suffix,omitempty"`
}

type profilePromoteRequest struct {
	GroupID  string `json:"group_id,omitempty"`
	MemberID string `json:"member_id"`
	Name     string `json:"name,omitempty"`
}

type memberRPCPayload struct {
	channels.Member
	Avatar *string `json:"avatar,omitempty"`
}

func memberDetailFromWire(w wireFullMember, ch wireFullChannel, avatarFallback string) MemberDetail {
	av := w.Avatar
	if av == "" {
		av = avatarFallback
	}
	name := strings.TrimSpace(w.DisplayName)
	if name == "" {
		name = strings.TrimSpace(w.Handle)
	}
	var overrides map[string]bool
	if len(w.ProfileOverrides) > 0 {
		overrides = make(map[string]bool, len(w.ProfileOverrides))
		for k, v := range w.ProfileOverrides {
			if v && strings.TrimSpace(k) != "" {
				overrides[k] = true
			}
		}
		if len(overrides) == 0 {
			overrides = nil
		}
	}
	skills := channels.CleanSkills(w.Skills)
	if len(skills) == 0 {
		skills = nil
	}
	return MemberDetail{
		ID:               w.ID,
		GroupID:          firstNonEmpty(w.ChannelID, ch.ID),
		GroupName:        ch.Name,
		GroupKind:        normalizeChannelKind(ch.Kind),
		ProfileID:        strings.TrimSpace(w.ProfileID),
		ProfileOverrides: overrides,
		Avatar:           safeAvatar(av),
		Handle:           strings.TrimSpace(w.Handle),
		Name:             name,
		AgentKind:        strings.TrimSpace(w.AgentKind),
		Model:            strings.TrimSpace(w.Model),
		ThoughtLevel:     strings.TrimSpace(w.ThoughtLevel),
		PermissionMode:   strings.TrimSpace(w.PermissionMode),
		Kind:             string(channels.NormalizeMemberKind(channels.MemberKind(strings.TrimSpace(w.Kind)))),
		RoleKind:         string(channels.NormalizeRoleKind(channels.RoleKind(strings.TrimSpace(w.RoleKind)))),
		Remote:           strings.TrimSpace(w.Remote),
		WorkDir:          strings.TrimSpace(w.WorkDir),
		Role:             strings.TrimSpace(w.Role),
		Persona:          w.Persona,
		SkillMode:        string(channels.NormalizeSkillMode(channels.SkillMode(strings.TrimSpace(w.SkillMode)), skills)),
		Skills:           skills,
		AutoApprove:      w.AutoApprove,
		CompactPercent:   channels.NormalizeCompactPercent(w.CompactPercent),
		BillionContext:   w.BillionContext,
		Enabled:          w.Enabled,
		ConfigVersion:    w.ConfigVersion,
		CreatedAt:        int64(w.CreatedAt),
		UpdatedAt:        int64(w.UpdatedAt),
	}
}

func profileDetailFromWire(w wireProfile) ProfileDetail {
	skills := channels.CleanSkills(w.Skills)
	if len(skills) == 0 {
		skills = nil
	}
	return ProfileDetail{
		ID:             w.ID,
		Handle:         strings.TrimSpace(w.Handle),
		Name:           strings.TrimSpace(w.Name),
		Avatar:         safeAvatar(w.Avatar),
		AgentKind:      strings.TrimSpace(w.AgentKind),
		Model:          strings.TrimSpace(w.Model),
		ThoughtLevel:   strings.TrimSpace(w.ThoughtLevel),
		PermissionMode: strings.TrimSpace(w.PermissionMode),
		Kind:           string(channels.NormalizeMemberKind(channels.MemberKind(strings.TrimSpace(w.Kind)))),
		RoleKind:       string(channels.NormalizeRoleKind(channels.RoleKind(strings.TrimSpace(w.RoleKind)))),
		Remote:         strings.TrimSpace(w.Remote),
		WorkDir:        strings.TrimSpace(w.WorkDir),
		Role:           strings.TrimSpace(w.Role),
		Persona:        w.Persona,
		SkillMode:      string(channels.NormalizeSkillMode(channels.SkillMode(strings.TrimSpace(w.SkillMode)), skills)),
		Skills:         skills,
		AutoApprove:    w.AutoApprove,
		CompactPercent: channels.NormalizeCompactPercent(w.CompactPercent),
		BillionContext: w.BillionContext,
		CreatedAt:      int64(w.CreatedAt),
		UpdatedAt:      int64(w.UpdatedAt),
	}
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return strings.TrimSpace(a)
	}
	return strings.TrimSpace(b)
}

func validTextField(s string, maxBytes int, allowEmpty bool, allowNewlines bool) bool {
	if !utf8.ValidString(s) || len(s) > maxBytes {
		return false
	}
	if !allowEmpty && strings.TrimSpace(s) == "" {
		return false
	}
	return strings.IndexFunc(s, func(r rune) bool {
		if allowNewlines && (r == '\n' || r == '\r' || r == '\t') {
			return false
		}
		return unicode.IsControl(r)
	}) < 0
}

func validAvatarInput(av string) bool {
	if av == "" {
		return true
	}
	return safeAvatar(av) == av
}

func normalizeMemberKindInput(raw string) (channels.MemberKind, bool) {
	trimmed := strings.TrimSpace(raw)
	switch channels.MemberKind(trimmed) {
	case "", channels.MemberExec:
		return channels.MemberExec, true
	case channels.MemberDesign:
		return channels.MemberDesign, true
	case channels.MemberJudge:
		return channels.MemberJudge, true
	default:
		return "", false
	}
}

func normalizeSkillModeInput(raw string, skills []string) (channels.SkillMode, bool) {
	trimmed := strings.TrimSpace(raw)
	switch channels.SkillMode(trimmed) {
	case "":
		return channels.NormalizeSkillMode("", skills), true
	case channels.SkillAuto, channels.SkillManual, channels.SkillOff:
		return channels.SkillMode(trimmed), true
	default:
		return "", false
	}
}

func validateSkillsList(raw []string) ([]string, bool) {
	if len(raw) > maxFieldSkills {
		return nil, false
	}
	for _, s := range raw {
		if !validTextField(s, maxFieldSkillBytes, false, false) {
			return nil, false
		}
	}
	return channels.CleanSkills(raw), true
}

func validateCommonFields(name, agentKind, model, thoughtLevel, permMode, kind, roleKind, remote, workDir, role, persona, skillMode string, skills []string, requireName, requireWorkDir bool) (channels.MemberKind, channels.SkillMode, []string, bool) {
	if !validTextField(name, maxFieldNameBytes, !requireName, false) {
		return "", "", nil, false
	}
	if !validTextField(agentKind, maxFieldValueBytes, false, false) {
		return "", "", nil, false
	}
	if !validTextField(model, maxFieldValueBytes, true, false) ||
		!validTextField(thoughtLevel, maxFieldValueBytes, true, false) ||
		!validTextField(permMode, maxFieldValueBytes, true, false) ||
		!validTextField(roleKind, maxFieldValueBytes, true, false) ||
		!validTextField(remote, maxFieldValueBytes, true, false) {
		return "", "", nil, false
	}
	if !validTextField(workDir, maxFieldWorkDirBytes, !requireWorkDir, false) {
		return "", "", nil, false
	}
	if !validTextField(role, maxFieldRoleBytes, true, true) ||
		!validTextField(persona, maxFieldPersonaBytes, true, true) {
		return "", "", nil, false
	}
	mk, ok := normalizeMemberKindInput(kind)
	if !ok {
		return "", "", nil, false
	}
	cleanedSkills, ok := validateSkillsList(skills)
	if !ok {
		return "", "", nil, false
	}
	sm, ok := normalizeSkillModeInput(skillMode, cleanedSkills)
	if !ok {
		return "", "", nil, false
	}
	return mk, sm, cleanedSkills, true
}

func findWireMember(ch wireFullChannel, memberID string) (wireFullMember, bool) {
	for _, m := range ch.Members {
		if m.ID == memberID {
			return m, true
		}
	}
	return wireFullMember{}, false
}

func mainTopicOfFullChannel(ch wireFullChannel) (wireTopic, bool) {
	for _, t := range ch.Topics {
		if t.IsMain {
			return t, true
		}
	}
	for _, t := range ch.Topics {
		if t.ParentMsgID == 0 && t.Title == "默认对话" {
			return t, true
		}
	}
	for _, t := range ch.Topics {
		if t.ParentMsgID == 0 && sanitizeTopicStatus(t.Status) != "resolved" {
			return t, true
		}
	}
	if len(ch.Topics) > 0 {
		return ch.Topics[0], true
	}
	return wireTopic{}, false
}

func (b *IPCBackend) mobileAvatarMap(ctx context.Context) map[string]string {
	var mobile []wireChannel
	if err := b.call(ctx, protocol.MethodChannelsList, map[string]any{"mobile": true}, &mobile); err != nil {
		return nil
	}
	out := make(map[string]string)
	for _, ch := range mobile {
		for _, m := range ch.Members {
			if m.ID != "" && m.Avatar != "" {
				out[m.ID] = safeAvatar(m.Avatar)
			}
		}
	}
	return out
}

func (b *IPCBackend) fullChannel(ctx context.Context, groupID string) (wireFullChannel, error) {
	var ch wireFullChannel
	if err := b.call(ctx, protocol.MethodChannelsGet, map[string]string{"id": groupID}, &ch); err != nil {
		return wireFullChannel{}, err
	}
	return ch, nil
}

func (b *IPCBackend) fullChannels(ctx context.Context) ([]wireFullChannel, error) {
	var list []wireFullChannel
	if err := b.call(ctx, protocol.MethodChannelsList, map[string]any{}, &list); err != nil {
		return nil, err
	}
	return list, nil
}

func (b *IPCBackend) wireProfiles(ctx context.Context) ([]wireProfile, error) {
	var list []wireProfile
	if err := b.call(ctx, protocol.MethodChannelsProfilesList, struct{}{}, &list); err != nil {
		return nil, err
	}
	return list, nil
}

func findProfileByID(list []wireProfile, id string) (wireProfile, bool) {
	for _, p := range list {
		if p.ID == id {
			return p, true
		}
	}
	return wireProfile{}, false
}

func (b *IPCBackend) listMembers(ctx context.Context, groupID string) ([]MemberDetail, error) {
	avatars := b.mobileAvatarMap(ctx)
	var list []wireFullChannel
	if groupID != "" {
		ch, err := b.fullChannel(ctx, groupID)
		if err != nil {
			return nil, err
		}
		list = []wireFullChannel{ch}
	} else {
		var err error
		list, err = b.fullChannels(ctx)
		if err != nil {
			return nil, err
		}
	}
	out := make([]MemberDetail, 0)
	for _, ch := range list {
		for _, m := range ch.Members {
			out = append(out, memberDetailFromWire(m, ch, avatars[m.ID]))
		}
	}
	return out, nil
}

func (b *IPCBackend) addMember(ctx context.Context, req memberAddRequest) (MemberDetail, error) {
	mk, sm, skills, ok := validateCommonFields(
		req.Name, req.AgentKind, req.Model, req.ThoughtLevel, req.PermissionMode,
		req.Kind, req.RoleKind, req.Remote, req.WorkDir, req.Role, req.Persona,
		req.SkillMode, req.Skills, false, true,
	)
	if !ok {
		return MemberDetail{}, ErrInvalid
	}
	if !validAvatarInput(req.Avatar) {
		return MemberDetail{}, ErrInvalid
	}
	ch, err := b.fullChannel(ctx, req.GroupID)
	if err != nil {
		return MemberDetail{}, err
	}
	if normalizeChannelKind(ch.Kind) == "dm" {
		return MemberDetail{}, ErrInvalid
	}
	profileID := strings.TrimSpace(req.ProfileID)
	handle := ""
	if profileID != "" {
		if !validID(profileID) {
			return MemberDetail{}, ErrInvalid
		}
		profiles, err := b.wireProfiles(ctx)
		if err != nil {
			return MemberDetail{}, err
		}
		prof, found := findProfileByID(profiles, profileID)
		if !found {
			return MemberDetail{}, ErrNotFound
		}
		if base := channels.NormalizeHandle(prof.Handle); base != "" {
			taken := false
			for _, m := range ch.Members {
				if strings.EqualFold(channels.NormalizeHandle(m.Handle), base) {
					taken = true
					break
				}
			}
			if !taken {
				handle = base
			}
		}
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	av := req.Avatar
	payload := memberRPCPayload{
		Member: channels.Member{
			ChannelID:      req.GroupID,
			ProfileID:      profileID,
			Handle:         handle,
			DisplayName:    strings.TrimSpace(req.Name),
			AgentKind:      strings.TrimSpace(req.AgentKind),
			Model:          strings.TrimSpace(req.Model),
			ThoughtLevel:   strings.TrimSpace(req.ThoughtLevel),
			PermissionMode: strings.TrimSpace(req.PermissionMode),
			Kind:           mk,
			RoleKind:       channels.NormalizeRoleKind(channels.RoleKind(req.RoleKind)),
			Remote:         strings.TrimSpace(req.Remote),
			WorkDir:        strings.TrimSpace(req.WorkDir),
			Role:           strings.TrimSpace(req.Role),
			Persona:        req.Persona,
			SkillMode:      sm,
			Skills:         skills,
			AutoApprove:    req.AutoApprove,
			CompactPercent: channels.NormalizeCompactPercent(req.CompactPercent),
			BillionContext: req.BillionContext,
			Enabled:        enabled,
		},
		Avatar: &av,
	}
	var out wireFullMember
	if err := b.call(ctx, protocol.MethodChannelsMemberAdd, payload, &out); err != nil {
		return MemberDetail{}, err
	}
	return memberDetailFromWire(out, ch, av), nil
}

func (b *IPCBackend) updateMember(ctx context.Context, req memberUpdateRequest) (memberWriteResult, error) {
	mk, sm, skills, ok := validateCommonFields(
		req.Name, req.AgentKind, req.Model, req.ThoughtLevel, req.PermissionMode,
		req.Kind, req.RoleKind, req.Remote, req.WorkDir, req.Role, req.Persona,
		req.SkillMode, req.Skills, false, true,
	)
	if !ok {
		return memberWriteResult{}, ErrInvalid
	}
	if req.Avatar != nil && !validAvatarInput(*req.Avatar) {
		return memberWriteResult{}, ErrInvalid
	}
	ch, err := b.fullChannel(ctx, req.GroupID)
	if err != nil {
		return memberWriteResult{}, err
	}
	existing, found := findWireMember(ch, req.MemberID)
	if !found {
		return memberWriteResult{}, ErrNotFound
	}
	existingHandle := channels.NormalizeHandle(existing.Handle)
	reqHandle := channels.NormalizeHandle(req.Handle)
	if existingHandle != "" && reqHandle != "" && !strings.EqualFold(reqHandle, existingHandle) {
		return memberWriteResult{}, ErrHandleImmutable
	}
	profileID := strings.TrimSpace(req.ProfileID)
	if profileID != "" {
		if !validID(profileID) {
			return memberWriteResult{}, ErrInvalid
		}
		profiles, err := b.wireProfiles(ctx)
		if err != nil {
			return memberWriteResult{}, err
		}
		if _, found := findProfileByID(profiles, profileID); !found {
			return memberWriteResult{}, ErrNotFound
		}
	}
	enabled := existing.Enabled
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	displayName := strings.TrimSpace(req.Name)
	if displayName == "" {
		displayName = existing.DisplayName
	}
	payload := memberRPCPayload{
		Member: channels.Member{
			ID:             existing.ID,
			ChannelID:      ch.ID,
			ProfileID:      profileID,
			Handle:         existing.Handle,
			DisplayName:    displayName,
			AgentKind:      strings.TrimSpace(req.AgentKind),
			Model:          strings.TrimSpace(req.Model),
			ThoughtLevel:   strings.TrimSpace(req.ThoughtLevel),
			PermissionMode: strings.TrimSpace(req.PermissionMode),
			Kind:           mk,
			RoleKind:       channels.NormalizeRoleKind(channels.RoleKind(req.RoleKind)),
			Remote:         strings.TrimSpace(req.Remote),
			WorkDir:        strings.TrimSpace(req.WorkDir),
			Role:           strings.TrimSpace(req.Role),
			Persona:        req.Persona,
			SkillMode:      sm,
			Skills:         skills,
			AutoApprove:    req.AutoApprove,
			CompactPercent: channels.NormalizeCompactPercent(req.CompactPercent),
			BillionContext: req.BillionContext,
			Enabled:        enabled,
		},
		Avatar: req.Avatar,
	}
	var resp struct {
		Member          wireFullMember `json:"member"`
		EndpointChanged bool           `json:"endpoint_changed"`
	}
	if err := b.call(ctx, protocol.MethodChannelsMemberUpdate, payload, &resp); err != nil {
		return memberWriteResult{}, err
	}
	fallbackAvatar := ""
	if req.Avatar != nil {
		fallbackAvatar = *req.Avatar
	}
	return memberWriteResult{
		Member:          memberDetailFromWire(resp.Member, ch, fallbackAvatar),
		EndpointChanged: resp.EndpointChanged,
	}, nil
}

func (b *IPCBackend) deleteMember(ctx context.Context, groupID, memberID string) error {
	ch, err := b.fullChannel(ctx, groupID)
	if err != nil {
		return err
	}
	if normalizeChannelKind(ch.Kind) == "dm" {
		return ErrInvalid
	}
	if _, found := findWireMember(ch, memberID); !found {
		return ErrNotFound
	}
	return b.call(ctx, protocol.MethodChannelsMemberDelete, map[string]string{
		"channel_id": groupID,
		"member_id":  memberID,
	}, nil)
}

func (b *IPCBackend) setMemberEnabled(ctx context.Context, groupID, memberID string, enabled bool) error {
	ch, err := b.fullChannel(ctx, groupID)
	if err != nil {
		return err
	}
	if _, found := findWireMember(ch, memberID); !found {
		return ErrNotFound
	}
	return b.call(ctx, protocol.MethodChannelsMemberSetEnabled, map[string]any{
		"channel_id": groupID,
		"member_id":  memberID,
		"enabled":    enabled,
	}, nil)
}

func (b *IPCBackend) resetMember(ctx context.Context, req memberResetRequest) error {
	var chID, topicID, memberID string
	if req.ProfileID != "" {
		list, err := b.fullChannels(ctx)
		if err != nil {
			return err
		}
		found := false
		for _, ch := range list {
			if normalizeChannelKind(ch.Kind) != "dm" {
				continue
			}
			matches := ch.DMProfileID == req.ProfileID
			var dmMem wireFullMember
			for _, m := range ch.Members {
				if m.ProfileID == req.ProfileID {
					matches = true
					dmMem = m
					break
				}
			}
			if !matches {
				continue
			}
			if dmMem.ID == "" && len(ch.Members) > 0 {
				dmMem = ch.Members[0]
			}
			top, ok := mainTopicOfFullChannel(ch)
			if !ok || dmMem.ID == "" {
				return ErrNotFound
			}
			chID, topicID, memberID = ch.ID, top.ID, dmMem.ID
			found = true
			break
		}
		if !found {
			return ErrNotFound
		}
	} else {
		ch, err := b.fullChannel(ctx, req.GroupID)
		if err != nil {
			return err
		}
		if _, found := findWireMember(ch, req.MemberID); !found {
			return ErrNotFound
		}
		chID = ch.ID
		memberID = req.MemberID
		if req.TopicID != "" {
			hasTopic := false
			for _, t := range ch.Topics {
				if t.ID == req.TopicID {
					hasTopic = true
					break
				}
			}
			if !hasTopic {
				return ErrNotFound
			}
			topicID = req.TopicID
		} else {
			top, ok := mainTopicOfFullChannel(ch)
			if !ok {
				return ErrNotFound
			}
			topicID = top.ID
		}
	}
	return b.call(ctx, protocol.MethodChannelsResetMember, map[string]string{
		"channel_id": chID,
		"topic_id":   topicID,
		"member_id":  memberID,
	}, nil)
}

func (b *IPCBackend) copyMember(ctx context.Context, req memberCopyRequest) (MemberDetail, error) {
	avatars := b.mobileAvatarMap(ctx)
	srcCh, err := b.fullChannel(ctx, req.SourceGroupID)
	if err != nil {
		return MemberDetail{}, err
	}
	src, found := findWireMember(srcCh, req.SourceMemberID)
	if !found {
		return MemberDetail{}, ErrNotFound
	}
	targetCh, err := b.fullChannel(ctx, req.TargetGroupID)
	if err != nil {
		return MemberDetail{}, err
	}
	if normalizeChannelKind(targetCh.Kind) == "dm" {
		return MemberDetail{}, ErrInvalid
	}
	av := safeAvatar(firstNonEmpty(src.Avatar, avatars[src.ID]))
	skills := channels.CleanSkills(src.Skills)
	// Always decouple copies: clear ID, Handle, ProfileID, ProfileOverrides, SessionID, ConfigVersion, and LastSeenMsgID.
	payload := memberRPCPayload{
		Member: channels.Member{
			ChannelID:      targetCh.ID,
			DisplayName:    src.DisplayName,
			AgentKind:      src.AgentKind,
			Model:          src.Model,
			ThoughtLevel:   src.ThoughtLevel,
			PermissionMode: src.PermissionMode,
			Kind:           channels.NormalizeMemberKind(channels.MemberKind(src.Kind)),
			RoleKind:       channels.NormalizeRoleKind(channels.RoleKind(src.RoleKind)),
			Remote:         src.Remote,
			WorkDir:        src.WorkDir,
			Role:           src.Role,
			Persona:        src.Persona,
			SkillMode:      channels.NormalizeSkillMode(channels.SkillMode(src.SkillMode), skills),
			Skills:         skills,
			AutoApprove:    src.AutoApprove,
			CompactPercent: channels.NormalizeCompactPercent(src.CompactPercent),
			BillionContext: src.BillionContext,
			Enabled:        src.Enabled,
		},
		Avatar: &av,
	}
	var out wireFullMember
	if err := b.call(ctx, protocol.MethodChannelsMemberAdd, payload, &out); err != nil {
		return MemberDetail{}, err
	}
	return memberDetailFromWire(out, targetCh, av), nil
}

func (b *IPCBackend) listProfiles(ctx context.Context) ([]ProfileDetail, error) {
	list, err := b.wireProfiles(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ProfileDetail, 0, len(list))
	for _, p := range list {
		out = append(out, profileDetailFromWire(p))
	}
	return out, nil
}

func (b *IPCBackend) prepareProfilePayload(ctx context.Context, req profileSaveRequest, requireID bool) (channels.MemberProfile, error) {
	id := strings.TrimSpace(req.ID)
	if requireID && id == "" {
		return channels.MemberProfile{}, ErrInvalid
	}
	if id != "" && !validID(id) {
		return channels.MemberProfile{}, ErrInvalid
	}
	mk, sm, skills, ok := validateCommonFields(
		req.Name, req.AgentKind, req.Model, req.ThoughtLevel, req.PermissionMode,
		req.Kind, req.RoleKind, req.Remote, req.WorkDir, req.Role, req.Persona,
		req.SkillMode, req.Skills, true, false,
	)
	if !ok {
		return channels.MemberProfile{}, ErrInvalid
	}
	if req.Avatar != nil && !validAvatarInput(*req.Avatar) {
		return channels.MemberProfile{}, ErrInvalid
	}
	handle := ""
	avatar := ""
	if req.Avatar != nil {
		avatar = *req.Avatar
	}
	if id != "" {
		profiles, err := b.wireProfiles(ctx)
		if err != nil {
			return channels.MemberProfile{}, err
		}
		existing, found := findProfileByID(profiles, id)
		if !found {
			return channels.MemberProfile{}, ErrNotFound
		}
		existingHandle := channels.NormalizeHandle(existing.Handle)
		reqHandle := channels.NormalizeHandle(req.Handle)
		if existingHandle != "" && reqHandle != "" && !strings.EqualFold(reqHandle, existingHandle) {
			return channels.MemberProfile{}, ErrHandleImmutable
		}
		handle = existing.Handle
		if req.Avatar == nil {
			avatar = existing.Avatar
		}
	}
	return channels.MemberProfile{
		ID:             id,
		Handle:         handle,
		Name:           strings.TrimSpace(req.Name),
		Avatar:         avatar,
		AgentKind:      strings.TrimSpace(req.AgentKind),
		Model:          strings.TrimSpace(req.Model),
		ThoughtLevel:   strings.TrimSpace(req.ThoughtLevel),
		PermissionMode: strings.TrimSpace(req.PermissionMode),
		Kind:           mk,
		RoleKind:       channels.NormalizeRoleKind(channels.RoleKind(req.RoleKind)),
		Remote:         strings.TrimSpace(req.Remote),
		WorkDir:        strings.TrimSpace(req.WorkDir),
		Role:           strings.TrimSpace(req.Role),
		Persona:        req.Persona,
		SkillMode:      sm,
		Skills:         skills,
		AutoApprove:    req.AutoApprove,
		CompactPercent: channels.NormalizeCompactPercent(req.CompactPercent),
		BillionContext: req.BillionContext,
	}, nil
}

func (b *IPCBackend) saveProfile(ctx context.Context, req profileSaveRequest) (ProfileDetail, error) {
	payload, err := b.prepareProfilePayload(ctx, req, false)
	if err != nil {
		return ProfileDetail{}, err
	}
	var out wireProfile
	if err := b.call(ctx, protocol.MethodChannelsProfilesSave, payload, &out); err != nil {
		return ProfileDetail{}, err
	}
	return profileDetailFromWire(out), nil
}

func (b *IPCBackend) deleteProfile(ctx context.Context, id string) error {
	return b.call(ctx, protocol.MethodChannelsProfilesDelete, map[string]string{"id": id}, nil)
}

func (b *IPCBackend) duplicateProfile(ctx context.Context, id, suffix string) (ProfileDetail, error) {
	var out wireProfile
	if err := b.call(ctx, protocol.MethodChannelsProfilesDuplicate, map[string]string{
		"id":     id,
		"suffix": suffix,
	}, &out); err != nil {
		return ProfileDetail{}, err
	}
	return profileDetailFromWire(out), nil
}

func (b *IPCBackend) promoteMember(ctx context.Context, req profilePromoteRequest) (profilePromoteResult, error) {
	var ch wireFullChannel
	if req.GroupID != "" {
		var err error
		ch, err = b.fullChannel(ctx, req.GroupID)
		if err != nil {
			return profilePromoteResult{}, err
		}
		if _, found := findWireMember(ch, req.MemberID); !found {
			return profilePromoteResult{}, ErrNotFound
		}
	}
	var resp struct {
		Profile wireProfile    `json:"profile"`
		Member  wireFullMember `json:"member"`
	}
	if err := b.call(ctx, protocol.MethodChannelsProfilesPromote, map[string]string{
		"member_id": req.MemberID,
		"name":      strings.TrimSpace(req.Name),
	}, &resp); err != nil {
		return profilePromoteResult{}, err
	}
	if ch.ID == "" && resp.Member.ChannelID != "" {
		if loaded, err := b.fullChannel(ctx, resp.Member.ChannelID); err == nil {
			ch = loaded
		}
	}
	return profilePromoteResult{
		Profile: profileDetailFromWire(resp.Profile),
		Member:  memberDetailFromWire(resp.Member, ch, ""),
	}, nil
}

func (b *IPCBackend) syncProfile(ctx context.Context, req profileSaveRequest) (profileSyncResult, error) {
	payload, err := b.prepareProfilePayload(ctx, req, true)
	if err != nil {
		return profileSyncResult{}, err
	}
	var resp struct {
		Profile wireProfile `json:"profile"`
		Count   int         `json:"count"`
	}
	if err := b.call(ctx, protocol.MethodChannelsProfilesSync, payload, &resp); err != nil {
		return profileSyncResult{}, err
	}
	return profileSyncResult{
		Profile: profileDetailFromWire(resp.Profile),
		Count:   resp.Count,
	}, nil
}

func (b *IPCBackend) unlinkProfile(ctx context.Context, id string) (int, error) {
	var resp struct {
		Count int `json:"count"`
	}
	if err := b.call(ctx, protocol.MethodChannelsProfilesUnlinkAll, map[string]string{"id": id}, &resp); err != nil {
		return 0, err
	}
	return resp.Count, nil
}

func (s *Server) memberBackend(w http.ResponseWriter) (memberBackend, bool) {
	backend, ok := s.backend.(memberBackend)
	if !ok {
		writeBackendError(w, ErrUnavailable)
		return nil, false
	}
	return backend, true
}

func (s *Server) decodeMemberJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	if ct := r.Header.Get("Content-Type"); ct != "" {
		mediaType, _, err := mime.ParseMediaType(ct)
		if err != nil || mediaType != "application/json" {
			writeError(w, http.StatusUnsupportedMediaType, "content type must be application/json")
			return false
		}
	}
	r.Body = http.MaxBytesReader(w, r.Body, s.maxMemberBodyBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, "request too large")
			return false
		}
		writeError(w, http.StatusBadRequest, "invalid body")
		return false
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || !utf8.Valid(body) || trimmed[0] != '{' {
		writeError(w, http.StatusBadRequest, "invalid body")
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return false
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		writeError(w, http.StatusBadRequest, "invalid body")
		return false
	}
	return true
}

func encodeJSONBytes(payload any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(payload); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeRawJSON(w http.ResponseWriter, status int, data []byte) {
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_, _ = w.Write(data)
}

func writeBoundedJSON(w http.ResponseWriter, status int, payload any, limit int) {
	data, err := encodeJSONBytes(payload)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if len(data) > limit {
		writeError(w, http.StatusBadGateway, "response too large")
		return
	}
	writeRawJSON(w, status, data)
}

func stripPhotoAvatar(av string) string {
	if strings.HasPrefix(av, "photo:") {
		return ""
	}
	return av
}

func (s *Server) handleListMembers(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, "GET")
		return
	}
	q, err := parseQuery(r.URL.RawQuery, map[string]bool{"group_id": true})
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	groupID := q["group_id"]
	if groupID != "" && !validID(groupID) {
		writeError(w, http.StatusBadRequest, "invalid group_id")
		return
	}
	backend, ok := s.memberBackend(w)
	if !ok {
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	members, err := backend.listMembers(ctx, groupID)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	if members == nil {
		members = []MemberDetail{}
	}
	payload := struct {
		Members []MemberDetail `json:"members"`
	}{Members: members}
	data, err := encodeJSONBytes(payload)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if len(data) > maxMemberResponseBytes {
		stripped := slices.Clone(members)
		for i := range stripped {
			stripped[i].Avatar = stripPhotoAvatar(stripped[i].Avatar)
		}
		payload.Members = stripped
		data, err = encodeJSONBytes(payload)
		if err != nil || len(data) > maxMemberResponseBytes {
			writeError(w, http.StatusBadGateway, "response too large")
			return
		}
	}
	writeRawJSON(w, http.StatusOK, data)
}

func (s *Server) handleAddMember(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	if r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "unexpected query")
		return
	}
	var req memberAddRequest
	if !s.decodeMemberJSON(w, r, &req) {
		return
	}
	if !validID(req.GroupID) {
		writeError(w, http.StatusBadRequest, "invalid group_id")
		return
	}
	if strings.TrimSpace(req.AgentKind) == "" || strings.TrimSpace(req.WorkDir) == "" {
		writeError(w, http.StatusBadRequest, "invalid request")
		return
	}
	if !validAvatarInput(req.Avatar) {
		writeError(w, http.StatusBadRequest, "invalid avatar")
		return
	}
	backend, ok := s.memberBackend(w)
	if !ok {
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	created, err := backend.addMember(ctx, req)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	writeBoundedJSON(w, http.StatusOK, created, maxMemberResponseBytes)
}

func (s *Server) handleUpdateMember(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	if r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "unexpected query")
		return
	}
	var req memberUpdateRequest
	if !s.decodeMemberJSON(w, r, &req) {
		return
	}
	if !validID(req.GroupID) || !validID(req.MemberID) {
		writeError(w, http.StatusBadRequest, "invalid group_id or member_id")
		return
	}
	if strings.TrimSpace(req.AgentKind) == "" || strings.TrimSpace(req.WorkDir) == "" {
		writeError(w, http.StatusBadRequest, "invalid request")
		return
	}
	if req.Avatar != nil && !validAvatarInput(*req.Avatar) {
		writeError(w, http.StatusBadRequest, "invalid avatar")
		return
	}
	backend, ok := s.memberBackend(w)
	if !ok {
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	res, err := backend.updateMember(ctx, req)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	writeBoundedJSON(w, http.StatusOK, res, maxMemberResponseBytes)
}

func (s *Server) handleDeleteMember(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	if r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "unexpected query")
		return
	}
	var req memberDeleteRequest
	if !s.decodeMemberJSON(w, r, &req) {
		return
	}
	if !validID(req.GroupID) || !validID(req.MemberID) {
		writeError(w, http.StatusBadRequest, "invalid group_id or member_id")
		return
	}
	backend, ok := s.memberBackend(w)
	if !ok {
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	if err := backend.deleteMember(ctx, req.GroupID, req.MemberID); err != nil {
		writeBackendError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, okResponse{OK: true})
}

func (s *Server) handleSetMemberEnabled(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	if r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "unexpected query")
		return
	}
	var req memberEnabledRequest
	if !s.decodeMemberJSON(w, r, &req) {
		return
	}
	if !validID(req.GroupID) || !validID(req.MemberID) || req.Enabled == nil {
		writeError(w, http.StatusBadRequest, "invalid request")
		return
	}
	backend, ok := s.memberBackend(w)
	if !ok {
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	if err := backend.setMemberEnabled(ctx, req.GroupID, req.MemberID, *req.Enabled); err != nil {
		writeBackendError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, okResponse{OK: true})
}

func (s *Server) handleResetMember(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	if r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "unexpected query")
		return
	}
	var req memberResetRequest
	if !s.decodeMemberJSON(w, r, &req) {
		return
	}
	hasProfile := req.ProfileID != ""
	hasMember := req.GroupID != "" || req.MemberID != "" || req.TopicID != ""
	if hasProfile == hasMember {
		writeError(w, http.StatusBadRequest, "invalid request")
		return
	}
	if hasProfile {
		if !validID(req.ProfileID) {
			writeError(w, http.StatusBadRequest, "invalid profile_id")
			return
		}
	} else {
		if !validID(req.GroupID) || !validID(req.MemberID) || (req.TopicID != "" && !validID(req.TopicID)) {
			writeError(w, http.StatusBadRequest, "invalid request")
			return
		}
	}
	backend, ok := s.memberBackend(w)
	if !ok {
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	if err := backend.resetMember(ctx, req); err != nil {
		writeBackendError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, okResponse{OK: true})
}

func (s *Server) handleCopyMember(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	if r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "unexpected query")
		return
	}
	var req memberCopyRequest
	if !s.decodeMemberJSON(w, r, &req) {
		return
	}
	if !validID(req.SourceGroupID) || !validID(req.SourceMemberID) || !validID(req.TargetGroupID) {
		writeError(w, http.StatusBadRequest, "invalid request")
		return
	}
	backend, ok := s.memberBackend(w)
	if !ok {
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	created, err := backend.copyMember(ctx, req)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	writeBoundedJSON(w, http.StatusOK, created, maxMemberResponseBytes)
}

func (s *Server) handleListProfiles(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, "GET")
		return
	}
	if _, err := parseQuery(r.URL.RawQuery, map[string]bool{}); err != nil {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	backend, ok := s.memberBackend(w)
	if !ok {
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	profiles, err := backend.listProfiles(ctx)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	if profiles == nil {
		profiles = []ProfileDetail{}
	}
	payload := struct {
		Profiles []ProfileDetail `json:"profiles"`
	}{Profiles: profiles}
	data, err := encodeJSONBytes(payload)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if len(data) > maxMemberResponseBytes {
		stripped := slices.Clone(profiles)
		for i := range stripped {
			stripped[i].Avatar = stripPhotoAvatar(stripped[i].Avatar)
		}
		payload.Profiles = stripped
		data, err = encodeJSONBytes(payload)
		if err != nil || len(data) > maxMemberResponseBytes {
			writeError(w, http.StatusBadGateway, "response too large")
			return
		}
	}
	writeRawJSON(w, http.StatusOK, data)
}

func (s *Server) handleSaveProfile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	if r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "unexpected query")
		return
	}
	var req profileSaveRequest
	if !s.decodeMemberJSON(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Name) == "" || strings.TrimSpace(req.AgentKind) == "" {
		writeError(w, http.StatusBadRequest, "invalid request")
		return
	}
	if req.ID != "" && !validID(req.ID) {
		writeError(w, http.StatusBadRequest, "invalid id")
		return
	}
	if req.Avatar != nil && !validAvatarInput(*req.Avatar) {
		writeError(w, http.StatusBadRequest, "invalid avatar")
		return
	}
	backend, ok := s.memberBackend(w)
	if !ok {
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	saved, err := backend.saveProfile(ctx, req)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	writeBoundedJSON(w, http.StatusOK, saved, maxMemberResponseBytes)
}

func (s *Server) handleDeleteProfile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	if r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "unexpected query")
		return
	}
	var req profileIDRequest
	if !s.decodeMemberJSON(w, r, &req) {
		return
	}
	if !validID(req.ID) {
		writeError(w, http.StatusBadRequest, "invalid id")
		return
	}
	backend, ok := s.memberBackend(w)
	if !ok {
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	if err := backend.deleteProfile(ctx, req.ID); err != nil {
		writeBackendError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, okResponse{OK: true})
}

func (s *Server) handleDuplicateProfile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	if r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "unexpected query")
		return
	}
	var req profileDuplicateRequest
	if !s.decodeMemberJSON(w, r, &req) {
		return
	}
	if !validID(req.ID) || !validTextField(req.Suffix, maxSuffixBytes, true, false) {
		writeError(w, http.StatusBadRequest, "invalid request")
		return
	}
	backend, ok := s.memberBackend(w)
	if !ok {
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	created, err := backend.duplicateProfile(ctx, req.ID, req.Suffix)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	writeBoundedJSON(w, http.StatusOK, created, maxMemberResponseBytes)
}

func (s *Server) handlePromoteMember(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	if r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "unexpected query")
		return
	}
	var req profilePromoteRequest
	if !s.decodeMemberJSON(w, r, &req) {
		return
	}
	if !validID(req.MemberID) || (req.GroupID != "" && !validID(req.GroupID)) || !validTextField(req.Name, maxFieldNameBytes, true, false) {
		writeError(w, http.StatusBadRequest, "invalid request")
		return
	}
	backend, ok := s.memberBackend(w)
	if !ok {
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	res, err := backend.promoteMember(ctx, req)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	writeBoundedJSON(w, http.StatusOK, res, maxMemberResponseBytes)
}

func (s *Server) handleSyncProfile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	if r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "unexpected query")
		return
	}
	var req profileSaveRequest
	if !s.decodeMemberJSON(w, r, &req) {
		return
	}
	if !validID(req.ID) || strings.TrimSpace(req.Name) == "" || strings.TrimSpace(req.AgentKind) == "" {
		writeError(w, http.StatusBadRequest, "invalid request")
		return
	}
	if req.Avatar != nil && !validAvatarInput(*req.Avatar) {
		writeError(w, http.StatusBadRequest, "invalid avatar")
		return
	}
	backend, ok := s.memberBackend(w)
	if !ok {
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	res, err := backend.syncProfile(ctx, req)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	writeBoundedJSON(w, http.StatusOK, res, maxMemberResponseBytes)
}

func (s *Server) handleUnlinkProfile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	if r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "unexpected query")
		return
	}
	var req profileIDRequest
	if !s.decodeMemberJSON(w, r, &req) {
		return
	}
	if !validID(req.ID) {
		writeError(w, http.StatusBadRequest, "invalid id")
		return
	}
	backend, ok := s.memberBackend(w)
	if !ok {
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	count, err := backend.unlinkProfile(ctx, req.ID)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"count": count})
}
