package testhome

import (
	"bufio"
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// homeVar matches a test setting a home variable itself instead of through Set or SetVar.
var homeVar = regexp.MustCompile(`Setenv\("(HOME|USERPROFILE|KIRO_HOME)"`)

// homeUse matches a test file that reads or writes a home path.
var homeUse = regexp.MustCompile(`"(HOME|USERPROFILE|KIRO_HOME)"|UserHomeDir|testhome\.`)

// homeDeps are the packages whose code resolves a home path: a package depending on one reaches the real home
// unless its tests run under Main.
var homeDeps = []string{
	"github.com/cplieger/marotte/internal/workspace",
	"github.com/cplieger/marotte/internal/bot",
}

type pkg struct {
	path, dir string
	tests     []string
}

func moduleRoot(t *testing.T) string {
	t.Helper()
	root, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}").Output()
	if err != nil {
		t.Fatalf("go list -m: %v", err)
	}
	return strings.TrimSpace(string(root))
}

func modulePackages(t *testing.T) []pkg {
	t.Helper()

	cmd := exec.Command("go", "list", "-f",
		"{{.ImportPath}}\t{{.Dir}}\t{{join .TestGoFiles \" \"}} {{join .XTestGoFiles \" \"}}", "./...")
	cmd.Dir = moduleRoot(t)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list ./...: %v", err)
	}
	var pkgs []pkg
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		f := strings.Split(sc.Text(), "\t")
		if len(f) != 3 {
			continue
		}
		pkgs = append(pkgs, pkg{path: f[0], dir: f[1], tests: strings.Fields(f[2])})
	}
	return pkgs
}

// testBinaryDeps is each package's test binary graph, its own deps and its tests' together, by import path: the
// `<pkg>.test` main go list -test names depends on everything the binary links.
func testBinaryDeps(t *testing.T) map[string][]string {
	t.Helper()
	cmd := exec.Command("go", "list", "-test", "-f", "{{.ImportPath}}\t{{join .Deps \" \"}}", "./...")
	cmd.Dir = moduleRoot(t)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list -test ./...: %v", err)
	}
	deps := map[string][]string{}
	for line := range strings.Lines(string(out)) {
		f := strings.SplitN(strings.TrimRight(line, "\n"), "\t", 2)
		if len(f) == 2 && strings.HasSuffix(f[0], ".test") {
			deps[strings.TrimSuffix(f[0], ".test")] = strings.Fields(f[1])
		}
	}
	return deps
}

// reachesByGraph reports whether p's test binary links workspace or bot.
func reachesByGraph(p string, graph map[string][]string) bool {
	return slices.Contains(homeDeps, p) || slices.ContainsFunc(graph[p], func(d string) bool {
		// go list -test names a package recompiled for the test binary "<path> [<pkg>.test]".
		path, _, _ := strings.Cut(d, " [")
		return slices.Contains(homeDeps, path)
	})
}

func readTests(t *testing.T, p pkg) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, name := range p.tests {
		b, err := os.ReadFile(filepath.Join(p.dir, name))
		if err != nil {
			t.Fatal(err)
		}
		out[name] = string(b)
	}
	return out
}

// guarded reports whether a test file's TestMain runs its tests only through testhome.Main or testhome.Run: the call is
// one of TestMain's own statements, outside any branch, loop or function literal, and m.Run appears nowhere else.
func guarded(src string) bool {
	f, err := parser.ParseFile(token.NewFileSet(), "", src, parser.SkipObjectResolution)
	if err != nil {
		return false
	}
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Name.Name != "TestMain" || fn.Body == nil {
			continue
		}
		return slices.ContainsFunc(fn.Body.List, runsHomeCall) && !runsTestsOutside(fn)
	}
	return false
}

