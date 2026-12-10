package composition

import (
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"testing"
)

// Build's deny-list consumers, each as the package and function receiving it and the argument it takes. A zero-value
// filebrowse.Sensitive refuses nothing, and the agent's file verbs, searches and mentions run with no engine in a
// composition test, so this reads Build's source: a consumer that stops receiving browseSensitive's list goes red.
var sensitiveConsumers = []struct {
	pkg, fn string
	arg     int
}{
	{"agent", "WithSensitive", 0},
	{"filebrowse", "New", 0},
	{"preview", "New", 1},
	{"server", "WithSensitive", 0},
}

func TestBuild_HandsTheOneDenyListToEveryFileSurface(t *testing.T) {
	t.Parallel()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "composition.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	idx := slices.IndexFunc(f.Decls, func(d ast.Decl) bool {
		fn, ok := d.(*ast.FuncDecl)
		return ok && fn.Recv == nil && fn.Name.Name == "Build"
	})
	if idx < 0 {
		t.Fatal("composition.go has no top-level func Build")
	}
	var list string
	got := map[string]string{}
	ast.Inspect(f.Decls[idx].(*ast.FuncDecl).Body, func(n ast.Node) bool {
		if as, ok := n.(*ast.AssignStmt); ok && len(as.Lhs) == 1 && len(as.Rhs) == 1 {
			if call, ok := as.Rhs[0].(*ast.CallExpr); ok {
				if id, ok := call.Fun.(*ast.Ident); ok && id.Name == "browseSensitive" {
					list = as.Lhs[0].(*ast.Ident).Name
				}
			}
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		pkg, ok := sel.X.(*ast.Ident)
		if !ok {
			return true
		}
		for _, c := range sensitiveConsumers {
			if pkg.Name == c.pkg && sel.Sel.Name == c.fn && len(call.Args) > c.arg {
				if id, ok := call.Args[c.arg].(*ast.Ident); ok {
					got[c.pkg+"."+c.fn] = id.Name
				}
			}
		}
		return true
	})
	if list == "" {
		t.Fatal("Build assigns no browseSensitive result")
	}
	for _, c := range sensitiveConsumers {
		if name := c.pkg + "." + c.fn; got[name] != list {
			t.Errorf("Build passes %s %q, want the deny list %q", name, got[name], list)
		}
	}
}
