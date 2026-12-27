package kascap

import (
	"flag"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/kirorelease"
	"github.com/cplieger/marotte/internal/testsupport/testhome"
	"github.com/cplieger/marotte/internal/workspace"
)

// Spelled as a flag rather than the repo's UPDATE_GOLDEN env gate because regenerating this fixture
// is a review action, not a formatting one: every line it adds is a capability somebody has to
// judge.
var updateCensus = flag.Bool("update", false,
	"rewrite testdata/unclaimed.txt from the local agent-server bundle")

const (
	unclaimedPath   = "testdata/unclaimed.txt"
	entrypointPath  = "../../entrypoint.sh"
	censusUpdateCmd = "go test ./internal/kascap/ -run TestCapabilityCensus -update"

	bindingScopeReach = 64 << 10

	// Every anchor is built from it because the bundle's identifiers are mangled.
	jsIdent = `[A-Za-z_$][A-Za-z0-9_$]*`
	// identStart opens an anchor on a mangled name: RE2's \b is ASCII, so it misses `$x` and matches inside it.
	identStart = `(?:^|[^A-Za-z0-9_$])`
)

var (
	kiroCLIVersionRe = shortRe(`(?m)^KIRO_CLI_VERSION="([^"]+)"`)

	// capResolverRe names the mangled resolveCapabilities, the one function mapping the whole
	// _meta.kiro block onto a resolved struct, anchored on property names that survive mangling.
	capResolverRe = scanRe(
		`resolvedCapabilities\s*=\s*(` + jsIdent + `)\(\s*` + jsIdent + `\.clientCapabilities\s*\)`,
	)

	// clientMetaReadRe matches a read off the agent's stored copy, this.clientMeta, assigned only
	// from the initialize block.
	clientMetaReadRe = shortRe(`\bclientMeta\??\.(` + jsIdent + `)`)

	// initBindRe matches a site binding a local to the client's _meta.kiro block; group 1 is the
	// local. The receiver is wildcarded.
	initBindRe = shortRe(
		`(` + jsIdent + `)\s*=\s*` + jsIdent + `\.clientCapabilities\?\._meta\?\.kiro`,
	)
	initBindLit = ".clientCapabilities?._meta?.kiro"

	// clientMetaAliasRe matches a clientMeta member renamed to a local, `clientMeta:x`; group 1 is the local.
	clientMetaAliasRe = shortRe(`[{,]clientMeta:(` + jsIdent + `)[,}]`)

	// flagHelperRe names a helper reading one flag off that block by a key parameter,
	// `function f(t,e){let n=t.clientCapabilities?._meta?.kiro;return n!==null&&...&&Reflect.get(n,e)===!0}`;
	// groups 2 and 3 must equal the receiver and groups 4 to 7 the local, which RE2 cannot say.
	flagHelperRe = scanRe(`function (` + jsIdent + `)\((` + jsIdent + `),(` + jsIdent + `)\)\{let (` + jsIdent +
		`)=(` + jsIdent + `)\.clientCapabilities\?\._meta\?\.kiro;return (` + jsIdent + `)!==null&&typeof (` + jsIdent +
		`)=="object"&&Reflect\.get\((` + jsIdent + `),(` + jsIdent + `)\)===!0\}`)

	// gateSettingReadRe is the experiment-gate resolver reading each gate's key off the request's settings first,
	// `for(let n of G){let r=f(t.settings,n.settingKey),...`; group 2 is the gate array, and groups 1 and 3 must be
	// the one loop variable.
	gateSettingReadRe = scanRe(`for\(let (` + jsIdent + `) of (` + jsIdent + `)\)\{let ` + jsIdent + `=` + jsIdent +
		`\(` + jsIdent + `\.settings,(` + jsIdent + `)\.settingKey\)`)
	jsIdentOnlyRe = shortRe(`^` + jsIdent + `$`)
	// gateFactoryRe names defineExperimentGate, whose calls declare each gate's settingKey.
	gateFactoryRe = shortRe(identStart + jsIdent + `\((` + jsIdent + `),"defineExperimentGate"\)`)

	// settingEnabledFnRe names the mangled isSettingEnabled by its BODY, since the module-local
	// identifier does not survive.
	settingEnabledFnRe = scanRe(
		`function\s+(` + jsIdent + `)\s*\(` + jsIdent + `,\s*` + jsIdent +
			`\)\s*\{\s*(?:let|var|const)\s+` + jsIdent + `\s*=\s*` + jsIdent +
			`\[` + jsIdent + `\];\s*return typeof\s+` + jsIdent +
			`\s*==\s*"object"\s*&&\s*` + jsIdent + `\s*!==\s*null\s*\?\s*` +
			jsIdent + `\.enabled\s*:\s*!1\s*\}`,
	)

	// featureEnabledFnRe names the mangled isFeatureEnabled wrapper through the model-config
	// provider method it forwards to.
	featureEnabledFnRe = scanRe(
		`function\s+(` + jsIdent + `)\s*\(` + jsIdent + `\)\s*\{\s*return\s+` +
			jsIdent + `\.isFeatureEnabled\(` + jsIdent + `\)\s*\}`,
	)

	// settingResolverRe is the resolver family, which reads the same block but applies a per-key
	// default; the receiver is a wildcard.
	settingResolverRe = shortRe(jsIdent + `\.data\.(` + jsIdent + `)\?\.enabled`)

	// settingDestructureRe is the resolver family's second spelling, for resolvers with a compound
	// value (resolveSpecPlan, resolveSessionEviction).
	settingDestructureRe = shortRe(
		`(?:let|var|const)\s+` + jsIdent + `\s*=\s*` + jsIdent + `\.data\.(` + jsIdent + `)[,;]`,
	)

	// settingComputedFnRe names the generic resolver reading a settings key through a computed
	// member, `function f(e,t,r){return e.data[t]?.enabled??r}`, by its body.
	settingComputedFnRe = scanRe(
		`function\s+(` + jsIdent + `)\s*\(` + jsIdent + `,\s*` + jsIdent + `,\s*` + jsIdent +
			`\)\s*\{\s*return\s+` + jsIdent + `\.data\[` + jsIdent + `\]\?\.enabled\s*\?\?\s*` +
			jsIdent + `\s*;?\s*\}`,
	)

	// wireReaderRe is the settings registry's reader object for one fixed key,
	// `{keys:["sessionTools"],read:...}`.
	wireReaderRe  = scanRe(`\{keys:\["(` + jsIdent + `)"\],read:`)
	wireReaderLit = `{keys:[`

	// wireFactoryRe names a registry reader factory taking its key as the first parameter,
	// `function f(t,e){return{keys:[t],read:...}}`; group 2 must equal group 3, which RE2 cannot say.
	wireFactoryRe = scanRe(
		`function\s+(` + jsIdent + `)\s*\((` + jsIdent + `)[^()]*\)\s*\{\s*return\s*\{keys:\[(` +
			jsIdent + `)\],read:`,
	)

	// absentTrueResolverRe is settingResolverRe's subset whose fallback ends in a literal true, so
	// an ABSENT key resolves TRUE.
	absentTrueResolverRe = shortRe(
		jsIdent + `\.data\.(` + jsIdent + `)\?\.enabled\s*\?\?[^;]*?\?\?\s*(?:true|!0)`,
	)
)

