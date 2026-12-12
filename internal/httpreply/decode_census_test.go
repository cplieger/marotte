package httpreply

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// oneShotDecodes is each encoding/json Decoder in file that decodes a value with nothing proving the input ends
// after it, so `{"a":1} {"b":2}` reads as `{"a":1}`: a NewDecoder(...).Decode chain, a kept decoder its function
// neither walks with More nor reads to io.EOF (eofChecked), and, failing closed, a decoder the census cannot
// follow (not kept in a local, or two locals of one name in a function). A decoder handed to another function
// counts as a one-shot decode unless its own function walks it or reads it to io.EOF.
func oneShotDecodes(file *ast.File) []token.Pos {
	pkg := ""
	for _, imp := range file.Imports {
		if path, _ := strconv.Unquote(imp.Path.Value); path == "encoding/json" {
			pkg = "json"
			if imp.Name != nil {
				pkg = imp.Name.Name
			}
		}
	}
	if pkg == "" {
		return nil
	}
	var bad []token.Pos
	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Body != nil {
			bad = append(bad, oneShotDecodesIn(fn.Body, pkg)...)
		}
	}
	return bad
}

func oneShotDecodesIn(body *ast.BlockStmt, pkg string) []token.Pos {
	isNew := func(e ast.Expr) bool {
		call, ok := e.(*ast.CallExpr)
		if !ok {
			return false
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "NewDecoder" {
			return false
		}
		x, ok := sel.X.(*ast.Ident)
		return ok && x.Name == pkg
	}
	kept := map[*ast.CallExpr]string{}
	declared := map[string]token.Pos{}
	var bad []token.Pos
	keep := func(lhs, rhs []ast.Expr) {
		for i, r := range rhs {
			if !isNew(r) || len(lhs) != len(rhs) {
				continue
			}
			id, ok := lhs[i].(*ast.Ident)
			if !ok {
				continue
			}
			if _, twice := declared[id.Name]; twice {
				bad = append(bad, r.Pos())
			}
			declared[id.Name] = r.Pos()
			kept[r.(*ast.CallExpr)] = id.Name
		}
	}
	chained := map[*ast.CallExpr]bool{}
	calls := map[string]map[string]bool{}
	handed := map[string]bool{}
	ast.Inspect(body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt:
			keep(n.Lhs, n.Rhs)
		case *ast.ValueSpec:
			lhs := make([]ast.Expr, len(n.Names))
			for i, name := range n.Names {
				lhs[i] = name
			}
			keep(lhs, n.Values)
		case *ast.CallExpr:
			for _, arg := range n.Args {
				if id, ok := arg.(*ast.Ident); ok {
					handed[id.Name] = true
				}
			}
			sel, ok := n.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if isNew(sel.X) {
				chained[sel.X.(*ast.CallExpr)] = true
			}
			if id, ok := sel.X.(*ast.Ident); ok {
				if calls[id.Name] == nil {
					calls[id.Name] = map[string]bool{}
				}
				calls[id.Name][sel.Sel.Name] = true
			}
		}
		return true
	})
	eof := eofChecked(body)
	ast.Inspect(body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || !isNew(call) {
			return true
		}
		name, isKept := kept[call]
		switch {
		case !isKept || chained[call]:
			bad = append(bad, call.Pos())
		case (calls[name]["Decode"] || handed[name]) && !calls[name]["More"] && !eof[name]:
			bad = append(bad, call.Pos())
		}
		return true
	})
	slices.Sort(bad)
	return slices.Compact(bad)
}

// eofChecked is each decoder name whose Token error is tested against io.EOF where it is read, by the if that
// assigns it or by an if right after the assignment, and whose non-EOF path returns a failure (leavesUnlessEOF).
// A check inside a function literal is not counted, since its return does not leave the decoding function.
func eofChecked(body *ast.BlockStmt) map[string]bool {
	checked := map[string]bool{}
	check := func(dec, errName string, ifs *ast.IfStmt, after ast.Stmt) {
		if positive, ok := eofTest(ifs.Cond, errName); ok && leavesUnlessEOF(ifs, after, positive, errName) {
			checked[dec] = true
		}
	}
	at := func(list []ast.Stmt, i int) ast.Stmt {
		if i < len(list) {
			return list[i]
		}
		return nil
	}
	inList := func(list []ast.Stmt) {
		for i, s := range list {
			if ifs, ok := s.(*ast.IfStmt); ok {
				if dec, errName, ok := tokenErr(ifs.Init); ok {
					check(dec, errName, ifs, at(list, i+1))
				}
			}
			if dec, errName, ok := tokenErr(s); ok {
				if next, ok := at(list, i+1).(*ast.IfStmt); ok && next.Init == nil {
					check(dec, errName, next, at(list, i+2))
				}
			}
		}
	}
	ast.Inspect(body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.IfStmt:
			if next, ok := n.Else.(*ast.IfStmt); ok {
				inList([]ast.Stmt{next})
			}
		case *ast.BlockStmt:
			inList(n.List)
		case *ast.CaseClause:
			inList(n.Body)
		case *ast.CommClause:
			inList(n.Body)
		}
		return true
	})
	return checked
}

