package kascap

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/translate"
)

// kiroProtectedSource is the rule source KAS gives the ask guarding the files it loads or runs in later sessions.
const kiroProtectedSource = "kiro-scope:protected-path"

// kiroProtectedDirs are the .kiro folders whose writes KAS keeps behind that ask, home and workspace alike.
var kiroProtectedDirs = []string{"agents", "hooks", "powers", "workflows"}

var (
	ruleScopeEnumRe  = shortRe(`\bscope:` + jsIdent + `\.enum\(\[("[a-z_]+"(?:,"[a-z_]+")*)\]\),source:`)
	managedSetUseRe  = shortRe(`(` + jsIdent + `)\.has\(` + jsIdent + `\.scope\)\?"managed_rule"`)
	tierSourcesRe    = scanRe(`\{alwaysAsk:(` + jsIdent + `),untrustedAsk:(` + jsIdent + `)\}`)
	folderTierRe     = shortRe(`(\[` + jsIdent + `\]|[a-z-]+):\{home:"([A-Za-z]+)",workspace:"([A-Za-z]+)"\}`)
	consentScopeCopy = scanRe(`matchedRule:` + jsIdent + `,scope:(` + jsIdent + `)\.scope,source:(` + jsIdent + `)\.source`)
	quotedRe         = shortRe(`"([^"]*)"`)
	askTypeFromRe    = shortRe(identStart + `(` + jsIdent + `)=` + jsIdent + `\.isExplicitAsk\?"explicit":"implicit"`)
	ruleGuardRe      = shortRe(identStart + `(` + jsIdent + `)=(` + jsIdent + `)\.isExplicitAsk&&(` + jsIdent + `)\.matchedRule&&`)
	guardedSpreadRe  = shortRe(`^!?` + jsIdent + `&&\{`)
	plainCallRe      = shortRe(`^(` + jsIdent + `)\([^()]*\)$`)
)

// fixedAsks are KAS's asks no rule raises, by the name KAS keeps for each function, with the answer it builds.
var fixedAsks = []struct{ name, answer string }{
	{"dangerousDeleteAnswer", `{effect:"ask",isExplicitAsk:!0,`},
	{"failedCheckAsk", `effect:"ask",isExplicitAsk:!0,basis:{kind:"check-failed"}`},
}

// TestKASConsentScopeCensus pins the scope strings both unattended floors key their refusals on: a renamed scope,
// a protected folder dropped from the ask tier, or a consent that stops naming its scope would let a switch answer
// an ask no person saw, with no other test failing.
func TestKASConsentScopeCensus(t *testing.T) {
	forEachBundle(t, func(t *testing.T, b bundle) {
		scopes := ruleScopes(t, b.src)
		if !slices.Contains(scopes, translate.ConsentScopeKiro) {
			t.Errorf("KAS's rule scopes %v lack %q, the scope askerOf reads as Kiro's own ask", scopes, translate.ConsentScopeKiro)
		}
		managed := managedScopes(t, b.src)
		for _, s := range scopes {
			if got, want := translate.ManagedConsentScope(s), slices.Contains(managed, s); got != want {
				t.Errorf("translate.ManagedConsentScope(%q) = %v, but KAS's managed_rule scopes are %v", s, got, managed)
			}
		}
		if !kiroAskRule(b.src) {
			t.Errorf("no {effect:\"ask\"} rule at scope:%q with source %q; the protected-path ask moved", translate.ConsentScopeKiro, kiroProtectedSource)
		}
		tiers := folderTiers(b.src)
		for _, dir := range kiroProtectedDirs {
			if !slices.Contains(tiers["alwaysAsk"], dir) {
				t.Errorf("the .kiro folder %q is not in KAS's alwaysAsk tier (alwaysAsk: %v)", dir, tiers["alwaysAsk"])
			}
		}
		if !slices.Contains(tiers["deny"], "settings") {
			t.Errorf("the .kiro settings folder is not in KAS's deny tier (deny: %v)", tiers["deny"])
		}
		if !copiesConsentScope(b.src) {
			t.Error("buildConsentRequest no longer copies the matched rule's scope onto the consent")
		}
		for _, p := range fixedAsksExplicit(b.src) {
			t.Error(p)
		}
	})
}

