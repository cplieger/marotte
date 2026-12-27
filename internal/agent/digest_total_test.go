package agent

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/go/sse/v2"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/subject"
	"github.com/cplieger/marotte/internal/translate"
)

// subjectKinds parses internal/subject for every Kind constant, the members wire-codegen generates,
// so a kind added there without a digest arm fails here rather than in a gap hello.
func subjectKinds(t *testing.T) []subject.Kind {
	t.Helper()
	dir := filepath.Join("..", "subject")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read internal/subject: %v", err)
	}
	fset := token.NewFileSet()
	var out []subject.Kind
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.CONST {
				continue
			}
			for _, spec := range gen.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok || len(vs.Values) != len(vs.Names) {
					continue
				}
				if id, ok := vs.Type.(*ast.Ident); !ok || id.Name != "Kind" {
					continue
				}
				for _, v := range vs.Values {
					lit, ok := v.(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						t.Fatalf("%s: a Kind constant that is not a string literal", name)
					}
					s, err := strconv.Unquote(lit.Value)
					if err != nil {
						t.Fatalf("%s: unquote %s: %v", name, lit.Value, err)
					}
					out = append(out, subject.Kind(s))
				}
			}
		}
	}
	if len(out) == 0 {
		t.Fatal("parsed internal/subject and found no Kind constants; the scan is broken, not the digest")
	}
	return out
}

// Every kind answers gone only from the default arm or for a ref that no longer exists, so each
// kind is held at a ref that exists: one that still answers gone reached the default. A kind
// whose ref can stop existing needs a live ref below.
func TestResolveDigest_EveryRegisteredKindHasAnArm(t *testing.T) {
	t.Parallel()
	h := newBudgetRuntime(t)
	if _, err := h.chatStore.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool { c.Name = "x"; return true }); err != nil {
		t.Fatalf("seed chat: %v", err)
	}
	liveTurn, _ := h.stagePromptTurn(t, "c1")
	t.Cleanup(func() { endTurn(t, h, "c1", liveTurn) })
	runTurn, _, err := h.runs.log.open(t.Context(), &translate.RunStep{RunID: "wf-1", NodePath: "wf-1/step", SessionID: "sess-step"}, "c2")
	if err != nil {
		t.Fatalf("open step turn: %v", err)
	}
	liveRef := map[subject.Kind]string{
		subject.KindChat:     "c1",
		subject.KindLiveTurn: liveTurn,
		subject.KindRunTurn:  "wf-1/" + runTurn.ID(),
	}

	for _, kind := range subjectKinds(t) {
		if kind == "run" || kind == "run_passes" {
			t.Errorf("subject.Kind %q is the run store's subject, carried by the ask cell's revision: it is no digest kind", kind)
			continue
		}
		ref, ok := liveRef[kind]
		if !ok {
			ref = "ref-1"
		}
		states, err := h.resolveDigest(t.Context(), []sse.Held{held(kind, ref)})
		if err != nil {
			t.Errorf("%s:%s: resolveDigest: %v", kind, ref, err)
			continue
		}
		if st := stateFor(t, states, kind, ref); st.Status != sse.StatusCurrent || st.Version == "" {
			t.Errorf("%s:%s = {%q %q}, want current with a version: the digest does not serve the kind, "+
				"so a gap hello would make the page forget it", kind, ref, st.Version, st.Status)
		}
	}
}
