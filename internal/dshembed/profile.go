package dshembed

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	// pluginPackageName is the profile bundle that carries the embed client
	// plugin. The directory name under plugins/ and node_modules/ is derived from
	// it, so the two always agree.
	pluginPackageName = "@codebay/dsh-embed"
	// pluginVersion is the version of the embedded plugin payload. Bumping it
	// makes the next Ensure rewrite the plugin files.
	pluginVersion = "0.4.1"
	// markerVersion is the schema version of codebay-profile.json.
	markerVersion = 1
	// markerFile records what this package materialized, so a normal start does
	// not rewrite the profile on every launch.
	markerFile = "codebay-profile.json"
	// templateProfile is the shipped profile the CodeBay profile is cloned from.
	templateProfile = "web"
	// profileCreateTimeout bounds profile creation; it is offline and fast.
	profileCreateTimeout = 120 * time.Second
	// versionTimeout bounds the harmless "dsh --version" probe.
	versionTimeout = 15 * time.Second
)

// providerIDs are the loader entries that make a profile able to run a session:
// the model-provider definitions and the default model that points at one of
// them. A template without either boots but cannot answer.
var providerIDs = []string{"llm-pi-ai", "agent-default-model"}

// templateProfiles is the order in which existing profiles are searched for the
// provider entries.
var templateProfiles = []string{"dsh-tui", "web", "desktop"}

// welcomeNoticeID is the client settings entry that carries the one-time preview
// notice acknowledgement.
const welcomeNoticeID = "ui-settings-general"

// welcomeNoticeVersion is the preview-notice copy version DSH 0.2.2-rc.1 ships
// (WELCOME_NOTICE_VERSION in @deepseek-ai/dsh-client-ui-settings-models). An
// embedded view opens on its own, so stopping on a modal nobody clicked is a
// bug; pre-acknowledging the current copy keeps it out of the way. A DSH upgrade
// that bumps the version shows the notice once more, which is the intent of the
// version comparison.
const welcomeNoticeVersion = "2026-09-28.1"

// pluginFS is the plugin package shipped inside the binary. It is written to the
// profile at start-up rather than installed from a registry, so the embedded
// webview never depends on the network or on pnpm.
//
//go:embed all:plugin
var pluginFS embed.FS

// pluginRoot is the directory in pluginFS that holds the package contents.
const pluginRoot = "plugin"

// marker is what codebay-profile.json records about the materialization.
type marker struct {
	Version       int    `json:"version"`
	PluginVersion string `json:"pluginVersion"`
	DSH           string `json:"dsh"`
}

// ensureProfile creates the profile when it is missing and brings CodeBay's
// additions (plugin package, bundle entry, provider entries, marker) up to date.
// A profile carrying a current marker is left alone, which is what keeps user
// edits to the profile intact across launches.
func (m *Manager) ensureProfile(ctx context.Context, exe string) error {
	dir := m.ProfileDir()
	if !fileExists(filepath.Join(dir, "package.json")) {
		if err := m.createProfile(ctx, exe); err != nil {
			return err
		}
		if !fileExists(filepath.Join(dir, "package.json")) {
			return fmt.Errorf("dshembed: profile %q was not created at %s", m.profile(), dir)
		}
	}
	if markerCurrent(dir) && pluginInstalled(dir) {
		return nil
	}

	// The probe only runs on the slow path: a normal start must not pay for an
	// extra CLI launch.
	dshVersion := m.dshVersion(ctx, exe)
	warning, err := materializePlugin(dir, m.profilesRoot(), dshVersion)
	if err != nil {
		return err
	}
	if warning != "" {
		m.logf("dshembed: %s", warning)
	}
	return nil
}

// createProfile clones the shipped web profile. The CLI writes the profile and
// exits; --dump-config is what makes it not boot a host.
func (m *Manager) createProfile(ctx context.Context, exe string) error {
	ctx, cancel := context.WithTimeout(ctx, profileCreateTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, exe, m.profile(), "--from-default-profile", templateProfile, "--dump-config")
	cmd.Env = m.environ()
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("dshembed: create profile %q from %q: %w; output: %s", m.profile(), templateProfile, err, tailText(string(out), 800))
	}
	m.logf("dshembed: created dsh profile %q from the %q template", m.profile(), templateProfile)
	return nil
}

// dshVersion is the first line of "dsh --version" for the marker, or "" when the
// probe fails: the version is informational, never a reason to fail a start.
func (m *Manager) dshVersion(ctx context.Context, exe string) string {
	ctx, cancel := context.WithTimeout(ctx, versionTimeout)
	defer cancel()

	out, err := exec.CommandContext(ctx, exe, "--version").Output()
	if err != nil {
		return ""
	}
	line, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	return strings.TrimSpace(line)
}

