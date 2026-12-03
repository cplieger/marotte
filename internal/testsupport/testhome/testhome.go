// Package testhome gives every test process one temporary home: HOME, USERPROFILE and KIRO_HOME point at it
// before any test runs, so no test reads, writes or removes a file under the developer's real home.
package testhome

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Main runs m under Run. Call it from TestMain in every package that reaches a home path.
func Main(m *testing.M) int {
	return Run(m.Run)
}

// realHomeEnv carries the developer's own home into any child test process, for Set's refusal.
const realHomeEnv = "MAROTTE_TESTHOME_REAL"

// realHome is the developer's own home, read once at Run before HOME moves, so a test that empties its environment
// still has it.
var realHome string

// Run calls run with HOME and USERPROFILE at a new temporary directory, its .kiro made, and KIRO_HOME unset so the
// kiro home resolves below that HOME (an inherited KIRO_HOME names the real one, and a set one would override the HOME a
// test chooses), then removes the directory; for a TestMain that wraps m.Run in more setup of its own.
func Run(run func() int) int {
	home, err := os.MkdirTemp("", "marotte-test-home-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "testhome: temp home:", err)
		return 1
	}
	defer func() { _ = os.RemoveAll(home) }()
	if err := os.Mkdir(filepath.Join(home, ".kiro"), 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "testhome: temp KIRO_HOME:", err)
		return 1
	}
	realHome = os.Getenv(realHomeEnv)
	if realHome == "" {
		if own, err := os.UserHomeDir(); err == nil {
			realHome = own
			_ = os.Setenv(realHomeEnv, own)
		}
	}
	for _, key := range []string{"HOME", "USERPROFILE"} {
		if err := os.Setenv(key, home); err != nil {
			fmt.Fprintln(os.Stderr, "testhome:", key, err)
			return 1
		}
	}
	if err := os.Unsetenv("KIRO_HOME"); err != nil {
		fmt.Fprintln(os.Stderr, "testhome: KIRO_HOME:", err)
		return 1
	}
	return run()
}

// Set points HOME, USERPROFILE and KIRO_HOME (home's .kiro) at home for t. A path inside the developer's own home that
// is not under the temporary directory fails t, made yet or not, links resolved; an empty or relative one is allowed,
// since a home must be absolute for marotte to write below it.
func Set(t testing.TB, home string) {
	t.Helper()
	refuseReal(t, home)
	for key, value := range vars(home) {
		t.Setenv(key, value)
	}
}

// SetVar sets one of HOME, USERPROFILE or KIRO_HOME alone for t, for a test of how a home resolves from them, with
// Set's refusal.
func SetVar(t testing.TB, key, value string) {
	t.Helper()
	refuseReal(t, value)
	t.Setenv(key, value)
}

func vars(home string) map[string]string {
	kiro := ""
	if home != "" {
		kiro = filepath.Join(home, ".kiro")
	}
	return map[string]string{"HOME": home, "USERPROFILE": home, "KIRO_HOME": kiro}
}

func refuseReal(t testing.TB, dir string) {
	t.Helper()
	if !filepath.IsAbs(dir) {
		return
	}
	resolved := resolve(dir)
	if Under(resolved, resolve(os.TempDir())) {
		return
	}
	if realHome == "" {
		if _, err := os.Stat(dir); err == nil {
			t.Fatalf("testhome: %q is a real directory and the developer's home is unknown", dir)
		}
		return
	}
	if Under(resolved, resolve(realHome)) {
		t.Fatalf("testhome: %q is in the developer's home %q", dir, realHome)
	}
}

// resolve is dir with the links in its longest existing prefix resolved, so a link under the temporary directory that
// points into the home is judged by where it points.
func resolve(dir string) string {
	dir = filepath.Clean(dir)
	rest := ""
	for {
		if target, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(target, rest)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return filepath.Join(dir, rest)
		}
		rest = filepath.Join(filepath.Base(dir), rest)
		dir = parent
	}
}

// Under reports whether dir is root or below it, both made absolute and cleaned.
func Under(dir, root string) bool {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(dir))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
