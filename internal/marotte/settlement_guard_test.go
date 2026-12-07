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

// A call's settlement is Settlement's alone: outside settlement.go no code marks a result provisional, sets an
// aborted status, or clears a hook refusal.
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
			if why := fieldWrite(sel.Sel.Name, rhsAt(n.Rhs, i)); why != "" {
				return why
			}
		}
	case *ast.KeyValueExpr:
		if key, ok := n.Key.(*ast.Ident); ok {
			return fieldWrite(key.Name, n.Value)
		}
	case *ast.CallExpr:
		if fn, ok := n.Fun.(*ast.Ident); ok && fn.Name == "delete" && len(n.Args) == 2 {
			if lit, ok := n.Args[1].(*ast.BasicLit); ok && lit.Value == `"hook_refusal"` {
				return "a cleared hook refusal"
			}
		}
	}
	return ""
}

// fieldWrite names the settlement decision setting field to value makes, "" for none; value is nil when unknown.
func fieldWrite(field string, value ast.Expr) string {
	switch {
	case field == "Provisional":
		return "a provisional mark"
	case field == "HookRefusal" && value != nil && isNil(value):
		return "a cleared hook refusal"
	case field == "Status" && value != nil && endsIn(value, "ToolAborted"):
		return "an aborted status"
	}
	return ""
}

func rhsAt(rhs []ast.Expr, i int) ast.Expr {
	if i < len(rhs) {
		return rhs[i]
	}
	return nil
}

func TestSettlementWrite_CatchesEverySpelling(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{`r.Provisional = true`, "a provisional mark"},
		{`_ = EntryToolResult{Provisional: true}`, "a provisional mark"},
		{`r.HookRefusal = nil`, "a cleared hook refusal"},
		{`_ = EntryToolResult{HookRefusal: nil}`, "a cleared hook refusal"},
		{`delete(fields, "hook_refusal")`, "a cleared hook refusal"},
		{`r.Status = ToolAborted`, "an aborted status"},
		{`r.Status = marotte.ToolAborted`, "an aborted status"},
		{`_ = EntryToolResult{Status: marotte.ToolAborted}`, "an aborted status"},
		{`r.Status = ToolFailed`, ""},
		{`r.HookRefusal = refusal`, ""},
		{`delete(fields, "output")`, ""},
	} {
		f, err := parser.ParseFile(token.NewFileSet(), "probe.go", "package p\nfunc f() {\n"+tc.src+"\n}\n", 0)
		if err != nil {
			t.Fatalf("%s: %v", tc.src, err)
		}
		var got string
		ast.Inspect(f, func(n ast.Node) bool {
			if why := settlementWrite(n); why != "" && got == "" {
				got = why
			}
			return true
		})
		if got != tc.want {
			t.Errorf("%s: settlementWrite = %q, want %q", tc.src, got, tc.want)
		}
	}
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
