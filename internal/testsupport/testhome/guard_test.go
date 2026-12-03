package testhome

import (
	"bufio"
	"bytes"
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
	deps      []string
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
		"{{.ImportPath}}\t{{.Dir}}\t{{join .Deps \" \"}} {{join .TestImports \" \"}} {{join .XTestImports \" \"}}\t{{join .TestGoFiles \" \"}} {{join .XTestGoFiles \" \"}}", "./...")
	cmd.Dir = moduleRoot(t)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list ./...: %v", err)
	}
	var pkgs []pkg
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		f := strings.Split(sc.Text(), "\t")
		if len(f) != 4 {
			continue
		}
		pkgs = append(pkgs, pkg{path: f[0], dir: f[1], deps: strings.Fields(f[2]), tests: strings.Fields(f[3])})
	}
	return pkgs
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

// Every package whose tests can reach a home path runs them under Main or Run, so a test that sets nothing still
// resolves a temporary home.
func TestEveryPackageThatReachesAHomeRunsUnderMain(t *testing.T) {
	for _, p := range modulePackages(t) {
		if len(p.tests) == 0 || strings.HasSuffix(p.path, "/testhome") {
			continue
		}
		files := readTests(t, p)
		reaches := slices.Contains(homeDeps, p.path) || slices.ContainsFunc(p.deps, func(d string) bool {
			return slices.Contains(homeDeps, d)
		})
		guarded := false
		for _, src := range files {
			reaches = reaches || homeUse.MatchString(src)
			guarded = guarded || strings.Contains(src, "testhome.Main(") || strings.Contains(src, "testhome.Run(")
		}
		if reaches && !guarded {
			t.Errorf("%s reaches a home path, but no TestMain runs it under testhome.Main or testhome.Run", p.path)
		}
	}
}

// The walk judges a package by what its tests import too: a test alone can reach a home through workspace or bot.
func TestTheWalkReadsWhatTheTestsImport(t *testing.T) {
	cmd := exec.Command("go", "list", "-f", "{{.ImportPath}}\t{{join .TestImports \" \"}} {{join .XTestImports \" \"}}", "./...")
	cmd.Dir = moduleRoot(t)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list ./...: %v", err)
	}
	deps := map[string][]string{}
	for _, p := range modulePackages(t) {
		deps[p.path] = p.deps
	}
	for line := range strings.Lines(string(out)) {
		f := strings.SplitN(strings.TrimRight(line, "\n"), "\t", 2)
		if len(f) != 2 {
			continue
		}
		for _, imp := range strings.Fields(f[1]) {
			if !slices.Contains(deps[f[0]], imp) {
				t.Errorf("%s: the walk misses its test import %s", f[0], imp)
			}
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