// tokenErr reads `_, err := dec.Token()` (or `=`) as the decoder's name and the error's name.
func tokenErr(s ast.Stmt) (dec, errName string, ok bool) {
	assign, isAssign := s.(*ast.AssignStmt)
	if !isAssign || len(assign.Lhs) != 2 || len(assign.Rhs) != 1 {
		return "", "", false
	}
	call, isCall := assign.Rhs[0].(*ast.CallExpr)
	if !isCall || len(call.Args) != 0 {
		return "", "", false
	}
	sel, isSel := call.Fun.(*ast.SelectorExpr)
	if !isSel || sel.Sel.Name != "Token" {
		return "", "", false
	}
	x, isIdent := sel.X.(*ast.Ident)
	errID, isErr := assign.Lhs[1].(*ast.Ident)
	if !isIdent || !isErr || errID.Name == "_" {
		return "", "", false
	}
	return x.Name, errID.Name, true
}

// eofTest reads a cond that is exactly errors.Is(errName, io.EOF) or errName == io.EOF (positive), or their
// negation or != (not positive). A wider cond fails closed, since its other terms can skip either arm.
func eofTest(cond ast.Expr, errName string) (positive, ok bool) {
	isName := func(e ast.Expr, pkg, name string) bool {
		if pkg == "" {
			id, ok := e.(*ast.Ident)
			return ok && id.Name == name
		}
		sel, ok := e.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != name {
			return false
		}
		x, ok := sel.X.(*ast.Ident)
		return ok && x.Name == pkg
	}
	pair := func(a, b ast.Expr) bool { return isName(a, "", errName) && isName(b, "io", "EOF") }
	isCall := func(e ast.Expr) bool {
		call, ok := e.(*ast.CallExpr)
		return ok && isName(call.Fun, "errors", "Is") && len(call.Args) == 2 && pair(call.Args[0], call.Args[1])
	}
	switch c := cond.(type) {
	case *ast.UnaryExpr:
		return false, c.Op == token.NOT && isCall(c.X)
	case *ast.CallExpr:
		return true, isCall(c)
	case *ast.BinaryExpr:
		if !pair(c.X, c.Y) && !pair(c.Y, c.X) {
			return false, false
		}
		return c.Op == token.EQL, c.Op == token.EQL || c.Op == token.NEQ
	}
	return false, false
}

// leavesUnlessEOF reports whether ifs returns a failure when the token is not io.EOF: a negated test's body, a
// positive test's else, or with no else the statement after ifs (after, nil when none) ends in a return whose last
// result is neither nil nor the Token error, which is nil when a second value follows the first.
func leavesUnlessEOF(ifs *ast.IfStmt, after ast.Stmt, positive bool, errName string) bool {
	last := after
	switch {
	case !positive:
		last = lastStmt(ifs.Body)
	case ifs.Else != nil:
		els, ok := ifs.Else.(*ast.BlockStmt)
		if !ok {
			return false
		}
		last = lastStmt(els)
	}
	ret, ok := last.(*ast.ReturnStmt)
	if !ok || len(ret.Results) == 0 {
		return false
	}
	id, isIdent := ret.Results[len(ret.Results)-1].(*ast.Ident)
	return !isIdent || (id.Name != "nil" && id.Name != errName)
}

func lastStmt(b *ast.BlockStmt) ast.Stmt {
	if len(b.List) == 0 {
		return nil
	}
	return b.List[len(b.List)-1]
}

