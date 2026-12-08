package kascap

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const toolIdentitySource = "../translate/tool_identity.go"

// parseToolIdentity reads the translator's source, so the translator exports nothing for these
// tests: its single-name string consts, and its single-name values by name.
func parseToolIdentity(t *testing.T) (consts map[string]string, values map[string]ast.Expr) {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), toolIdentitySource, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", toolIdentitySource, err)
	}
	consts, values = map[string]string{}, map[string]ast.Expr{}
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
		values[spec.Names[0].Name] = spec.Values[0]
		return true
	})
	return consts, values
}

// declaredStringConst is the value of the translator's string const named name.
func declaredStringConst(t *testing.T, name string) string {
	t.Helper()
	consts, _ := parseToolIdentity(t)
	s, ok := consts[name]
	if !ok || s == "" {
		t.Fatalf("%s: no string const named %s; the declaration moved", toolIdentitySource, name)
	}
	return s
}

// declaredToolMap reads the translator's string-to-string map literal named name. A key or value
// may be a string const declared in the same file.
func declaredToolMap(t *testing.T, name string) map[string]string {
	t.Helper()
	consts, values := parseToolIdentity(t)
	literal, _ := values[name].(*ast.CompositeLit)
	if literal == nil {
		t.Fatalf("%s: no map literal named %s; the declaration moved", toolIdentitySource, name)
	}
	str := func(e ast.Expr) string {
		switch e := e.(type) {
		case *ast.BasicLit:
			if e.Kind == token.STRING {
				if s, err := strconv.Unquote(e.Value); err == nil {
					return s
				}
			}
		case *ast.Ident:
			if s, ok := consts[e.Name]; ok {
				return s
			}
		}
		t.Fatalf("%s: %s holds an entry that is neither a string literal nor a string const", toolIdentitySource, name)
		return ""
	}
	out := map[string]string{}
	for _, elt := range literal.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			t.Fatalf("%s: %s is not a keyed map literal", toolIdentitySource, name)
		}
		out[str(kv.Key)] = str(kv.Value)
	}
	if len(out) == 0 {
		t.Fatalf("%s: %s is empty", toolIdentitySource, name)
	}
	return out
}

// toolIDKeepName is the keep-names literal of KAS's membership function over the set of action types it stamps
// `_meta.kiro.toolId` for.
const toolIDKeepName = "isToolIdRoutedActionType"

// toolIDMetaSet answers that set's members, read from tokens: the one call `k(f,"isToolIdRoutedActionType")`, the
// declaration of f visible there, whose body is `return s.has(p)`, then s's one assignment in f's scope,
// `new Set([...])` of strings or of names each bound to one string, ending the expression, and no use of s but `.has(`,
// that assignment and a declaration. Any other shape is an error.
func toolIDMetaSet(src string) ([]string, error) {
	s, err := lexScope(src)
	if err != nil {
		return nil, fmt.Errorf("the source does not lex as JavaScript (%w)", err)
	}
	call, err := s.keepNamesCall(toolIDKeepName)
	if err != nil {
		return nil, err
	}
	fn := s.toks[call+2].text
	params, err := s.visibleFunction(fn, call)
	if err != nil {
		return nil, err
	}
	set, ref, ok := s.membershipTest(params)
	if !ok {
		return nil, fmt.Errorf("function %s: body is not `return <set>.has(<param>)`", fn)
	}
	init, err := s.onlyAssignment(set, ref)
	if err != nil {
		return nil, err
	}
	if err := s.onlyMembershipReads(set, ref); err != nil {
		return nil, err
	}
	return s.setMembers(set, init)
}

