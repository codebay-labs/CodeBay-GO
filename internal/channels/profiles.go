package channels

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// MemberProfile is a global, reusable agent member template that can stay
// synchronized across multiple channels while still permitting per-channel
// field overrides.
type MemberProfile struct {
	ID             string     `json:"id"`
	Handle         string     `json:"handle,omitempty"`
	Name           string     `json:"name"`
	Avatar         string     `json:"avatar,omitempty"`
	AgentKind      string     `json:"agent_kind"`
	Model          string     `json:"model,omitempty"`
	ThoughtLevel   string     `json:"thought_level,omitempty"`
	PermissionMode string     `json:"permission_mode,omitempty"`
	Kind           MemberKind `json:"kind,omitempty"`
	RoleKind       RoleKind   `json:"role_kind,omitempty"`
	Remote         string     `json:"remote,omitempty"`
	WorkDir        string     `json:"work_dir,omitempty"`
	Role           string     `json:"role,omitempty"`
	Persona        string     `json:"persona,omitempty"`
	SkillMode      SkillMode  `json:"skill_mode,omitempty"`
	Skills         []string   `json:"skills,omitempty"`
	AutoApprove    bool       `json:"auto_approve,omitempty"`
	CompactPercent int        `json:"compact_percent,omitempty"`
	BillionContext bool       `json:"billion_context,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

func initProfilesSchema(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS member_profiles (
		id TEXT PRIMARY KEY,
		handle TEXT NOT NULL DEFAULT '',
		name TEXT NOT NULL,
		avatar TEXT NOT NULL DEFAULT '',
		agent_kind TEXT NOT NULL,
		model TEXT NOT NULL DEFAULT '',
		thought_level TEXT NOT NULL DEFAULT '',
		permission_mode TEXT NOT NULL DEFAULT '',
		kind TEXT NOT NULL DEFAULT 'exec',
		role_kind TEXT NOT NULL DEFAULT '',
		remote TEXT NOT NULL DEFAULT '',
		work_dir TEXT NOT NULL DEFAULT '',
		role TEXT NOT NULL DEFAULT '',
		persona TEXT NOT NULL DEFAULT '',
		skill_mode TEXT NOT NULL DEFAULT '',
		skills_json TEXT NOT NULL DEFAULT '[]',
		auto_approve INTEGER NOT NULL DEFAULT 0,
		compact_percent INTEGER NOT NULL DEFAULT 0,
		billion_context INTEGER NOT NULL DEFAULT 0,
		created_at INTEGER NOT NULL,
		updated_at INTEGER NOT NULL
	);`)
	if err != nil {
		return fmt.Errorf("channels: init member_profiles: %w", err)
	}
	if err := migrateColumns(db, "member_profiles", map[string]string{
		"handle":          "TEXT NOT NULL DEFAULT ''",
		"compact_percent": "INTEGER NOT NULL DEFAULT 0",
		"billion_context": "INTEGER NOT NULL DEFAULT 0",
	}); err != nil {
		return err
	}
	return nil
}

func encodeProfileOverrides(ov map[string]bool) string {
	if len(ov) == 0 {
		return "{}"
	}
	clean := make(map[string]bool, len(ov))
	for k, v := range ov {
		if v && strings.TrimSpace(k) != "" {
			clean[k] = true
		}
	}
	if len(clean) == 0 {
		return "{}"
	}
	b, err := json.Marshal(clean)
	if err != nil {
		return "{}"
	}
	return string(b)
}

func decodeProfileOverrides(raw string) map[string]bool {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "{}" || raw == "null" {
		return nil
	}
	var out map[string]bool
	if json.Unmarshal([]byte(raw), &out) != nil || len(out) == 0 {
		return nil
	}
	return out
}

