package app

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// This file is a Phase 0 architecture ratchet for the daemon-core migration.
// It parses every non-test Go source in this directory with go/parser instead
// of relying on the current GOOS build tags, so macOS, Linux and Windows CI
// enforce exactly the same import and os/exec budgets.
//
// The budgets may only shrink. When the migration removes a dependency or a
// direct os/exec call, lower the corresponding number in this file; never raise
// it without an explicit architecture review.

const archGuardModulePrefix = "github.com/codebay-labs/codebay-go/"

// archGuardBannedImports are permanently forbidden in internal/app non-test
// sources. They represent storage, daemon internals, transport servers and
// services that must stay behind the daemon RPC boundary.
var archGuardBannedImports = map[string]string{
	"modernc.org/sqlite":     "storage engine must live in the daemon",
	"database/sql":           "storage engine must live in the daemon",
	"internal/daemoncmd":     "the UI must talk to the daemon through internal/client",
	"internal/daemon":        "the UI must not embed daemon internals",
	"internal/rpc":           "RPC dispatch belongs to the daemon",
	"internal/channelsapi":   "RPC handlers belong to the daemon",
	"internal/sidequery":     "retired desktop side-question feature; progress queries remain daemon-owned",
	"internal/settingsapi":   "RPC handlers belong to the daemon",
	"internal/systemapi":     "RPC handlers belong to the daemon",
	"internal/relay":         "relay transport belongs to the daemon",
	"internal/gitdiff":       "execution belongs to the daemon",
	"internal/gitgraph":      "execution belongs to the daemon",
	"internal/gitlog":        "execution belongs to the daemon",
	"internal/gitread":       "execution belongs to the daemon",
	"internal/gitwrite":      "execution belongs to the daemon",
	"internal/gitx":          "execution belongs to the daemon",
	"internal/cbvfsserver":   "execution belongs to the daemon",
	"internal/sessionlock":   "lease checks belong to daemon",
	"internal/remotessh":     "remote SSH transport belongs to the daemon",
	"internal/hostrouter":    "SSH host routing and tunnels belong to the daemon",
	"internal/lspapi":        "LSP process management belongs to the daemon",
	"internal/vfsapi":        "remote VFS mounts belong to the daemon",
	"internal/filesapi":      "file transfer handlers belong to the daemon",
	"internal/gitapi":        "git read handlers belong to the daemon",
	"internal/gitwriteapi":   "git write handlers belong to the daemon",
	"internal/bilicontext":   "removed context runtime",
	"internal/contextlaunch": "context launch belongs to the daemon",
	"internal/contextengine": "context engine belongs to the daemon",
	"internal/settings":      "settings storage must stay behind the daemon RPC boundary",
	"internal/tabs":          "terminal tab storage must stay behind the daemon RPC boundary",
	"internal/indexdb":       "session index storage must stay behind the daemon RPC boundary",
	"internal/agentsapi":     "agent session scanning belongs to the daemon",
	"internal/remotecache":   "remote cache storage is owned by the daemon and exposed through cache.* RPCs",
	"internal/aiapi":         "AI key storage and upstream model calls belong to the daemon",
}

// archGuardBannedStoreCalls lists package-level constructors that open a data
// store inside the desktop process. Type-only imports (projects.Project,
// workspace.State) stay legal until the remaining UI code migrates, but the
// desktop must always reach durable state through daemon RPCs.
var archGuardBannedStoreCalls = map[string][]string{
	"internal/lsp":        {"Start", "StartCommand", "Install", "Installed", "Find", "RootFor", "ResolveSpec", "InstallPlan"},
	"internal/projects":   {"Open"},
	"internal/workspace":  {"Open"},
	"internal/settings":   {"Open"},
	"internal/tabs":       {"Open"},
	"internal/indexdb":    {"Open"},
	"internal/agentsapi":  {"New"},
	"internal/quota":      {"NewService", "NewStore", "StoreIn"},
	"internal/ai":         {"NewKeyStore", "KeyStoreIn", "NewClient"},
	"internal/completion": {"NewClient"},
	"internal/channels":   {"Open", "NewHub"},
	"internal/sidequery":  {"New", "NewWithSettings"},
	// Project capture is daemon-owned; the desktop may only present immutable RPC bytes.
	"internal/htmlbundle": {"Capture"},
}

