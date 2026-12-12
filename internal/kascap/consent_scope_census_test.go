package kascap

import (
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
	ruleScopeEnumRe  = regexp.MustCompile(`\bscope:` + jsIdent + `\.enum\(\[("[a-z_]+"(?:,"[a-z_]+")*)\]\),source:`)
	managedSetUseRe  = regexp.MustCompile(`(` + jsIdent + `)\.has\(` + jsIdent + `\.scope\)\?"managed_rule"`)
	tierSourcesRe    = regexp.MustCompile(`\{alwaysAsk:(` + jsIdent + `),untrustedAsk:(` + jsIdent + `)\}`)
	folderTierRe     = regexp.MustCompile(`(\[` + jsIdent + `\]|[a-z-]+):\{home:"([A-Za-z]+)",workspace:"([A-Za-z]+)"\}`)
	consentScopeCopy = regexp.MustCompile(`matchedRule:` + jsIdent + `,scope:(` + jsIdent + `)\.scope,source:(` + jsIdent + `)\.source`)
	quotedRe         = regexp.MustCompile(`"([^"]*)"`)
)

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
		`function VGr(e){return{...f&&{matchedRule:f,scope:e.scope,source:e.source}}}a(VGr,"buildConsentRequest");`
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
}

// ruleScopes is KAS's permission-rule scope enum, in its order.
func ruleScopes(t *testing.T, src string) []string {
	t.Helper()
	m := ruleScopeEnumRe.FindStringSubmatch(src)
	if m == nil {
		t.Fatal("no rule scope enum (scope:T.enum([...]),source:); the permission rule schema was reshaped")
	}
	return quoted(m[1])
}

// managedScopes is the set of scopes whose explicit ask KAS reports as managed_rule.
func managedScopes(t *testing.T, src string) []string {
	t.Helper()
	m := managedSetUseRe.FindStringSubmatch(src)
	if m == nil {
		t.Fatal(`no <set>.has(<x>.scope)?"managed_rule"; KAS's managed-rule test was reshaped`)
	}
	set := regexp.MustCompile(`(?:^|[^A-Za-z0-9_$.])` + regexp.QuoteMeta(m[1]) + `=new Set\(\[([^\]]*)\]\)`).FindStringSubmatch(src)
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
	for _, m := range folderTierRe.FindAllStringSubmatch(src, -1) {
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

// stringBindings is every string literal id is assigned; a minified name can be bound in several modules.
func stringBindings(src, id string) []string {
	var out []string
	re := regexp.MustCompile(`(?:^|[^A-Za-z0-9_$.])` + regexp.QuoteMeta(id) + `="([^"]*)"`)
	for _, m := range re.FindAllStringSubmatch(src, -1) {
		out = append(out, m[1])
	}
	return out
}

// bindingsOf is every identifier assigned the string literal value.
func bindingsOf(src, value string) []string {
	var out []string
	re := regexp.MustCompile(`(` + jsIdent + `)="` + regexp.QuoteMeta(value) + `"`)
	for _, m := range re.FindAllStringSubmatch(src, -1) {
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
