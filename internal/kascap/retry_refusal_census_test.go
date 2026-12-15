package kascap

import (
	"go/ast"
	"go/parser"
	"go/token"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const retryableSource = "../workflow/inspect.go"

var (
	resetBindingRe = shortRe(`[\w$]+\(([\w$]+),"resetFailedNodesRecursive"\)`)
	// resetLeafRe is the leaf arm: a node with no children is reset when its status is one of the compared ones.
	resetLeafRe = shortRe(`children\.length===0\)return ((?:[\w$]+\.status==="[a-z_]+"(?:\|\|)?)+)\?`)
	// resetSelfRe is a container's own arm: one whose subtree reset nothing is reset when its status is compared.
	resetSelfRe  = shortRe(`![\w$]+&&\(((?:[\w$]+\.status==="[a-z_]+"(?:\|\|)?)+)\)\?`)
	resetCaseRe  = shortRe(`\.status==="([a-z_]+)"`)
	emptyResetRe = "%s\\([\\w$]+\\.state\\.root,([\\w$]+)\\),([\\w$]+)\\.length===0\\)throw new Error\\(`[^`]*" +
		regexp.QuoteMeta(emptyResetMessage) + "`"
)

// emptyResetMessage is the refusal emptyResetRe ends on, the literal findAround anchors it on: the pattern opens
// on the walk's minified name, too short a prefix for a whole-bundle scan.
const emptyResetMessage = "has no failed or aborted nodes to retry."

// retryReset is KAS's whole-run retry as the census reads it: the statuses its reset walk resets a leaf and a
// container for, and whether the retry throws when that walk collects nothing.
type retryReset struct {
	leaf, container []string
	refusesEmpty    bool
}

func resetStatuses(t *testing.T, re *regexp.Regexp, body, arm string) []string {
	t.Helper()
	m := re.FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("resetFailedNodesRecursive: no %s arm matched; the walk was reshaped upstream, so fix the pattern", arm)
	}
	var out []string
	for _, c := range resetCaseRe.FindAllStringSubmatch(m[1], -1) {
		out = append(out, c[1])
	}
	slices.Sort(out)
	return out
}

func retryResetOf(t *testing.T, src string) retryReset {
	t.Helper()
	binds := allSubmatches(src, findAround(resetBindingRe, `,"resetFailedNodesRecursive")`, src))
	if len(binds) != 1 {
		t.Fatalf("found %d functions named resetFailedNodesRecursive, want exactly 1; re-anchor on KAS's retry walk", len(binds))
	}
	name := binds[0][1]
	decl := "function " + name + "("
	if n := strings.Count(src, decl); n != 1 {
		t.Fatalf("found %d declarations %q, want exactly 1", n, decl)
	}
	at := strings.Index(src, decl)
	body := jsBracketed(src, at+strings.IndexByte(src[at:], '{'))
	if body == "" {
		t.Fatal("resetFailedNodesRecursive: unbalanced braces from its declaration")
	}
	empty := shortRe(strings.Replace(emptyResetRe, "%s", regexp.QuoteMeta(name), 1))
	throws := allSubmatches(src, findAround(empty, emptyResetMessage, src))
	return retryReset{
		leaf:      resetStatuses(t, resetLeafRe, body, "leaf"),
		container: resetStatuses(t, resetSelfRe, body, "container"),
		// The walk's collector must be the array whose emptiness throws.
		refusesEmpty: len(throws) == 1 && throws[0][1] == throws[0][2],
	}
}

// declaredRetryStatuses reads workflow.retryStatuses, resolving each constant it names from the same file.
func declaredRetryStatuses(t *testing.T) []string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), retryableSource, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", retryableSource, err)
	}
	consts := map[string]string{}
	var names []string
	ast.Inspect(file, func(node ast.Node) bool {
		spec, ok := node.(*ast.ValueSpec)
		if !ok || len(spec.Names) != 1 || len(spec.Values) != 1 {
			return true
		}
		if lit, ok := spec.Values[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
			if s, err := strconv.Unquote(lit.Value); err == nil {
				consts[spec.Names[0].Name] = s
			}
		}
		if list, ok := spec.Values[0].(*ast.CompositeLit); ok && spec.Names[0].Name == "retryStatuses" {
			for _, e := range list.Elts {
				if id, ok := e.(*ast.Ident); ok {
					names = append(names, id.Name)
				}
			}
		}
		return true
	})
	out := make([]string, 0, len(names))
	for _, n := range names {
		v, ok := consts[n]
		if !ok {
			t.Fatalf("%s: retryStatuses names %s, which is no string constant of the file", retryableSource, n)
		}
		out = append(out, v)
	}
	if len(out) == 0 {
		t.Fatalf("%s: found no retryStatuses entries; the declaration moved", retryableSource)
	}
	slices.Sort(out)
	return out
}

func TestRetryRefusalExtractor(t *testing.T) {
	const src = `x;function Q$(t,e){if(!t.children||t.children.length===0)return t.status==="failed"||t.status==="aborted"?` +
		`(S(t),e.push(t.nodeId),!0):!1;let n=!1;for(let r of t.children)Q$(r,e)&&(n=!0);return n&&(t.status==="failed"||` +
		`t.status==="completed")&&(t.status="pending"),!n&&(t.status==="aborted")?(e.push(t.nodeId),!0):n}` +
		`a(Q$,"resetFailedNodesRecursive");y;if(Q$(p.state.root,m),m.length===0)throw new Error(` +
		"`Workflow '${l.workflowId}' has no failed or aborted nodes to retry.`)}"
	got := retryResetOf(t, src)
	if !slices.Equal(got.leaf, []string{"aborted", "failed"}) {
		t.Errorf("leaf = %v, want [aborted failed]", got.leaf)
	}
	if !slices.Equal(got.container, []string{"aborted"}) {
		t.Errorf("container = %v, want [aborted]: the arm that also resets a completed ancestor is not the self arm", got.container)
	}
	if !got.refusesEmpty {
		t.Error("refusesEmpty = false, want the throw after the root walk found")
	}
	if retryResetOf(t, strings.Replace(src, "m.length===0", "m.length<0", 1)).refusesEmpty {
		t.Error("refusesEmpty = true for a retry that does not throw on an empty reset")
	}
}

// TestRetryRefusalMatchesBundle fails when KAS changes which node statuses its whole-run retry resets, or stops
// refusing a retry that resets nothing: the workflow package's retryableOf withholds Retry on exactly that refusal,
// and the client reports every successful retry as resetting at least one step.
func TestRetryRefusalMatchesBundle(t *testing.T) {
	want := declaredRetryStatuses(t)
	forEachBundle(t, func(t *testing.T, b bundle) {
		got := retryResetOf(t, b.src)
		if !slices.Equal(got.leaf, want) {
			t.Errorf("resetFailedNodesRecursive resets a leaf that is %v, want workflow.retryStatuses %v", got.leaf, want)
		}
		if !slices.Equal(got.container, want) {
			t.Errorf("resetFailedNodesRecursive resets a container that is %v, want workflow.retryStatuses %v", got.container, want)
		}
		if !got.refusesEmpty {
			t.Error(`the whole-run retry no longer throws "has no failed or aborted nodes to retry." after walking ` +
				"the root, so withholding Retry for a run with no such node may hide a retry KAS would take")
		}
	})
}
