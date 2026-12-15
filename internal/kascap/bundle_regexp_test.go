package kascap

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"testing"
)

// TestBundleReadersCompileThroughScanRe keeps every pattern in this package behind scanRe or shortRe, so a reader
// added with a raw regexp.MustCompile cannot reintroduce an unanchored whole-bundle scan.
func TestBundleReadersCompileThroughScanRe(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, path := range files {
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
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

func TestScanReRefusesAPatternWithNoLiteralPrefix(t *testing.T) {
	for _, pattern := range []string{`[,;]([\w$]+)="memory"`, `(?:^|[^\w$])x=`, `\bscope:`} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("scanRe(%q) compiled a pattern with no literal prefix", pattern)
				}
			}()
			scanRe(pattern)
		}()
	}
	if re := scanRe(`="memory";`); re == nil {
		t.Error("scanRe refused a pattern opening on a literal")
	}
}