// applyProfile merges p's fields onto m for every field not overridden locally.
// Handle, ChannelID, ID, and Enabled always stay scoped to the channel member.
func applyProfile(m Member, p MemberProfile) Member {
	ov := m.ProfileOverrides
	if !ov["display_name"] && strings.TrimSpace(p.Name) != "" {
		m.DisplayName = p.Name
	}
	if !ov["avatar"] {
		m.Avatar = p.Avatar
	}
	if !ov["agent_kind"] && strings.TrimSpace(p.AgentKind) != "" {
		m.AgentKind = p.AgentKind
	}
	if !ov["model"] {
		m.Model = p.Model
	}
	if !ov["thought_level"] {
		m.ThoughtLevel = p.ThoughtLevel
	}
	if !ov["permission_mode"] {
		m.PermissionMode = p.PermissionMode
	}
	if !ov["kind"] {
		m.Kind = NormalizeMemberKind(p.Kind)
	}
	if !ov["role_kind"] {
		m.RoleKind = NormalizeRoleKind(p.RoleKind)
	}
	if !ov["remote"] {
		m.Remote = p.Remote
	}
	if !ov["work_dir"] && strings.TrimSpace(p.WorkDir) != "" {
		m.WorkDir = p.WorkDir
	}
	if !ov["role"] {
		m.Role = p.Role
	}
	if !ov["persona"] {
		m.Persona = p.Persona
	}
	if !ov["skill_mode"] {
		m.SkillMode = p.SkillMode
	}
	if !ov["skills"] {
		m.Skills = append([]string(nil), p.Skills...)
	}
	if !ov["auto_approve"] {
		m.AutoApprove = p.AutoApprove
	}
	if !ov["compact_percent"] {
		m.CompactPercent = NormalizeCompactPercent(p.CompactPercent)
	}
	if !ov["billion_context"] {
		m.BillionContext = p.BillionContext
	}
	return m
}

// ComputeProfileOverrides returns the set of profile field keys where m differs
// from p so channel-local customizations survive future profile updates.
func ComputeProfileOverrides(m Member, p MemberProfile) map[string]bool {
	ov := map[string]bool{}
	if strings.TrimSpace(m.DisplayName) != strings.TrimSpace(p.Name) {
		ov["display_name"] = true
	}
	if m.Avatar != p.Avatar {
		ov["avatar"] = true
	}
	if strings.TrimSpace(m.AgentKind) != strings.TrimSpace(p.AgentKind) {
		ov["agent_kind"] = true
	}
	if strings.TrimSpace(m.Model) != strings.TrimSpace(p.Model) {
		ov["model"] = true
	}
	if strings.TrimSpace(m.ThoughtLevel) != strings.TrimSpace(p.ThoughtLevel) {
		ov["thought_level"] = true
	}
	if m.PermissionMode != p.PermissionMode {
		ov["permission_mode"] = true
	}
	if NormalizeMemberKind(m.Kind) != NormalizeMemberKind(p.Kind) {
		ov["kind"] = true
	}
	if NormalizeRoleKind(m.RoleKind) != NormalizeRoleKind(p.RoleKind) {
		ov["role_kind"] = true
	}
	if strings.TrimSpace(m.Remote) != strings.TrimSpace(p.Remote) {
		ov["remote"] = true
	}
	if strings.TrimSpace(m.WorkDir) != strings.TrimSpace(p.WorkDir) {
		ov["work_dir"] = true
	}
	if strings.TrimSpace(m.Role) != strings.TrimSpace(p.Role) {
		ov["role"] = true
	}
	if m.Persona != p.Persona {
		ov["persona"] = true
	}
	if m.SkillMode != p.SkillMode {
		ov["skill_mode"] = true
	}
	if !slices.Equal(CleanSkills(m.Skills), CleanSkills(p.Skills)) {
		ov["skills"] = true
	}
	if m.AutoApprove != p.AutoApprove {
		ov["auto_approve"] = true
	}
	if NormalizeCompactPercent(m.CompactPercent) != NormalizeCompactPercent(p.CompactPercent) {
		ov["compact_percent"] = true
	}
	if m.BillionContext != p.BillionContext {
		ov["billion_context"] = true
	}
	if len(ov) == 0 {
		return nil
	}
	return ov
}

