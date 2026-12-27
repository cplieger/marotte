package kascap

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/translate"
)

var (
	selectLabelRe = func(label string) *regexp.Regexp {
		return regexp.MustCompile(`a\((` + jsIdent + `),"` + label + `"\)`)
	}
	// savesEnoughRe is checkSelectAnswer's `a(b=>c-b>=c*EMi,"savesEnough")`; group 1 is the multiplier's binding.
	savesEnoughRe = regexp.MustCompile(jsIdent + `=>` + jsIdent + `-` + jsIdent + `>=` + jsIdent + `\*(` + jsIdent + `),"savesEnough"`)
	// truncateCutRe is tallyDecisions' truncated text, `${cut(p.head,qVe)}${iBe}`: the cut, its length and the suffix.
	truncateCutRe = regexp.MustCompile(`\$\{(` + jsIdent + `)\(` + jsIdent + `\.head,(` + jsIdent + `)\)\}\$\{(` + jsIdent + `)\}`)
	// dropPriceRe is tallyDecisions' drop price, estimateTokens(rBe, model), right before the truncate arm.
	dropPriceRe = regexp.MustCompile(`estimateTokens\((` + jsIdent + `),` + jsIdent + `\)\);else\{`)
	// noteTextRe is clientSummaryText's body, the prefix, a newline and the note.
	noteTextRe = regexp.MustCompile("^\\(" + jsIdent + "\\)\\{return`\\$\\{(" + jsIdent + ")\\}\n\\$\\{" + jsIdent + "\\}`\\}")
	// estimateGenericRe is TokenEstimator.estimateGeneric's whole body, which truncatedResultTokens ports.
	estimateGenericRe = regexp.MustCompile(`estimateGeneric\(` + jsIdent + `\)\{if\(!` + jsIdent + `\|\|` + jsIdent +
		`\.length===0\)return 0;let ` + jsIdent + `=Math\.ceil\(` + jsIdent + `\.length/4\),` + jsIdent + `=` + jsIdent +
		"\\.length>0\\?Math\\.ceil\\(" + jsIdent + "\\.split\\(`\n`\\)\\.length\\*\\.5\\):0," + jsIdent + `=\(` + jsIdent +
		"\\.match\\(/```/g\\)\\|\\|\\[\\]\\)\\.length\\*2;return " + jsIdent + `\+` + jsIdent + `\+` + jsIdent + `\}`)
	// tokenizerMapRe is getTokenizerType reading its per-model map after the default; group 1 is the map.
	tokenizerMapRe = regexp.MustCompile(`let ` + jsIdent + `=this\.config\.defaultTokenizer;if\((` + jsIdent + `)\[`)
	// selectDeclRe is declaredCompactionSelectTimeout reading the top-level object off the initialize block.
	selectDeclRe = regexp.MustCompile(`_meta\?\.kiro\?\.compactionSelect;if\(typeof ` + jsIdent + `!="object"`)
	selectModeRe = regexp.MustCompile(`mode:` + jsIdent + `\.literal\("(\w+)"\)`)
	selectActRe  = regexp.MustCompile(`action:` + jsIdent + `\.enum\(\[("keep",[^\]]*)\]\)`)
)

