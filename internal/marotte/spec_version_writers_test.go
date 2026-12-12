package marotte

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// specVersionWrites names each function in the module's non-test Go code that assigns, increments or takes the address
// of a field called SpecVersion, or sets it in a Bot literal (or one whose type is elided), as "<path>:<func>". A
// header's copy in a BotSummary literal reads the field.
func specVersionWrites(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if name := d.Name(); path != root && (strings.HasPrefix(name, ".") || name == "node_modules" || name == "testdata" || name == "vendor") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		for _, decl := range f.Decls {
			owner := "<package level>"
			if fn, ok := decl.(*ast.FuncDecl); ok {
				owner = fn.Name.Name
			}
			ast.Inspect(decl, func(n ast.Node) bool {
				if writesSpecVersion(n) {
					out = append(out, filepath.ToSlash(rel)+":"+owner)
				}
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk the module: %v", err)
	}
	return out
}

func writesSpecVersion(n ast.Node) bool {
	isField := func(e ast.Expr) bool {
		sel, ok := e.(*ast.SelectorExpr)
		return ok && sel.Sel.Name == "SpecVersion"
	}
	switch n := n.(type) {
	case *ast.AssignStmt:
		return slices.ContainsFunc(n.Lhs, isField)
	case *ast.IncDecStmt:
		return isField(n.X)
	case *ast.UnaryExpr:
		return n.Op == token.AND && isField(n.X)
	case *ast.CompositeLit:
		if n.Type != nil && !namesBot(n.Type) {
			return false
		}
		return slices.ContainsFunc(n.Elts, func(e ast.Expr) bool {
			kv, ok := e.(*ast.KeyValueExpr)
			if !ok {
				return false
			}
			key, ok := kv.Key.(*ast.Ident)
			return ok && key.Name == "SpecVersion"
		})
	}
	return false
}

// TestBotSpecVersion_OnlyBotWriterWritesIt pins the save's base check: a write of a Bot's view that moved
// SpecVersion any other way could set a version an earlier write already published.
func TestBotSpecVersion_OnlyBotWriterWritesIt(t *testing.T) {
	writes := specVersionWrites(t, filepath.Join("..", ".."))

	if len(writes) == 0 {
		t.Fatal("found no write of SpecVersion, want BotWriter's: the scan reads nothing")
	}
	for _, w := range writes {
		if w != "internal/marotte/domain_bot.go:BotWriter" {
			t.Errorf("%s writes SpecVersion, want only BotWriter to", w)
		}
	}
}

// namesBot reports whether a literal's type is Bot, in this package or another.
func namesBot(e ast.Expr) bool {
	switch e := e.(type) {
	case *ast.Ident:
		return e.Name == "Bot"
	case *ast.SelectorExpr:
		return e.Sel.Name == "Bot"
	}
	return false
}

func TestWritesSpecVersion_ReadsOnlyABotLiteralsKey(t *testing.T) {
	cases := map[string]bool{
		"Bot{SpecVersion: 1}":                    true,
		"marotte.Bot{SpecVersion: 1}":            true,
		"[]Bot{{SpecVersion: 1}}":                true,
		"BotSummary{SpecVersion: b.SpecVersion}": false,
		"Bot{Goal: \"g\"}":                       false,
	}
	for src, want := range cases {
		expr, err := parser.ParseExpr(src)
		if err != nil {
			t.Fatalf("parse %s: %v", src, err)
		}
		got := false
		ast.Inspect(expr, func(n ast.Node) bool {
			got = got || writesSpecVersion(n)
			return true
		})
		if got != want {
			t.Errorf("writesSpecVersion(%s) = %v, want %v", src, got, want)
		}
	}
}