// archGuardBannedLiterals are durable-storage table names or file names that
// must never be read or written directly by the desktop process; quota state
// is owned by the daemon and exposed through quota.* RPCs.
var archGuardBannedLiterals = map[string]string{
	"quota_snap_v4":       "quota snapshots must be cached by the daemon, not the desktop",
	"remote-cache.sqlite": "the daemon owns the remote cache database",
	"ai-key":              "the AI API key file is owned by the daemon and exposed through ai.key.* RPCs",
	"channels.sqlite":     "the channels database is owned by the daemon and exposed through channels.* RPCs",
}

// archGuardAllowedImports may be imported by internal/app for the long term.
// They are protocol definitions, thin clients, shared UI helpers or small
// standalone utilities that do not own daemon-side state.
var archGuardAllowedImports = map[string]bool{
	"internal/agentopts":  true,
	"internal/attention":  true,
	"internal/channelmcp": true,
	"internal/client":     true,
	"internal/cron":       true,
	// Reviewed UI exception: isolated, ephemeral loopback sandbox for immutable
	// artifact bytes fetched via scoped RPC; no durable project or database access.
	"internal/htmlbundle":  true,
	"internal/ipc":         true,
	"internal/paths":       true,
	"internal/protocol":    true,
	"internal/updateproxy": true,
	"internal/verifyapi":   true,
}

// archGuardLegacyImportCaps records the exact number of internal/app files
// currently importing each legacy core package. Phase 1-3 must drive these
// counts down; any new file or unregistered package fails the guard.
var archGuardLegacyImportCaps = map[string]int{
	"internal/acp":          17,
	"internal/acpservice":   15,
	"internal/agentsession": 13,
	"internal/ai":           3,
	"internal/channels":     31,
	"internal/chatbridge":   1,
	"internal/completion":   4,
	"internal/files":        11,
	"internal/launch":       21,
	"internal/lsp":          11,
	"internal/policy":       3,
	"internal/projects":     31,
	"internal/proxyconfig":  4,
	"internal/quota":        2,
	"internal/skillsapi":    3,
	"internal/workspace":    22,
}

const (
	archGuardMaxOsCalls      = 28
	archGuardMaxExecCommands = 6
)

type archGuardCallSite struct {
	pos  token.Position
	what string
}

func archGuardSourceDir(t *testing.T, subdir string) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Join(filepath.Dir(file), subdir)
}

// parseArchGuardDir parses non-test Go files directly from dir. It ignores
// build constraints on purpose: CI must enforce the same rules on every OS.
func parseArchGuardDir(t *testing.T, dir string) (*token.FileSet, []*ast.File) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	fset := token.NewFileSet()
	var files []*ast.File
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		path := filepath.Join(dir, name)
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		files = append(files, file)
	}
	return fset, files
}

func archGuardImportPath(raw string) string {
	p := strings.Trim(raw, `"`)
	return strings.TrimPrefix(p, archGuardModulePrefix)
}