// CreateMemberProfile inserts a new global member profile.
func (s *Store) CreateMemberProfile(p MemberProfile) (MemberProfile, error) {
	p.Name = strings.TrimSpace(p.Name)
	p.AgentKind = strings.TrimSpace(p.AgentKind)
	if p.Name == "" {
		return MemberProfile{}, errors.New("channels: profile name is required")
	}
	if p.AgentKind == "" {
		return MemberProfile{}, errors.New("channels: profile agent_kind is required")
	}
	if p.ID == "" {
		p.ID = newID("prof")
	}
	p.Handle = NormalizeHandle(p.Handle)
	if p.Handle == "" {
		p.Handle = NormalizeHandle(p.Name)
	}
	p.Kind = NormalizeMemberKind(p.Kind)
	p.RoleKind = NormalizeRoleKind(p.RoleKind)
	p.Model = strings.TrimSpace(p.Model)
	p.ThoughtLevel = strings.TrimSpace(p.ThoughtLevel)
	p.Remote = strings.TrimSpace(p.Remote)
	p.WorkDir = strings.TrimSpace(p.WorkDir)
	p.Role = strings.TrimSpace(p.Role)
	p.Skills = CleanSkills(p.Skills)
	p.CompactPercent = NormalizeCompactPercent(p.CompactPercent)
	skillsJSON, _ := json.Marshal(p.Skills)
	now := time.Now().UnixMilli()
	p.CreatedAt = time.UnixMilli(now)
	p.UpdatedAt = p.CreatedAt

	_, err := s.db.Exec(
		`INSERT INTO member_profiles(
			id, handle, name, avatar, agent_kind, model, thought_level, permission_mode, kind, role_kind, remote, work_dir,
			role, persona, skill_mode, skills_json, auto_approve, compact_percent, billion_context, created_at, updated_at
		) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.ID, p.Handle, p.Name, p.Avatar, p.AgentKind, p.Model, p.ThoughtLevel, p.PermissionMode,
		string(p.Kind), string(p.RoleKind), p.Remote, p.WorkDir, p.Role, p.Persona,
		string(p.SkillMode), string(skillsJSON), boolInt(p.AutoApprove), p.CompactPercent, boolInt(p.BillionContext), now, now,
	)
	if err != nil {
		return MemberProfile{}, fmt.Errorf("channels: insert member profile: %w", err)
	}
	return p, nil
}

// UpdateMemberProfile updates a global profile and bumps roster_version on every
// channel referencing it so active sessions refresh their context on the next turn.
func (s *Store) UpdateMemberProfile(p MemberProfile) (MemberProfile, error) {
	p.ID = strings.TrimSpace(p.ID)
	p.Name = strings.TrimSpace(p.Name)
	p.AgentKind = strings.TrimSpace(p.AgentKind)
	if p.ID == "" || p.Name == "" || p.AgentKind == "" {
		return MemberProfile{}, errors.New("channels: profile id, name and agent_kind are required")
	}
	p.Handle = NormalizeHandle(p.Handle)
	if p.Handle == "" {
		p.Handle = NormalizeHandle(p.Name)
	}
	p.Kind = NormalizeMemberKind(p.Kind)
	p.RoleKind = NormalizeRoleKind(p.RoleKind)
	p.Model = strings.TrimSpace(p.Model)
	p.ThoughtLevel = strings.TrimSpace(p.ThoughtLevel)
	p.Remote = strings.TrimSpace(p.Remote)
	p.WorkDir = strings.TrimSpace(p.WorkDir)
	p.Role = strings.TrimSpace(p.Role)
	p.Skills = CleanSkills(p.Skills)
	p.CompactPercent = NormalizeCompactPercent(p.CompactPercent)
	skillsJSON, _ := json.Marshal(p.Skills)
	now := time.Now().UnixMilli()

	tx, err := s.db.Begin()
	if err != nil {
		return MemberProfile{}, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(
		`UPDATE member_profiles
		 SET handle=?, name=?, avatar=?, agent_kind=?, model=?, thought_level=?, permission_mode=?, kind=?, role_kind=?, remote=?, work_dir=?,
		     role=?, persona=?, skill_mode=?, skills_json=?, auto_approve=?, compact_percent=?, billion_context=?, updated_at=?
		 WHERE id=?`,
		p.Handle, p.Name, p.Avatar, p.AgentKind, p.Model, p.ThoughtLevel, p.PermissionMode,
		string(p.Kind), string(p.RoleKind), p.Remote, p.WorkDir, p.Role, p.Persona,
		string(p.SkillMode), string(skillsJSON), boolInt(p.AutoApprove), p.CompactPercent, boolInt(p.BillionContext), now, p.ID,
	)
	if err != nil {
		return MemberProfile{}, fmt.Errorf("channels: update member profile: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return MemberProfile{}, ErrNotFound
	}
	if _, err := tx.Exec(
		`UPDATE channels SET roster_version=roster_version+1, updated_at=?
		 WHERE id IN (SELECT DISTINCT channel_id FROM channel_members WHERE profile_id=?)`,
		now, p.ID,
	); err != nil {
		return MemberProfile{}, fmt.Errorf("channels: bump roster for profile: %w", err)
	}
	// A DM's cached title follows its bot's resolved label; keep it in step so
	// the conversation list and pinned grid update when the profile is renamed.
	dmNames := map[string]string{}
	rows, err := tx.Query(
		`SELECT c.id, m.display_name, m.handle, m.overrides_json
		 FROM channels c JOIN channel_members m ON m.channel_id = c.id
		 WHERE c.kind=? AND m.profile_id=?
		 ORDER BY m.created_at ASC, m.rowid ASC`,
		string(ChannelDM), p.ID,
	)
	if err != nil {
		return MemberProfile{}, fmt.Errorf("channels: list linked dm names: %w", err)
	}
	for rows.Next() {
		var channelID, displayName, handle, overridesJSON string
		if err := rows.Scan(&channelID, &displayName, &handle, &overridesJSON); err != nil {
			rows.Close()
			return MemberProfile{}, fmt.Errorf("channels: scan linked dm name: %w", err)
		}
		name := p.Name
		if decodeProfileOverrides(overridesJSON)["display_name"] {
			name = strings.TrimSpace(displayName)
			if name == "" {
				name = strings.TrimSpace(handle)
			}
		}
		if name != "" {
			dmNames[channelID] = name
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return MemberProfile{}, fmt.Errorf("channels: list linked dm names: %w", err)
	}
	rows.Close()
	for channelID, name := range dmNames {
		if _, err := tx.Exec(`UPDATE channels SET name=? WHERE id=?`, name, channelID); err != nil {
			return MemberProfile{}, fmt.Errorf("channels: sync dm name: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return MemberProfile{}, err
	}
	return s.GetMemberProfile(p.ID)
}

// DeleteMemberProfile freezes every linked member's resolved values onto its
// channel row, unbinds profile_id/overrides_json, and deletes the profile.
func (s *Store) DeleteMemberProfile(id string) error {
	prof, err := s.GetMemberProfile(id)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	rows, err := tx.Query(
		`SELECT id, channel_id, handle, display_name, avatar, agent_kind, model, thought_level, permission_mode, kind, role_kind, remote, work_dir,
		        role, persona, skills_json, skill_mode, auto_approve, compact_percent, billion_context, enabled, overrides_json
		 FROM channel_members WHERE profile_id=?`, id,
	)
	if err != nil {
		return err
	}
	var linked []Member
	for rows.Next() {
		var m Member
		var memberKind, roleKind, skillsJSON, ovJSON string
		var autoApprove, biliCtx, enabled int
		if err := rows.Scan(
			&m.ID, &m.ChannelID, &m.Handle, &m.DisplayName, &m.Avatar, &m.AgentKind, &m.Model, &m.ThoughtLevel, &m.PermissionMode,
			&memberKind, &roleKind, &m.Remote, &m.WorkDir, &m.Role, &m.Persona, &skillsJSON, &m.SkillMode, &autoApprove, &m.CompactPercent, &biliCtx, &enabled, &ovJSON,
		); err != nil {
			rows.Close()
			return err
		}
		_ = json.Unmarshal([]byte(skillsJSON), &m.Skills)
		m.Kind = NormalizeMemberKind(MemberKind(memberKind))
		m.RoleKind = NormalizeRoleKind(RoleKind(roleKind))
		m.AutoApprove = autoApprove != 0
		m.CompactPercent = NormalizeCompactPercent(m.CompactPercent)
		m.BillionContext = biliCtx != 0
		m.Enabled = enabled != 0
		m.ProfileOverrides = decodeProfileOverrides(ovJSON)
		linked = append(linked, applyProfile(m, prof))
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	now := time.Now().UnixMilli()
	for _, m := range linked {
		skillsJSON, _ := json.Marshal(CleanSkills(m.Skills))
		if _, err := tx.Exec(
			`UPDATE channel_members
			 SET display_name=?, avatar=?, agent_kind=?, model=?, thought_level=?, permission_mode=?, kind=?, role_kind=?, remote=?, work_dir=?,
			     role=?, persona=?, skills_json=?, skill_mode=?, auto_approve=?, compact_percent=?, billion_context=?, profile_id='', overrides_json='{}', updated_at=?
			 WHERE id=?`,
			m.DisplayName, m.Avatar, m.AgentKind, m.Model, m.ThoughtLevel, m.PermissionMode, string(m.Kind), string(m.RoleKind),
			m.Remote, m.WorkDir, m.Role, m.Persona, string(skillsJSON), string(m.SkillMode), boolInt(m.AutoApprove), NormalizeCompactPercent(m.CompactPercent), boolInt(m.BillionContext), now, m.ID,
		); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM member_profiles WHERE id=?`, id); err != nil {
		return fmt.Errorf("channels: delete member profile: %w", err)
	}
	return tx.Commit()
}