// activeKASVersion is the kiro-cli version this repo runs, read from the pin the
// image build and Renovate both use. Deliberately not "whatever is newest in the
// local cache": the census is only meaningful against the version marotte ships.
func activeKASVersion(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(entrypointPath)
	if err != nil {
		t.Fatalf("read %s: %v", entrypointPath, err)
	}
	m := kiroCLIVersionRe.FindSubmatch(raw)
	if m == nil {
		t.Fatalf(`no KIRO_CLI_VERSION="..." pin in %s.
The census resolves the active agent server from that pin; if the pin moved,
point this test at its new home rather than guessing from the local cache.`, entrypointPath)
	}
	return string(m[1])
}

// bundle is one pinned agent server's source for the bundle readers.
type bundle struct {
	name string // "local", or the architecture of the fetched archive
	src  string
	path string
}

// forEachBundle runs check as a subtest against every bundle bundles returns; CONTRIBUTING.md says how
// to unpack a missing one.
func forEachBundle(t *testing.T, check func(t *testing.T, b bundle)) {
	t.Helper()
	for _, b := range bundles(t, activeKASVersion(t)) {
		t.Run(b.name, func(t *testing.T) { check(t, b) })
	}
}

// bundleRel is the agent server's path inside a runtime entry's kas/ tree.
var bundleRel = filepath.Join("node_modules", "@kiro", "agent", "dist", "server", "acp-server.js")

// bundles returns the pinned agent server the kiro-cli on PATH unpacked on this machine
// (workspace.KASLookup.Find); else, on a pull request that changes the pin, the one inside each
// changed archive (bundle_fetch_test.go); else it skips.
func bundles(t *testing.T, active string) []bundle {
	t.Helper()
	bin, _ := exec.LookPath(kirorelease.Name) // none: Find answers no bundle, and the fetch or the skip follows
	l := localLookup()
	if local := l.Find(workspace.KiroCLI{Binary: bin, Version: active}).Server; local != "" {
		read := pristineBundle(local)
		raw, err := os.ReadFile(read)
		if err != nil {
			t.Fatalf("read bundle %s: %v", read, err)
		}
		return []bundle{{name: "local", src: string(raw), path: read}}
	}
	var fetchedBundles []bundle
	for _, arch := range changedArchesOnThisPR(t) {
		fetchedBundles = append(fetchedBundles, fetchedBundle(t, active, arch))
	}
	if len(fetchedBundles) == 0 {
		root, err := l.Env.RuntimeRoot(bin)
		if err != nil {
			root = err.Error()
		}
		t.Skipf(`no agent-server bundle for kiro-cli %s under the runtime root (%s) of the kiro-cli on PATH (%q).
It is fetched only on a pull request that changes the pin; elsewhere unpack it as CONTRIBUTING.md's
census paragraph describes.`, active, root, bin)
	}
	return fetchedBundles
}

// localLookup is the lookup of the developer's installed kiro-cli runtime, which testhome's temporary HOME would hide.
func localLookup() workspace.KASLookup {
	l := workspace.KASLookupFromEnv()
	l.Env = testhome.KiroEnv()
	return l
}

// pristineBundle returns path's .orig sibling when one exists, else path: local kiro-cli patches
// rewrite acp-server.js in place and keep the original beside it.
func pristineBundle(path string) string {
	orig := path + ".orig"
	if fi, err := os.Stat(orig); err == nil && fi.Mode().IsRegular() {
		return orig
	}
	return path
}

// TestBundles_PrefersThePristineSibling pins the .orig preference, which is
// the difference between reading upstream and reading our own patches.
func TestBundles_PrefersThePristineSibling(t *testing.T) {
	const active = "9.9.9"
	live := fakeBundle(t, active, "patched")
	orig := live + ".orig"
	if err := os.WriteFile(orig, []byte("pristine"), 0o600); err != nil {
		t.Fatalf("write %s: %v", orig, err)
	}

	got := bundlesInSubtest(t, active)
	want := []bundle{{name: "local", src: "pristine", path: orig}}
	if !slices.Equal(got, want) {
		t.Errorf("bundles(%q) = %+v, want %+v (the .orig sibling)", active, got, want)
	}
}

// TestBundles_FallsBackToTheLiveBundle covers the unpatched machine, where
// there is no .orig to prefer.
func TestBundles_FallsBackToTheLiveBundle(t *testing.T) {
	const active = "9.9.9"
	live := fakeBundle(t, active, "stock")

	got := bundlesInSubtest(t, active)
	want := []bundle{{name: "local", src: "stock", path: live}}
	if !slices.Equal(got, want) {
		t.Errorf("bundles(%q) = %+v, want %+v", active, got, want)
	}
}

// bundlesInSubtest runs bundles in a subtest, so a lookup that misses the fixture skips only the subtest and the
// caller's comparison fails.
func bundlesInSubtest(t *testing.T, active string) []bundle {
	t.Helper()
	var got []bundle
	t.Run("lookup", func(t *testing.T) { got = bundles(t, active) })
	return got
}

func fakeBundle(t *testing.T, active, content string) string {
	t.Helper()
	data := t.TempDir()
	path := plantRuntimeEntry(t, filepath.Join(data, "kiro-cli", "runtime"), active, content)
	t.Setenv("XDG_DATA_HOME", data)
	t.Setenv("KIRO_RUNTIME_DIR", "")
	fakeKiroCLIOnPath(t)
	return path
}

// plantRuntimeEntry writes active's runtime entry under root with an agent server holding content, and returns the
// server's path. Find ignores an entry that has no .complete file.
func plantRuntimeEntry(t *testing.T, root, active, content string) string {
	t.Helper()
	entry := filepath.Join(root, active+"-0000000000000000")
	path := filepath.Join(entry, "kas", bundleRel)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	for f, body := range map[string]string{path: content, filepath.Join(entry, ".complete"): ""} {
		if err := os.WriteFile(f, []byte(body), 0o600); err != nil {
			t.Fatalf("write %s: %v", f, err)
		}
	}
	return path
}