// isHomeCall reports whether n is a call of testhome.Main or testhome.Run.
func isHomeCall(n ast.Node) bool {
	call, ok := n.(*ast.CallExpr)
	if !ok {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && pkg.Name == "testhome" && (sel.Sel.Name == "Main" || sel.Sel.Name == "Run")
}

// runsHomeCall reports whether st is a plain statement that makes the call when it runs.
func runsHomeCall(st ast.Stmt) bool {
	switch st.(type) {
	case *ast.ExprStmt, *ast.AssignStmt, *ast.ReturnStmt, *ast.DeclStmt:
	default:
		return false
	}
	found := false
	ast.Inspect(st, func(n ast.Node) bool {
		if _, lit := n.(*ast.FuncLit); lit || found {
			return false
		}
		found = isHomeCall(n)
		return !found
	})
	return found
}

// runsTestsOutside reports whether fn calls its *testing.M's Run anywhere but inside the testhome call.
func runsTestsOutside(fn *ast.FuncDecl) bool {
	params := fn.Type.Params.List
	if len(params) != 1 || len(params[0].Names) != 1 {
		return false
	}
	m := params[0].Names[0].Name
	outside := false
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if isHomeCall(n) || outside {
			return false
		}
		if call, ok := n.(*ast.CallExpr); ok {
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Run" {
				if x, ok := sel.X.(*ast.Ident); ok && x.Name == m {
					outside = true
				}
			}
		}
		return !outside
	})
	return outside
}

// Every package whose tests can reach a home path runs them under Main or Run, so a test that sets nothing still
// resolves a temporary home.
func TestEveryPackageThatReachesAHomeRunsUnderMain(t *testing.T) {
	graph := testBinaryDeps(t)
	for _, p := range modulePackages(t) {
		if len(p.tests) == 0 || strings.HasSuffix(p.path, "/testhome") {
			continue
		}
		files := readTests(t, p)
		reaches := reachesByGraph(p.path, graph)
		underMain := false
		for _, src := range files {
			reaches = reaches || homeUse.MatchString(src)
			underMain = underMain || guarded(src)
		}
		if reaches && !underMain {
			t.Errorf("%s reaches a home path, but no TestMain runs it under testhome.Main or testhome.Run", p.path)
		}
	}
}

// The walk judges a package by its test binary's whole graph: forges reaches workspace only through a package its
// external tests import (wirespec), and nodeopts only through its own tests' imports.
func TestTheWalkSeesAHomeReachedOnlyThroughTheTests(t *testing.T) {
	if !reachesByGraph("x", map[string][]string{"x": {"github.com/cplieger/marotte/internal/bot [x.test]"}}) {
		t.Error("a home package recompiled for the test binary is not seen")
	}
	graph := testBinaryDeps(t)
	for _, p := range []string{"github.com/cplieger/marotte/internal/forges", "github.com/cplieger/marotte/internal/nodeopts"} {
		if !reachesByGraph(p, graph) {
			t.Errorf("%s: its test binary links workspace or bot, but the walk does not see it", p)
		}
	}
}

// A test points a home variable only through Set or SetVar, which refuse a real directory outside the temporary
// one and keep HOME, USERPROFILE and KIRO_HOME together.
func TestNoTestSetsAHomeVariableItself(t *testing.T) {
	for _, p := range modulePackages(t) {
		if strings.HasSuffix(p.path, "/testhome") {
			continue
		}
		for name, src := range readTests(t, p) {
			for i, line := range strings.Split(src, "\n") {
				if !strings.HasPrefix(strings.TrimSpace(line), "//") && homeVar.MatchString(line) {
					t.Errorf("%s:%d sets a home variable itself; use testhome.Set or testhome.SetVar", filepath.Join(p.dir, name), i+1)
				}
			}
		}
	}
}

func TestMainPointsTheHomeAtATemporaryDirectory(t *testing.T) {
	home := os.Getenv("HOME")
	if !Under(home, os.TempDir()) || os.Getenv("USERPROFILE") != home {
		t.Fatalf("HOME %q USERPROFILE %q, want one home under %q", home, os.Getenv("USERPROFILE"), os.TempDir())
	}
	if kiro, set := os.LookupEnv("KIRO_HOME"); set {
		t.Errorf("KIRO_HOME = %q, want it unset so the kiro home resolves below HOME", kiro)
	}
	if got, err := os.UserHomeDir(); err != nil || got != home {
		t.Errorf("os.UserHomeDir() = %q, %v; want %q", got, err, home)
	}
}