// onlyMembershipReads fails on a use of the set a reference at ref reads other than `.has(`, an assignment or a
// declaration with no initializer: a `.add(`, a computed member, an alias, an argument or a return can change it.
func (s *jsScope) onlyMembershipReads(set string, ref int) error {
	for _, i := range s.bindingUses(set, ref) {
		rest := s.toks[i+1:]
		switch {
		case len(rest) >= 3 && rest[0].is(".") && rest[1].text == "has" && rest[2].is("("):
		case s.assignedOrDeclared(i):
		default:
			return fmt.Errorf("%s: a use other than .has( may change the set or let it escape", set)
		}
	}
	return nil
}

// declaredBare reports whether the name at i is a declarator of a let, const or var list, read back over the
// earlier declarators at its own bracket depth.
func (s *jsScope) declaredBare(i int) bool {
	if i+1 < len(s.toks) && !s.toks[i+1].is(",") && !s.toks[i+1].is(";") {
		return false
	}
	for j := i - 1; j >= 0 && s.parent[j] == s.parent[i]; j-- {
		tok := s.toks[j]
		switch {
		case tok.kind == jsName && !s.isMember(j) && (tok.text == "var" || tok.text == "let" || tok.text == "const"):
			return true
		case j == i-1 && !tok.is(","), tok.is(";"):
			return false
		case s.match[j] >= 0 && s.match[j] < j:
			j = s.match[j]
		}
	}
	return false
}

// keepNamesCall returns the callee index of the one call `k(f,"<name>")`.
func (s *jsScope) keepNamesCall(name string) (int, error) {
	var at []int
	for i := 0; i+5 < len(s.toks); i++ {
		if s.toks[i].kind == jsName && s.toks[i+1].is("(") && s.toks[i+2].kind == jsName && s.toks[i+3].is(",") &&
			s.toks[i+5].is(")") {
			if v, ok := jsStaticString(s.toks[i+4]); ok && v == name {
				at = append(at, i)
			}
		}
	}
	if len(at) != 1 {
		return 0, fmt.Errorf("found %d keep-names calls for %q, want exactly 1", len(at), name)
	}
	return at[0], nil
}

// membershipTest reads `(p){return set.has(p)}` from the parameter list opening at open.
func (s *jsScope) membershipTest(open int) (set string, ref int, ok bool) {
	shape := []string{"(", "", ")", "{", "return", "", ".", "has", "(", "", ")", "}"}
	if open+len(shape) > len(s.toks) {
		return "", 0, false
	}
	for k, want := range shape {
		tok := s.toks[open+k]
		if want == "" && tok.kind != jsName || want != "" && tok.text != want {
			return "", 0, false
		}
	}
	if s.toks[open+1].text != s.toks[open+9].text {
		return "", 0, false
	}
	return s.toks[open+5].text, open + 5, true
}

// setMembers reads `new Set([...])` at init, each member a string or a name bound to one string where the set is.
// The constructor's `)` must end the assignment: a `,`, `;` or `}` follows it, or nothing does.
func (s *jsScope) setMembers(set string, init int) ([]string, error) {
	if init+4 > len(s.toks) || s.toks[init].text != "new" || s.toks[init+1].text != "Set" ||
		!s.toks[init+2].is("(") || !s.toks[init+3].is("[") || s.match[init+3]+1 != s.match[init+2] {
		return nil, fmt.Errorf("%s: initializer is not new Set([...])", set)
	}
	if after := s.match[init+2] + 1; after < len(s.toks) && !s.toks[after].is(",") && !s.toks[after].is(";") &&
		!s.toks[after].is("}") {
		return nil, fmt.Errorf("%s: %q continues the expression after new Set([...])", set, s.toks[after].text)
	}
	var members []string
	for j, end := init+4, s.match[init+3]; j < end; j += 2 {
		if j+1 < end && !s.toks[j+1].is(",") {
			return nil, fmt.Errorf("%s: member %q is neither a string nor a name", set, s.toks[j].text)
		}
		if v, ok := jsStaticString(s.toks[j]); ok {
			members = append(members, v)
			continue
		}
		if s.toks[j].kind != jsName {
			return nil, fmt.Errorf("%s: member %q is neither a string nor a name", set, s.toks[j].text)
		}
		v, err := s.stringAssignment(s.toks[j].text, init)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", set, err)
		}
		members = append(members, v)
	}
	return members, nil
}

