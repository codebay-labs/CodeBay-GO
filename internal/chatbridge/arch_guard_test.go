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
// Phase 1 moved the daemon-side data/execution paths out of chatbridge. The
// retired bridge-side cache/ACP/launch dependencies are banned below, and the
// remaining legacy dependencies are capped at their current file counts and may
// only go down.

const chatbridgeGuardModulePrefix = "github.com/codebay-labs/codebay-go/"

// chatbridgeGuardBannedImports must never be imported by chatbridge: they would
// create cycles, bypass the daemon RPC boundary, or reintroduce bridge-side
// cache/ACP/launch paths retired in Phase 1.
var chatbridgeGuardBannedImports = map[string]bool{
	"internal/app":         true,
	"internal/daemoncmd":   true,
	"internal/channelsapi": true,
	"internal/settingsapi": true,
	"internal/rpc":         true,
	"internal/daemon":      true,
	"modernc.org/sqlite":   true,
	"database/sql":         true,
	"internal/acp":         true,
	"internal/acpservice":  true,
	"internal/bilicontext": true,
	"internal/launch":      true,
	"internal/skillsapi":   true,
}

// chatbridgeGuardAllowedImports are contract/transport packages that chatbridge
// may keep using while its remaining legacy dependencies are migrated.
var chatbridgeGuardAllowedImports = map[string]bool{
	"internal/agentopts": true,
	"internal/ipc":       true,
	"internal/protocol":  true,
}

// chatbridgeGuardLegacyImportCaps records the current file count of every
// legacy dependency chatbridge still owns. The retired Phase 1 closure targets
// (sqlite, database/sql, acp, acpservice, bilicontext, launch, skillsapi) are
// banned above; the remaining cross-layer imports are pinned and may only go
// down.
var chatbridgeGuardLegacyImportCaps = map[string]int{
	"internal/channels":  4,
	"internal/relay":     1,
	"internal/quota":     1,
	"internal/verifyapi": 1,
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

// chatbridgeGuardQuotaBannedDirectCalls are chatbridge-local helpers that read
// or write the legacy bridge-side quota cache. quota.go must stay a pure
// single-RPC proxy and leave caching, cooldown and stale fallback to the daemon.
var chatbridgeGuardQuotaBannedDirectCalls = map[string]bool{
	"readCacheValue":  true,
	"writeCacheValue": true,
	"openCacheSQLite": true,
}

const chatbridgeGuardQuotaImportPath = "github.com/codebay-labs/codebay-go/internal/quota"

func TestArchGuardQuotaSingleRPCProxy(t *testing.T) {
	dir := chatbridgeGuardSourceDir(t)
	path := filepath.Join(dir, "quota.go")
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}

	quotaAlias := ""
	for _, imp := range file.Imports {
		if strings.Trim(imp.Path.Value, `"`) != chatbridgeGuardQuotaImportPath {
			continue
		}
		quotaAlias = "quota"
		if imp.Name != nil {
			quotaAlias = imp.Name.Name
		}
	}

	var violations []string
	record := func(pos token.Position, what string) {
		violations = append(violations, pos.String()+" "+what)
	}
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		switch fun := call.Fun.(type) {
		case *ast.Ident:
			if chatbridgeGuardQuotaBannedDirectCalls[fun.Name] {
				record(fset.Position(call.Pos()), fun.Name+"()")
			}
			if quotaAlias == "." && fun.Name == "MergeStaleFallback" {
				record(fset.Position(call.Pos()), "quota.MergeStaleFallback()")
			}
		case *ast.SelectorExpr:
			ident, ok := fun.X.(*ast.Ident)
			if !ok {
				return true
			}
			if quotaAlias != "" && quotaAlias != "." && ident.Name == quotaAlias && fun.Sel.Name == "MergeStaleFallback" {
				record(fset.Position(call.Pos()), quotaAlias+".MergeStaleFallback()")
			}
			if chatbridgeGuardQuotaBannedDirectCalls[fun.Sel.Name] {
				record(fset.Position(call.Pos()), ident.Name+"."+fun.Sel.Name+"()")
			}
		}
		return true
	})
	sort.Strings(violations)
	for _, v := range violations {
		t.Errorf("quota.go must not call bridge-side cache/fallback helpers: %s", v)
	}
}

// chatbridgeGuardMemberOptionsBannedRefs lists the bridge-local aggregation and
// cache helpers member_options.go owned before the daemon took over agent
// options. The bridge file must stay a pure single-RPC proxy.
var chatbridgeGuardMemberOptionsBannedRefs = map[string]bool{
	"readCacheValue":            true,
	"writeCacheValue":           true,
	"openCacheSQLite":           true,
	"loadCachedCatalog":         true,
	"saveCachedCatalog":         true,
	"refreshLocalMemberOptions": true,
	"mergeCachedCatalog":        true,
}