func TestOneShotDecodes_ReadsHowEachDecoderIsUsed(t *testing.T) {
	cases := []struct {
		name, body string
		bad        int
	}{
		{"a chained decode", `json.NewDecoder(r.Body).Decode(&v)`, 1},
		{"a chained decode through a limit", `json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&v)`, 1},
		{"a kept decoder with no EOF check", `dec := json.NewDecoder(r); dec.DisallowUnknownFields(); _ = dec.Decode(&v)`, 1},
		{"a var-declared decoder with no EOF check", `var dec = json.NewDecoder(r); _ = dec.Decode(&v)`, 1},
		{"a decoder handed on", `use(json.NewDecoder(r))`, 1},
		{"a decoder kept in a field", `s.dec = json.NewDecoder(r)`, 1},
		{"a kept decoder handed on", `dec := json.NewDecoder(r); readOne(dec)`, 1},
		{"a token walker handed on", `dec := json.NewDecoder(r); for dec.More() { skipValue(dec) }`, 0},
		{"two decoders of one name", `dec := json.NewDecoder(a); if _, err := dec.Token(); !errors.Is(err, io.EOF) { return errTrailing }; dec = json.NewDecoder(b); _ = dec.Decode(&v)`, 1},
		{"a decode then a discarded token", `dec := json.NewDecoder(r); _ = dec.Decode(&v); _, _ = dec.Token()`, 1},
		{"a decode then an unchecked token error", `dec := json.NewDecoder(r); _ = dec.Decode(&v); _, err := dec.Token(); _ = err`, 1},
		{"a decode then a token error checked later", `dec := json.NewDecoder(r); _ = dec.Decode(&v); _, err := dec.Token(); use(); if errors.Is(err, io.EOF) {}`, 1},
		{"a decode then another decoder's EOF", `dec := json.NewDecoder(r); _ = dec.Decode(&v); if _, err := other.Token(); errors.Is(err, io.EOF) {}`, 1},
		{"a decode then an EOF check in the if", `dec := json.NewDecoder(r); _ = dec.Decode(&v); if _, err := dec.Token(); !errors.Is(err, io.EOF) { return errTrailing }`, 0},
		{"a decode then an EOF check after", `dec := json.NewDecoder(r); _ = dec.Decode(&v); _, err := dec.Token(); if err != io.EOF { return errTrailing }`, 0},
		{"a decode then a positive EOF check with an else", `dec := json.NewDecoder(r); _ = dec.Decode(&v); if _, err := dec.Token(); errors.Is(err, io.EOF) { return nil } else { return errTrailing }`, 0},
		{"a decode then an EOF check with an empty body", `dec := json.NewDecoder(r); _ = dec.Decode(&v); if _, err := dec.Token(); !errors.Is(err, io.EOF) {}`, 1},
		{"a decode then an EOF check that does not leave", `dec := json.NewDecoder(r); _ = dec.Decode(&v); _, err := dec.Token(); if err != io.EOF { log(err) }`, 1},
		{"a decode then a positive EOF check with no else", `dec := json.NewDecoder(r); _ = dec.Decode(&v); if _, err := dec.Token(); errors.Is(err, io.EOF) { return nil }`, 1},
		{"a decode then a positive EOF check and a failure after it", `dec := json.NewDecoder(r); _ = dec.Decode(&v); if _, e := dec.Token(); e == io.EOF { return nil }; return errTrailing`, 0},
		{"a decode then a token error, a positive EOF check and a failure after it", `dec := json.NewDecoder(r); _ = dec.Decode(&v); _, err := dec.Token(); if errors.Is(err, io.EOF) { return nil }; return errTrailing`, 0},
		{"a decode then a positive EOF check and nil after it", `dec := json.NewDecoder(r); _ = dec.Decode(&v); if _, err := dec.Token(); errors.Is(err, io.EOF) { return nil }; return nil`, 1},
		{"a decode then a positive EOF check and the token error after it", `dec := json.NewDecoder(r); _ = dec.Decode(&v); if _, err := dec.Token(); errors.Is(err, io.EOF) { return nil }; return err`, 1},
		{"a decode then a positive EOF check and another statement after it", `dec := json.NewDecoder(r); _ = dec.Decode(&v); if _, err := dec.Token(); errors.Is(err, io.EOF) { return nil }; log(); return errTrailing`, 1},
		{"a decode then an EOF test in a wider condition", `dec := json.NewDecoder(r); _ = dec.Decode(&v); if _, err := dec.Token(); !errors.Is(err, io.EOF) && strict { return errTrailing }`, 1},
		{"an EOF break in a loop with a condition", `dec := json.NewDecoder(r); for i := 0; i < 1; i++ { _, err := dec.Token(); if errors.Is(err, io.EOF) { break } }; readOne(dec)`, 1},
		{"a decode then an EOF check that returns nil", `dec := json.NewDecoder(r); _ = dec.Decode(&v); if _, err := dec.Token(); !errors.Is(err, io.EOF) { return nil }`, 1},
		{"a decode then an EOF check that returns the token error", `dec := json.NewDecoder(r); _ = dec.Decode(&v); if _, err := dec.Token(); !errors.Is(err, io.EOF) { return err }`, 1},
		{"a decode then a positive EOF check whose else returns nil", `dec := json.NewDecoder(r); _ = dec.Decode(&v); if _, err := dec.Token(); errors.Is(err, io.EOF) { return errTrailing } else { return nil }`, 1},
		{"a decode then an EOF check in a nested function", `dec := json.NewDecoder(r); _ = dec.Decode(&v); _ = func() error { if _, err := dec.Token(); !errors.Is(err, io.EOF) { return errTrailing }; return nil }()`, 1},
		{"a decode then a bare return in a nested function", `dec := json.NewDecoder(r); _ = dec.Decode(&v); func() { if _, err := dec.Token(); !errors.Is(err, io.EOF) { return } }()`, 1},
		{"a decode then tokens discarded to EOF", `dec := json.NewDecoder(r); _ = dec.Decode(&v); for { _, err := dec.Token(); if errors.Is(err, io.EOF) { break } }`, 1},
		{"a token loop to EOF handed on", `dec := json.NewDecoder(r); for { _, err := dec.Token(); if errors.Is(err, io.EOF) { break } }; readOne(dec)`, 1},
		{"a token walk", `dec := json.NewDecoder(r); for dec.More() { _ = dec.Decode(&v) }`, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			src := "package p\nimport \"encoding/json\"\nfunc f() {\n" + c.body + "\n}\n"
			file, err := parser.ParseFile(token.NewFileSet(), "p.go", src, 0)
			if err != nil {
				t.Fatal(err)
			}
			if got := len(oneShotDecodes(file)); got != c.bad {
				t.Errorf("%s: %d refused, want %d", c.body, got, c.bad)
			}
		})
	}
}