// TestBundles_IgnoresTheTemporaryHome pins that the census lookup resolves a runtime root outside the temporary HOME
// the test process runs under, so a runtime planted below that HOME is never the bundle it returns.
func TestBundles_IgnoresTheTemporaryHome(t *testing.T) {
	const active = "9.9.9"
	home := t.TempDir()
	path := plantRuntimeEntry(t, filepath.Join(home, ".local", "share", "kiro-cli", "runtime"), active, "temporary-home")
	testhome.SetVar(t, "HOME", home)
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("KIRO_RUNTIME_DIR", "")
	fakeKiroCLIOnPath(t)
	bin, err := exec.LookPath(kirorelease.Name)
	if err != nil {
		t.Fatalf("look up the fake %s: %v", kirorelease.Name, err)
	}

	l := localLookup()
	if got := l.Find(workspace.KiroCLI{Binary: bin, Version: active}).Server; got == path {
		t.Errorf("Find(%q) = %s, the temporary HOME's runtime entry", active, path)
	}
	root, err := l.Env.RuntimeRoot(bin)
	if err != nil {
		t.Fatalf("RuntimeRoot(%q): %v, want the developer's data dir runtime", bin, err)
	}
	if testhome.Under(root, home) {
		t.Errorf("RuntimeRoot(%q) = %s, under the temporary HOME %s", bin, root, home)
	}
}

// fakeKiroCLIOnPath puts a stand-in kiro-cli alone on PATH, with no lib/kiro-cli beside its bin/, so bundles
// resolves the runtime root from the fixture's KIRO_RUNTIME_DIR or XDG_DATA_HOME on a machine with no kiro-cli.
func fakeKiroCLIOnPath(t *testing.T) {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "bin")
	if err := os.MkdirAll(bin, 0o750); err != nil {
		t.Fatalf("mkdir %s: %v", bin, err)
	}
	if err := os.WriteFile(filepath.Join(bin, kirorelease.Name), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatalf("write fake %s: %v", kirorelease.Name, err)
	}
	t.Setenv("PATH", bin)
}

// TestBundles_FindsTheRuntimeDirEntry reads the bundle from kiro-cli's runtime dir, where kiro-cli
// 3.0.0 unpacks it when KIRO_RUNTIME_DIR is set.
func TestBundles_FindsTheRuntimeDirEntry(t *testing.T) {
	const active = "9.9.9"
	rt := t.TempDir()
	path := plantRuntimeEntry(t, rt, active, "runtime-dir")
	t.Setenv("KIRO_RUNTIME_DIR", rt)
	fakeKiroCLIOnPath(t)

	got := bundlesInSubtest(t, active)
	want := []bundle{{name: "local", src: "runtime-dir", path: path}}
	if !slices.Equal(got, want) {
		t.Errorf("bundles(%q) = %+v, want %+v (the runtime-dir entry)", active, got, want)
	}
}

// jsBracketed returns the balanced `{...}` or `[...]` run opening at index open; strings are skipped.
func jsBracketed(src string, open int) string {
	depth := 0
	for i := open; i < len(src); i++ {
		switch c := src[i]; c {
		case '"', '\'', '`':
			i = jsStringEnd(src, i)
		case '{', '[':
			depth++
		case '}', ']':
			if depth--; depth == 0 {
				return src[open : i+1]
			}
		}
	}
	return ""
}

// jsStringEnd returns the index of the quote closing the string opening at i.
func jsStringEnd(src string, i int) int {
	q := src[i]
	for i++; i < len(src); i++ {
		switch src[i] {
		case '\\':
			i++
		case q:
			return i
		}
	}
	return i
}

// identBefore returns the identifier ending at src[end] and where it starts: the maximal run of
// identifier bytes, "" when that run is empty or opens with a digit.
func identBefore(src string, end int) (string, int) {
	start := end
	for start > 0 && isIdentByte(src[start-1], true) {
		start--
	}
	if start == end || !isIdentByte(src[start], false) {
		return "", start
	}
	return src[start:end], start
}

// identAt returns the identifier starting at src[i], "" when there is none.
func identAt(src string, i int) string {
	end := i
	for end < len(src) && isIdentByte(src[end], end > i) {
		end++
	}
	return src[i:end]
}

// literalSites returns every index where lit starts in src at an identifier boundary: not after an
// identifier byte, nor after a dot unless afterDot. A literal search, because a regexp opening on a
// character class scans the whole bundle byte by byte, which -race makes minutes per test.
func literalSites(src, lit string, afterDot bool) []int {
	var sites []int
	for i := 0; ; {
		j := strings.Index(src[i:], lit)
		if j < 0 {
			return sites
		}
		at := i + j
		if at == 0 || !isIdentByte(src[at-1], true) && (afterDot || src[at-1] != '.') {
			sites = append(sites, at)
		}
		i = at + len(lit)
	}
}

// discoverOne returns the single group-1 match of re and fails unless there is exactly one, for
// every dynamic anchor.
func discoverOne(t *testing.T, what string, re *regexp.Regexp, src string) string {
	t.Helper()
	seen := make(map[string]bool)
	for _, m := range re.FindAllStringSubmatch(src, -1) {
		seen[m[1]] = true
	}
	names := slices.Sorted(maps.Keys(seen))
	if len(names) != 1 {
		t.Fatalf(`%s: found %d candidate names %v in the bundle, want exactly 1.
This anchor names a mangled upstream function from its surrounding structure,
so it holds only while that structure is unique. Re-read the pattern against
the bundle; do not regenerate the fixture, which would record the miss as the
new expectation.`, what, len(names), names)
	}
	return names[0]
}

// indexesOf returns every non-overlapping index of lit in src.
func indexesOf(src, lit string) []int {
	var out []int
	for next := 0; ; {
		j := strings.Index(src[next:], lit)
		if j < 0 {
			return out
		}
		out = append(out, next+j)
		next += j + len(lit)
	}
}

// scanRePrefixFloor is the shortest literal prefix scanRe accepts. A one-byte prefix such as `"` occurs so often
// that the skip saves little: `"([^"]*)"` takes about 12 s under -race over one 3.10.3 bundle.
const scanRePrefixFloor = 4