func TestSetRefusesAPathInTheDevelopersHomeMadeOrNot(t *testing.T) {
	own := realHome
	if own == "" || Under(resolve(own), resolve(os.TempDir())) {
		t.Skip("the developer's home is unknown or under the temporary directory")
	}
	link := filepath.Join(t.TempDir(), "home-link")
	if err := os.Symlink(own, link); err != nil {
		t.Fatal(err)
	}
	for name, dir := range map[string]string{
		"not made yet":                   filepath.Join(own, ".kiro", "testhome-not-made-yet"),
		"a link from the temp dir to it": filepath.Join(link, ".kiro"),
	} {
		t.Run(name, func(t *testing.T) {
			tb := &fatalRecorder{TB: t}
			func() {
				defer func() { _ = recover() }()
				SetVar(tb, "KIRO_HOME", dir)
			}()
			if !tb.fataled {
				t.Errorf("SetVar(KIRO_HOME, %q) accepted a path in the developer's home", dir)
			}
		})
	}
}

func TestSetRefusesADirectoryInTheDevelopersHome(t *testing.T) {
	tb := &fatalRecorder{TB: t}
	Set(tb, t.TempDir())
	if tb.fataled {
		t.Error("Set refused a home under the temporary directory")
	}
	own := realHome
	if own == "" || Under(own, os.TempDir()) {
		t.Skip("the developer's home is unknown or under the temporary directory")
	}
	tb = &fatalRecorder{TB: t}
	func() {
		defer func() { _ = recover() }()
		Set(tb, own)
	}()
	if !tb.fataled {
		t.Errorf("Set(%q) accepted the developer's own home", own)
	}
}

func TestKiroEnvResolvesTheRecordedHome(t *testing.T) {
	tmp, real := withRoots(t)
	SetVar(t, homeKey, tmp)
	t.Run("the data dir below the recorded home", func(t *testing.T) {
		t.Setenv("XDG_DATA_HOME", "")
		t.Setenv("KIRO_RUNTIME_DIR", "")
		e := KiroEnv()
		if e.Home != real {
			t.Errorf("KiroEnv().Home = %q with HOME %q, want the recorded home %q", e.Home, tmp, real)
		}
		want := filepath.Join(real, ".local", "share", "kiro-cli")
		if dir, ok := e.DataDir(); !ok || dir != want {
			t.Errorf("KiroEnv().DataDir() = %q, %v; want %q", dir, ok, want)
		}
	})
	t.Run("the process's own overrides", func(t *testing.T) {
		data, rt := filepath.Join(tmp, "data"), filepath.Join(tmp, "runtime")
		t.Setenv("XDG_DATA_HOME", data)
		t.Setenv("KIRO_RUNTIME_DIR", rt)
		if e := KiroEnv(); e.DataHome != data || e.RuntimeDir != rt {
			t.Errorf("KiroEnv() = %+v, want DataHome %q and RuntimeDir %q", e, data, rt)
		}
	})
}

func TestMain(m *testing.M) {
	os.Exit(Main(m))
}

// fatalRecorder records a Fatalf instead of stopping the test, then stops the refusing call.
type fatalRecorder struct {
	testing.TB
	fataled bool
}

func (f *fatalRecorder) Fatalf(string, ...any) {
	f.fataled = true
	panic("testhome refused")
}