// The fixture is the 3.10 bundle's shape, its identifiers renamed.
func TestConsentScopeExtractors(t *testing.T) {
	const src = `var V5="hooks",QI="agents",JR="powers",wre="workflows",Cye="kiro-scope:protected-path",IJe="kiro-scope:untrusted-kiro";` +
		`iPe={[QI]:{home:"alwaysAsk",workspace:"alwaysAsk"},[V5]:{home:"alwaysAsk",workspace:"alwaysAsk"},` +
		`[JR]:{home:"alwaysAsk",workspace:"alwaysAsk"},[wre]:{home:"alwaysAsk",workspace:"alwaysAsk"},` +
		`settings:{home:"deny",workspace:"deny"},"sandbox-curl":{home:"deny",workspace:"untrustedAsk"}};` +
		`wVi={rule:{capability:"fs_write",match:[...h8c],effect:"ask"},scope:"kiro",source:Cye};` +
		`var S8c={alwaysAsk:Cye,untrustedAsk:IJe};` +
		`w={scope:T.enum(["global","workspace"]),path:T.string()};` +
		`x={scope:T.enum(["kiro","organization","administration","user"]),source:T.string()};` +
		`B0d=new Set(["organization","administration"]);function j0d(t,e){return t.scope!==void 0&&B0d.has(t.scope)?"managed_rule":"ask_rule"}` +
		`function VGr(t){return t}` +
		`function nVr(t,e,n,r){let o={scope:"kiro",source:sRd,basis:{kind:"dangerous-delete-target",...i},analysis:e};` +
		`return rVr(i.place)?{effect:"deny",...o}:{effect:"ask",isExplicitAsk:!0,...o}}a(nVr,"dangerousDeleteAnswer");` +
		`function uVr(t){return t?.effect==="deny"?t:{...t,effect:"ask",isExplicitAsk:!0,basis:{kind:"check-failed"}}}a(uVr,"failedCheckAsk");` +
		`function P(t){return{persistableConsent:!0}}a(P,"persistence");` +
		`async function VGr(t,e,n,r){let u=e.isExplicitAsk?"explicit":"implicit",` +
		`f=e.isExplicitAsk&&e.matchedRule&&e.matchedRule.effect!=="evaluate"?{...e.matchedRule,effect:e.matchedRule.effect}:void 0;` +
		`return{capability:c,askType:u,...P(e,c),...f&&{matchedRule:f,scope:e.scope,source:e.source}}}a(VGr,"buildConsentRequest");`
	if got, want := ruleScopes(t, src), []string{"kiro", "organization", "administration", "user"}; !slices.Equal(got, want) {
		t.Errorf("ruleScopes = %v, want %v", got, want)
	}
	if got, want := managedScopes(t, src), []string{"organization", "administration"}; !slices.Equal(got, want) {
		t.Errorf("managedScopes = %v, want %v", got, want)
	}
	if !kiroAskRule(src) {
		t.Error("kiroAskRule = false, want the protected-path ask found")
	}
	tiers := folderTiers(src)
	if got, want := slices.Sorted(slices.Values(tiers["alwaysAsk"])), kiroProtectedDirs; !slices.Equal(got, want) {
		t.Errorf("folderTiers alwaysAsk = %v, want %v", got, want)
	}
	if !slices.Contains(tiers["deny"], "settings") {
		t.Errorf("folderTiers deny = %v, want settings", tiers["deny"])
	}
	if !copiesConsentScope(src) {
		t.Error("copiesConsentScope = false, want the copy found")
	}
	if got := fixedAsksExplicit(src); len(got) != 0 {
		t.Errorf("fixedAsksExplicit = %q, want none", got)
	}
	for _, c := range []struct{ name, from, to, want string }{
		{
			"an implicit delete ask", `{effect:"ask",isExplicitAsk:!0,...o}`, `{effect:"ask",isExplicitAsk:!1,...o}`,
			"dangerousDeleteAnswer no longer builds",
		},
		{
			"an implicit failed-check ask", `isExplicitAsk:!0,basis:{kind:"check-failed"}`, `isExplicitAsk:!1,basis:{kind:"check-failed"}`,
			"failedCheckAsk no longer builds",
		},
		{
			"a failed-check ask naming a rule", `basis:{kind:"check-failed"}}}`, `basis:{kind:"check-failed"},matchedRule:r}}`,
			"failedCheckAsk now names a matched rule",
		},
		{
			"askType read from another field", `u=e.isExplicitAsk?`, `u=e.isManaged?`,
			"buildConsentRequest no longer takes askType from isExplicitAsk",
		},
		{
			"a rule copied with no explicit guard", `f=e.isExplicitAsk&&e.matchedRule&&`, `f=e.matchedRule&&`,
			"buildConsentRequest copies a matched rule other than an explicit decision's own",
		},
		{
			"the delete ask kept under two names", `a(nVr,"dangerousDeleteAnswer");`, `a(nVr,"dangerousDeleteAnswer");a(x,"dangerousDeleteAnswer");`,
			`KAS keeps no single function as "dangerousDeleteAnswer"`,
		},
		{
			"no builder kept", `a(VGr,"buildConsentRequest");`, ``,
			`KAS keeps no single function as "buildConsentRequest"`,
		},
		{
			"a spread that turns the delete ask implicit", `let o={scope:"kiro",`, `let o={isExplicitAsk:!1,scope:"kiro",`,
			"dangerousDeleteAnswer sets isExplicitAsk more than once",
		},
		{
			"a nested function of the same name", `function nVr(t,e,n,r){let o=`,
			`function nVr(t,e,n,r){function nVr(){return{effect:"ask",isExplicitAsk:!0}}let o=`,
			"dangerousDeleteAnswer sets isExplicitAsk more than once",
		},
		{
			"askType bound again after the ternary", `return{capability:c,askType:u,`, `u="explicit";return{capability:c,askType:u,`,
			"buildConsentRequest no longer takes askType from isExplicitAsk",
		},
		{
			"an implicit decision's rule as the fallback", `:void 0;`, `:e.matchedRule;`,
			"buildConsentRequest copies a matched rule other than an explicit decision's own",
		},
		{
			"askType left out of the returned consent", `return{capability:c,askType:u,`, `let o={askType:u,};return{capability:c,`,
			"buildConsentRequest no longer takes askType from isExplicitAsk",
		},
		{
			"askType only in a nested function's return", `return{capability:c,askType:u,`,
			`return{capability:c,askType:"implicit",...h(function(){return{askType:u}}),`,
			"buildConsentRequest no longer takes askType from isExplicitAsk",
		},
		{
			"a later member that sets askType again", `...P(e,c),`, `...P(e,c),askType:"implicit",`,
			"buildConsentRequest no longer takes askType from isExplicitAsk",
		},
		{
			"a later guarded spread that sets askType", `...P(e,c),`, `...P(e,c),...g&&{askType:"implicit"},`,
			"buildConsentRequest no longer takes askType from isExplicitAsk",
		},
		{
			"a later call that sets askType", `return{persistableConsent:!0}`, `return{persistableConsent:!0,askType:"implicit"}`,
			"buildConsentRequest no longer takes askType from isExplicitAsk",
		},
		{
			"a later spread of a value", `...P(e,c),`, `...P(e,c),...e,`,
			"buildConsentRequest no longer takes askType from isExplicitAsk",
		},
		{
			"a spread inside a later guarded literal", `...P(e,c),`, `...P(e,c),...g&&{...h},`,
			"buildConsentRequest no longer takes askType from isExplicitAsk",
		},
		{
			"a quoted askType in a later guarded literal", `...P(e,c),`, `...P(e,c),...g&&{"askType":"implicit"},`,
			"buildConsentRequest no longer takes askType from isExplicitAsk",
		},
		{
			"a later computed member", `...P(e,c),`, `...P(e,c),[k]:"implicit",`,
			"buildConsentRequest no longer takes askType from isExplicitAsk",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			if strings.Count(src, c.from) != 1 {
				t.Fatalf("the fixture holds %q %d times, want once", c.from, strings.Count(src, c.from))
			}
			if got := fixedAsksExplicit(strings.Replace(src, c.from, c.to, 1)); len(got) != 1 ||
				(got[0] != c.want && !strings.HasPrefix(got[0], c.want+" ")) {
				t.Errorf("fixedAsksExplicit = %q, want the one problem %q", got, c.want)
			}
		})
	}
	long := strings.Repeat("x", 2*aroundReach)
	if got, want := stringBindings(`a.V5="no";V5="hooks";`+`V5="`+long+`";xV5="no"`, "V5"), []string{"hooks", long}; !slices.Equal(got, want) {
		t.Errorf("stringBindings kept %d bindings, want hooks and the %d-byte one", len(got), len(long))
	}
}