// scanRe compiles a pattern a reader runs over a whole bundle, panicking unless it opens on a literal of at least
// scanRePrefixFloor bytes: Go's regexp skips ahead only on a literal prefix, and without a distinctive one every
// reader pays seconds per bundle, about ten under -race, which CI's two-archive run on a bump PR multiplies past
// the package timeout. A pattern that cannot lead with such a literal is a shortRe run through findAround.
func scanRe(pattern string) *regexp.Regexp {
	re := regexp.MustCompile(pattern)
	if prefix, _ := re.LiteralPrefix(); len(prefix) < scanRePrefixFloor {
		panic(fmt.Sprintf("scanRe: %s opens on the literal %q, under %d bytes; compile it with shortRe and run it through findAround",
			pattern, prefix, scanRePrefixFloor))
	}
	return re
}

// shortRe compiles a pattern run only on short input: findAround's windows, a span cut out of a bundle, a
// `^`-anchored match at one site, or a file other than the bundle. TestBundleReadersCompileThroughScanRe refuses
// a Find or Match call on a shortRe pattern whose argument is a bundle's .src.
func shortRe(pattern string) *regexp.Regexp {
	return regexp.MustCompile(pattern)
}

// aroundReach is how far a findAround match may extend on either side of its literal.
const aroundReach = 1 << 10

// findAround returns re's submatch indices over src for the matches containing an occurrence of
// lit, which every match of re must contain. It runs re only on identifier-bounded windows around
// each lit, the whole-bundle scan scanRe refuses for a pattern with no literal prefix.
func findAround(re *regexp.Regexp, lit, src string) [][]int {
	var out [][]int
	seen := make(map[int]bool)
	for _, at := range indexesOf(src, lit) {
		lo, hi := max(0, at-aroundReach), min(len(src), at+len(lit)+aroundReach)
		for lo > 0 && isIdentByte(src[lo-1], true) {
			lo--
		}
		for hi < len(src) && isIdentByte(src[hi], true) {
			hi++
		}
		for _, m := range re.FindAllStringSubmatchIndex(src[lo:hi], -1) {
			if lo+m[0] > at || lo+m[1] < at+len(lit) || seen[lo+m[0]] {
				continue
			}
			seen[lo+m[0]] = true
			for i := range m {
				if m[i] >= 0 {
					m[i] += lo
				}
			}
			out = append(out, m)
		}
	}
	slices.SortFunc(out, func(a, b []int) int { return a[0] - b[0] })
	return out
}

// allSubmatches is FindAllStringSubmatch over findAround's matches.
func allSubmatches(src string, ms [][]int) [][]string {
	out := make([][]string, 0, len(ms))
	for i := range ms {
		out = append(out, submatches(src, ms[i:i+1]))
	}
	return out
}

// submatches is FindStringSubmatch over findAround's first match: nil when there is none.
func submatches(src string, ms [][]int) []string {
	if len(ms) == 0 {
		return nil
	}
	out := make([]string, len(ms[0])/2)
	for i := range out {
		if ms[0][2*i] >= 0 {
			out[i] = src[ms[0][2*i]:ms[0][2*i+1]]
		}
	}
	return out
}

// keysAround returns the sorted distinct first captures of re's matches around lit, through findAround.
func keysAround(re *regexp.Regexp, lit, src string) []string {
	seen := make(map[string]bool)
	for _, m := range findAround(re, lit, src) {
		seen[src[m[2]:m[3]]] = true
	}
	return slices.Sorted(maps.Keys(seen))
}

// requireNonEmpty keeps the census honest: each source is a regex over a 21 MB third-party bundle,
// and it dies by matching nothing, which would read as a clean census.
func requireNonEmpty(t *testing.T, source string, keys []string) []string {
	t.Helper()
	if len(keys) == 0 {
		t.Fatalf(`census source %q extracted NOTHING from the bundle.
That is a broken extractor, not a clean result: the pattern this source relies
on was reshaped upstream. Fix the pattern; do not regenerate the fixture, which
would record the emptiness as the new expectation.`, source)
	}
	return keys
}

// readCapabilityKeys returns every top-level _meta.kiro key the pinned agent
// server reads from the client, from every reader shape that reads one.
func readCapabilityKeys(t *testing.T, src string) []string {
	t.Helper()
	resolved := requireNonEmpty(t, "resolveCapabilities body", resolvedBlockKeys(t, src))
	stored := requireNonEmpty(t, "clientMeta reads", keysAround(clientMetaReadRe, "clientMeta", src))
	adhoc := requireNonEmpty(t, "initialize-scope reads", initScopeKeys(t, src))
	flagged := requireNonEmpty(t, "flag-helper reads", flagHelperKeys(t, src))
	aliased := requireNonEmpty(t, "destructured clientMeta reads", aliasedMetaKeys(t, src))

	all := slices.Concat(resolved, stored, adhoc, flagged, aliased)
	slices.Sort(all)
	return slices.Compact(all)
}

// resolvedBlockKeys returns the keys resolveCapabilities reads off the client's top-level
// _meta.kiro block, discovered in three steps because none of the names survive mangling.
func resolvedBlockKeys(t *testing.T, src string) []string {
	t.Helper()
	name := discoverOne(t, "resolveCapabilities", capResolverRe, src)

	fnRe := scanRe(`function\s+` + regexp.QuoteMeta(name) +
		`\s*\((` + jsIdent + `)\)\s*\{`)
	loc := fnRe.FindStringSubmatchIndex(src)
	if loc == nil {
		t.Fatalf(`resolveCapabilities resolved to %q, but no `+
			`"function %s(<one parameter>) {" declares it.
The name came from its call site, so it exists; the declaration is either
spelled another way (an arrow function, a method) or takes a different number
of parameters. Re-read the pattern rather than regenerating the fixture.`,
			name, name)
	}
	param := src[loc[2]:loc[3]]
	body := jsBracketed(src, loc[1]-1)
	if body == "" {
		t.Fatalf("resolveCapabilities (%s): unbalanced braces from its declaration", name)
	}

	bindRe := shortRe(`(` + jsIdent + `)\s*=\s*` +
		regexp.QuoteMeta(param) + `\??\._meta\?\.kiro`)
	local := discoverOne(t, "the top-level _meta.kiro local in "+name, bindRe, body)
	at := bindRe.FindStringSubmatchIndex(body)
	return scopedReads(t, body[at[2]:], local)
}