func TestArchGuard(t *testing.T) {
	dir := archGuardSourceDir(t, ".")
	fset, files := parseArchGuardDir(t, dir)
	if len(files) == 0 {
		t.Fatal("no non-test Go files found for architecture guard")
	}

	imports := map[string][]string{} // normalized import -> files
	importLines := map[string][]token.Position{}
	osCalls := 0
	execCalls := 0
	var osSites, execSites, storeSites, literalSites []archGuardCallSite

	for _, file := range files {
		fileName := filepath.Base(fset.Position(file.Pos()).Filename)
		osName := ""
		execName := ""
		storeAliases := map[string]string{} // local identifier -> normalized package
		for _, imp := range file.Imports {
			raw := strings.Trim(imp.Path.Value, `"`)
			normalized := archGuardImportPath(raw)
			imports[normalized] = append(imports[normalized], fileName)
			importLines[normalized] = append(importLines[normalized], fset.Position(imp.Pos()))
			alias := ""
			if imp.Name != nil {
				alias = imp.Name.Name
			}
			if _, ok := archGuardBannedStoreCalls[normalized]; ok {
				local := alias
				if local == "" {
					local = normalized[strings.LastIndex(normalized, "/")+1:]
				}
				if local != "_" && local != "." {
					storeAliases[local] = normalized
				}
			}
			switch raw {
			case "os":
				if alias != "" && alias != "_" && alias != "." {
					osName = alias
				} else {
					osName = "os"
				}
			case "os/exec":
				if alias != "" && alias != "_" && alias != "." {
					execName = alias
				} else {
					execName = "exec"
				}
			}
		}

		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pos := fset.Position(call.Pos())
			// No executable resolution by desktop code: agent installation
			// detection must be backed by agents.list in the daemon.
			if sel.Sel.Name == "Resolve" {
				storeSites = append(storeSites, archGuardCallSite{pos: pos, what: "direct executable Resolve"})
			}
			ident, ok := sel.X.(*ast.Ident)
			if !ok {
				return true
			}
			if osName != "" && ident.Name == osName {
				osCalls++
				osSites = append(osSites, archGuardCallSite{pos: pos, what: "os." + sel.Sel.Name})
			}
			if execName != "" && ident.Name == execName && (sel.Sel.Name == "Command" || sel.Sel.Name == "CommandContext") {
				execCalls++
				execSites = append(execSites, archGuardCallSite{pos: pos, what: execName + "." + sel.Sel.Name})
			}
			if pkg, ok := storeAliases[ident.Name]; ok {
				for _, fn := range archGuardBannedStoreCalls[pkg] {
					if sel.Sel.Name == fn {
						storeSites = append(storeSites, archGuardCallSite{pos: pos, what: ident.Name + "." + sel.Sel.Name})
					}
				}
			}
			return true
		})

		ast.Inspect(file, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			value, err := strconv.Unquote(lit.Value)
			if err != nil {
				return true
			}
			for needle, why := range archGuardBannedLiterals {
				if strings.Contains(value, needle) {
					literalSites = append(literalSites, archGuardCallSite{
						pos:  fset.Position(lit.Pos()),
						what: strconv.Quote(needle) + " (" + why + ")",
					})
				}
			}
			return true
		})
	}

	for _, list := range imports {
		sort.Strings(list)
	}
	sort.Slice(osSites, func(i, j int) bool { return osSites[i].pos.String() < osSites[j].pos.String() })
	sort.Slice(execSites, func(i, j int) bool { return execSites[i].pos.String() < execSites[j].pos.String() })
	sort.Slice(storeSites, func(i, j int) bool { return storeSites[i].pos.String() < storeSites[j].pos.String() })
	sort.Slice(literalSites, func(i, j int) bool { return literalSites[i].pos.String() < literalSites[j].pos.String() })

	internalPackages := 0
	for pkg := range imports {
		if strings.HasPrefix(pkg, "internal/") {
			internalPackages++
		}
	}
	t.Logf("internal/app: %d files, %d internal packages, os calls %d/%d, exec commands %d/%d",
		len(files), internalPackages, osCalls, archGuardMaxOsCalls, execCalls, archGuardMaxExecCommands)

	// 1. Permanently banned imports.
	for _, banned := range sortedArchGuardKeys(archGuardBannedImports) {
		filesForImport := imports[banned]
		if len(filesForImport) == 0 {
			continue
		}
		positions := make([]string, 0, len(importLines[banned]))
		for _, pos := range importLines[banned] {
			positions = append(positions, pos.String())
		}
		t.Errorf("banned import %q used by %d file(s) %s at %s: %s",
			banned, len(filesForImport), strings.Join(filesForImport, ", "),
			strings.Join(positions, ", "), archGuardBannedImports[banned])
	}

	// 2. Controlled internal/* allowlist plus per-package legacy file caps.
	var newPackages []string
	for pkg := range imports {
		if !strings.HasPrefix(pkg, "internal/") {
			continue
		}
		if archGuardAllowedImports[pkg] {
			if _, banned := archGuardBannedImports[pkg]; banned {
				t.Errorf("architecture guard config error: %q is both allowed and banned", pkg)
			}
			continue
		}
		cap, known := archGuardLegacyImportCaps[pkg]
		if !known {
			newPackages = append(newPackages, pkg)
			continue
		}
		got := len(imports[pkg])
		if got > cap {
			t.Errorf("legacy internal package %q imported by %d files, cap is %d; migrate or split the new usage: %s",
				pkg, got, cap, strings.Join(imports[pkg], ", "))
		}
	}
	sort.Strings(newPackages)
	for _, pkg := range newPackages {
		t.Errorf("unregistered internal package %q imported by: %s (add it to the allowlist or legacy caps after architecture review)",
			pkg, strings.Join(imports[pkg], ", "))
	}
	for pkg := range archGuardLegacyImportCaps {
		if _, ok := imports[pkg]; !ok {
			t.Logf("legacy package %q is no longer imported; lower or remove its cap (%d)", pkg, archGuardLegacyImportCaps[pkg])
		}
	}

	// 3. Direct store constructors are permanently banned in the desktop.
	if len(storeSites) > 0 {
		t.Errorf("internal/app opens data stores directly; route durable state through daemon RPCs. Call sites:\n%s",
			formatArchGuardSites(storeSites))
	}

	// 4. Durable storage identifiers must not be hardcoded in the desktop.
	if len(literalSites) > 0 {
		t.Errorf("internal/app references daemon-owned storage identifiers directly. Call sites:\n%s",
			formatArchGuardSites(literalSites))
	}

	// 5. Direct os.* and os/exec command ratchets.
	if osCalls > archGuardMaxOsCalls {
		t.Errorf("internal/app direct os.* calls = %d, cap is %d; route filesystem work through the daemon or internal/client. Call sites:\n%s",
			osCalls, archGuardMaxOsCalls, formatArchGuardSites(osSites))
	}
	if execCalls > archGuardMaxExecCommands {
		t.Errorf("internal/app direct exec.Command/CommandContext calls = %d, cap is %d; execute commands in the daemon or shell through the daemon. Call sites:\n%s",
			execCalls, archGuardMaxExecCommands, formatArchGuardSites(execSites))
	}
}

func sortedArchGuardKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func formatArchGuardSites(sites []archGuardCallSite) string {
	lines := make([]string, 0, len(sites))
	for _, site := range sites {
		lines = append(lines, site.pos.String()+" "+site.what)
	}
	return "  " + strings.Join(lines, "\n  ")
}

// TestArchGuardChannelStoreIsolation enforces the P1-6 boundary: the desktop
// owns no local channel store or hub and no dual-track flag. Every channel read
// and write goes through the daemon RPC gateway. This is an AST check over
// non-test files so it does not depend on build tags or on tests running.
func TestArchGuardChannelStoreIsolation(t *testing.T) {
	dir := archGuardSourceDir(t, ".")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read app dir: %v", err)
	}
	var storeSites, hubSites, dualTrackSites []archGuardCallSite
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		channelsAliases := map[string]bool{}
		sideQueryAliases := map[string]bool{}
		for _, imp := range file.Imports {
			normalized := archGuardImportPath(strings.Trim(imp.Path.Value, `"`))
			alias := normalized[strings.LastIndex(normalized, "/")+1:]
			if imp.Name != nil {
				alias = imp.Name.Name
			}
			switch normalized {
			case "internal/channels":
				channelsAliases[alias] = true
			case "internal/sidequery":
				sideQueryAliases[alias] = true
			}
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.Ident:
				switch node.Name {
				case "daemonBacked", "appChannelDriver", "initChannelsAt", "LocalStore", "isDaemon":
					dualTrackSites = append(dualTrackSites, archGuardCallSite{
						pos:  fset.Position(node.Pos()),
						what: node.Name + " is a removed local channel dual-track symbol; use the daemon RPC gateway",
					})
				}
			case *ast.SelectorExpr:
				if node.Sel == nil {
					return true
				}
				if node.Sel.Name == "store" || node.Sel.Name == "hub" {
					storeSites = append(storeSites, archGuardCallSite{
						pos:  fset.Position(node.Pos()),
						what: "local channels store/hub access; route it through the daemon RPC gateway",
					})
				}
				if id, ok := node.X.(*ast.Ident); ok {
					if channelsAliases[id.Name] && (node.Sel.Name == "Store" || node.Sel.Name == "Hub" || node.Sel.Name == "Open" || node.Sel.Name == "NewHub") {
						hubSites = append(hubSites, archGuardCallSite{
							pos:  fset.Position(node.Pos()),
							what: "channels." + node.Sel.Name + " belongs to the daemon; the desktop must not embed a local store or hub",
						})
					}
					if sideQueryAliases[id.Name] && (node.Sel.Name == "New" || node.Sel.Name == "NewWithSettings" || node.Sel.Name == "Engine") {
						hubSites = append(hubSites, archGuardCallSite{
							pos:  fset.Position(node.Pos()),
							what: "sidequery." + node.Sel.Name + " belongs to the daemon; call channels.side.* RPCs",
						})
					}
				}
			}
			return true
		})
	}
	if len(storeSites) > 0 {
		t.Errorf("desktop code touches a local channels store/hub; route it through the daemon RPC gateway:\n%s",
			formatArchGuardSites(storeSites))
	}
	if len(hubSites) > 0 {
		t.Errorf("desktop embeds daemon-owned channel store/hub/sidequery types:\n%s",
			formatArchGuardSites(hubSites))
	}
	if len(dualTrackSites) > 0 {
		t.Errorf("desktop still references removed local channel dual-track symbols:\n%s",
			formatArchGuardSites(dualTrackSites))
	}
}