// profilesRoot is the directory holding every profile under this DSH home.
func (m *Manager) profilesRoot() string { return filepath.Join(m.home(), "profiles") }

// materializePlugin writes everything CodeBay adds to a profile. It backs up the
// user's patch file before touching it, then writes the plugin files, links the
// package, appends the bundle entry and the provider entries, and finally
// records the marker. The returned warning is a non-fatal problem, such as no
// existing profile providing model-provider entries.
func materializePlugin(dir, profilesRoot, dshVersion string) (warning string, err error) {
	patchPath := filepath.Join(dir, "cordis.patch.yml")
	if raw, readErr := os.ReadFile(patchPath); readErr == nil {
		if err := os.WriteFile(patchPath+".bak", raw, 0o644); err != nil {
			return "", fmt.Errorf("dshembed: back up %s: %w", patchPath, err)
		}
	}

	if err := writePluginFiles(dir); err != nil {
		return "", err
	}
	if err := linkPlugin(dir); err != nil {
		return "", err
	}
	if err := appendBundle(filepath.Join(dir, "package.json")); err != nil {
		return "", err
	}
	warning, err = appendProviderEntries(patchPath, profilesRoot)
	if err != nil {
		return "", err
	}
	if err := appendWelcomeNotice(patchPath); err != nil {
		return "", err
	}
	if warning != "" && patchHasProviders(patchPath) {
		// The patch already names both entries (for example a profile that
		// predates this package); the warning only applies when it does not.
		warning = ""
	}

	raw, err := json.Marshal(marker{Version: markerVersion, PluginVersion: pluginVersion, DSH: dshVersion})
	if err != nil {
		return "", fmt.Errorf("dshembed: encode marker: %w", err)
	}
	if warning != "" {
		// Leave the marker out: the next start must retry the provider copy once
		// one of the template profiles exists.
		return warning, nil
	}
	if err := os.WriteFile(filepath.Join(dir, markerFile), append(raw, '\n'), 0o644); err != nil {
		return "", fmt.Errorf("dshembed: write marker: %w", err)
	}
	return "", nil
}

// markerCurrent reports whether this package already materialized the profile at
// the current marker and plugin versions.
func markerCurrent(dir string) bool {
	raw, err := os.ReadFile(filepath.Join(dir, markerFile))
	if err != nil {
		return false
	}
	var got marker
	if err := json.Unmarshal(raw, &got); err != nil {
		return false
	}
	return got.Version == markerVersion && got.PluginVersion == pluginVersion
}

// pluginDir is the materialized plugin package inside the profile.
func pluginDir(dir string) string {
	return filepath.Join(dir, "plugins", filepath.FromSlash(pluginPackageName))
}

// pluginLink is the node_modules entry the loader resolves the bundle through.
func pluginLink(dir string) string {
	return filepath.Join(dir, "node_modules", filepath.FromSlash(pluginPackageName))
}

// pluginInstalled reports whether the plugin files are present and resolvable
// through node_modules. It checks existence only: content is rewritten whenever
// the marker version changes.
func pluginInstalled(dir string) bool {
	for _, name := range []string{"package.json", "cordis.patch.yml", "lib/index.js", "lib/client.js"} {
		if !fileExists(filepath.Join(pluginDir(dir), filepath.FromSlash(name))) {
			return false
		}
	}
	for _, name := range []string{"package.json", "lib/client.js"} {
		if !fileExists(filepath.Join(pluginLink(dir), filepath.FromSlash(name))) {
			return false
		}
	}
	return true
}

// writePluginFiles copies the embedded plugin package to the profile.
func writePluginFiles(dir string) error {
	dest := pluginDir(dir)
	if err := os.RemoveAll(dest); err != nil {
		return fmt.Errorf("dshembed: clear %s: %w", dest, err)
	}
	return fs.WalkDir(pluginFS, pluginRoot, func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(pluginRoot, name)
		if err != nil {
			return err
		}
		if rel == "." {
			return os.MkdirAll(dest, 0o755)
		}
		target := filepath.Join(dest, filepath.FromSlash(rel))
		if entry.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := pluginFS.ReadFile(name)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(target, data, 0o644); err != nil {
			return fmt.Errorf("dshembed: write %s: %w", target, err)
		}
		return nil
	})
}

