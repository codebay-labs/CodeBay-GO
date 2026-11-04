package agentadapters

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/agentscan"
	"github.com/codebay-labs/codebay-go/internal/agentsession"
)

// The tokens a user may write in a definition's paths, matching the client's
// spelling so one settings file means the same to both.
const (
	placeholderProject     = "{project}"
	placeholderProjectName = "{project-name}"
	placeholderProjectSlug = "{project-slug}"
	placeholderHome        = "{home}"
)

// CustomScope is how a definition's directory maps onto projects.
type CustomScope string

const (
	// ScopePerProject expects one directory per project.
	ScopePerProject CustomScope = "perProject"
	// ScopeShared lists every session under whichever project is open.
	ScopeShared CustomScope = "shared"
)

// CustomAgentDefinition is a user-defined agent's history location, as data.
// SQLite is carried through untouched: scanning a database is the next batch's
// work, and a definition that sets it scans nothing rather than its files.
type CustomAgentDefinition struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// SessionsDirectory may use the placeholders above.
	SessionsDirectory string          `json:"sessionsDirectory,omitempty"`
	Scope             CustomScope     `json:"scope,omitempty"`
	WatchDirectories  []string        `json:"watchDirectories,omitempty"`
	FileExtensions    []string        `json:"fileExtensions,omitempty"`
	IDFields          []string        `json:"idFields,omitempty"`
	TitleFields       []string        `json:"titleFields,omitempty"`
	SQLite            json.RawMessage `json:"sqlite,omitempty"`
}

// usesSQLite reports whether the history is a database this batch cannot read.
func (d CustomAgentDefinition) usesSQLite() bool {
	return len(d.SQLite) > 0 && string(d.SQLite) != "null"
}

// Custom indexes one user-defined agent through the heuristic scanner.
type Custom struct {
	definition CustomAgentDefinition
	scanner    *agentscan.GenericScanner
}

// NewCustom returns an adapter for one definition.
func NewCustom(definition CustomAgentDefinition) *Custom {
	return &Custom{definition: definition, scanner: agentscan.NewGenericScanner()}
}

// Kind is the custom kind this definition names, or one derived from its name:
// a definition saved without an id still gets a stable kind.
func (c *Custom) Kind() agentsession.AgentKind {
	if c.definition.ID != "" {
		return agentsession.CustomKind(c.definition.ID)
	}
	return agentsession.CustomKind(definitionSlug(c.definition.Name))
}

// definitionSlug is a name's id shape: lowercased, runs of punctuation collapsed
// to one dash, and "agent" when the name holds nothing else.
func definitionSlug(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		if isLetterOrDigit(r) {
			b.WriteRune(r)
			continue
		}
		b.WriteByte('-')
	}
	collapsed := strings.Builder{}
	for _, part := range strings.Split(b.String(), "-") {
		if part == "" {
			continue
		}
		if collapsed.Len() > 0 {
			collapsed.WriteByte('-')
		}
		collapsed.WriteString(part)
	}
	if collapsed.Len() == 0 {
		return "agent"
	}
	return collapsed.String()
}

// Scan reads the directories the definition points at. A definition that names
// no directory reads nothing rather than guessing one.
func (c *Custom) Scan(ctx context.Context, project Project, settings Settings) ([]agentsession.AgentSession, error) {
	// A database-backed agent lists through the SQLite reader, not its folder.
	if c.definition.usesSQLite() {
		return c.scanSQLite(ctx, project, settings)
	}
	targets := c.targets(project, settings)
	sessions := make([]agentsession.AgentSession, 0)
	seen := map[string]bool{}
	for _, target := range targets {
		if err := contextErr(ctx); err != nil {
			return nil, err
		}
		root := resolvePath(target.root)
		if !isDir(root) {
			continue
		}
		found := c.scanner.ScanRecursive(root, agentscan.ScanOptions{
			ProjectID:        normalizeProjectID(project.ID),
			Agent:            c.Kind(),
			IDFields:         []agentscan.IDField{agentscan.IDSessionHeaderID, agentscan.IDSessionID, agentscan.IDID, agentscan.IDFileStemUUID, agentscan.IDFileStem},
			TitleFields:      []agentscan.TitleField{agentscan.TitleTitle, agentscan.TitleSummary, agentscan.TitleFirstUser},
			TimestampFields:  []agentscan.TimestampField{agentscan.TimestampISO8601, agentscan.TimestampUnixMilli, agentscan.TimestampUnixSeconds},
			NamedIDFields:    c.definition.IDFields,
			NamedTitleFields: c.definition.TitleFields,
			FileExtensions:   extensionsOrNil(c.definition.FileExtensions),
			Since:            settings.Since,
		})
		for _, session := range found {
			// A flat target *is* one project's history: siblings are someone
			// else's. Symlinked, because /var and /private/var differ as text.
			if target.flat && !inDirectory(session.FileURL, root) {
				continue
			}
			if seen[session.StableIdentity()] {
				continue
			}
			seen[session.StableIdentity()] = true
			sessions = append(sessions, session)
		}
	}
	sortSessions(sessions)
	return sessions, nil
}

// WatchPaths is each target's fixed prefix: the parent of a per-project
// template is all that exists before a project is chosen.
func (c *Custom) WatchPaths(settings Settings) []string {
	var paths []string
	if directory := c.staticDirectory(settings); directory != "" {
		paths = append(paths, directory)
	}
	for _, template := range c.definition.WatchDirectories {
		if prefix := staticPrefix(template); prefix != "" {
			paths = append(paths, expandHome(prefix, settings.home()))
		}
	}
	return watchList(paths...)
}

type scanTarget struct {
	root string
	// flat means only root's own top level belongs to this project.
	flat bool
}