// initScopeKeys returns the keys read off every local the agent server binds to
// the client's _meta.kiro block, within the block that scopes each binding.
// Zero sites is caught by readCapabilityKeys' requireNonEmpty.
func initScopeKeys(t *testing.T, src string) []string {
	t.Helper()
	var keys []string
	for _, m := range findAround(initBindRe, initBindLit, src) {
		local := src[m[2]:m[3]]
		scope := bindingScope(src, m[0])
		if scope == "" {
			t.Fatalf("the _meta.kiro binding at byte %d has no enclosing block within %d bytes", m[0], bindingScopeReach)
		}
		keys = append(keys, scopedReads(t, scope, local)...)
	}
	slices.Sort(keys)
	return slices.Compact(keys)
}

// flagHelperKeys returns the literal keys passed to each helper that reads one flag off the client's
// _meta.kiro block by a key parameter.
func flagHelperKeys(t *testing.T, src string) []string {
	t.Helper()
	var keys []string
	for _, m := range findAround(flagHelperRe, initBindLit+";return ", src) {
		g := submatches(src, [][]int{m})
		local, key := g[4], g[3]
		if g[5] != g[2] || g[6] != local || g[7] != local || g[8] != local || g[9] != key {
			continue
		}
		keys = append(keys, literalArgKeys(t, src, g[1], 1)...)
	}
	slices.Sort(keys)
	return slices.Compact(keys)
}

// aliasedMetaKeys returns the keys read off each local a destructuring binding takes from a clientMeta
// member, `let{...,clientMeta:x,...}=t`, within the block that scopes the binding; an object literal
// passing clientMeta on is no binding.
func aliasedMetaKeys(t *testing.T, src string) []string {
	t.Helper()
	var keys []string
	for _, m := range findAround(clientMetaAliasRe, "clientMeta:", src) {
		open := enclosingBrace(src, m[2])
		if open < 0 {
			continue
		}
		end := open + len(jsBracketed(src, open))
		head := src[:open]
		declared := strings.HasSuffix(head, "let") || strings.HasSuffix(head, "var") || strings.HasSuffix(head, "const")
		if !declared || end >= len(src) || src[end] != '=' {
			continue
		}
		keys = append(keys, scopedReads(t, bindingScope(src, end), src[m[2]:m[3]])...)
	}
	slices.Sort(keys)
	return slices.Compact(keys)
}

// literalArgKeys returns the identifier-shaped static string passed as argument n at each call of fn, read from
// src's JavaScript tokens; it fails when src does not lex as a whole script, which would leave strings and comments
// read as code.
func literalArgKeys(t *testing.T, src, fn string, n int) []string {
	t.Helper()
	seen := make(map[string]bool)
	var calls []*literalCall
	callee := 0 // 1 after fn, 2 after fn?.
	err := lexJS(src, func(tok jsToken) {
		for _, c := range calls {
			if key, ok := c.feed(tok, n); ok {
				seen[key] = true
			}
		}
		for len(calls) > 0 && calls[len(calls)-1].depth == 0 {
			calls = calls[:len(calls)-1]
		}
		switch {
		case callee > 0 && tok.is("("):
			calls, callee = append(calls, &literalCall{depth: 1}), 0
		case callee == 1 && tok.is("?."):
			callee = 2
		case tok.kind == jsName && tok.text == fn:
			callee = 1
		default:
			callee = 0
		}
	})
	if err != nil {
		t.Fatalf("calls of %s: the bundle does not lex as JavaScript (%v); fix lexJS, the census reads its keys", fn, err)
	}
	return slices.Sorted(maps.Keys(seen))
}

// literalCall tracks one open call's arguments for literalArgKeys.
type literalCall struct {
	key       string
	depth     int
	arg, toks int
	static    bool
}

// feed takes the call's next token and returns the key argument n held when tok ends it.
func (c *literalCall) feed(tok jsToken, n int) (string, bool) {
	closes := tok.is(")") || tok.is("]") || tok.is("}") || tok.kind == jsTemplateTail
	if c.depth == 1 && (closes || tok.is(",")) {
		key, ok := c.key, c.arg == n && c.toks == 1 && c.static && jsIdentOnlyRe.MatchString(c.key)
		c.arg, c.toks = c.arg+1, 0
		if closes {
			c.depth = 0
		}
		return key, ok
	}
	switch {
	case closes:
		c.depth--
	case tok.is("(") || tok.is("[") || tok.is("{") || tok.kind == jsTemplateHead:
		c.depth++
		c.toks++
	case c.depth == 1:
		c.toks++
		c.key, c.static = jsStaticString(tok)
	}
	return "", false
}

// enclosingBrace returns the index of the innermost `{` whose balanced block holds pos, or -1.
func enclosingBrace(src string, pos int) int {
	floor := max(0, pos-bindingScopeReach)
	for open := strings.LastIndexByte(src[:pos], '{'); open >= floor; open = strings.LastIndexByte(src[:open], '{') {
		if body := jsBracketed(src, open); body != "" && open+len(body) > pos {
			return open
		}
	}
	return -1
}

// bindingScope returns src from pos to the end of the innermost block that encloses pos, which is
// the lexical scope of a let binding made there. A read of the same name outside that block is a
// different variable.
func bindingScope(src string, pos int) string {
	open := enclosingBrace(src, pos)
	if open < 0 {
		return ""
	}
	return src[pos : open+len(jsBracketed(src, open))]
}

// readSettingKeys returns the _meta.kiro.settings keys the agent server reads through its eight
// static reader shapes.
func readSettingKeys(t *testing.T, src string) []string {
	t.Helper()
	settingFn := discoverOne(t, "isSettingEnabled", settingEnabledFnRe, src)
	featureFn := discoverOne(t, "the isFeatureEnabled wrapper", featureEnabledFnRe, src)

	direct := requireNonEmpty(t, "isSettingEnabled calls", slices.Concat(
		literalArgKeys(t, src, "isSettingEnabled", 1), literalArgKeys(t, src, settingFn, 1),
	))
	features := requireNonEmpty(t, "isFeatureEnabled calls", slices.Concat(
		literalArgKeys(t, src, "isFeatureEnabled", 0), literalArgKeys(t, src, featureFn, 0),
	))
	resolved := requireNonEmpty(t, "settings resolvers", keysAround(settingResolverRe, ".data.", src))
	destructured := requireNonEmpty(t, "destructuring resolvers", keysAround(settingDestructureRe, ".data.", src))
	computed := requireNonEmpty(t, "computed-member resolver calls", computedResolverKeys(t, src))
	wired := requireNonEmpty(t, "fixed-key wire readers", keysAround(wireReaderRe, wireReaderLit, src))
	built := requireNonEmpty(t, "wire-reader factory calls", wireFactoryKeys(t, src))
	gated := requireNonEmpty(t, "experiment-gate reads", gateSettingKeys(t, src))

	all := slices.Concat(direct, features, resolved, destructured, computed, wired, built, gated)
	slices.Sort(all)
	return slices.Compact(all)
}

