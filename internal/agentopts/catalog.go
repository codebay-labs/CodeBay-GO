// Package agentopts holds the daemon-owned Agent Catalog / Member Options wire
// shapes and merge rules shared by the daemon, the mobile bridge and the
// desktop app. Keeping them in one leaf package makes the daemon the single
// writer of cached catalogs while thin clients stay free of ACP internals.
package agentopts

import (
	"strings"
	"time"
	"unicode/utf8"

	"github.com/codebay-labs/codebay-go/internal/acp"
)

const (
	// FreshFor is how long a cover catalog stays usable before a session must
	// pre-start to learn the menus again.
	FreshFor = 15 * time.Minute
	// MaxWorkspaces caps workspace options returned to thin clients.
	MaxWorkspaces = 200
	// MaxHosts caps known execution hosts returned to thin clients.
	MaxHosts = 100
	// MaxSkills caps discovered skills returned to thin clients.
	MaxSkills = 200
	// MaxSkillDescBytes caps descriptions embedded in option payloads.
	MaxSkillDescBytes = 256
	// TableMemberOptions stores merged per-(remote, kind) option catalogs.
	TableMemberOptions = "member-options"
	// TableCatalog stores per-(remote, kind, work_dir) cover catalogs.
	TableCatalog = "catalog"
	// TableMemberAgents stores cached per-host installed agent engines.
	TableMemberAgents = "channel-agents"
	// TableQuotaSnapshot is reserved for the quota coordinator; the generic
	// cache RPCs must never read or write it.
	TableQuotaSnapshot = "quota_snap_v4"
	// MaxCacheValueBytes caps one generic cache value so a response never
	// approaches the 4 MiB IPC frame limit.
	MaxCacheValueBytes = 3 << 20
)

// Catalog is the menu config a session learned (or a cover session cached) for
// one agent kind and workspace. It is persisted in the daemon remote cache.
type Catalog struct {
	At            int64                        `json:"at"`
	Config        []acp.ConfigOption           `json:"config"`
	Modes         []acp.ModeOption             `json:"modes"`
	CurrentMode   string                       `json:"current_mode"`
	Commands      []acp.Command                `json:"commands"`
	ModelThoughts map[string][]acp.ConfigValue `json:"model_thoughts,omitempty"`
}

// MemberOptionsKey builds the cache key for a (remote, agent kind) catalog.
func MemberOptionsKey(remote, kind string) string {
	return strings.TrimSpace(remote) + "|" + strings.TrimSpace(kind)
}

// CatalogKey builds the cache key for a (remote, agent kind, work dir) cover
// catalog.
func CatalogKey(remote, kind, dir string) string {
	return strings.TrimSpace(remote) + "|" + strings.TrimSpace(kind) + "|" + strings.TrimSpace(dir)
}

// Usable reports whether the catalog carries any selectable menu.
func (c Catalog) Usable() bool {
	return len(c.Config) > 0 || len(c.Modes) > 0
}

// Fresh reports whether the catalog was learned within FreshFor.
func (c Catalog) Fresh(now time.Time) bool {
	if c.At <= 0 {
		return false
	}
	return now.Sub(time.Unix(c.At, 0)) <= FreshFor
}

// Merge folds fresh options into a previously cached catalog while preserving
// per-model thought levels learned across models. It is the only catalog merge
// implementation; the daemon owns it and thin clients call RPCs instead.
func Merge(prev, next Catalog) Catalog {
	out := prev
	if next.At > 0 {
		out.At = next.At
	} else if out.At == 0 {
		out.At = time.Now().Unix()
	}
	if len(next.Config) > 0 {
		out.Config = next.Config
	}
	if len(next.Modes) > 0 {
		out.Modes = next.Modes
		out.CurrentMode = next.CurrentMode
	} else if _, hasModeCfg := acp.FindConfig(next.Config, "mode"); hasModeCfg {
		out.Modes = nil
		out.CurrentMode = next.CurrentMode
	}
	if len(next.Commands) > 0 {
		out.Commands = next.Commands
	}
	if len(prev.ModelThoughts) > 0 || len(next.ModelThoughts) > 0 {
		merged := make(map[string][]acp.ConfigValue, len(prev.ModelThoughts)+len(next.ModelThoughts))
		for k, v := range prev.ModelThoughts {
			merged[k] = append([]acp.ConfigValue(nil), v...)
		}
		for k, v := range next.ModelThoughts {
			merged[k] = append([]acp.ConfigValue(nil), v...)
		}
		out.ModelThoughts = merged
	}
	if modelOpt, ok := acp.FindConfig(next.Config, "model"); ok && modelOpt.CurrentValue != "" {
		if thoughtOpt, ok := acp.FindConfig(next.Config, "thought_level"); ok && len(thoughtOpt.Options) > 0 {
			if out.ModelThoughts == nil {
				out.ModelThoughts = map[string][]acp.ConfigValue{}
			}
			out.ModelThoughts[modelOpt.CurrentValue] = append([]acp.ConfigValue(nil), thoughtOpt.Options...)
		}
	}
	return out
}