// The pinned agent server titles a built-in from its tool class (`static id="x";static title="Y"`)
// or definition object (`{id:"x",title:"Y"`), else falls back to the bare id when it carries no
// `remote_` or `subagent_` prefix. Each row of the translator's table must be one of those.
func TestBuiltinToolTitlesMatchTheBundle(t *testing.T) {
	forEachBundle(t, func(t *testing.T, b bundle) {
		for title, id := range declaredToolMap(t, "builtinToolByTitle") {
			class := `static id="` + id + `";static title="` + title + `"`
			object := `{id:"` + id + `",title:"` + title + `"`
			bare := title == id && !strings.HasPrefix(id, "remote_") && !strings.HasPrefix(id, "subagent_") &&
				strings.Contains(b.src, `"`+id+`"`) && !strings.Contains(b.src, `static id="`+id+`"`)
			if !strings.Contains(b.src, class) && !strings.Contains(b.src, object) && !bare {
				t.Errorf("%s: no tool titled %q with id %q; fix builtinToolByTitle in internal/translate/tool_identity.go", b.name, title, id)
			}
		}
	})
}

// remoteWrapperIdentity reads the static idPrefix and serverName of KAS's one RemoteWrapper class, each a string or
// a name bound to one string where the class is.
func remoteWrapperIdentity(src string) (prefix, server string, err error) {
	s, err := lexScope(src)
	if err != nil {
		return "", "", fmt.Errorf("the source does not lex as JavaScript (%w)", err)
	}
	call, err := s.keepNamesCall("RemoteWrapper")
	if err != nil {
		return "", "", err
	}
	if call < 2 || !s.toks[call-1].is("{") || s.toks[call-2].text != "static" || s.parent[call-1] < 0 {
		return "", "", fmt.Errorf("RemoteWrapper's keep-names call is not in a class's static block")
	}
	body := s.parent[call-1]
	field := func(name string) (string, error) {
		var at []int
		for j := body + 1; j+3 < s.match[body]; j++ {
			if s.parent[j] == body && s.toks[j].text == "static" && s.toks[j+1].text == name && s.toks[j+2].is("=") {
				at = append(at, j+3)
			}
		}
		if len(at) != 1 {
			return "", fmt.Errorf("RemoteWrapper: found %d `static %s=` fields, want exactly 1", len(at), name)
		}
		if v, ok := jsStaticString(s.toks[at[0]]); ok {
			return v, nil
		}
		if s.toks[at[0]].kind != jsName {
			return "", fmt.Errorf("RemoteWrapper: static %s is %q, neither a string nor a name", name, s.toks[at[0]].text)
		}
		return s.stringAssignment(s.toks[at[0]].text, at[0])
	}
	if prefix, err = field("idPrefix"); err != nil {
		return "", "", err
	}
	if server, err = field("serverName"); err != nil {
		return "", "", err
	}
	return prefix, server, nil
}

func TestRemoteWrapperIdentityExtractor(t *testing.T) {
	literal := `var W=class t extends I{static{a(this,"RemoteWrapper")}static idPrefix="remote_";static serverName="remote";x(){let idPrefix="no"}}`
	bound := `var P,Q=E(()=>{P="remote_"});var W=class t extends I{static{a(this,"RemoteWrapper")}static idPrefix=P;static serverName="remote"}`
	for name, src := range map[string]string{"string fields": literal, "a prefix bound to a name": bound} {
		if prefix, server, err := remoteWrapperIdentity(src); err != nil || prefix != "remote_" || server != "remote" {
			t.Errorf("%s: remoteWrapperIdentity = %q, %q, %v; want remote_, remote", name, prefix, server, err)
		}
	}
	if _, _, err := remoteWrapperIdentity(`var P=1;var W=class{static{a(this,"RemoteWrapper")}static idPrefix=P;static serverName="remote"}`); err == nil {
		t.Error("a prefix bound to a number was accepted, want an error")
	}
	if _, _, err := remoteWrapperIdentity(literal + `;var V=class{static{a(this,"RemoteWrapper")}}`); err == nil {
		t.Error("two RemoteWrapper classes were accepted, want no unique discovery")
	}
}

