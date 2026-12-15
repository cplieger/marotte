package wirespec

import (
	"cmp"
	"errors"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"slices"
	"testing"

	"golang.org/x/tools/go/packages"
)

// TestRegistry_EnumValuesListEveryConstant pins each registered enum's Values to its constants in
// source order: wiregen takes an enum's members from Values alone, so a constant left out of it
// would silently drop from the wire.
func TestRegistry_EnumValuesListEveryConstant(t *testing.T) {
	var paths []string
	for _, ref := range wireEnums {
		if !slices.Contains(paths, ref.Type.PkgPath) {
			paths = append(paths, ref.Type.PkgPath)
		}
	}
	cfg := &packages.Config{Mode: packages.NeedName | packages.NeedTypes | packages.NeedSyntax | packages.NeedTypesInfo}
	pkgs, err := packages.Load(cfg, paths...)
	if err != nil {
		t.Fatalf("load enum packages: %v", err)
	}
	byPath := map[string]*packages.Package{}
	for _, p := range pkgs {
		if len(p.Errors) > 0 {
			t.Fatalf("load %s: %v", p.PkgPath, p.Errors)
		}
		byPath[p.PkgPath] = p
	}
	for _, ref := range wireEnums {
		t.Run(ref.Type.Name, func(t *testing.T) {
			p := byPath[ref.Type.PkgPath]
			obj := p.Types.Scope().Lookup(ref.Type.Name)
			if obj == nil {
				t.Fatalf("%s.%s is not declared", p.Name, ref.Type.Name)
			}
			named, ok := obj.Type().(*types.Named)
			if !ok {
				t.Fatalf("%s.%s is not a named type", p.Name, ref.Type.Name)
			}
			want := declaredConstants(p, named)
			got, err := literalValues(p, named)
			if err != nil {
				t.Fatalf("%s.%s: %v", p.Name, ref.Type.Name, err)
			}
			if !slices.Equal(got, want) {
				t.Errorf("%s.%s Values() = %q, want its constants in source order %q", p.Name, ref.Type.Name, got, want)
			}
		})
	}
}

// declaredConstants returns the values of named's package-level constants, in file then position order.
func declaredConstants(p *packages.Package, named *types.Named) []string {
	type site struct {
		pos   token.Position
		value string
	}
	var sites []site
	scope := p.Types.Scope()
	for _, name := range scope.Names() {
		c, ok := scope.Lookup(name).(*types.Const)
		if ok && types.Identical(c.Type(), named) {
			sites = append(sites, site{p.Fset.Position(c.Pos()), constant.StringVal(c.Val())})
		}
	}
	slices.SortFunc(sites, func(a, b site) int {
		return cmp.Or(cmp.Compare(a.pos.Filename, b.pos.Filename), cmp.Compare(a.pos.Offset, b.pos.Offset))
	})
	out := make([]string, len(sites))
	for i, s := range sites {
		out[i] = s.value
	}
	return out
}

// literalValues reads the []string literal named's Values method returns, which must hold constants only.
func literalValues(p *packages.Package, named *types.Named) ([]string, error) {
	for _, file := range p.Syntax {
		for _, decl := range file.Decls {
			fd, ok := decl.(*ast.FuncDecl)
			if !ok || fd.Recv == nil || fd.Name.Name != "Values" {
				continue
			}
			fn, ok := p.TypesInfo.Defs[fd.Name].(*types.Func)
			if !ok || !types.Identical(fn.Signature().Recv().Type(), named) {
				continue
			}
			var lit *ast.CompositeLit
			if len(fd.Body.List) == 1 {
				if ret, ok := fd.Body.List[0].(*ast.ReturnStmt); ok && len(ret.Results) == 1 {
					lit, _ = ret.Results[0].(*ast.CompositeLit)
				}
			}
			if lit == nil {
				return nil, errNotLiteral
			}
			out := make([]string, 0, len(lit.Elts))
			for _, elt := range lit.Elts {
				v := p.TypesInfo.Types[elt].Value
				if v == nil || v.Kind() != constant.String {
					return nil, errNotLiteral
				}
				out = append(out, constant.StringVal(v))
			}
			return out, nil
		}
	}
	return nil, errNoValues
}

var (
	errNotLiteral = errors.New("its Values must return one []string literal of string constants")
	errNoValues   = errors.New("has no Values method on the value receiver")
)
