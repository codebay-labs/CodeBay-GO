package chatbridge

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

// This file anchors the Phase 0 architecture boundary of internal/chatbridge.
// It parses every non-test Go source with go/parser so the same rules hold on
// macOS, Linux and Windows regardless of GOOS build tags.
//
// Phase 1 will move the daemon-side data/execution paths out of chatbridge.
// Until then the legacy dependencies below are capped at their current file
// counts and may only go down.

const chatbridgeGuardModulePrefix = "github.com/codebay-labs/codebay-go/"

// chatbridgeGuardBannedImports must never be imported by chatbridge: they would
// create cycles or bypass the daemon RPC boundary.
var chatbridgeGuardBannedImports = map[string]bool{
	"internal/app":         true,
	"internal/daemoncmd":   true,
	"internal/channelsapi": true,
	"internal/settingsapi": true,
	"internal/rpc":         true,
	"internal/daemon":      true,
}

// chatbridgeGuardAllowedImports are contract/transport packages that chatbridge
// may keep using while its remaining legacy dependencies are migrated.
var chatbridgeGuardAllowedImports = map[string]bool{
	"internal/ipc":      true,
	"internal/protocol": true,
}

// chatbridgeGuardLegacyImportCaps records the current file count of every
// legacy dependency chatbridge still owns. The four Phase 1 closure targets
// called out in the architecture plan (sqlite, acpservice, bilicontext, launch,
// skillsapi, channels) and the remaining cross-layer imports are all pinned.
var chatbridgeGuardLegacyImportCaps = map[string]int{
	"modernc.org/sqlite":   1,
	"database/sql":         1,
	"internal/acp":         1,
	"internal/acpservice":  1,
	"internal/bilicontext": 1,
	"internal/launch":      1,
	"internal/skillsapi":   1,
	"internal/channels":    4,
	"internal/relay":       1,
	"internal/quota":       1,
	"internal/verifyapi":   1,
}

const (
	chatbridgeGuardMaxOsCalls      = 13
	chatbridgeGuardMaxExecCommands = 1
)

type chatbridgeGuardCallSite struct {
	pos  token.Position
	what string
}

func chatbridgeGuardSourceDir(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Dir(file)
}

func chatbridgeGuardFiles(t *testing.T, dir string) (*token.FileSet, []*ast.File) {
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

func TestArchGuard(t *testing.T) {
	dir := chatbridgeGuardSourceDir(t)
	fset, files := chatbridgeGuardFiles(t, dir)
	if len(files) == 0 {
		t.Fatal("no non-test Go files found for architecture guard")
	}

	internalImports := map[string][]string{}
	internalLines := map[string][]token.Position{}
	osCalls := 0
	execCalls := 0
	var osSites, execSites []chatbridgeGuardCallSite

	for _, file := range files {
		fileName := filepath.Base(fset.Position(file.Pos()).Filename)
		osName := ""
		execName := ""
		for _, imp := range file.Imports {
			raw := strings.Trim(imp.Path.Value, `"`)
			normalized := strings.TrimPrefix(raw, chatbridgeGuardModulePrefix)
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
			if strings.HasPrefix(normalized, "internal/") || normalized == "modernc.org/sqlite" || normalized == "database/sql" {
				internalImports[normalized] = append(internalImports[normalized], fileName)
				internalLines[normalized] = append(internalLines[normalized], fset.Position(imp.Pos()))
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
				osSites = append(osSites, chatbridgeGuardCallSite{pos: pos, what: "os." + sel.Sel.Name})
			}
			if execName != "" && ident.Name == execName && (sel.Sel.Name == "Command" || sel.Sel.Name == "CommandContext") {
				execCalls++
				execSites = append(execSites, chatbridgeGuardCallSite{pos: pos, what: execName + "." + sel.Sel.Name})
			}
			return true
		})
	}

	for _, list := range internalImports {
		sort.Strings(list)
	}
	sort.Slice(osSites, func(i, j int) bool { return osSites[i].pos.String() < osSites[j].pos.String() })
	sort.Slice(execSites, func(i, j int) bool { return execSites[i].pos.String() < execSites[j].pos.String() })

	t.Logf("internal/chatbridge: %d files, %d tracked imports, os calls %d/%d, exec commands %d/%d",
		len(files), len(internalImports), osCalls, chatbridgeGuardMaxOsCalls, execCalls, chatbridgeGuardMaxExecCommands)

	// 1. Permanently banned imports.
	for _, imp := range sortedChatbridgeGuardKeys(chatbridgeGuardBannedImports) {
		filesForImport := internalImports[imp]
		if len(filesForImport) == 0 {
			continue
		}
		positions := make([]string, 0, len(internalLines[imp]))
		for _, pos := range internalLines[imp] {
			positions = append(positions, pos.String())
		}
		t.Errorf("banned import %q used by files %s at %s", imp, strings.Join(filesForImport, ", "), strings.Join(positions, ", "))
	}

	// 2. Retained allowlist plus capped legacy dependencies.
	var unknown []string
	for imp := range internalImports {
		if chatbridgeGuardBannedImports[imp] {
			continue
		}
		if chatbridgeGuardAllowedImports[imp] {
			continue
		}
		cap, ok := chatbridgeGuardLegacyImportCaps[imp]
		if !ok {
			unknown = append(unknown, imp)
			continue
		}
		got := len(internalImports[imp])
		if got > cap {
			t.Errorf("legacy import %q used by %d files, cap is %d: %s", imp, got, cap, strings.Join(internalImports[imp], ", "))
		}
	}
	sort.Strings(unknown)
	for _, imp := range unknown {
		t.Errorf("unregistered import %q used by files %s; add it to the allowlist or legacy caps after architecture review",
			imp, strings.Join(internalImports[imp], ", "))
	}
	for imp := range chatbridgeGuardLegacyImportCaps {
		if _, ok := internalImports[imp]; !ok {
			t.Logf("legacy import %q is no longer used; lower or remove its cap (%d)", imp, chatbridgeGuardLegacyImportCaps[imp])
		}
	}

	// 3. Direct os/exec ratchets.
	if osCalls > chatbridgeGuardMaxOsCalls {
		t.Errorf("internal/chatbridge direct os.* calls = %d, cap is %d. Call sites:\n%s",
			osCalls, chatbridgeGuardMaxOsCalls, formatChatbridgeGuardSites(osSites))
	}
	if execCalls > chatbridgeGuardMaxExecCommands {
		t.Errorf("internal/chatbridge direct exec.Command/CommandContext calls = %d, cap is %d. Call sites:\n%s",
			execCalls, chatbridgeGuardMaxExecCommands, formatChatbridgeGuardSites(execSites))
	}
}

func sortedChatbridgeGuardKeys(m map[string]bool) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func formatChatbridgeGuardSites(sites []chatbridgeGuardCallSite) string {
	lines := make([]string, 0, len(sites))
	for _, site := range sites {
		lines = append(lines, site.pos.String()+" "+site.what)
	}
	return "  " + strings.Join(lines, "\n  ")
}