// TestCompactionSelectContractMatchesTheBundle pins every KAS fact translate.PlanCompactionSelect relies on, since
// kiro-cli's select ask is undocumented: where KAS reads the declaration, the answer vocabulary, that only
// kasSummary false applies in place, the saving floor under marotte's target, and the strings and estimator it
// prices a truncation with. A miss in the policy only falls back to KAS's own summary; this test makes it visible.
func TestCompactionSelectContractMatchesTheBundle(t *testing.T) {
	want := translate.CompactionSelectContract()
	forEachBundle(t, func(t *testing.T, b bundle) {
		src := b.src
		if !strings.Contains(src, `"_kiro/compaction/select"`) {
			t.Fatal(`the bundle no longer carries "_kiro/compaction/select"`)
		}
		if !selectDeclRe.MatchString(src) {
			t.Error("KAS no longer reads _meta.kiro.compactionSelect as a top-level object; re-check the kascap row")
		}
		modes := map[string]bool{}
		for _, m := range selectModeRe.FindAllStringSubmatch(src, -1) {
			modes[m[1]] = true
		}
		for _, m := range want.Modes {
			if !modes[m] {
				t.Errorf("the select answer schema has no mode %q", m)
			}
		}
		acts := selectActRe.FindAllStringSubmatch(src, -1)
		if len(acts) != 1 || !slices.Contains(quoted(acts[0][1]), want.Action) {
			t.Errorf("select decision actions = %v, want exactly one enum holding %q", acts, want.Action)
		}

		check := jsFunction(t, src, oneLabel(t, src, "checkSelectAnswer"))
		if !strings.Contains(check, "kasSummary!==!1") {
			t.Error("checkSelectAnswer no longer applies a selection in place only for kasSummary false")
		}
		floor := oneGroup(t, "savesEnough", savesEnoughRe, check)
		if v, err := decimalBinding(src, floor); err != nil || v >= want.TrimTarget {
			t.Errorf("savesEnough multiplier %s = %v (%v), want a floor under marotte's trim target %v", floor, v, err, want.TrimTarget)
		}

		tally := jsFunction(t, src, oneLabel(t, src, "tallyDecisions"))
		cut := truncateCutRe.FindStringSubmatch(tally)
		if cut == nil {
			t.Fatal("tallyDecisions no longer prices a truncate as ${cut(head, n)}${suffix}")
		}
		if n, err := numberBinding(src, cut[2]); err != nil || n != want.HeadUnits {
			t.Errorf("truncate head %s = %d (%v), want %d", cut[2], n, err, want.HeadUnits)
		}
		// A minified name repeats across modules, so the cut is found by its whole body.
		if n := len(sliceCutRe(cut[1]).FindAllString(src, -1)); n != 1 {
			t.Errorf("found %d declarations of the head cut %s as a JS slice in UTF-16 units, want 1", n, cut[1])
		}
		if got := templateBindings(src, cut[3]); !slices.Equal(got, []string{want.TruncateSuffix}) {
			t.Errorf("truncate suffix %s = %q, want [%q]", cut[3], got, want.TruncateSuffix)
		}
		drop := oneGroup(t, "drop price", dropPriceRe, tally)
		if got := stringBindings(src, drop); !slices.Equal(got, []string{want.DroppedPlaceholder}) {
			t.Errorf("drop placeholder %s = %q, want [%q]", drop, got, want.DroppedPlaceholder)
		}

		note := jsFunction(t, src, oneLabel(t, src, "clientSummaryText"))
		prefix := noteTextRe.FindStringSubmatch(note)
		if prefix == nil {
			t.Fatalf("clientSummaryText is no longer prefix, newline, note: %s", note)
		}
		if got := stringBindings(src, prefix[1]); !slices.Equal(got, []string{want.NotePrefix}) {
			t.Errorf("note prefix %s = %q, want [%q]", prefix[1], got, want.NotePrefix)
		}

		if n := len(estimateGenericRe.FindAllString(src, -1)); n != 1 {
			t.Errorf("found %d estimateGeneric bodies matching translate's port, want 1", n)
		}
		if !strings.Contains(src, `defaultTokenizer:"generic"`) {
			t.Error(`TokenEstimator's default tokenizer is no longer "generic"`)
		}
		tokenizers := oneGroup(t, "tokenizer map", tokenizerMapRe, src)
		if !containsBinding(src, tokenizers+"={}") {
			t.Errorf("the per-model tokenizer map %s is no longer empty, so some model is priced off estimateGeneric", tokenizers)
		}
	})
}

// sliceCutRe is cut's body, `function Qde(t,e){return t.length>e?t.slice(0,e):t}`.
func sliceCutRe(name string) *regexp.Regexp {
	return regexp.MustCompile(`(?:^|[^A-Za-z0-9_$.])function ` + regexp.QuoteMeta(name) + `\(` + jsIdent + `,` + jsIdent +
		`\)\{return ` + jsIdent + `\.length>` + jsIdent + `\?` + jsIdent + `\.slice\(0,` + jsIdent + `\):` + jsIdent + `\}`)
}

func oneLabel(t *testing.T, src, label string) string {
	t.Helper()
	return oneGroup(t, label, selectLabelRe(label), src)
}

// oneGroup is re's group 1, which must be one distinct value in src.
func oneGroup(t *testing.T, what string, re *regexp.Regexp, src string) string {
	t.Helper()
	seen := map[string]bool{}
	for _, m := range re.FindAllStringSubmatch(src, -1) {
		seen[m[1]] = true
	}
	if len(seen) != 1 {
		t.Fatalf("%s: found %d candidates in the bundle, want exactly 1", what, len(seen))
	}
	for v := range seen {
		return v
	}
	return ""
}

// jsFunction is the text of `function name` from its parameter list through its balanced closing brace.
func jsFunction(t *testing.T, src, name string) string {
	t.Helper()
	sites := literalSites(src, "function "+name+"(", false)
	if len(sites) != 1 {
		t.Fatalf("found %d declarations of function %s, want 1", len(sites), name)
	}
	start := sites[0] + len("function "+name)
	open := strings.IndexByte(src[start:], '{')
	if open < 0 {
		t.Fatalf("function %s has no body", name)
	}
	depth := 0
	for i := start + open; i < len(src); i++ {
		switch src[i] {
		case '{':
			depth++
		case '}':
			if depth--; depth == 0 {
				return src[start : i+1]
			}
		}
	}
	t.Fatalf("function %s's body never closes", name)
	return ""
}

// decimalBinding is the one decimal literal (`.25`, `0.25`) assigned to ident.
func decimalBinding(src, ident string) (float64, error) {
	re := regexp.MustCompile(`(?:^|[^A-Za-z0-9_$.])` + regexp.QuoteMeta(ident) + `=([0-9]*\.?[0-9]+)[,;)]`)
	ms := re.FindAllStringSubmatch(src, -1)
	if len(ms) != 1 {
		return 0, strconv.ErrSyntax
	}
	return strconv.ParseFloat(ms[0][1], 64)
}

// templateBindings is every substitution-free template literal id is assigned.
func templateBindings(src, id string) []string {
	var out []string
	re := regexp.MustCompile("(?:^|[^A-Za-z0-9_$.])" + regexp.QuoteMeta(id) + "=`([^`$]*)`")
	for _, m := range re.FindAllStringSubmatch(src, -1) {
		out = append(out, m[1])
	}
	return out
}