// The translator reads a remote_<name> id with server remote as a built-in. That holds while KAS's
// remote wrapper declares exactly that prefix and server and builds user MCP ids as mcp_<...>.
func TestRemoteWrapperIdentityMatchesTheBundle(t *testing.T) {
	prefix := declaredStringConst(t, "remoteWrapperIDPrefix")
	server := declaredStringConst(t, "remoteWrapperServer")
	forEachBundle(t, func(t *testing.T, b bundle) {
		gotPrefix, gotServer, err := remoteWrapperIdentity(b.src)
		if err != nil {
			t.Fatalf("%s: no remote wrapper identity (%v); re-anchor this test", b.name, err)
		}
		if gotPrefix != prefix || gotServer != server {
			t.Errorf("%s: the remote wrapper declares idPrefix %q and serverName %q, want %q and %q; fix remoteWrapperIDPrefix and remoteWrapperServer in internal/translate/tool_identity.go",
				b.name, gotPrefix, gotServer, prefix, server)
		}
		if !strings.Contains(b.src, "`mcp_${") {
			t.Errorf("%s: no mcp_ tool id builder; a user MCP id may now collide with %s<name>", b.name, prefix)
		}
	})
}

// builtinToolName prefers `_meta.kiro.toolId`, and keeps a title table only because KAS stamps it on
// so few tools. When the set grows, key on it and shrink builtinToolByTitle.
func TestToolIDMetaIsStampedOnTheKnownTools(t *testing.T) {
	forEachBundle(t, func(t *testing.T, b bundle) {
		got, err := toolIDMetaSet(b.src)
		if err != nil {
			t.Fatalf("%s: no toolId action-type set behind isToolIdRoutedActionType (%v); re-anchor this test", b.name, err)
		}
		// run_subagent_session is stamped only for a client declaring subagentSessions, which marotte withholds.
		// code_index_explore (from 3.9.0) draws no glyph of its own, so builtinToolName names nothing for it.
		want := []string{"disclose_context", "create_diagram", "code_index_explore", "run_subagent_session"}
		if !slices.Equal(got, want) {
			t.Errorf("%s: KAS stamps toolId on %v, want %v", b.name, got, want)
		}
	})
}

