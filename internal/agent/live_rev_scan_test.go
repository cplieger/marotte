package agent

// The liveness revision's write discipline, by source: a liveness field written, a revision minted or read, or a
// revisioned turn_opened built outside its one owner fails, in production and test files alike.

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// stubImporter hands the checker an empty package for every import: the rules below select only this package's own
// lifecycle fields, which type-check without the imported ones.
type stubImporter struct{}

var majorSuffix = regexp.MustCompile(`^v[0-9]+$`)

func (stubImporter) Import(path string) (*types.Package, error) {
	parts := strings.Split(path, "/")
	name := parts[len(parts)-1]
	if majorSuffix.MatchString(name) && len(parts) > 1 {
		name = parts[len(parts)-2]
	}
	p := types.NewPackage(path, strings.ReplaceAll(name, "-", ""))
	p.MarkComplete()
	return p, nil
}

type liveScan struct {
	bad []string
	// writes counts the allowed writes of each liveness field, so a scan that matches nothing is caught.
	writes map[string]int
}

func scanLiveRevisions(t *testing.T, fset *token.FileSet, files []*ast.File) liveScan {
	t.Helper()
	info := &types.Info{Selections: map[*ast.SelectorExpr]*types.Selection{}}
	conf := types.Config{Importer: stubImporter{}, Error: func(error) {}}
	pkg, _ := conf.Check("agent", fset, files, info)
	obj := pkg.Scope().Lookup("chatLifecycle")
	if obj == nil {
		t.Fatal("the scanned package declares no chatLifecycle")
	}
	st, ok := obj.Type().Underlying().(*types.Struct)
	if !ok {
		t.Fatal("chatLifecycle is not a struct")
	}
	fields := map[*types.Var]string{}
	for f := range st.Fields() {
		switch f.Name() {
		case "own", "pending", "reserved", "rev":
			fields[f] = f.Name()
		}
	}
	field := func(e ast.Expr) string {
		sel, ok := ast.Unparen(e).(*ast.SelectorExpr)
		if !ok {
			return ""
		}
		if s := info.Selections[sel]; s != nil {
			if v, ok := s.Obj().(*types.Var); ok {
				return fields[v]
			}
		}
		return ""
	}
	isMint := func(call *ast.CallExpr) bool {
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "mintLocked" {
			return false
		}
		s := info.Selections[sel]
		return s != nil && strings.HasSuffix(types.TypeString(s.Recv(), nil), "chatLifecycle")
	}
	out := liveScan{writes: map[string]int{}}
	for _, f := range files {
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			name, lifecycleMethod := fn.Name.Name, false
			if fn.Recv != nil && len(fn.Recv.List) == 1 {
				lifecycleMethod = strings.TrimPrefix(types.ExprString(fn.Recv.List[0].Type), "*") == "chatLifecycle"
			}
			setter := lifecycleMethod && name == "setLiveLocked"
			report := func(pos token.Pos, what string) {
				out.bad = append(out.bad, fset.Position(pos).String()+": "+name+" "+what)
			}
			written := map[*ast.SelectorExpr]bool{}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.AssignStmt:
					for _, l := range x.Lhs {
						if fld := field(l); fld != "" && fld != "rev" {
							written[ast.Unparen(l).(*ast.SelectorExpr)] = true
							if setter {
								out.writes[fld]++
							} else {
								report(x.Pos(), "writes lc."+fld+" outside setLiveLocked")
							}
						}
					}
				case *ast.IncDecStmt:
					if fld := field(x.X); fld != "" && fld != "rev" && !setter {
						report(x.Pos(), "writes lc."+fld+" outside setLiveLocked")
					}
				case *ast.UnaryExpr:
					if fld := field(x.X); x.Op == token.AND && fld != "" && fld != "rev" && !setter {
						report(x.Pos(), "takes &lc."+fld+" outside setLiveLocked")
					}
				case *ast.CallExpr:
					if isMint(x) && (!lifecycleMethod || (name != "setLiveLocked" && name != "endLifeLocked")) {
						report(x.Pos(), "mints a revision outside setLiveLocked and endLifeLocked")
					}
				case *ast.SelectorExpr:
					if field(x) == "rev" && (!lifecycleMethod || !strings.HasSuffix(name, "Locked")) {
						report(x.Pos(), "reads lc.rev outside the lifecycle's locked methods")
					}
				case *ast.CompositeLit:
					if x.Type != nil && strings.HasSuffix(types.ExprString(x.Type), "TurnOpenedPayload") && name != "announceTurnOpened" {
						for _, el := range x.Elts {
							if kv, ok := el.(*ast.KeyValueExpr); ok && types.ExprString(kv.Key) == "LiveRev" {
								report(x.Pos(), "builds a turn_opened with a live_rev outside announceTurnOpened")
							}
						}
					}
				}
				return true
			})
		}
	}
	return out
}