// withRoots points the refusal at a temporary root and a developer home of the test's own, both under t.TempDir, so a
// sentinel real home can be built and linked to.
func withRoots(t *testing.T) (tmp, real string) {
	t.Helper()
	base := t.TempDir()
	tmp, real = filepath.Join(base, "tmp"), filepath.Join(base, "real")
	for _, dir := range []string{tmp, filepath.Join(real, ".kiro")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	oldRoot, oldHome := tempRoot, realHome
	tempRoot, realHome = func() string { return tmp }, real
	t.Cleanup(func() { tempRoot, realHome = oldRoot, oldHome })
	return tmp, real
}

// refused reports whether set failed its TB.
func refused(t *testing.T, set func(testing.TB)) bool {
	t.Helper()
	tb := &fatalRecorder{TB: t}
	func() {
		defer func() { _ = recover() }()
		set(tb)
	}()
	return tb.fataled
}

// A temporary home whose .kiro links to the developer's own passes a check of the home alone, and KIRO_HOME then
// resolves through the link; every door judges the .kiro the home derives too.
func TestSetRefusesAHomeWhoseKiroLinksIntoTheDevelopersHome(t *testing.T) {
	tmp, real := withRoots(t)
	linked := filepath.Join(tmp, "linked")
	if err := os.Mkdir(linked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(real, ".kiro"), filepath.Join(linked, ".kiro")); err != nil {
		t.Fatal(err)
	}
	clean := filepath.Join(tmp, "clean")

	if !refused(t, func(tb testing.TB) { Set(tb, linked) }) {
		t.Error("Set accepted a home whose .kiro links into the developer's home")
	}
	if !refused(t, func(tb testing.TB) { SetVar(tb, "HOME", linked) }) {
		t.Error("SetVar(HOME) accepted a home whose .kiro links into the developer's home")
	}
	if !refused(t, func(tb testing.TB) { CheckEnv(tb, []string{"HOME=" + linked}) }) {
		t.Error("CheckEnv accepted a child whose HOME's .kiro links into the developer's home")
	}
	if !refused(t, func(tb testing.TB) {
		CheckEnv(tb, []string{"HOME=" + clean, "KIRO_HOME=" + filepath.Join(real, ".kiro")})
	}) {
		t.Error("CheckEnv accepted a child whose KIRO_HOME is the developer's")
	}
	if refused(t, func(tb testing.TB) { Set(tb, clean) }) || refused(t, func(tb testing.TB) { CheckEnv(tb, []string{"HOME=" + clean}) }) {
		t.Error("a clean temporary home was refused")
	}
}

// The guard is a call on TestMain's own body, never a mention of one in a comment or a helper TestMain does not run.
func TestGuardedSeesOnlyACallFromTestMain(t *testing.T) {
	for name, tc := range map[string]struct {
		src  string
		want bool
	}{
		"Main":                   {"package p\nfunc TestMain(m *testing.M) { os.Exit(testhome.Main(m)) }\n", true},
		"Run":                    {"package p\nfunc TestMain(m *testing.M) { os.Exit(testhome.Run(func() int { return m.Run() })) }\n", true},
		"a comment alone":        {"package p\n// testhome.Main(m)\nfunc TestMain(m *testing.M) { os.Exit(m.Run()) }\n", false},
		"an unused helper":       {"package p\nfunc helper(m *testing.M) int { return testhome.Main(m) }\nfunc TestMain(m *testing.M) { os.Exit(m.Run()) }\n", false},
		"no TestMain at all":     {"package p\nfunc helper(m *testing.M) int { return testhome.Main(m) }\n", false},
		"a call that never runs": {"package p\nfunc TestMain(m *testing.M) {\n\tif false {\n\t\tos.Exit(testhome.Main(m))\n\t}\n\tos.Exit(m.Run())\n}\n", false},
		"m.Run beside the call":  {"package p\nfunc TestMain(m *testing.M) { _ = testhome.Main(m); os.Exit(m.Run()) }\n", false},
	} {
		t.Run(name, func(t *testing.T) {
			if got := guarded(tc.src); got != tc.want {
				t.Errorf("guarded = %v, want %v", got, tc.want)
			}
		})
	}
}

// A child env that names no home leaves the home it resolves to the child's own defaults, so CheckEnv cannot vouch
// for it.
func TestCheckEnvRefusesAnEnvThatNamesNoHome(t *testing.T) {
	withRoots(t)
	if !refused(t, func(tb testing.TB) { CheckEnv(tb, []string{"PATH=/usr/bin"}) }) {
		t.Error("CheckEnv accepted a child env with no HOME")
	}
}
