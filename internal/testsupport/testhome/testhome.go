// Package testhome gives every test process one temporary home: HOME, USERPROFILE and KIRO_HOME point at it
// before any test runs, so no test writes or removes a file under the developer's real home, and the one read below it
// is the installed kiro-cli's runtime, through KiroEnv.
package testhome

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/go/kirocli"
)

// Main runs m under Run. Call it from TestMain in every package that reaches a home path.
func Main(m *testing.M) int {
	return Run(m.Run)
}

// realHomeEnv carries the developer's own home into any child test process, for Set's refusal.
const realHomeEnv = "MAROTTE_TESTHOME_REAL"

// tempRoot is where a temporary home may live; a test of the refusal points it elsewhere.
var tempRoot = os.TempDir

// homeKey is the variable a home resolves from first; homeKeys are every one it can resolve from.
const (
	homeKey    = "HOME"
	profileKey = "USERPROFILE"
	kiroKey    = "KIRO_HOME"
)

var homeKeys = []string{homeKey, profileKey, kiroKey}

// CheckEnv fails t when a child process's env names no HOME, or names a home, or a home's .kiro, inside the
// developer's own, as Set would refuse it: for a test that hands a spawned process an environment of its own.
func CheckEnv(t testing.TB, env []string) {
	t.Helper()
	if err := EnvRefusal(env); err != nil {
		t.Fatalf("testhome: %v", err)
	}
}

// EnvRefusal is CheckEnv's verdict as an error, for a check that runs off the test's goroutine. A child env with no
// HOME resolves the home its own defaults pick, which nothing here can vouch for.
func EnvRefusal(env []string) error {
	named := false
	for _, kv := range env {
		key, value, ok := strings.Cut(kv, "=")
		if !ok || !slices.Contains(homeKeys, key) {
			continue
		}
		named = named || key == homeKey
		if err := varRefusal(key, value); err != nil {
			return err
		}
	}
	if !named {
		return errors.New("the child env names no HOME")
	}
	return nil
}

// realHome is the developer's own home, read once at Run before HOME moves, so a test that empties its environment
// still has it.
var realHome string

// KiroEnv is the environment the developer's kiro-cli resolves its data and runtime directories from: the process's
// XDG_DATA_HOME and KIRO_RUNTIME_DIR, with the home Run recorded in place of the temporary one. Home is "" when the
// developer's home is unknown, so the data-dir arm resolves nothing. Its paths are for reading only.
func KiroEnv() kirocli.Env {
	e := kirocli.EnvFromOS()
	e.Home = realHome
	return e
}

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
	for _, key := range []string{homeKey, profileKey} {
		if err := os.Setenv(key, home); err != nil {
			fmt.Fprintln(os.Stderr, "testhome:", key, err)
			return 1
		}
	}
	if err := os.Unsetenv(kiroKey); err != nil {
		fmt.Fprintln(os.Stderr, "testhome: KIRO_HOME:", err)
		return 1
	}
	return run()
}

// Set points HOME, USERPROFILE and KIRO_HOME (home's .kiro) at home for t. A path inside the developer's own home that
// is not under the temporary directory fails t, made yet or not, links resolved, and so does a home whose .kiro is
// one; an empty or relative one is allowed, since a home must be absolute for marotte to write below it.
func Set(t testing.TB, home string) {
	t.Helper()
	refuseVar(t, homeKey, home)
	for key, value := range vars(home) {
		t.Setenv(key, value)
	}
}

// SetVar sets one of HOME, USERPROFILE or KIRO_HOME alone for t, for a test of how a home resolves from them, with
// Set's refusal.
func SetVar(t testing.TB, key, value string) {
	t.Helper()
	refuseVar(t, key, value)
	t.Setenv(key, value)
}

// refuseVar fails t when varRefusal refuses value for key.
func refuseVar(t testing.TB, key, value string) {
	t.Helper()
	if err := varRefusal(key, value); err != nil {
		t.Fatalf("testhome: %v", err)
	}
}

// varRefusal refuses value for key: the directory itself and, for a home, the .kiro marotte derives below it.
func varRefusal(key, value string) error {
	if err := realRefusal(value); err != nil || key == kiroKey || value == "" {
		return err
	}
	return realRefusal(filepath.Join(value, ".kiro"))
}

func vars(home string) map[string]string {
	kiro := ""
	if home != "" {
		kiro = filepath.Join(home, ".kiro")
	}
	return map[string]string{homeKey: home, profileKey: home, kiroKey: kiro}
}

func realRefusal(dir string) error {
	if !filepath.IsAbs(dir) {
		return nil
	}
	resolved := resolve(dir)
	if Under(resolved, resolve(tempRoot())) {
		return nil
	}
	if realHome == "" {
		if _, err := os.Stat(dir); err == nil {
			return fmt.Errorf("%q is a real directory and the developer's home is unknown", dir)
		}
		return nil
	}
	if Under(resolved, resolve(realHome)) {
		return fmt.Errorf("%q is in the developer's home %q", dir, realHome)
	}
	return nil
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
