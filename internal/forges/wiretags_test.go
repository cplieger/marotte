package forges_test

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/wiregen/v3"
	"github.com/cplieger/marotte/internal/forges"
)

// Both paths are read off a type rather than written as literals, so a moved
// package cannot leave the walk scanning nothing.
var (
	forgesPkgPath   = wiregen.TypeRef[forges.PR]().PkgPath
	forgeapiPkgPath = wiregen.TypeRef[forgeapi.RepoRef]().PkgPath
)

type typeDecl struct {
	spec     *ast.TypeSpec
	forgeapi map[string]bool
}

// forgeTypeDecls parses every non-test file of this package. Source rather than
// reflection, because the registry holds names and only the declaration says
// what a field's type is written as.
func forgeTypeDecls(t *testing.T) map[string]typeDecl {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read internal/forges: %v", err)
	}
	fset := token.NewFileSet()
	out := map[string]typeDecl{}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		imported := forgeapiImportNames(file)
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.TYPE {
				continue
			}
			for _, spec := range gen.Specs {
				if ts, ok := spec.(*ast.TypeSpec); ok {
					out[ts.Name.Name] = typeDecl{spec: ts, forgeapi: imported}
				}
			}
		}
	}
	return out
}

func forgeapiImportNames(file *ast.File) map[string]bool {
	names := map[string]bool{}
	for _, imp := range file.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		if err != nil || (path != forgeapiPkgPath && !strings.HasPrefix(path, forgeapiPkgPath+"/")) {
			continue
		}
		local := path[strings.LastIndex(path, "/")+1:]
		if imp.Name != nil {
			local = imp.Name.Name
		}
		names[local] = true
	}
	return names
}

func forgeapiTypeIn(decls map[string]typeDecl, expr ast.Expr, imported, seen map[string]bool) string {
	found := ""
	ast.Inspect(expr, func(n ast.Node) bool {
		if found != "" {
			return false
		}
		switch n := n.(type) {
		case *ast.SelectorExpr:
			if pkg, ok := n.X.(*ast.Ident); ok && imported[pkg.Name] {
				found = pkg.Name + "." + n.Sel.Name
			}
			return false
		case *ast.Ident:
			d, local := decls[n.Name]
			if local && !seen[n.Name] {
				seen[n.Name] = true
				found = forgeapiTypeIn(decls, d.spec.Type, d.forgeapi, seen)
			}
		}
		return true
	})
	return found
}

// generatedForgeTypes names every type of this package the generated client has a
// decoder for. It reads the manifest wire-codegen writes, since wiregen also
// generates the types the registry reaches without listing them; CI's drift check
// holds the manifest to the registry.
func generatedForgeTypes(t *testing.T) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "static-src", "wire", "wiregen-manifest.json"))
	if err != nil {
		t.Fatalf("read the wiregen manifest: %v", err)
	}
	var manifest struct {
		Pairs []struct {
			Go struct {
				Package string `json:"package"`
				Name    string `json:"name"`
			} `json:"go"`
			TS struct {
				File string `json:"file"`
			} `json:"ts"`
		} `json:"pairs"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatalf("decode the wiregen manifest: %v", err)
	}
	var out []string
	for _, p := range manifest.Pairs {
		if p.Go.Package == forgesPkgPath && p.TS.File == "decoders.gen.ts" {
			out = append(out, p.Go.Name)
		}
	}
	return out
}

// TestWireTags_EveryGeneratedForgeStruct holds every struct the wire registry
// generates from this package to two rules: each field that reaches the wire names
// its JSON key, and none holds a forgeapi type. The first is what keeps the
// generated TypeScript's keys the ones the routes write; the second keeps a
// library change from changing the client's wire.
func TestWireTags_EveryGeneratedForgeStruct(t *testing.T) {
	decls := forgeTypeDecls(t)
	generated := generatedForgeTypes(t)
	if len(generated) == 0 {
		t.Fatalf("the wiregen manifest names no type from %s; the walk is broken, not the package", forgesPkgPath)
	}
	for _, name := range generated {
		d, ok := decls[name]
		if !ok {
			t.Errorf("forges.%s is generated but declared in no non-test file of the package", name)
			continue
		}
		st, ok := d.spec.Type.(*ast.StructType)
		if !ok {
			continue // an enum or a named map has no fields to hold to the rules
		}
		t.Run(name, func(t *testing.T) {
			for _, field := range st.Fields.List {
				for _, fieldName := range wireFieldNames(field) {
					if key := jsonKey(field); key == "" {
						t.Errorf("forges.%s.%s reaches the wire with no json key in its tag", name, fieldName)
					}
					if via := forgeapiTypeIn(decls, field.Type, d.forgeapi, map[string]bool{}); via != "" {
						t.Errorf("forges.%s.%s holds %s; a wire struct carries plain values", name, fieldName, via)
					}
				}
			}
		})
	}
}

// wireFieldNames answers the exported names field declares, the only ones
// encoding/json writes. An embedded field is named for its type.
func wireFieldNames(field *ast.Field) []string {
	var out []string
	if len(field.Names) == 0 {
		typ := field.Type
		if star, ok := typ.(*ast.StarExpr); ok {
			typ = star.X
		}
		switch typ := typ.(type) {
		case *ast.Ident:
			out = append(out, typ.Name)
		case *ast.SelectorExpr:
			out = append(out, typ.Sel.Name)
		}
	}
	for _, n := range field.Names {
		out = append(out, n.Name)
	}
	exported := out[:0]
	for _, n := range out {
		if ast.IsExported(n) {
			exported = append(exported, n)
		}
	}
	return exported
}

func jsonKey(field *ast.Field) string {
	if field.Tag == nil {
		return ""
	}
	raw, err := strconv.Unquote(field.Tag.Value)
	if err != nil {
		return ""
	}
	key, _, _ := strings.Cut(reflect.StructTag(raw).Get("json"), ",")
	return key
}
