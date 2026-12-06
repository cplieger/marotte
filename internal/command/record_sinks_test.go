package command

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// sinkCallers are the only functions that may call a record sink: the destructive entry points' store halves, the
// teardown job and the delete grade it runs, and the by-chain teardown that removes the Bot directory last.
var sinkCallers = []string{
	"chat.Store.deleteIf",
	"chat.Store.purgeIdleLocked",
	"chat.Store.remove",
	"chat.removeDir",
	"command.Membership.runJob",
	"command.deleteChatTeardown",
	"agent.Runtime.DeleteChatStateByChain",
}

// sinkCall names the sink a call reaches, or "": the chat store's remove, removeDir, beginTeardown and os.RemoveAll, and
// bot.RemoveDir and DeleteChatStateByChain anywhere.
func sinkCall(pkg string, call *ast.CallExpr) string {
	switch fn := call.Fun.(type) {
	case *ast.SelectorExpr:
		x, _ := fn.X.(*ast.Ident)
		switch {
		case fn.Sel.Name == "DeleteChatStateByChain":
			return fn.Sel.Name
		case x != nil && x.Name == "bot" && fn.Sel.Name == "RemoveDir":
			return "bot.RemoveDir"
		case pkg == "chat" && x != nil && x.Name == "os" && fn.Sel.Name == "RemoveAll":
			return "os.RemoveAll"
		case pkg == "chat" && (fn.Sel.Name == "remove" || fn.Sel.Name == "beginTeardown"):
			return fn.Sel.Name
		}
	case *ast.Ident:
		if pkg == "chat" && fn.Name == "removeDir" {
			return fn.Name
		}
	}
	return ""
}

// funcName is decl's name qualified by its package and receiver type.
func funcName(pkg string, decl *ast.FuncDecl) string {
	if decl.Recv == nil || len(decl.Recv.List) == 0 {
		return pkg + "." + decl.Name.Name
	}
	typ := decl.Recv.List[0].Type
	if star, ok := typ.(*ast.StarExpr); ok {
		typ = star.X
	}
	if id, ok := typ.(*ast.Ident); ok {
		return pkg + "." + id.Name + "." + decl.Name.Name
	}
	return pkg + ".?." + decl.Name.Name
}

// unlistedSinkCalls names each sink call in src made from a function not in callers.
func unlistedSinkCalls(t *testing.T, pkg, path string, src any, callers []string) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), path, src, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	var out []string
	for _, d := range f.Decls {
		decl, ok := d.(*ast.FuncDecl)
		if !ok || decl.Body == nil {
			continue
		}
		name := funcName(pkg, decl)
		ast.Inspect(decl.Body, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok {
				if sink := sinkCall(pkg, call); sink != "" && !slices.Contains(callers, name) {
					out = append(out, name+" calls "+sink)
				}
			}
			return true
		})
	}
	return out
}

func TestRecordSinks_OnlyListedFunctionsCallThem(t *testing.T) {
	for _, pkg := range []string{"chat", "command", "agent", "composition"} {
		dir := filepath.Join("..", pkg)
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
				continue
			}
			path := filepath.Join(dir, e.Name())
			if bad := unlistedSinkCalls(t, pkg, path, nil, sinkCallers); len(bad) != 0 {
				t.Errorf("%s: %v", path, bad)
			}
		}
	}
}

func TestRecordSinks_RefusesASinkCallFromAnUnlistedFunction(t *testing.T) {
	src := `package chat
func (s *Store) sweepAll(id string) { s.remove(id); os.RemoveAll(id) }
func (s *Store) deleteIf(id string) { s.remove(id) }
func helper(id string) { bot.RemoveDir(id, nil) }
`
	got := unlistedSinkCalls(t, "chat", "fixture.go", src, sinkCallers)

	want := []string{"chat.Store.sweepAll calls remove", "chat.Store.sweepAll calls os.RemoveAll", "chat.helper calls bot.RemoveDir"}
	if !slices.Equal(got, want) {
		t.Errorf("unlisted = %v, want %v", got, want)
	}
}
