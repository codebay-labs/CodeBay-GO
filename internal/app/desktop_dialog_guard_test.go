package app

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

// All custom centered desktop dialogs must share the Sage surface and backdrop.
// An anchored popover, native system file picker, or full workspace isn't a
// centered dialog and deliberately keeps its own interaction geometry.
func TestDesktopDialogSurfaceGuard(t *testing.T) {
	paths, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var dialogs int
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		uiAlias := ""
		for _, im := range f.Imports {
			if im.Path.Value != `"github.com/egoist/mygo/ui"` {
				continue
			}
			uiAlias = "ui"
			if im.Name != nil {
				uiAlias = im.Name.Name
			}
		}
		if uiAlias == "" {
			continue
		}
		ast.Inspect(f, func(n ast.Node) bool {
			c, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := c.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pkg, ok := sel.X.(*ast.Ident)
			if !ok || pkg.Name != uiAlias {
				return true
			}
			if sel.Sel.Name == "Dialog" || sel.Sel.Name == "Modal" {
				t.Errorf("%s: use panelDialog, not the native default appearance", fset.Position(c.Pos()))
			}
			if sel.Sel.Name != "DialogBase" {
				return true
			}
			dialogs++
			var backdrop, surface bool
			ast.Inspect(c, func(n ast.Node) bool {
				if cl, ok := n.(*ast.CallExpr); ok {
					if id, ok := cl.Fun.(*ast.Ident); ok {
						backdrop = backdrop || id.Name == "desktopModalBackdrop"
						surface = surface || id.Name == "desktopDialogSurface"
					}
				}
				return true
			})
			if !backdrop || !surface {
				t.Errorf("%s: custom DialogBase must share desktopModalBackdrop and desktopDialogSurface", fset.Position(c.Pos()))
			}
			return false
		})
	}
	if dialogs == 0 {
		t.Fatal("did not examine the shared desktop dialog implementation")
	}
}
