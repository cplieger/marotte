package kascap

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

// TestBundleReadersCompileThroughScanRe keeps every pattern in this package behind scanRe or shortRe: it refuses a
// raw regexp compile, and a Find or Match method call on a variable compiled with shortRe whose argument is a
// bundle's .src field. A whole-bundle scan then compiles through scanRe, whose literal-prefix floor it enforces at
// init. A shortRe pattern run over a bundle string passed under another name is not caught.
func TestBundleReadersCompileThroughScanRe(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var parsed []*ast.File
	short := map[string]bool{}
	for _, path := range files {
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		parsed = append(parsed, file)
		ast.Inspect(file, func(n ast.Node) bool {
			var names []*ast.Ident
			var values []ast.Expr
			switch n := n.(type) {
			case *ast.ValueSpec:
				names, values = n.Names, n.Values
			case *ast.AssignStmt:
				for _, l := range n.Lhs {
					if id, ok := l.(*ast.Ident); ok {
						names = append(names, id)
					}
				}
				values = n.Rhs
			default:
				return true
			}
			for i, v := range values {
				if call, ok := v.(*ast.CallExpr); ok && i < len(names) {
					if fn, ok := call.Fun.(*ast.Ident); ok && fn.Name == "shortRe" {
						short[names[i].Name] = true
					}
				}
			}
			return true
		})
	}
	for _, file := range parsed {
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || !strings.HasPrefix(sel.Sel.Name, "Find") && !strings.HasPrefix(sel.Sel.Name, "Match") {
				return true
			}
			if recv, ok := sel.X.(*ast.Ident); !ok || !short[recv.Name] {
				return true
			}
			for _, arg := range call.Args {
				if src, ok := arg.(*ast.SelectorExpr); ok && src.Sel.Name == "src" {
					t.Errorf("%s: shortRe pattern %s.%s runs over a whole bundle; compile it with scanRe or run it through findAround",
						fset.Position(call.Pos()), sel.X.(*ast.Ident).Name, sel.Sel.Name)
				}
			}
			return true
		})
	}
	for _, file := range parsed {
		for _, decl := range file.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && (fn.Name.Name == "scanRe" || fn.Name.Name == "shortRe") {
				continue
			}
			ast.Inspect(decl, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "regexp" {
					switch sel.Sel.Name {
					case "MustCompile", "Compile", "MustCompilePOSIX", "CompilePOSIX":
						t.Errorf("%s: regexp.%s outside scanRe and shortRe", fset.Position(sel.Pos()), sel.Sel.Name)
					}
				}
				return true
			})
		}
	}
}

func TestScanReRefusesAShortLiteralPrefix(t *testing.T) {
	for _, pattern := range []string{`[,;]([\w$]+)="memory"`, `(?:^|[^\w$])x=`, `\bscope:`, `"([^"]*)"`, `\{v:[\w$]+`} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("scanRe(%q) compiled a pattern opening on no literal of %d bytes", pattern, scanRePrefixFloor)
				}
			}()
			scanRe(pattern)
		}()
	}
	if re := scanRe(`="memory";`); re == nil {
		t.Error("scanRe refused a pattern opening on a literal")
	}
}
