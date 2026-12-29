package kascap

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

const stepErrorClassifier = `,"classifyStepError")`

// stepErrorTokenRe matches what classifyStepError tests an error by (its class, its name, a list of names) and the
// verdict those tests lead to.
var stepErrorTokenRe = shortRe(`instanceof (` + jsIdent + `)|\.name==="(\w+)"|(` + jsIdent + `)\.includes\(\w+\.name\)|kind:"([a-z-]+)"`)

// indirectTransientClasses are the transientClasses entries classifyStepError reaches by no class or name:
// ConnectionResetError by an ECONNRESET in the message, GatewayNoReplyError by the network code of its cause.
var indirectTransientClasses = []string{"ConnectionResetError", "GatewayNoReplyError"}

// stepErrorVerdicts returns, per error class name classifyStepError tests for, whether its verdict is one a retry
// can clear: a throttle or a transient kind.
func stepErrorVerdicts(t *testing.T, src string) map[string]bool {
	t.Helper()
	sites := indexesOf(src, stepErrorClassifier)
	if len(sites) != 1 {
		t.Fatalf("found %d functions named classifyStepError, want exactly 1; re-anchor on KAS's step error classifier", len(sites))
	}
	fn, _ := identBefore(src, sites[0])
	at := strings.LastIndex(src[:sites[0]], "function "+fn+"(")
	if fn == "" || at < 0 {
		t.Fatal("classifyStepError: no declaration before its name")
	}
	names := make(map[string][]string)
	for _, c := range jsClasses(src) {
		if c.name != "" {
			names[c.id] = append(names[c.id], c.name)
		}
	}
	verdicts := make(map[string]bool)
	var tested []string
	for _, m := range stepErrorTokenRe.FindAllStringSubmatch(src[at:sites[0]], -1) {
		switch {
		case m[1] != "":
			tested = append(tested, names[m[1]]...)
		case m[2] != "":
			tested = append(tested, m[2])
		case m[3] != "":
			list, err := stringArrayBinding(src, m[3])
			if err != nil {
				t.Fatal(err)
			}
			tested = append(tested, list...)
		default:
			for _, name := range tested {
				verdicts[name] = m[4] == "throttle" || strings.HasPrefix(m[4], "transient-")
			}
			tested = nil
		}
	}
	return verdicts
}

func TestStepErrorVerdictExtractor(t *testing.T) {
	const src = `Ab=class extends Error{name="AbortedError"},Re=class extends Error{name="ResetError"},Tl=class extends Error{name="TlsError"},` +
		`Ga=class extends Error{name="GateError"};var ls=["SlowError","BusyError"];` +
		`function cl(t){if(!(t instanceof Error))return{kind:"permanent"};if(t instanceof Ab||t.message==="Abort")return{kind:"interruption"};` +
		`if(ls.includes(t.name))return{kind:"throttle",code:t.name};if(t instanceof Tl)return{kind:"permanent"};` +
		`return t instanceof Re||t.name==="ServerError"?{kind:"transient-network",code:t.name}:{kind:"permanent"}}a(cl,"classifyStepError");`
	want := map[string]bool{
		"AbortedError": false, "SlowError": true, "BusyError": true, "TlsError": false, "ResetError": true, "ServerError": true,
	}
	if got := stepErrorVerdicts(t, src); !maps.Equal(got, want) {
		t.Errorf("stepErrorVerdicts = %v, want %v", got, want)
	}
}

// TestTransientClassesMatchBundle holds transientClasses against KAS's own step error classifier, both ways, for every
// class a broken turn can name. GatewayError is graded by its retry type (Mapped.Transient), never by its class.
func TestTransientClassesMatchBundle(t *testing.T) {
	const listed = "transientClasses"
	known := declaredMapKeys(t, knownClassesSource, "knownClasses")
	transient := declaredMapKeys(t, knownClassesSource, listed)
	forEachBundle(t, func(t *testing.T, b bundle) {
		verdicts := stepErrorVerdicts(t, b.src)
		for _, name := range slices.Sorted(maps.Keys(verdicts)) {
			if known[name] && name != "GatewayError" && verdicts[name] != transient[name] {
				t.Errorf("classifyStepError grades %s transient=%v, but %s (%s) says %v", name, verdicts[name], listed, knownClassesSource, transient[name])
			}
		}
		for _, name := range slices.Sorted(maps.Keys(transient)) {
			if _, ok := verdicts[name]; !ok && !slices.Contains(indirectTransientClasses, name) {
				t.Errorf("%s (%s) lists %s, which classifyStepError no longer names", listed, knownClassesSource, name)
			}
		}
	})
}
