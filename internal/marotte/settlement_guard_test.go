package marotte

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// A call's settlement is Settlement's alone: outside settlement.go no code marks a result provisional, builds the
// close's aborted result, or clears a hook refusal.
func TestSettlement_NoOtherCodeDecidesACallsSettlement(t *testing.T) {
	root := filepath.Join("..")
	var found []string
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") ||
			filepath.Base(path) == "settlement.go" {
			return err
		}
		f, perr := parser.ParseFile(fset, path, nil, 0)
		if perr != nil {
			return perr
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if why := settlementWrite(n); why != "" {
				found = append(found, fset.Position(n.Pos()).String()+": "+why)
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(found) == 0 {
		return
	}
	t.Errorf("settlement decided outside settlement.go:\n%s", strings.Join(found, "\n"))
}

// settlementWrite names the settlement decision n makes, "" for none.
func settlementWrite(n ast.Node) string {
	switch n := n.(type) {
	case *ast.AssignStmt:
		for i, lhs := range n.Lhs {
			sel, ok := lhs.(*ast.SelectorExpr)
			if !ok {
				continue
			}
			switch sel.Sel.Name {
			case "Provisional":
				return "a provisional mark"
			case "HookRefusal":
				if i < len(n.Rhs) && isNil(n.Rhs[i]) {
					return "a cleared hook refusal"
				}
			}
		}
	case *ast.KeyValueExpr:
		key, ok := n.Key.(*ast.Ident)
		if !ok {
			return ""
		}
		if key.Name == "Provisional" {
			return "a provisional mark"
		}
		if key.Name == "Status" && endsIn(n.Value, "ToolAborted") {
			return "an aborted result literal"
		}
	}
	return ""
}

func isNil(e ast.Expr) bool {
	id, ok := e.(*ast.Ident)
	return ok && id.Name == "nil"
}

func endsIn(e ast.Expr, name string) bool {
	switch e := e.(type) {
	case *ast.Ident:
		return e.Name == name
	case *ast.SelectorExpr:
		return e.Sel.Name == name
	}
	return false
}