// targets is the override, a template naming the project, a child named after
// it, then the root itself when transcripts sit directly in it.
func (c *Custom) targets(project Project, settings Settings) []scanTarget {
	template := strings.TrimSpace(c.definition.SessionsDirectory)
	if c.definition.Scope == ScopeShared {
		root := settings.SessionsRoot
		if root == "" && template != "" {
			root = substitute(template, c.values(project, settings))
		}
		if root == "" {
			return nil
		}
		return []scanTarget{{root: canonicalPath(root, settings.home())}}
	}
	// An override still names a directory *of projects*: reading it whole would
	// hand every project the same list.
	if settings.SessionsRoot != "" {
		return perProjectTargets(canonicalPath(settings.SessionsRoot, settings.home()), project)
	}
	if template == "" {
		return nil
	}
	if namesProject(template) {
		return []scanTarget{{root: canonicalPath(substitute(template, c.values(project, settings)), settings.home())}}
	}
	return perProjectTargets(canonicalPath(substitute(template, c.values(project, settings)), settings.home()), project)
}

func perProjectTargets(root string, project Project) []scanTarget {
	if match := projectSubdirectory(root, project); match != "" {
		return []scanTarget{{root: match}}
	}
	if hasSessionFiles(root) {
		return []scanTarget{{root: root, flat: true}}
	}
	return nil
}

func (c *Custom) values(project Project, settings Settings) map[string]string {
	return map[string]string{
		placeholderProject:     project.Path,
		placeholderProjectName: baseName(project.Path),
		placeholderProjectSlug: slugFor(project.Path),
		placeholderHome:        settings.home(),
	}
}

// staticDirectory is the fixed prefix of the sessions template, or empty when
// the template is all tokens.
func (c *Custom) staticDirectory(settings Settings) string {
	prefix := staticPrefix(strings.TrimSpace(c.definition.SessionsDirectory))
	if prefix == "" {
		return ""
	}
	return expandHome(prefix, settings.home())
}

// extensionsOrNil treats "no extensions configured" as "the scanner's own
// default": an empty JSON list is not a request for zero file types.
func extensionsOrNil(extensions []string) []string {
	if len(extensions) == 0 {
		return nil
	}
	return extensions
}

// substitute replaces known tokens; an unknown brace stays verbatim, since an
// argument may contain literal text that looks like one.
func substitute(template string, values map[string]string) string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool { return len(keys[i]) > len(keys[j]) })
	for _, key := range keys {
		template = strings.ReplaceAll(template, key, values[key])
	}
	return template
}

func namesProject(template string) bool {
	for _, token := range []string{placeholderProject, placeholderProjectName, placeholderProjectSlug} {
		if strings.Contains(template, token) {
			return true
		}
	}
	return false
}

// staticPrefix is the template up to its first project token; with no token the
// template is the directory itself, and trimming a separator would turn an
// absolute path into a relative one.
func staticPrefix(template string) string {
	earliest := len(template)
	for _, token := range []string{placeholderProject, placeholderProjectName, placeholderProjectSlug} {
		if index := strings.Index(template, token); index >= 0 && index < earliest {
			earliest = index
		}
	}
	if earliest == len(template) {
		return template
	}
	// Only the separator the token was appended to comes off.
	return strings.TrimSuffix(template[:earliest], "/")
}

// isLetterOrDigit covers the letters and digits a non-ASCII name can use: the
// exact Unicode categories are not worth a table, and a dash for one is only a
// cosmetic difference in a slug.
func isLetterOrDigit(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r > 127
}

// slugFor is the flattening Claude Code and dsh share: anything not a letter or
// digit becomes "-".
func slugFor(path string) string {
	var b strings.Builder
	for _, r := range path {
		if isLetterOrDigit(r) {
			b.WriteRune(r)
			continue
		}
		b.WriteByte('-')
	}
	return b.String()
}

// projectSubdirectory matches a child by fingerprint, longest match first: a
// project "app" under a parent also holding "app" resolves to the deeper name.
func projectSubdirectory(root string, project Project) string {
	entries, err := os.ReadDir(root)
	if err != nil {
		return ""
	}
	wanted := map[string]bool{}
	for _, candidate := range []string{project.Path, baseName(project.Path), slugFor(project.Path)} {
		if fingerprint := customFingerprint(candidate); fingerprint != "" {
			wanted[fingerprint] = true
		}
	}
	best, bestLength := "", 0
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		candidate := customFingerprint(entry.Name())
		if !wanted[candidate] || len(candidate) < bestLength {
			continue
		}
		best, bestLength = filepath.Join(root, entry.Name()), len(candidate)
	}
	return best
}

// customFingerprint ignores case and punctuation, so "My App" and "my-app"
// compare equal while "app" still differs from "other-app".
func customFingerprint(value string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(value) {
		if isLetterOrDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func hasSessionFiles(root string) bool {
	entries, err := os.ReadDir(root)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		extension := strings.TrimPrefix(strings.ToLower(filepath.Ext(entry.Name())), ".")
		for _, candidate := range agentscan.DefaultExtensions {
			if extension == candidate {
				return true
			}
		}
	}
	return false
}

// inDirectory is resolvedRoot compared against the file's own directory:
// /var and /private/var name the same store but differ as text.
func inDirectory(fileURL *agentsession.FileURL, resolvedRoot string) bool {
	if fileURL == nil {
		return false
	}
	return resolvePath(filepath.Dir(fileURL.Path())) == resolvedRoot
}

// resolvePath is EvalSymlinks, falling back to the path as written when the
// directory does not resolve.
func resolvePath(path string) string {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return path
	}
	return resolved
}