// GetMemberProfile loads one global member profile by ID.
func (s *Store) GetMemberProfile(id string) (MemberProfile, error) {
	var p MemberProfile
	var memberKind, roleKind, skillsJSON, skillMode string
	var autoApprove, biliCtx int
	var created, updated int64
	err := s.db.QueryRow(
		`SELECT id, handle, name, avatar, agent_kind, model, thought_level, permission_mode, kind, role_kind, remote, work_dir,
		        role, persona, skill_mode, skills_json, auto_approve, compact_percent, billion_context, created_at, updated_at
		 FROM member_profiles WHERE id=?`, id,
	).Scan(
		&p.ID, &p.Handle, &p.Name, &p.Avatar, &p.AgentKind, &p.Model, &p.ThoughtLevel, &p.PermissionMode,
		&memberKind, &roleKind, &p.Remote, &p.WorkDir, &p.Role, &p.Persona, &skillMode, &skillsJSON, &autoApprove, &p.CompactPercent, &biliCtx, &created, &updated,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return MemberProfile{}, ErrNotFound
	}
	if err != nil {
		return MemberProfile{}, fmt.Errorf("channels: get member profile: %w", err)
	}
	_ = json.Unmarshal([]byte(skillsJSON), &p.Skills)
	p.Kind = NormalizeMemberKind(MemberKind(memberKind))
	p.RoleKind = NormalizeRoleKind(RoleKind(roleKind))
	p.SkillMode = SkillMode(skillMode)
	p.AutoApprove = autoApprove != 0
	p.CompactPercent = NormalizeCompactPercent(p.CompactPercent)
	p.BillionContext = biliCtx != 0
	p.CreatedAt = time.UnixMilli(created)
	p.UpdatedAt = time.UnixMilli(updated)
	return p, nil
}