// ruleScopes is KAS's permission-rule scope enum, in its order.
func ruleScopes(t *testing.T, src string) []string {
	t.Helper()
	m := submatches(src, findAround(ruleScopeEnumRe, `]),source:`, src))
	if m == nil {
		t.Fatal("no rule scope enum (scope:T.enum([...]),source:); the permission rule schema was reshaped")
	}
	return quoted(m[1])
}

// managedScopes is the set of scopes whose explicit ask KAS reports as managed_rule.
func managedScopes(t *testing.T, src string) []string {
	t.Helper()
	m := submatches(src, findAround(managedSetUseRe, `.scope)?"managed_rule"`, src))
	if m == nil {
		t.Fatal(`no <set>.has(<x>.scope)?"managed_rule"; KAS's managed-rule test was reshaped`)
	}
	setRe := shortRe(`(?:^|[^A-Za-z0-9_$.])` + regexp.QuoteMeta(m[1]) + `=new Set\(\[([^\]]*)\]\)`)
	set := submatches(src, findAround(setRe, m[1]+"=new Set([", src))
	if set == nil {
		t.Fatalf("the managed-rule set %s has no new Set([...]) binding", m[1])
	}
	return quoted(set[1])
}

// kiroAskRule reports whether KAS declares an ask rule at Kiro's scope whose source is the protected-path one, and
// maps the alwaysAsk folder tier to that source.
func kiroAskRule(src string) bool {
	protected := bindingsOf(src, kiroProtectedSource)
	tier := tierSourcesRe.FindStringSubmatch(src)
	if tier == nil || !slices.Contains(protected, tier[1]) {
		return false
	}
	return strings.Contains(src, `effect:"ask"},scope:"`+translate.ConsentScopeKiro+`",source:`+tier[1]+`}`)
}