// linkPlugin makes the package visible to Node's resolver. A relative symlink is
// preferred so the profile stays portable; a filesystem that refuses symlinks
// (Windows without the right privilege) gets a plain copy instead.
func linkPlugin(dir string) error {
	link := pluginLink(dir)
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		return fmt.Errorf("dshembed: create %s: %w", filepath.Dir(link), err)
	}
	if err := os.RemoveAll(link); err != nil {
		return fmt.Errorf("dshembed: clear %s: %w", link, err)
	}
	if err := os.Symlink(filepath.FromSlash("../../plugins/"+pluginPackageName), link); err == nil {
		return nil
	}
	if err := copyTree(pluginDir(dir), link); err != nil {
		return fmt.Errorf("dshembed: link plugin package: %w", err)
	}
	return nil
}

// copyTree copies a directory tree, for the platforms where symlinks are not
// available.
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, name)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if entry.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
}

// appendBundle adds the plugin to dsh.profile.bundles, preserving every other
// field of package.json. A package that is already listed is left alone.
func appendBundle(pkgPath string) error {
	raw, err := os.ReadFile(pkgPath)
	if err != nil {
		return fmt.Errorf("dshembed: read %s: %w", pkgPath, err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return fmt.Errorf("dshembed: parse %s: %w", pkgPath, err)
	}
	dsh, _ := doc["dsh"].(map[string]any)
	if dsh == nil {
		dsh = map[string]any{}
		doc["dsh"] = dsh
	}
	profile, _ := dsh["profile"].(map[string]any)
	if profile == nil {
		profile = map[string]any{}
		dsh["profile"] = profile
	}
	bundles, _ := profile["bundles"].([]any)
	for _, entry := range bundles {
		if name, _ := entry.(string); name == pluginPackageName {
			return nil
		}
	}
	profile["bundles"] = append(bundles, pluginPackageName)

	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return fmt.Errorf("dshembed: encode %s: %w", pkgPath, err)
	}
	if err := os.WriteFile(pkgPath, append(out, '\n'), 0o644); err != nil {
		return fmt.Errorf("dshembed: write %s: %w", pkgPath, err)
	}
	return nil
}

// patchSegment is one top-level entry of a loader patch file.
type patchSegment struct {
	id   string
	text string
}

// segmentID matches the entry id at the start of a patch entry.
var segmentID = regexp.MustCompile(`^-\s+id:\s*([^\s#]+)`)

// splitPatchSegments splits a loader patch file at its top-level "- " entries.
// Comments and blank lines before the first entry are not a segment, and nested
// list items (indented) stay inside the entry they belong to.
func splitPatchSegments(content string) []patchSegment {
	var out []patchSegment
	var current []string
	flush := func() {
		if len(current) == 0 {
			return
		}
		text := strings.TrimRight(strings.Join(current, ""), "\n\r") + "\n"
		id := ""
		first := text
		if idx := strings.IndexByte(text, '\n'); idx >= 0 {
			first = text[:idx]
		}
		if match := segmentID.FindStringSubmatch(first); match != nil {
			id = match[1]
		}
		out = append(out, patchSegment{id: id, text: text})
		current = nil
	}
	for _, line := range strings.SplitAfter(content, "\n") {
		trimmed := strings.TrimRight(line, "\r\n")
		if trimmed == "-" || strings.HasPrefix(trimmed, "- ") {
			flush()
			current = append(current, line)
			continue
		}
		if len(current) > 0 {
			current = append(current, line)
		}
	}
	flush()
	return out
}

// providerSegments copies the model-provider entries from the first existing
// profile that defines all of them. The segments are copied as text, which keeps
// settings this package does not model (base URLs, keys, model lists) exactly as
// the user configured them.
func providerSegments(profilesRoot string) (segments []string, source, warning string) {
	for _, name := range templateProfiles {
		raw, err := os.ReadFile(filepath.Join(profilesRoot, name, "cordis.patch.yml"))
		if err != nil {
			continue
		}
		byID := map[string]string{}
		for _, seg := range splitPatchSegments(string(raw)) {
			if seg.id == "" {
				continue
			}
			if !wantedProvider(seg.id) {
				continue
			}
			if _, seen := byID[seg.id]; !seen {
				byID[seg.id] = seg.text
			}
		}
		if len(byID) != len(providerIDs) {
			continue
		}
		for _, id := range providerIDs {
			if _, ok := byID[id]; !ok {
				return nil, "", ""
			}
			segments = append(segments, byID[id])
		}
		return segments, filepath.Join(profilesRoot, name, "cordis.patch.yml"), ""
	}
	return nil, "", fmt.Sprintf("no profile under %s defines all of %s; the CodeBay profile will boot without model providers", profilesRoot, strings.Join(providerIDs, ", "))
}

