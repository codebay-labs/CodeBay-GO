package app

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"sort"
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
	"internal/settingsapi":   "RPC handlers belong to the daemon",
	"internal/systemapi":     "RPC handlers belong to the daemon",
	"internal/relay":         "relay transport belongs to the daemon",
	"internal/remotessh":     "remote SSH transport belongs to the daemon",
	"internal/contextengine": "context engine belongs to the daemon",
}

// archGuardAllowedImports may be imported by internal/app for the long term.
// They are protocol definitions, thin clients, shared UI helpers or small
// standalone utilities that do not own daemon-side state.
var archGuardAllowedImports = map[string]bool{
	"internal/attention":   true,
	"internal/channelmcp":  true,
	"internal/client":      true,
	"internal/cron":        true,
	"internal/ipc":         true,
	"internal/paths":       true,
	"internal/protocol":    true,
	"internal/sidequery":   true,
	"internal/updateproxy": true,
	"internal/verifyapi":   true,
}

// archGuardLegacyImportCaps records the exact number of internal/app files
// currently importing each legacy core package. Phase 1-3 must drive these
// counts down; any new file or unregistered package fails the guard.
var archGuardLegacyImportCaps = map[string]int{
	"internal/acp":          17,
	"internal/acpservice":   16,
	"internal/agentsapi":    1,
	"internal/agentsession": 13,
	"internal/ai":           4,
	"internal/aiapi":        1,
	"internal/bilicontext":  5,
	"internal/cbvfsserver":  1,
	"internal/channels":     30,
	"internal/chatbridge":   1,
	"internal/completion":   4,
	"internal/files":        11,
	"internal/gitdiff":      6,
	"internal/gitgraph":     3,
	"internal/gitlog":       8,
	"internal/gitread":      19,
	"internal/gitwrite":     12,
	"internal/gitx":         1,
	"internal/indexdb":      1,
	"internal/launch":       23,
	"internal/lsp":          11,
	"internal/policy":       3,
	"internal/projects":     32,
	"internal/proxyconfig":  4,
	"internal/quota":        2,
	"internal/remotecache":  1,
	"internal/sessionlock":  1,
	"internal/settings":     1,
	"internal/skillsapi":    3,
	"internal/tabs":         1,
	"internal/workspace":    22,
}

const (
	archGuardMaxOsCalls      = 115
	archGuardMaxExecCommands = 20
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
	var osSites, execSites []archGuardCallSite

	for _, file := range files {
		fileName := filepath.Base(fset.Position(file.Pos()).Filename)
		osName := ""
		execName := ""
		for _, imp := range file.Imports {
			raw := strings.Trim(imp.Path.Value, `"`)
			normalized := archGuardImportPath(raw)
			imports[normalized] = append(imports[normalized], fileName)
			importLines[normalized] = append(importLines[normalized], fset.Position(imp.Pos()))
			alias := ""
			if imp.Name != nil {
				alias = imp.Name.Name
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
			ident, ok := sel.X.(*ast.Ident)
			if !ok {
				return true
			}
			pos := fset.Position(call.Pos())
			if osName != "" && ident.Name == osName {
				osCalls++
				osSites = append(osSites, archGuardCallSite{pos: pos, what: "os." + sel.Sel.Name})
			}
			if execName != "" && ident.Name == execName && (sel.Sel.Name == "Command" || sel.Sel.Name == "CommandContext") {
				execCalls++
				execSites = append(execSites, archGuardCallSite{pos: pos, what: execName + "." + sel.Sel.Name})
			}
			return true
		})
	}

	for _, list := range imports {
		sort.Strings(list)
	}
	sort.Slice(osSites, func(i, j int) bool { return osSites[i].pos.String() < osSites[j].pos.String() })
	sort.Slice(execSites, func(i, j int) bool { return execSites[i].pos.String() < execSites[j].pos.String() })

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

	// 3. Direct os.* and os/exec command ratchets.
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