// folderTiers maps each .kiro folder tier to its folders whose home and workspace tiers agree, resolving a
// computed key through every string binding of its identifier.
func folderTiers(src string) map[string][]string {
	tiers := map[string][]string{}
	for _, m := range allSubmatches(src, findAround(folderTierRe, `:{home:"`, src)) {
		if m[2] != m[3] {
			continue
		}
		names := []string{m[1]}
		if id, ok := strings.CutPrefix(m[1], "["); ok {
			names = stringBindings(src, strings.TrimSuffix(id, "]"))
		}
		tiers[m[2]] = append(tiers[m[2]], names...)
	}
	return tiers
}

// copiesConsentScope reports whether buildConsentRequest spreads the matched rule's scope and source onto the
// consent it builds.
func copiesConsentScope(src string) bool {
	end := strings.Index(src, `,"buildConsentRequest")`)
	if end < 0 {
		return false
	}
	m := consentScopeCopy.FindStringSubmatch(src[max(0, end-4096):end])
	return m != nil && m[1] == m[2]
}

// fixedAsksExplicit is a tripwire on KAS's fixed asks, a recursive delete above home or the workspace and a policy
// check that could not run: it lists each known shape that changed. Each must be explicit and add no rule (the failed
// check keeps an unconditional ask rule it was handed), and
// buildConsentRequest must take askType from isExplicitAsk into the object literal it returns, with no later member
// there setting askType, and copy a rule only from an explicit decision's own. askerOf reads such an ask as Kiro's
// own (askConsent.raisedByNoRule); one that lost its explicit marker would read as a policy ask, which auto-approve
// on marotte's unattended floors may approve with no person. It reads minified text, not the program: a reshape it
// does not know, such as a second return or a caller that edits the result, passes unseen.
func fixedAsksExplicit(src string) []string {
	var out []string
	for _, a := range fixedAsks {
		body := keptFunction(src, a.name)
		switch {
		case body == "":
			out = append(out, fmt.Sprintf("KAS keeps no single function as %q", a.name))
		case !strings.Contains(body, a.answer):
			out = append(out, fmt.Sprintf("%s no longer builds %s", a.name, a.answer))
		case strings.Count(body, "isExplicitAsk") != 1:
			out = append(out, a.name+" sets isExplicitAsk more than once")
		case strings.Contains(body, "matchedRule"):
			out = append(out, a.name+" now names a matched rule")
		}
	}
	build := keptFunction(src, "buildConsentRequest")
	if build == "" {
		return append(out, fmt.Sprintf("KAS keeps no single function as %q", "buildConsentRequest"))
	}
	if m := askTypeFromRe.FindStringSubmatch(build); m == nil || !setsLast(src, ownReturn(build), "askType", m[1]) ||
		len(shortRe(identStart+regexp.QuoteMeta(m[1])+`=[^=]`).FindAllStringIndex(build, -1)) != 1 {
		out = append(out, "buildConsentRequest no longer takes askType from isExplicitAsk")
	}
	m := ruleGuardRe.FindStringSubmatch(build)
	if m == nil || m[2] != m[3] || strings.Count(build, "matchedRule:") != 1 || !strings.Contains(build, "{matchedRule:"+m[1]+",") ||
		!shortRe(identStart+regexp.QuoteMeta(m[1])+`=[^;]*:void 0;`).MatchString(build) {
		out = append(out, "buildConsentRequest copies a matched rule other than an explicit decision's own")
	}
	return out
}