const (
	chatbridgeGuardProtocolImportPath  = "github.com/codebay-labs/codebay-go/internal/protocol"
	chatbridgeGuardAgentOptsImportPath = "github.com/codebay-labs/codebay-go/internal/agentopts"
)

// chatbridgeGuardExprReferencesSelector reports whether expr references
// pkgAlias.name (or bare name for a dot import).
func chatbridgeGuardExprReferencesSelector(expr ast.Expr, pkgAlias, name string) bool {
	found := false
	ast.Inspect(expr, func(n ast.Node) bool {
		if found {
			return false
		}
		switch node := n.(type) {
		case *ast.SelectorExpr:
			ident, ok := node.X.(*ast.Ident)
			if ok && pkgAlias != "." && ident.Name == pkgAlias && node.Sel.Name == name {
				found = true
			}
		case *ast.Ident:
			if pkgAlias == "." && node.Name == name {
				found = true
			}
		}
		return !found
	})
	return found
}

func TestArchGuardMemberOptionsSingleRPCProxy(t *testing.T) {
	dir := chatbridgeGuardSourceDir(t)
	path := filepath.Join(dir, "member_options.go")
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}

	protocolAlias := ""
	agentoptsAlias := ""
	for _, imp := range file.Imports {
		raw := strings.Trim(imp.Path.Value, `"`)
		pos := fset.Position(imp.Pos())
		switch raw {
		case "database/sql", "github.com/codebay-labs/codebay-go/internal/ipc":
			t.Errorf("%s: member_options.go must not import %q; it must stay a pure agent.options RPC proxy", pos, raw)
		case chatbridgeGuardProtocolImportPath:
			protocolAlias = "protocol"
			if imp.Name != nil {
				protocolAlias = imp.Name.Name
			}
		case chatbridgeGuardAgentOptsImportPath:
			agentoptsAlias = "agentopts"
			if imp.Name != nil {
				agentoptsAlias = imp.Name.Name
			}
		}
	}
	if protocolAlias == "" || protocolAlias == "_" {
		t.Fatalf("%s: member_options.go must import internal/protocol and reference protocol.MethodAgentOptions",
			fset.Position(file.Package).String())
	}
	if agentoptsAlias == "" || agentoptsAlias == "_" {
		t.Fatalf("%s: member_options.go must import internal/agentopts for the agent.options wire types",
			fset.Position(file.Package).String())
	}

	type proxyCallSite struct {
		pos token.Position
	}
	var callSites []proxyCallSite
	var violations []string
	record := func(pos token.Position, what string) {
		violations = append(violations, pos.String()+" "+what)
	}

	ast.Inspect(file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.Ident:
			if chatbridgeGuardMemberOptionsBannedRefs[node.Name] {
				record(fset.Position(node.Pos()), "references banned bridge-local helper "+node.Name)
			}
		case *ast.SelectorExpr:
			if ident, ok := node.X.(*ast.Ident); ok && agentoptsAlias != "." && ident.Name == agentoptsAlias {
				if node.Sel.Name == "Merge" || node.Sel.Name == "LoadMerged" {
					record(fset.Position(node.Pos()), "references agentopts."+node.Sel.Name+"; catalog merging belongs to the daemon")
				}
			}
		case *ast.CallExpr:
			if sel, ok := node.Fun.(*ast.SelectorExpr); ok {
				if sel.Sel.Name != "call" {
					return true
				}
				pos := fset.Position(node.Pos())
				callSites = append(callSites, proxyCallSite{pos: pos})
				recv, _ := sel.X.(*ast.Ident)
				if recv == nil || recv.Name != "b" {
					record(pos, "member_options.go may only invoke b.call(...) for the agent.options RPC")
					return true
				}
				if len(node.Args) < 2 || !chatbridgeGuardExprReferencesSelector(node.Args[1], protocolAlias, "MethodAgentOptions") {
					record(pos, "b.call(...) must pass protocol.MethodAgentOptions as its method argument")
				}
				return true
			}
			if ident, ok := node.Fun.(*ast.Ident); ok && agentoptsAlias == "." &&
				(ident.Name == "Merge" || ident.Name == "LoadMerged") {
				record(fset.Position(node.Pos()), "calls agentopts."+ident.Name+"(); catalog merging belongs to the daemon")
			}
		}
		return true
	})

	if len(callSites) != 1 {
		sites := make([]string, 0, len(callSites))
		for _, site := range callSites {
			sites = append(sites, site.pos.String())
		}
		t.Errorf("%s: member_options.go must contain exactly one b.call(...) expression (the agent.options RPC), found %d at [%s]",
			fset.Position(file.Package).String(), len(callSites), strings.Join(sites, ", "))
	}
	sort.Strings(violations)
	for _, v := range violations {
		t.Errorf("member_options.go must stay a pure single-RPC agent.options proxy: %s", v)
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