// LoadMerged combines the persistent per-(remote, kind) catalog with a newer
// per-workspace cover catalog. memberOK/coverOK report whether each cache entry
// decoded into a usable catalog.
func LoadMerged(member Catalog, memberOK bool, cover Catalog, coverOK bool) (Catalog, bool) {
	out, ok := member, memberOK
	if coverOK && len(cover.Config) > 0 && (!ok || cover.At > out.At) {
		out = Merge(out, cover)
		ok = true
	}
	return out, ok
}

// ClipText trims raw to at most limit bytes on a rune boundary, appending an
// ellipsis when truncated. Mirrors the bridge's historical text clipping.
func ClipText(raw string, limit int) string {
	if raw == "" || limit <= 0 {
		return ""
	}
	s := strings.ToValidUTF8(raw, "")
	if len(s) <= limit {
		return s
	}
	end := limit
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end] + "…"
}

// ChoiceOptionsFromConfig converts ACP config values into wire choices.
func ChoiceOptionsFromConfig(values []acp.ConfigValue) []ChoiceOption {
	if len(values) == 0 {
		return []ChoiceOption{}
	}
	out := make([]ChoiceOption, 0, len(values))
	for _, v := range values {
		name := strings.TrimSpace(v.Name)
		if name == "" {
			name = acp.HumanValue(v.Value)
		}
		out = append(out, ChoiceOption{
			Value:       v.Value,
			Name:        name,
			Description: ClipText(strings.TrimSpace(v.Description), MaxSkillDescBytes),
			Group:       strings.TrimSpace(firstNonEmpty(v.GroupName, v.Group)),
		})
	}
	return out
}

// ModeChoices extracts permission-mode choices and the current selection.
func ModeChoices(config []acp.ConfigOption, modes []acp.ModeOption, currentMode string) ([]ChoiceOption, string) {
	for _, opt := range config {
		if (opt.Category == "mode" || opt.ID == "mode") && len(opt.Options) > 0 {
			return ChoiceOptionsFromConfig(opt.Options), opt.CurrentValue
		}
	}
	if len(modes) > 0 {
		out := make([]ChoiceOption, 0, len(modes))
		for _, m := range modes {
			name := strings.TrimSpace(m.Name)
			if name == "" {
				name = acp.HumanValue(m.ID)
			}
			out = append(out, ChoiceOption{
				Value:       m.ID,
				Name:        name,
				Description: ClipText(strings.TrimSpace(m.Description), MaxSkillDescBytes),
			})
		}
		return out, currentMode
	}
	return []ChoiceOption{}, currentMode
}

// Thoughts returns the thought-level choices for the selected model plus the
// full per-model map preserved across sessions.
func Thoughts(cat Catalog, selectedModel string) ([]ChoiceOption, map[string][]ChoiceOption) {
	var modelThoughts map[string][]ChoiceOption
	if len(cat.ModelThoughts) > 0 {
		modelThoughts = make(map[string][]ChoiceOption, len(cat.ModelThoughts))
		for k, opts := range cat.ModelThoughts {
			modelThoughts[k] = ChoiceOptionsFromConfig(opts)
		}
	}
	selected := strings.TrimSpace(selectedModel)
	if selected != "" && len(cat.ModelThoughts[selected]) > 0 {
		return ChoiceOptionsFromConfig(cat.ModelThoughts[selected]), modelThoughts
	}
	thoughtOpt, _ := acp.FindConfig(cat.Config, "thought_level")
	return ChoiceOptionsFromConfig(thoughtOpt.Options), modelThoughts
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}
