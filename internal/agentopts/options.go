package agentopts

// OptionsRequest captures the parameters for the daemon's agent.options RPC
// (and the GET /v1/member-options query on the mobile bridge).
type OptionsRequest struct {
	Remote    string `json:"remote,omitempty"`
	AgentKind string `json:"agent_kind,omitempty"`
	WorkDir   string `json:"work_dir,omitempty"`
	Model     string `json:"model,omitempty"`
	Refresh   bool   `json:"refresh,omitempty"`
}

// WorkspaceOption describes one registered desktop workspace.
type WorkspaceOption struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Path   string `json:"path"`
	Remote string `json:"remote,omitempty"`
}

// HostOption summarizes one known execution host (local or SSH).
type HostOption struct {
	Host         string `json:"host"`
	Connected    bool   `json:"connected"`
	Reconnecting bool   `json:"reconnecting,omitempty"`
	Error        string `json:"error,omitempty"`
}

// EngineOption describes one built-in agent engine and whether it is detected.
type EngineOption struct {
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Installed bool   `json:"installed"`
}

// BiliOptionStatus reports context-engine readiness for the requested host.
type BiliOptionStatus struct {
	ContextEngine  string `json:"context_engine,omitempty"`
	NodeInstalled  bool   `json:"node_installed,omitempty"`
	BiliInstalled  bool   `json:"bili_installed,omitempty"`
	Ready          bool   `json:"ready,omitempty"`
	Running        bool   `json:"running,omitempty"`
	EffectiveReady bool   `json:"effective_ready,omitempty"`
	Unknown        bool   `json:"unknown,omitempty"`
}

// ChoiceOption is one model, thinking-level, or permission-mode choice.
type ChoiceOption struct {
	Value       string `json:"value"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Group       string `json:"group,omitempty"`
}

// SkillOption describes one discovered agent skill.
type SkillOption struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Scope       string `json:"scope,omitempty"`
}

// OptionsResponse is the payload of agent.options and GET /v1/member-options.
type OptionsResponse struct {
	Remote        string                    `json:"remote,omitempty"`
	AgentKind     string                    `json:"agent_kind,omitempty"`
	WorkDir       string                    `json:"work_dir,omitempty"`
	Workspaces    []WorkspaceOption         `json:"workspaces"`
	Hosts         []HostOption              `json:"hosts"`
	Engines       []EngineOption            `json:"engines"`
	EnginesCached bool                      `json:"engines_cached,omitempty"`
	Bili          BiliOptionStatus          `json:"bili"`
	Models        []ChoiceOption            `json:"models"`
	Thoughts      []ChoiceOption            `json:"thoughts"`
	ModelThoughts map[string][]ChoiceOption `json:"model_thoughts,omitempty"`
	Modes         []ChoiceOption            `json:"modes"`
	CurrentMode   string                    `json:"current_mode,omitempty"`
	Skills        []SkillOption             `json:"skills"`
	CatalogAt     int64                     `json:"catalog_at,omitempty"`
	Cached        bool                      `json:"cached,omitempty"`
	Refreshed     bool                      `json:"refreshed,omitempty"`
	RefreshError  string                    `json:"refresh_error,omitempty"`
}

// EngineSpec describes a built-in engine independent of the launcher package so
// this package stays free of launch dependencies.
type EngineSpec struct {
	Kind string
	Name string
}

// BuildEngineOptions lists built-in engines in menu order and marks which are
// detected on the requested host.
func BuildEngineOptions(installed map[string]string, builtins []EngineSpec) []EngineOption {
	out := make([]EngineOption, 0, len(builtins))
	for _, b := range builtins {
		_, ok := installed[b.Kind]
		out = append(out, EngineOption{Kind: b.Kind, Name: b.Name, Installed: ok})
	}
	return out
}

// CatalogGetParams are the parameters of agent.catalog.get.
type CatalogGetParams struct {
	Remote    string `json:"remote,omitempty"`
	AgentKind string `json:"agent_kind,omitempty"`
	WorkDir   string `json:"work_dir,omitempty"`
	FreshOnly bool   `json:"fresh_only,omitempty"`
	// CoverOnly restricts the lookup to the per-workspace cover catalog and
	// never falls back to the shared member options. Cover pre-start uses it
	// so one workspace's menus cannot leak into another.
	CoverOnly bool `json:"cover_only,omitempty"`
}

// CatalogGetResult is the response of agent.catalog.get.
type CatalogGetResult struct {
	Catalog Catalog `json:"catalog"`
	Cached  bool    `json:"cached"`
	Fresh   bool    `json:"fresh"`
}

// CatalogSaveParams are the parameters of agent.catalog.save.
type CatalogSaveParams struct {
	Remote    string  `json:"remote,omitempty"`
	AgentKind string  `json:"agent_kind,omitempty"`
	WorkDir   string  `json:"work_dir,omitempty"`
	Catalog   Catalog `json:"catalog"`
	SaveCover bool    `json:"save_cover,omitempty"`
}

// CatalogSaveResult is the response of agent.catalog.save.
type CatalogSaveResult struct {
	Catalog Catalog `json:"catalog"`
}

// CacheGetParams are the parameters of cache.get.
type CacheGetParams struct {
	Table string `json:"tbl"`
	Key   string `json:"key"`
}

// CacheGetResult is the response of cache.get.
type CacheGetResult struct {
	Value string `json:"value"`
	Found bool   `json:"found"`
}

// CachePutParams are the parameters of cache.put.
type CachePutParams struct {
	Table string `json:"tbl"`
	Key   string `json:"key"`
	Value string `json:"value"`
}

// CacheDeleteParams are the parameters of cache.delete.
type CacheDeleteParams struct {
	Table string `json:"tbl"`
	Key   string `json:"key"`
}

// CacheDeletePrefixParams are the parameters of cache.deletePrefix.
type CacheDeletePrefixParams struct {
	Table  string `json:"tbl"`
	Prefix string `json:"prefix"`
}

// CacheDeletePrefixResult is the response of cache.deletePrefix.
type CacheDeletePrefixResult struct {
	Deleted int `json:"deleted"`
}

// CacheOKResult is the response of cache.put / cache.delete.
type CacheOKResult struct {
	OK bool `json:"ok"`
}
