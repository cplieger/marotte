package subject

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

// declaredKinds parses this package's source for every Kind constant. It reads source because
// the question is which kind the table does not mention.
func declaredKinds(t *testing.T) []Kind {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read internal/subject: %v", err)
	}
	fset := token.NewFileSet()
	var out []Kind
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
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
				if !ok || vs.Type == nil || len(vs.Values) != len(vs.Names) {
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
					out = append(out, Kind(s))
				}
			}
		}
	}
	if len(out) == 0 {
		t.Fatal("parsed internal/subject and found no Kind constants; the scan is broken, not the table")
	}
	return out
}

func TestTopics_EveryKindHasOneRow(t *testing.T) {
	rows := map[Kind]int{}
	for _, r := range Topics() {
		rows[r.Kind]++
	}
	declared := map[Kind]bool{}
	for _, k := range declaredKinds(t) {
		declared[k] = true
		switch rows[k] {
		case 0:
			t.Errorf("subject.Kind %q has no row in the topic table: emit and the page cannot agree on its topic", k)
		case 1:
		default:
			t.Errorf("subject.Kind %q has %d rows in the topic table, want one", k, rows[k])
		}
	}
	for k := range rows {
		if !declared[k] {
			t.Errorf("the topic table has a row for %q, which is no subject.Kind", k)
		}
	}
}

func TestTopicOf_SpellsEachShape(t *testing.T) {
	cases := []struct {
		kind Kind
		ref  string
		want string
	}{
		// emit publishes a chat's frames as broadcasts.
		{KindChat, "c-1", ""},
		{KindLiveTurn, "t-1", ""},
		// A run turn's ref is `<workflowID>/<turn>`; its frames ride the run's topic.
		{KindRunTurn, "wf_a/3", marotte.RunTopic("wf_a")},
		{KindChats, "", ""},
		{KindTabs, "", ""},
		{KindRuns, "", ""},
		{KindPending, "", ""},
		{KindCatalog, "", ""},
		{KindStatus, "", ""},
		{KindForgeInventory, "conn-1", ""},
		{KindMCPStatus, "", ""},
		{KindMCPIdentityProvider, "", ""},
	}
	for _, c := range cases {
		got, ok := TopicOf(c.kind, c.ref)
		if !ok {
			t.Errorf("TopicOf(%q, %q) answered no row", c.kind, c.ref)
			continue
		}
		if got != c.want {
			t.Errorf("TopicOf(%q, %q) = %q, want %q", c.kind, c.ref, got, c.want)
		}
	}
}

func TestTopicOf_AnUnknownKindHasNoRow(t *testing.T) {
	if got, ok := TopicOf(Kind("no_such_kind"), "x"); ok {
		t.Errorf("TopicOf(no_such_kind) = %q, ok; an unknown kind has no topic", got)
	}
}

func TestTopicOf_ARunTurnRefWithoutATurnIsTheRun(t *testing.T) {
	if got, _ := TopicOf(KindRunTurn, "wf_a"); got != marotte.RunTopic("wf_a") {
		t.Errorf("TopicOf(run_turn, wf_a) = %q, want %q", got, marotte.RunTopic("wf_a"))
	}
}