func TestToolIDMetaSetExtractor(t *testing.T) {
	adjacent := `var HWt="...",h1l=new Set(["disclose_context","create_diagram"]);function lOe(t){return h1l.has(t)}` +
		`a(lOe,"isToolIdRoutedActionType");function zWt(t,e){if(t!=="disclose_context")return}`
	hoisted := `function Dq(t){return bel.has(t)}function bGt(t,e){if(t!=="disclose_context")return}` +
		`var wGt,bel,A6=_(()=>{wGt="...",bel=new Set(["disclose_context","create_diagram"]);a(Dq,"isToolIdRoutedActionType");})`
	bound := `var U1,zIe,N5=E(()=>{U1="invoke_sub_agent",zIe="run_subagent_session"});` +
		`var Ain="...",zGl=new Set(["disclose_context","create_diagram",zIe]);function zW(t){return zGl.has(t)}a(zW,"isToolIdRoutedActionType");`
	if got, err := toolIDMetaSet(bound); err != nil || !slices.Equal(got, []string{"disclose_context", "create_diagram", "run_subagent_session"}) {
		t.Errorf("a member bound to a name: toolIDMetaSet = %v, %v; want it resolved to its string", got, err)
	}
	// A set whose name ends with the real set's name, and a local of the member's name in a scope closed before the
	// real set, both precede it: the member resolves at the real set's position.
	suffixed := `var azGl=new Set(["other"]);function q(){let zIe="decoy"}` + bound
	if got, err := toolIDMetaSet(suffixed); err != nil || !slices.Equal(got, []string{"disclose_context", "create_diagram", "run_subagent_session"}) {
		t.Errorf("a suffix-colliding set first: toolIDMetaSet = %v, %v; want the real set's members", got, err)
	}
	want := []string{"disclose_context", "create_diagram"}
	for name, src := range map[string]string{"set beside its function": adjacent, "set hoisted into a lazy module": hoisted} {
		if got, err := toolIDMetaSet(src); err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: toolIDMetaSet = %v, %v; want %v", name, got, err, want)
		}
	}
	if got, err := toolIDMetaSet(adjacent + hoisted); err == nil {
		t.Errorf("two keep-names calls: toolIDMetaSet = %v, want no unique discovery", got)
	}
	// Code only: a commented-out set, a call inside a string, and a same-named function or set in another scope.
	code := `/* s=new Set(["old"]) */var d='keep(f,"isToolIdRoutedActionType")';function g(){function f(t){return o.has(t)}` +
		`let s=new Set(["inner"])}var s=new Set(['new',` + "`t`" + `]);function f(t){return s.has(t)}keep(f,"isToolIdRoutedActionType")`
	if got, err := toolIDMetaSet(code); err != nil || !slices.Equal(got, []string{"new", "t"}) {
		t.Errorf("decoys outside the code in scope: toolIDMetaSet = %v, %v; want [new t]", got, err)
	}
	for name, src := range map[string]string{
		"a spread member":                  `var s=new Set([...x]);function f(t){return s.has(t)}keep(f,"isToolIdRoutedActionType")`,
		"a computed initializer":           `var s=mk(["a"]);function f(t){return s.has(t)}keep(f,"isToolIdRoutedActionType")`,
		"a member bound to a call":         `var m=id("a"),s=new Set([m]);function f(t){return s.has(t)}keep(f,"isToolIdRoutedActionType")`,
		"a function body it does not read": `var s=new Set(["a"]);function f(t){return!s.has(t)}keep(f,"isToolIdRoutedActionType")`,
		"a call on the new set":            `var s=new Set(["a"]).add("b");function f(t){return s.has(t)}keep(f,"isToolIdRoutedActionType")`,
		"a call on the grouped assignment": `var s;(s=new Set(["a"])).add("b");function f(t){return s.has(t)}keep(f,"isToolIdRoutedActionType")`,
		"an operator after the set":        `var s=new Set(["a"])||x;function f(t){return s.has(t)}keep(f,"isToolIdRoutedActionType")`,
		"a later add":                      `var s=new Set(["a"]);s.add("b");function f(t){return s.has(t)}keep(f,"isToolIdRoutedActionType")`,
		"a later computed add":             `var s=new Set(["a"]),m="add";s[m]("b");function f(t){return s.has(t)}keep(f,"isToolIdRoutedActionType")`,
		"an alias that adds":               `var s=new Set(["a"]);const alias=s;alias.add("b");function f(t){return s.has(t)}keep(f,"isToolIdRoutedActionType")`,
		"the set handed to a call":         `var s=new Set(["a"]);grow(s);function f(t){return s.has(t)}keep(f,"isToolIdRoutedActionType")`,
		"the set returned":                 `var s=new Set(["a"]);function g(){return s}function f(t){return s.has(t)}keep(f,"isToolIdRoutedActionType")`,
		"the set in an object":             `var s=new Set(["a"]),o={s};function f(t){return s.has(t)}keep(f,"isToolIdRoutedActionType")`,
	} {
		if got, err := toolIDMetaSet(src); err == nil {
			t.Errorf("%s: toolIDMetaSet = %v, want an error", name, got)
		}
	}
}