// wantedProvider reports whether id is one of the entries to copy.
func wantedProvider(id string) bool {
	for _, want := range providerIDs {
		if id == want {
			return true
		}
	}
	return false
}

// patchHasProviders reports whether the patch already defines every provider
// entry, so an old profile that carries them is not rebuilt forever.
func patchHasProviders(patchPath string) bool {
	raw, err := os.ReadFile(patchPath)
	if err != nil {
		return false
	}
	have := map[string]bool{}
	for _, seg := range splitPatchSegments(string(raw)) {
		have[seg.id] = true
	}
	for _, id := range providerIDs {
		if !have[id] {
			return false
		}
	}
	return true
}

// appendProviderEntries appends the provider segments the patch does not already
// carry. The template patch is an empty YAML array ("[]"), so that marker is
// removed before entries are appended, and a hand-edited patch keeps its own
// entries untouched.
func appendProviderEntries(patchPath, profilesRoot string) (warning string, err error) {
	segments, _, warning := providerSegments(profilesRoot)
	if len(segments) == 0 {
		return warning, nil
	}
	raw, readErr := os.ReadFile(patchPath)
	if readErr != nil && !os.IsNotExist(readErr) {
		return "", fmt.Errorf("dshembed: read %s: %w", patchPath, readErr)
	}
	content, added := appendPatchSegments(string(raw), segments)
	if !added {
		return "", nil
	}
	if err := os.WriteFile(patchPath, []byte(content), 0o644); err != nil {
		return "", fmt.Errorf("dshembed: write %s: %w", patchPath, err)
	}
	return "", nil
}

// welcomeNoticeSegment is the loader entry that pre-acknowledges the preview
// notice for this profile.
func welcomeNoticeSegment() string {
	return fmt.Sprintf("- id: %s\n  name: \"@deepseek-ai/dsh-client-ui-settings-general\"\n  config:\n    welcomeNoticeVersion: %q\n", welcomeNoticeID, welcomeNoticeVersion)
}

// appendWelcomeNotice pre-acknowledges the product preview notice, so the
// embedded view never stops on a modal that expects a click. A patch that
// already carries the entry keeps whatever version it holds, including a newer
// acknowledgement the user made in the page.
func appendWelcomeNotice(patchPath string) error {
	raw, readErr := os.ReadFile(patchPath)
	if readErr != nil && !os.IsNotExist(readErr) {
		return fmt.Errorf("dshembed: read %s: %w", patchPath, readErr)
	}
	content, added := appendPatchSegments(string(raw), []string{welcomeNoticeSegment()})
	if !added {
		return nil
	}
	if err := os.WriteFile(patchPath, []byte(content), 0o644); err != nil {
		return fmt.Errorf("dshembed: write %s: %w", patchPath, err)
	}
	return nil
}

// appendPatchSegments appends the segments the patch does not carry yet. It
// returns the new content and whether anything was added.
func appendPatchSegments(content string, segments []string) (string, bool) {
	present := map[string]bool{}
	for _, seg := range splitPatchSegments(content) {
		if seg.id != "" {
			present[seg.id] = true
		}
	}
	var add []string
	for _, seg := range segments {
		id := ""
		first := seg
		if idx := strings.IndexByte(seg, '\n'); idx >= 0 {
			first = seg[:idx]
		}
		if match := segmentID.FindStringSubmatch(first); match != nil {
			id = match[1]
		}
		if id == "" || present[id] {
			continue
		}
		present[id] = true
		add = append(add, strings.TrimRight(seg, "\n")+"\n")
	}
	if len(add) == 0 {
		return content, false
	}

	var kept []string
	for _, line := range strings.Split(strings.TrimRight(content, "\n"), "\n") {
		if strings.TrimSpace(line) == "[]" {
			continue
		}
		kept = append(kept, line)
	}
	var b strings.Builder
	if body := strings.TrimRight(strings.Join(kept, "\n"), " \t\r"); body != "" {
		b.WriteString(body)
		b.WriteString("\n")
	}
	b.WriteString(strings.Join(add, "\n"))
	return b.String(), true
}

// fileExists is the existence check used throughout materialization.
func fileExists(name string) bool {
	info, err := os.Stat(name)
	return err == nil && !info.IsDir()
}

// tailText trims text to the last limit bytes for an error message.
func tailText(text string, limit int) string {
	text = strings.TrimSpace(text)
	if len(text) <= limit {
		return text
	}
	return "…" + text[len(text)-limit:]
}