// ownReturn is the object literal a function body returns itself: its one `return{` outside every nested function
// and literal, "" unless it has exactly one.
func ownReturn(body string) string {
	var at []int
	depth := 0
	for i := 0; i < len(body); i++ {
		switch c := body[i]; c {
		case '"', '\'', '`':
			i = jsStringEnd(body, i)
		case '{', '[':
			depth++
		case '}', ']':
			depth--
		default:
			if depth == 1 && strings.HasPrefix(body[i:], "return{") && !isIdentByte(body[i-1], true) {
				at = append(at, i+len("return"))
			}
		}
	}
	if len(at) != 1 {
		return ""
	}
	return jsBracketed(body, at[0])
}

// setsLast reports whether obj, an object literal, sets key to value at its own level, and nothing after that member
// can set key again (mayAlsoSet).
func setsLast(src, obj, key, value string) bool {
	elements := topLevelElements(obj)
	at := slices.Index(elements, key+":"+value)
	return at >= 0 && !mayAlsoSet(src, elements[at+1:], key)
}

// mayAlsoSet reports whether any of elements, an object literal's members, may set key. A member sets nothing else
// only when it is a `name:value` member with a plain name other than key, a guarded literal spread (`...x&&{...}`)
// holding only such members, or a spread call of a function src keeps whose body never names key; any other member
// counts as setting key.
func mayAlsoSet(src string, elements []string, key string) bool {
	for _, el := range elements {
		spread, isSpread := strings.CutPrefix(el, "...")
		switch {
		case !isSpread:
			if name := identAt(el, 0); name == "" || name == key || !strings.HasPrefix(el[len(name):], ":") {
				return true
			}
		case guardedSpreadRe.MatchString(spread):
			lit := spread[strings.Index(spread, "&&")+len("&&"):]
			if jsBracketed(lit, 0) != lit || mayAlsoSet(src, topLevelElements(lit), key) {
				return true
			}
		default:
			m := plainCallRe.FindStringSubmatch(spread)
			if m == nil {
				return true
			}
			name := keptName(src, m[1])
			if name == "" {
				return true
			}
			if body := keptFunction(src, name); body == "" || strings.Contains(body, key) {
				return true
			}
		}
	}
	return false
}

// keptName is the one name src keeps the function id under (<keep>(id,"name")), "" unless there is exactly one.
func keptName(src, id string) string {
	name := ""
	for _, at := range indexesOf(src, "("+id+`,"`) {
		kept, _, found := strings.Cut(src[at+len(id)+len(`(,"`):], `")`)
		if !found || (name != "" && kept != name) {
			return ""
		}
		name = kept
	}
	return name
}

// keptFunction is the body of the one function KAS keeps under name (<keep>(<id>,"name")): the declaration of <id>
// whose body ends where that call starts, since the minifier reuses short names across modules and in nested
// scopes. "" unless name is kept once.
func keptFunction(src, name string) string {
	sites := indexesOf(src, `,"`+name+`")`)
	if len(sites) != 1 {
		return ""
	}
	id, idAt := identBefore(src, sites[0])
	if id == "" || idAt == 0 || src[idAt-1] != '(' {
		return ""
	}
	keep, call := identBefore(src, idAt-1)
	if keep == "" {
		return ""
	}
	for _, at := range slices.Backward(indexesOf(src[:call], "function "+id+"(")) {
		open := at + strings.IndexByte(src[at:], '{')
		if body := jsBracketed(src, open); body != "" && strings.TrimSuffix(src[open+len(body):call], ";") == "" {
			return body
		}
	}
	return ""
}

// stringBindings is every string literal id is assigned; a minified name can be bound in several modules. It
// reads each id=" not preceded by an identifier byte or a dot up to the next quote, with no length cap, so a
// long binding is never dropped.
func stringBindings(src, id string) []string {
	var out []string
	lit := id + `="`
	next := 0
	for _, at := range indexesOf(src, lit) {
		if at < next || (at > 0 && (isIdentByte(src[at-1], true) || src[at-1] == '.')) {
			continue
		}
		start := at + len(lit)
		end := strings.IndexByte(src[start:], '"')
		if end < 0 {
			break
		}
		out = append(out, src[start:start+end])
		next = start + end + 1
	}
	return out
}

// bindingsOf is every identifier assigned the string literal value.
func bindingsOf(src, value string) []string {
	var out []string
	re := shortRe(`(` + jsIdent + `)="` + regexp.QuoteMeta(value) + `"`)
	for _, m := range allSubmatches(src, findAround(re, `="`+value+`"`, src)) {
		out = append(out, m[1])
	}
	return out
}

func quoted(list string) []string {
	var out []string
	for _, m := range quotedRe.FindAllStringSubmatch(list, -1) {
		out = append(out, m[1])
	}
	return out
}