// ListMemberProfiles returns all global member profiles ordered by name.
func (s *Store) ListMemberProfiles() ([]MemberProfile, error) {
	rows, err := s.db.Query(
		`SELECT id, handle, name, avatar, agent_kind, model, thought_level, permission_mode, kind, role_kind, remote, work_dir,
		        role, persona, skill_mode, skills_json, auto_approve, compact_percent, billion_context, created_at, updated_at
		 FROM member_profiles ORDER BY LOWER(name) ASC, created_at ASC`,
	)
	if err != nil {
		return nil, fmt.Errorf("channels: list member profiles: %w", err)
	}
	defer rows.Close()
	var out []MemberProfile
	for rows.Next() {
		var p MemberProfile
		var memberKind, roleKind, skillsJSON, skillMode string
		var autoApprove, biliCtx int
		var created, updated int64
		if err := rows.Scan(
			&p.ID, &p.Handle, &p.Name, &p.Avatar, &p.AgentKind, &p.Model, &p.ThoughtLevel, &p.PermissionMode,
			&memberKind, &roleKind, &p.Remote, &p.WorkDir, &p.Role, &p.Persona, &skillMode, &skillsJSON, &autoApprove, &p.CompactPercent, &biliCtx, &created, &updated,
		); err != nil {
			return nil, fmt.Errorf("channels: scan member profile: %w", err)
		}
		_ = json.Unmarshal([]byte(skillsJSON), &p.Skills)
		p.Kind = NormalizeMemberKind(MemberKind(memberKind))
		p.RoleKind = NormalizeRoleKind(RoleKind(roleKind))
		p.SkillMode = SkillMode(skillMode)
		p.AutoApprove = autoApprove != 0
		p.CompactPercent = NormalizeCompactPercent(p.CompactPercent)
		p.BillionContext = biliCtx != 0
		p.CreatedAt = time.UnixMilli(created)
		p.UpdatedAt = time.UnixMilli(updated)
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) loadProfileMap() map[string]MemberProfile {
	list, err := s.ListMemberProfiles()
	if err != nil || len(list) == 0 {
		return nil
	}
	out := make(map[string]MemberProfile, len(list))
	for _, p := range list {
		out[p.ID] = p
	}
	return out
}

// PromoteMemberToProfile creates a global MemberProfile from an existing channel
// member and binds the member back to that profile with no local overrides.
func (s *Store) PromoteMemberToProfile(memberID, name string) (MemberProfile, Member, error) {
	m, err := s.GetMember(memberID)
	if err != nil {
		return MemberProfile{}, Member{}, err
	}
	if strings.TrimSpace(name) == "" {
		name = m.Label()
	}
	prof, err := s.CreateMemberProfile(MemberProfile{
		Handle:         m.Handle,
		Name:           name,
		Avatar:         m.Avatar,
		AgentKind:      m.AgentKind,
		Model:          m.Model,
		ThoughtLevel:   m.ThoughtLevel,
		PermissionMode: m.PermissionMode,
		Kind:           m.Kind,
		RoleKind:       m.RoleKind,
		Remote:         m.Remote,
		WorkDir:        m.WorkDir,
		Role:           m.Role,
		Persona:        m.Persona,
		SkillMode:      m.EffectiveSkillMode(),
		Skills:         append([]string(nil), m.Skills...),
		AutoApprove:    m.AutoApprove,
		CompactPercent: m.CompactPercent,
		BillionContext: m.BillionContext,
	})
	if err != nil {
		return MemberProfile{}, Member{}, err
	}
	m.ProfileID = prof.ID
	m.ProfileOverrides = nil
	updated, _, err := s.UpdateMember(m)
	if err != nil {
		return MemberProfile{}, Member{}, err
	}
	return prof, updated, nil
}

// EnsureAllMembersHaveProfiles upgrades any channel or DM member without a
// profile_id into a global MemberProfile (reusing an existing matching profile
// when available) and links dm_profile_id on DM channels.
func (s *Store) EnsureAllMembersHaveProfiles() error {
	profiles, err := s.ListMemberProfiles()
	if err != nil {
		return err
	}
	sigOf := func(handle, agent, remote, workDir string) string {
		return strings.ToLower(strings.TrimSpace(NormalizeHandle(handle)) + "|" +
			strings.TrimSpace(agent) + "|" + strings.TrimSpace(remote) + "|" + strings.TrimSpace(workDir))
	}
	bySig := make(map[string]string, len(profiles)*2)
	for _, p := range profiles {
		if h := NormalizeHandle(p.Handle); h != "" {
			bySig[sigOf(h, p.AgentKind, p.Remote, p.WorkDir)] = p.ID
		}
		if n := NormalizeHandle(p.Name); n != "" {
			bySig[sigOf(n, p.AgentKind, p.Remote, p.WorkDir)] = p.ID
		}
	}

	rows, err := s.db.Query(
		`SELECT m.id, m.channel_id, c.kind, c.dm_profile_id, m.handle, m.display_name, m.avatar, m.agent_kind, m.model,
		        m.thought_level, m.permission_mode, m.kind, m.role_kind, m.remote, m.work_dir, m.role, m.persona,
		        m.skills_json, m.skill_mode, m.auto_approve, m.compact_percent, m.billion_context
		 FROM channel_members m
		 JOIN channels c ON c.id = m.channel_id
		 WHERE m.profile_id = ''`,
	)
	if err != nil {
		return fmt.Errorf("channels: list unlinked members: %w", err)
	}
	type unlinked struct {
		mem         Member
		channelKind ChannelKind
		dmProfileID string
	}
	var list []unlinked
	for rows.Next() {
		var u unlinked
		var chKind, memberKind, roleKind, skillsJSON, skillMode string
		var autoApprove, biliCtx int
		if err := rows.Scan(
			&u.mem.ID, &u.mem.ChannelID, &chKind, &u.dmProfileID, &u.mem.Handle, &u.mem.DisplayName, &u.mem.Avatar,
			&u.mem.AgentKind, &u.mem.Model, &u.mem.ThoughtLevel, &u.mem.PermissionMode, &memberKind, &roleKind,
			&u.mem.Remote, &u.mem.WorkDir, &u.mem.Role, &u.mem.Persona, &skillsJSON, &skillMode,
			&autoApprove, &u.mem.CompactPercent, &biliCtx,
		); err != nil {
			rows.Close()
			return fmt.Errorf("channels: scan unlinked member: %w", err)
		}
		_ = json.Unmarshal([]byte(skillsJSON), &u.mem.Skills)
		u.channelKind = ChannelKind(chKind)
		u.mem.Kind = NormalizeMemberKind(MemberKind(memberKind))
		u.mem.RoleKind = NormalizeRoleKind(RoleKind(roleKind))
		u.mem.SkillMode = SkillMode(skillMode)
		u.mem.AutoApprove = autoApprove != 0
		u.mem.CompactPercent = NormalizeCompactPercent(u.mem.CompactPercent)
		u.mem.BillionContext = biliCtx != 0
		list = append(list, u)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(list) == 0 {
		return nil
	}

	now := time.Now().UnixMilli()
	for _, u := range list {
		m := u.mem
		sigH := sigOf(m.Handle, m.AgentKind, m.Remote, m.WorkDir)
		sigN := sigOf(m.Label(), m.AgentKind, m.Remote, m.WorkDir)
		profID := bySig[sigH]
		if profID == "" {
			profID = bySig[sigN]
		}
		if profID == "" {
			name := strings.TrimSpace(m.Label())
			if name == "" {
				name = m.Handle
			}
			prof, err := s.CreateMemberProfile(MemberProfile{
				Handle:         m.Handle,
				Name:           name,
				Avatar:         m.Avatar,
				AgentKind:      m.AgentKind,
				Model:          m.Model,
				ThoughtLevel:   m.ThoughtLevel,
				PermissionMode: m.PermissionMode,
				Kind:           m.Kind,
				RoleKind:       m.RoleKind,
				Remote:         m.Remote,
				WorkDir:        m.WorkDir,
				Role:           m.Role,
				Persona:        m.Persona,
				SkillMode:      m.EffectiveSkillMode(),
				Skills:         append([]string(nil), m.Skills...),
				AutoApprove:    m.AutoApprove,
				CompactPercent: m.CompactPercent,
				BillionContext: m.BillionContext,
			})
			if err != nil {
				return err
			}
			profID = prof.ID
			bySig[sigH] = profID
			bySig[sigN] = profID
		}
		if _, err := s.db.Exec(
			`UPDATE channel_members SET profile_id=?, overrides_json='{}', updated_at=? WHERE id=?`,
			profID, now, m.ID,
		); err != nil {
			return fmt.Errorf("channels: link member profile: %w", err)
		}
		if u.channelKind == ChannelDM && strings.TrimSpace(u.dmProfileID) == "" {
			if _, err := s.db.Exec(
				`UPDATE channels SET dm_profile_id=?, updated_at=? WHERE id=?`,
				profID, now, m.ChannelID,
			); err != nil {
				return fmt.Errorf("channels: link dm profile: %w", err)
			}
		}
	}
	return nil
}