func parsePackageAgent(t *testing.T) (*token.FileSet, []*ast.File) {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var files []*ast.File
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
			continue
		}
		f, err := parser.ParseFile(fset, e.Name(), nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("parse %s: %v", e.Name(), err)
		}
		if f.Name.Name == "agent" {
			files = append(files, f)
		}
	}
	return fset, files
}

func TestLiveRev_OnlyTheSetterWritesLivenessAndOnlyMintsAdvanceIt(t *testing.T) {
	t.Parallel()
	fset, files := parsePackageAgent(t)

	got := scanLiveRevisions(t, fset, files)

	for _, b := range got.bad {
		t.Error(b)
	}
	for _, fld := range []string{"own", "pending", "reserved"} {
		if got.writes[fld] == 0 {
			t.Errorf("setLiveLocked writes no lc.%s: the scan matched nothing, so it pins nothing", fld)
		}
	}
}

const liveScanFixture = `package agent

type activeTurn struct{}

type chatLifecycle struct {
	own, pending *activeTurn
	reserved     bool
	rev          uint64
}

type TurnOpenedPayload struct{ LiveRev *uint64 }

func (lc *chatLifecycle) setLiveLocked(own, pending *activeTurn, reserved bool) uint64 {
	lc.own, lc.pending, lc.reserved = own, pending, reserved
	return lc.mintLocked()
}
func (lc *chatLifecycle) mintLocked() uint64 { lc.rev++; return lc.rev }
func (lc *chatLifecycle) endLifeLocked()     { lc.mintLocked() }
func (lc *chatLifecycle) revLocked() uint64  { return lc.rev }
func announceTurnOpened(n *uint64) TurnOpenedPayload { return TurnOpenedPayload{LiveRev: n} }

func badOwn(lc *chatLifecycle)                { lc.own = nil }
func badReserved(lc *chatLifecycle)           { lc.reserved = true }
func (lc *chatLifecycle) badPending()         { lc.pending = nil }
func badMint(lc *chatLifecycle)               { lc.mintLocked() }
func badRead(lc *chatLifecycle) uint64        { return lc.rev }
func badPayload(n *uint64) TurnOpenedPayload  { return TurnOpenedPayload{LiveRev: n} }
`

func TestLiveRev_TheScanRefusesEveryKindOfViolation(t *testing.T) {
	t.Parallel()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "fixture.go", liveScanFixture, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}

	got := scanLiveRevisions(t, fset, []*ast.File{f})

	for _, want := range []string{"badOwn", "badReserved", "badPending", "badMint", "badRead", "badPayload"} {
		if !slices.ContainsFunc(got.bad, func(b string) bool { return strings.Contains(b, ": "+want+" ") }) {
			t.Errorf("the scan does not refuse %s; it reported %q", want, got.bad)
		}
	}
	if len(got.bad) != 6 {
		t.Errorf("the scan reported %d violations, want the fixture's 6: %q", len(got.bad), got.bad)
	}
}