// Every JSON value the module decodes is read as exactly one value: DecodeJSONInto, json.Unmarshal, or
// a decoder that asks for the next token. Build-tagged files are read too, since ParseFile ignores tags.
func TestJSONDecoders_RefuseDataAfterTheValue(t *testing.T) {
	fset := token.NewFileSet()
	err := filepath.WalkDir("../..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != "../.." && (d.Name() == "node_modules" || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		for _, pos := range oneShotDecodes(file) {
			t.Errorf("%s decodes JSON with no check for data after the value; use httpreply.DecodeJSONInto or ask the decoder for io.EOF",
				fset.Position(pos))
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk the module: %v", err)
	}
}

// libraryDecodes is each use in file of httpserver's own body decoders, which refuse a Unicode noncharacter.
func libraryDecodes(file *ast.File) []token.Pos {
	pkg := ""
	for _, imp := range file.Imports {
		if path, _ := strconv.Unquote(imp.Path.Value); path == "github.com/cplieger/go/httpserver/v3" {
			pkg = "httpserver"
			if imp.Name != nil {
				pkg = imp.Name.Name
			}
		}
	}
	if pkg == "" {
		return nil
	}
	var bad []token.Pos
	ast.Inspect(file, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if x, ok := sel.X.(*ast.Ident); ok && x.Name == pkg && (sel.Sel.Name == "DecodeJSONInto" || sel.Sel.Name == "DecodeBody") {
			bad = append(bad, sel.Pos())
		}
		return true
	})
	return bad
}

// Every request body in the module is decoded through httpreply's door, so none refuses a noncharacter.
func TestRequestBodies_DecodeThroughHTTPReply(t *testing.T) {
	fset := token.NewFileSet()
	err := filepath.WalkDir("../..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != "../.." && (d.Name() == "node_modules" || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		for _, pos := range libraryDecodes(file) {
			t.Errorf("%s decodes a body with httpserver's decoder, which refuses a noncharacter; use httpreply.DecodeJSONInto, DecodeJSON, DecodeBody or DecodeBodyOptional",
				fset.Position(pos))
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk the module: %v", err)
	}
}

func TestLibraryDecodes_FindsEachCallUnderItsImportName(t *testing.T) {
	for _, c := range []struct {
		name, src string
		bad       int
	}{
		{"DecodeJSONInto", `import "github.com/cplieger/go/httpserver/v3"
func f() { _ = httpserver.DecodeJSONInto(nil, nil, nil, 0) }`, 1},
		{"DecodeBody under an alias", `import hs "github.com/cplieger/go/httpserver/v3"
func f() { _ = hs.DecodeBody(nil, nil, nil, "") }`, 1},
		{"a func value", `import "github.com/cplieger/go/httpserver/v3"
var g = httpserver.DecodeJSONInto`, 1},
		{"another httpserver helper", `import "github.com/cplieger/go/httpserver/v3"
func f() { httpserver.LimitBody(nil, nil, 0) }`, 0},
		{"another package's DecodeBody", `import "example.com/httpserver"
func f() { _ = httpserver.DecodeBody(nil) }`, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			file, err := parser.ParseFile(token.NewFileSet(), "p.go", "package p\n"+c.src+"\n", 0)
			if err != nil {
				t.Fatal(err)
			}
			if got := len(libraryDecodes(file)); got != c.bad {
				t.Errorf("%d found, want %d", got, c.bad)
			}
		})
	}
}