// gateSettingKeys returns the settingKey of each experiment gate in the array the gate resolver loops over, which it
// reads off the request's settings through the gate, never as a literal at the read; it fails when a step is gone.
func gateSettingKeys(t *testing.T, src string) []string {
	t.Helper()
	var arrays []string
	for _, m := range gateSettingReadRe.FindAllStringSubmatch(src, -1) {
		if m[1] == m[3] {
			arrays = append(arrays, m[2])
		}
	}
	if len(arrays) != 1 {
		t.Fatalf("found %d experiment-gate resolvers reading the request's settings, want 1; re-read the gate resolver", len(arrays))
	}
	sites := literalSites(src, arrays[0]+"=[", false)
	if len(sites) != 1 {
		t.Fatalf("gate array %s: found %d `%s=[` assignments, want 1", arrays[0], len(sites), arrays[0])
	}
	list := jsBracketed(src, sites[0]+len(arrays[0])+1)
	factory := discoverOneAround(t, "defineExperimentGate", gateFactoryRe, `,"defineExperimentGate")`, src)
	var keys []string
	for gate := range strings.SplitSeq(strings.Trim(list, "[]"), ",") {
		decls := literalSites(src, gate+"="+factory+"(", false)
		if identAt(gate, 0) != gate || len(decls) != 1 {
			t.Fatalf("gate %q in %s: found %d `%s=%s(` declarations, want one gate built by the factory", gate, arrays[0], len(decls), gate, factory)
		}
		key, err := gateCallSettingKey(src, decls[0]+len(gate)+1+len(factory)+1)
		if err != nil {
			t.Fatalf("gate %s: %v; re-read the gate", gate, err)
		}
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return slices.Compact(keys)
}

// gateCallSettingKey returns the settingKey of the object literal opening at open, a gate factory call's argument;
// it fails unless the literal is the whole argument, since an expression around it can pass another object.
func gateCallSettingKey(src string, open int) (string, error) {
	obj := jsBracketed(src, open)
	if obj == "" || !strings.HasPrefix(src[open+len(obj):], ")") {
		return "", fmt.Errorf("the factory argument at %q is not one object literal", src[open:min(len(src), open+80)])
	}
	return gateOwnSettingKey(obj)
}

// gateOwnSettingKey returns the static value of obj's own settingKey property, named plainly, quoted or as a static
// computed key; a nested object's member is another object's. A later property overwrites an earlier one, so it
// fails unless exactly one property is named settingKey, as `settingKey: "<identifier>"`, and no spread or
// unresolved computed key could name it.
func gateOwnSettingKey(obj string) (string, error) {
	s, err := lexScope(obj)
	if err != nil || len(s.toks) == 0 || !s.toks[0].is("{") {
		return "", fmt.Errorf("the factory argument %q does not lex as an object literal (%v)", obj, err)
	}
	var values []string
	for i := 1; i < len(s.toks); i++ {
		if s.parent[i] != 0 || s.toks[i].is("}") || !s.toks[i-1].is("{") && !s.toks[i-1].is(",") {
			continue
		}
		if s.toks[i].is(".") {
			return "", fmt.Errorf("a spread in %q can supply settingKey", obj)
		}
		name, colon, known := gatePropertyKey(s, i)
		switch {
		case !known:
			return "", fmt.Errorf("a computed key in %q can name settingKey", obj)
		case name != "settingKey":
			continue
		case colon < 0:
			return "", fmt.Errorf("settingKey in %q is a shorthand, method or accessor", obj)
		}
		v := colon + 1
		val, ok := "", v+1 < len(s.toks) && (s.toks[v+1].is(",") || s.toks[v+1].is("}"))
		if ok {
			val, ok = jsStaticString(s.toks[v])
		}
		if !ok || !jsIdentOnlyRe.MatchString(val) {
			return "", fmt.Errorf("settingKey in %q is not a static identifier string", obj)
		}
		values = append(values, val)
	}
	if len(values) != 1 {
		return "", fmt.Errorf("found %d own settingKey properties in %q, want 1", len(values), obj)
	}
	return values[0], nil
}

// gatePropertyKey returns the static key of the property starting at token i and the index of its `:`, -1 for a
// shorthand, method or accessor; known is false for a computed key that is no static string.
func gatePropertyKey(s *jsScope, i int) (name string, colon int, known bool) {
	toks := s.toks
	if i+1 < len(toks) && (toks[i].is("*") || toks[i].kind == jsName && propertyModifiers[toks[i].text]) &&
		!toks[i+1].is(":") && !toks[i+1].is("(") && !toks[i+1].is(",") && !toks[i+1].is("}") {
		name, _, known = gatePropertyKey(s, i+1)
		return name, -1, known
	}
	end := i
	switch toks[i].kind {
	case jsPunct:
		if !toks[i].is("[") || s.match[i] != i+2 {
			return "", -1, false
		}
		end = i + 2
		if name, known = jsStaticString(toks[i+1]); !known {
			return "", -1, false
		}
	case jsString:
		if name, known = jsStaticString(toks[i]); !known {
			return "", -1, false
		}
	default:
		name = toks[i].text
	}
	if end+1 < len(toks) && toks[end+1].is(":") {
		return name, end + 1, true
	}
	return name, -1, true
}

// propertyModifiers are the words that may precede an object literal member's key.
var propertyModifiers = map[string]bool{"get": true, "set": true, "async": true}

// wireFactoryKeys returns the literal keys passed to the settings registry's reader factories.
func wireFactoryKeys(t *testing.T, src string) []string {
	t.Helper()
	var keys []string
	for _, fn := range requireNonEmpty(t, "wire-reader factories", wireFactories(src)) {
		keys = append(keys, literalArgKeys(t, src, fn, 0)...)
	}
	slices.Sort(keys)
	return slices.Compact(keys)
}

func wireFactories(src string) []string {
	seen := make(map[string]bool)
	for _, m := range findAround(wireFactoryRe, wireReaderLit, src) {
		if src[m[4]:m[5]] == src[m[6]:m[7]] {
			seen[src[m[2]:m[3]]] = true
		}
	}
	return slices.Sorted(maps.Keys(seen))
}

// computedResolverKeys returns the literal keys passed to the computed-member
// settings resolver at its call sites.
func computedResolverKeys(t *testing.T, src string) []string {
	t.Helper()
	fn := discoverOne(t, "the computed-member settings resolver", settingComputedFnRe, src)
	return literalArgKeys(t, src, fn, 1)
}

// A withheld row counts as declared: recording a deliberate omission is the table's job.
func declaredKeys() (capabilities, settings map[string]bool) {
	capabilities = map[string]bool{
		settingsKey: true,
	}
	settings = make(map[string]bool)
	for _, row := range table {
		switch {
		case row.door == doorEnvironment:
		case inSettings(row.resolver):
			settings[row.key] = true
		default:
			capabilities[row.key] = true
		}
	}
	return capabilities, settings
}

// TestCapabilityCensus reports every client-side key the pinned agent server reads that the table
// does not account for.
func TestCapabilityCensus(t *testing.T) {
	forEachBundle(t, func(t *testing.T, b bundle) {
		src := b.src
		declaredCaps, declaredSettings := declaredKeys()

		var unclaimed []string
		for _, key := range readCapabilityKeys(t, src) {
			if !declaredCaps[key] {
				unclaimed = append(unclaimed, "capability "+key)
			}
		}
		for _, key := range readSettingKeys(t, src) {
			if !declaredSettings[key] {
				unclaimed = append(unclaimed, "setting "+key)
			}
		}
		sessionKeys, err := sessionSchemaKeys(src)
		if err != nil {
			t.Fatalf("census source %q: %v", "session _meta.kiro schema", err)
		}
		declaredSession := declaredSessionKeys()
		for _, key := range requireNonEmpty(t, "session _meta.kiro schema", sessionKeys) {
			if !declaredSession[key] {
				unclaimed = append(unclaimed, "session "+key)
			}
		}
		slices.Sort(unclaimed)

		got := censusHeader + strings.Join(unclaimed, "\n") + "\n"
		if *updateCensus {
			if err := os.WriteFile(unclaimedPath, []byte(got), 0o600); err != nil {
				t.Fatalf("write %s: %v", unclaimedPath, err)
			}
			t.Logf("wrote %s (%d unclaimed)", unclaimedPath, len(unclaimed))
		}
		wantRaw, err := os.ReadFile(unclaimedPath)
		if err != nil {
			t.Fatalf("read %s (regenerate with: %s): %v", unclaimedPath, censusUpdateCmd, err)
		}
		if string(wantRaw) == got {
			return
		}
		t.Errorf(`the capability census changed.
A key appearing here is one the agent server reads and the table does not
account for; a key disappearing means it was claimed or upstream stopped reading
it. Either way it is a review, not a diff to wave through. Regenerate with:
  %s
--- want
%s
+++ got
%s`, censusUpdateCmd, wantRaw, got)
	})
}

// censusHeader names no kiro-cli version, so a version-only bump (same keys read, same table rows)
// leaves the fixture byte-identical.
const censusHeader = `# Client-side keys the kiro-cli agent server reads that internal/kascap does
# NOT account for: neither sent nor deliberately withheld.
#
# This is not a to-do list. Most entries are capabilities marotte has no handler
# for and should not claim. An entry leaves this file by gaining a table row in
# either direction: send:true with an implementation, or send:false with a
# because saying why not.
#
# Read from the pinned kiro-cli by TestCapabilityCensus.
# Regenerate: go test ./internal/kascap/ -run TestCapabilityCensus -update
`

// TestAbsentTrueMatchesTheBundle validates the absentTrue column against the agent server in both
// directions: it is a claim about somebody else's code.
func TestAbsentTrueMatchesTheBundle(t *testing.T) {
	forEachBundle(t, func(t *testing.T, b bundle) {
		src := b.src
		bundleTrue := requireNonEmpty(t, "inverse-default resolvers", keysAround(absentTrueResolverRe, ".data.", src))

		for _, row := range table {
			if !absentTrue[rowID(row)] {
				continue
			}
			if !slices.Contains(bundleTrue, row.key) {
				t.Errorf(`%s declares absentTrue, but no resolver in kiro-cli %s defaults it to true.
The bundle's inverse-default resolvers are %v. Either the claim was always wrong
or upstream changed the default, and both make the row's because misleading.`,
					rowID(row), activeKASVersion(t), bundleTrue)
			}
		}

		declared := make(map[string]*decl)
		for i, row := range table {
			if row.resolver == resolverSetting {
				declared[row.key] = &table[i]
			}
		}
		for _, key := range bundleTrue {
			row, ok := declared[key]
			if !ok {
				continue
			}
			if !absentTrue[rowID(*row)] {
				t.Errorf(`setting.%s is declared without absentTrue, but kiro-cli %s resolves an
ABSENT %s to TRUE. Withholding the key therefore ENABLES the feature, which
inverts how send reads on this row.`, key, activeKASVersion(t), key)
			}
		}
	})
}

// featureEnvRe matches every KIRO_FEATURE_*_ENABLED, KIRO_FEATURE_*_CONFIG (a JSON
// config arm) and KIRO_DISABLE_* literal in the bundle, and KIRO_TRUST_CLASSIFIER_MODE, the one
// named switch KAS reads outside its env provider.
var (
	featureEnvRe  = shortRe(`\bKIRO_(?:FEATURE_[A-Z0-9_]+_(?:ENABLED|CONFIG)|DISABLE_[A-Z0-9_]+|TRUST_CLASSIFIER_MODE)\b`)
	camelBoundary = shortRe(`([a-z0-9])([A-Z])`)
)

// bundleEnvArms returns the env arms the bundle reads. An experiment gate's arm is built at runtime from the settingKey
// of a gate the resolver reads (camelCase to SCREAMING_SNAKE, KIRO_FEATURE_ prefix, _ENABLED suffix), so it never
// appears as a literal.
func bundleEnvArms(t *testing.T, src string) []string {
	t.Helper()
	seen := make(map[string]bool)
	for _, m := range findAround(featureEnvRe, "KIRO_", src) {
		seen[src[m[0]:m[1]]] = true
	}
	for _, key := range gateSettingKeys(t, src) {
		upper := strings.ToUpper(camelBoundary.ReplaceAllString(key, "${1}_${2}"))
		seen["KIRO_FEATURE_"+upper+"_ENABLED"] = true
	}
	return slices.Sorted(maps.Keys(seen))
}

// TestEnvironmentArmCensus fails on any KIRO_FEATURE_* arm (or KIRO_DISABLE_*
// switch) the pinned bundle knows that the environment door has no row for. Every
// arm needs a row, sent or withheld, so none ramps silently.
func TestEnvironmentArmCensus(t *testing.T) {
	forEachBundle(t, func(t *testing.T, b bundle) {
		src := b.src
		arms := bundleEnvArms(t, src)
		if len(arms) < 10 {
			t.Fatalf("only %d env arms extracted (%v); the extraction patterns no longer match the bundle", len(arms), arms)
		}
		rows := make(map[string]bool)
		for _, row := range table {
			if row.door == doorEnvironment {
				rows[row.key] = true
			}
		}
		for _, arm := range arms {
			if !rows[arm] {
				t.Errorf("kiro-cli %s reads %s and the environment door has no row for it; add one (withheld follows the ramp)",
					activeKASVersion(t), arm)
			}
		}
		for key := range rows {
			if !slices.Contains(arms, key) {
				t.Errorf("environment row %s names a variable kiro-cli %s does not read", key, activeKASVersion(t))
			}
		}
	})
}

// trustClassifierReaderRe is KAS's whole reader of the classifier gate: the variable held in a
// const, then read off process.env, trimmed, lower-cased and compared with "enforce". From 3.9.0
// sessionClassifierMode sits between them and keeps the mode only on a trusted workspace, which an
// engine started without --workspace-trust is. From 3.14.0 availableClassifierMode follows it, which turns the mode
// off for an account Kiro has withdrawn "Approve for me" from.
var trustClassifierReaderRe = shortRe(
	`([A-Za-z_$][\w$]*)="KIRO_TRUST_CLASSIFIER_MODE";` +
		`(?:function ([A-Za-z_$][\w$]*)\(([A-Za-z_$][\w$]*),([A-Za-z_$][\w$]*)\)\{return ([A-Za-z_$][\w$]*)\?([A-Za-z_$][\w$]*):"off"\}[A-Za-z_$][\w$]*\(([A-Za-z_$][\w$]*),"sessionClassifierMode"\);)?` +
		`(?:function (` + jsIdent + `)\(` + jsIdent + `,` + jsIdent + `\)\{return (` + jsIdent + `)\(` + jsIdent + `\)\?"off":` + jsIdent + `\}` + jsIdent + `\(` + jsIdent + `,"availableClassifierMode"\);` +
		`function (` + jsIdent + `)\(` + jsIdent + `\)\{return ` + jsIdent + `\?\.get\(` + jsIdent + `\.TRUST_CLASSIFIER_UNAVAILABLE\)===!0\}` + jsIdent + `\(` + jsIdent + `,"classifierWithheld"\);)?` +
		`function [A-Za-z_$][\w$]*\([A-Za-z_$][\w$]*=process\.env\)\{return [A-Za-z_$][\w$]*\[([A-Za-z_$][\w$]*)\]\?\.trim\(\)\.toLowerCase\(\)==="enforce"`,
)

// workspaceTrustDefaultRe is KAS's --workspace-trust parser answering trusted when the flag is absent,
// as marotte starts the engine.
var workspaceTrustDefaultRe = scanRe(`="--workspace-trust";function [A-Za-z_$][\w$]*\([A-Za-z_$][\w$]*\)\{.{0,200}?if\([A-Za-z_$][\w$]*===void 0\)return\{workspaceTrusted:!0\}`)

// TestTrustClassifierGateMatchesBundle pins the value marotte's row sends against the bundle's
// reader: a renamed variable or another accepted value would leave the row inert.
func TestTrustClassifierGateMatchesBundle(t *testing.T) {
	forEachBundle(t, func(t *testing.T, b bundle) {
		m := submatches(b.src, findAround(trustClassifierReaderRe, `="KIRO_TRUST_CLASSIFIER_MODE";function `, b.src))
		if m == nil || m[1] != m[11] {
			t.Fatalf("kiro-cli %s has no reader comparing KIRO_TRUST_CLASSIFIER_MODE with \"enforce\"; re-read the gate and the row's value",
				activeKASVersion(t))
		}
		if strings.Contains(b.src, `"sessionClassifierMode"`) {
			if m[2] == "" || m[2] != m[7] || m[4] != m[5] || m[3] != m[6] {
				t.Fatalf("kiro-cli %s's sessionClassifierMode no longer keeps the mode on a trusted workspace; re-read it", activeKASVersion(t))
			}
			if !strings.Contains(b.src, "this.sessionMode="+m[2]+"(this.classifierMode,this.workspaceTrusted)") {
				t.Fatalf("kiro-cli %s no longer sets sessionMode from sessionClassifierMode; re-read where the session's classifier mode comes from",
					activeKASVersion(t))
			}
		}
		if strings.Contains(b.src, `"availableClassifierMode"`) && (m[8] == "" || m[9] != m[10] || strings.Count(b.src, m[8]+"(this.") == 0) {
			t.Fatalf("kiro-cli %s's availableClassifierMode no longer turns the mode off for an account without \"Approve for me\"; re-read it",
				activeKASVersion(t))
		}
		if strings.Contains(b.src, `"--workspace-trust"`) && findAround(workspaceTrustDefaultRe, `="--workspace-trust";function `, b.src) == nil {
			t.Fatalf("kiro-cli %s no longer trusts a workspace when --workspace-trust is absent, so the classifier may be off; re-read the flag's default",
				activeKASVersion(t))
		}
		for _, row := range table {
			if row.key == "KIRO_TRUST_CLASSIFIER_MODE" && row.value != "enforce" {
				t.Errorf("the row sends %#v; kiro-cli %s accepts only \"enforce\"", row.value, activeKASVersion(t))
			}
		}
	})
}

func TestBundleEnvArms_DerivesTheGateHelperName(t *testing.T) {
	got := bundleEnvArms(t, `x="KIRO_FEATURE_AUTH_EXPIRY_RETRY_ENABLED";a(lkr,"defineExperimentGate");g=lkr({settingKey:"vibeToDefaultV2Routing"}),`+
		`u=lkr({settingKey:"unusedGate"}),G=[g];function R(t){for(let n of G){let r=f(t.settings,n.settingKey)}}"KIRO_DISABLE_RECAP";`+
		`y=process.env.KIRO_FEATURE_X_CONFIG;N="KIRO_TRUST_CLASSIFIER_MODE";`+"`KIRO_FEATURE_${n}`")
	want := []string{
		"KIRO_DISABLE_RECAP", "KIRO_FEATURE_AUTH_EXPIRY_RETRY_ENABLED", "KIRO_FEATURE_VIBE_TO_DEFAULT_V2_ROUTING_ENABLED", "KIRO_FEATURE_X_CONFIG",
		"KIRO_TRUST_CLASSIFIER_MODE",
	}
	if !slices.Equal(got, want) {
		t.Errorf("bundleEnvArms = %q, want %q", got, want)
	}
}
