package composition

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/filebrowse"
)

// marker is the operator value each case plants; no rejection may echo it.
const marker = "s3cr3t"

func assertValueFree(t *testing.T, what, out string, wants ...string) {
	t.Helper()
	assertNone(t, what, out, marker)
	for _, w := range wants {
		if !strings.Contains(out, w) {
			t.Errorf("%s = %q, want it to hold %q", what, out, w)
		}
	}
}

// assertNone fails when out holds any of forbidden, each a fragment of the rejected value.
func assertNone(t *testing.T, what, out string, forbidden ...string) {
	t.Helper()
	for _, f := range forbidden {
		if strings.Contains(out, f) {
			t.Errorf("%s = %q, must not echo %q from the rejected value", what, out, f)
		}
	}
}

func TestBrowseRoots_ReportsRejectedEntriesByPosition(t *testing.T) {
	logs := captureDefaultLogger(t)
	roots := browseRoots("/work", "/config", "/srv/a:rel-"+marker+"::/"+"/../"+":/srv/b")
	if len(roots) != 5 {
		t.Errorf("browseRoots() = %v, want the three mounts and two grants", roots)
	}
	assertValueFree(t, "logs", logs.String(), "MAROTTE_BROWSE_ROOTS", `"rejected":"2 (not absolute), 4 (root grant defeats the allow-list)"`)
}

func TestAbsDir_DoesNotLogTheValue(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Getwd(); err == nil {
		t.Skip("this platform still resolves a removed working directory")
	}
	logs := captureDefaultLogger(t)
	absDir("KIRO_WORK_DIR", "rel-"+marker)
	assertValueFree(t, "logs", logs.String(), "KIRO_WORK_DIR")
}

func TestBundledToolsFiles_DoesNotLogAnExplicitPath(t *testing.T) {
	logs := captureDefaultLogger(t)
	if got := bundledToolsFiles(filepath.Join(t.TempDir(), marker+".json")); got != nil {
		t.Errorf("bundledToolsFiles() = %v, want nil", got)
	}
	assertValueFree(t, "logs", logs.String(), "MAROTTE_BUNDLED_TOOLS", "no such file or directory")
}

func TestListenAddrFromEnv_RefusalOmitsTheValue(t *testing.T) {
	for _, tc := range []struct {
		name, env, want string
		forbid          []string
	}{
		{"no port", marker, "the listen address is not a host and a port", nil},
		{"a port that is not a number", "localhost:" + marker, "port", []string{"localhost"}},
		{"a port with more than five digits", ":000080", "the port is not a number from 1 to 65535", []string{"000080", "80"}},
		{"a host that makes no URL", "a " + marker + ":9847", "URL", []string{"9847"}},
		{"a host that is not loopback", marker + ".example:9847", "loopback", []string{".example", "9847"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(listenAddrVar, tc.env)
			_, _, err := listenAddrFromEnv()
			if err == nil {
				t.Fatalf("listenAddrFromEnv() with LISTEN_ADDR=%q error = nil, want a refusal", tc.env)
			}
			assertValueFree(t, "error", err.Error(), "LISTEN_ADDR", tc.want)
			assertNone(t, "error", err.Error(), tc.forbid...)
		})
	}
}

func TestDirProblem_OmitsTheValue(t *testing.T) {
	for _, dir := range []string{"rel-" + marker, "/srv/" + marker + "\x7f"} {
		err := dirProblem("KIRO_CONFIG_DIR", dir)
		if err == nil {
			t.Fatalf("dirProblem(%q) = nil, want a refusal", dir)
		}
		assertValueFree(t, "error", err.Error(), "KIRO_CONFIG_DIR")
	}
}

func TestRunPaths_IgnoredKiroHomeIsNotLogged(t *testing.T) {
	base := t.TempDir()
	env := map[string]string{
		"KIRO_CONFIG_DIR": filepath.Join(base, "config"), "HOME": filepath.Join(base, "home"),
		"KIRO_HOME": "rel-" + marker, "PATH": "/usr/bin",
	}
	var out, errOut bytes.Buffer
	if rc := runPaths(&out, &errOut, func(k string) (string, bool) { v, ok := env[k]; return v, ok }); rc != 0 {
		t.Fatalf("runPaths = %d; stderr: %s", rc, errOut.String())
	}
	assertValueFree(t, "stderr", errOut.String(), "KIRO_HOME", "relative")
}

func TestValidateConfig_RefusalsOmitTheValues(t *testing.T) {
	base := t.TempDir()
	config := filepath.Join(base, "config-"+marker)
	if err := os.Mkdir(config, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		cfg   Config
		wants []string
	}{
		{
			"a missing workspace",
			Config{ConfigDir: config, WorkDir: filepath.Join(base, "work-"+marker)},
			[]string{"KIRO_WORK_DIR", "no such file or directory"},
		},
		{
			"a missing config folder",
			Config{ConfigDir: filepath.Join(base, "gone-"+marker), WorkDir: base},
			[]string{"KIRO_CONFIG_DIR", "no such file or directory"},
		},
		{
			"a workspace that holds the config folder",
			Config{ConfigDir: config, WorkDir: base},
			[]string{"KIRO_WORK_DIR is or contains KIRO_CONFIG_DIR"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateConfig(t.Context(), &tc.cfg)
			if err == nil {
				t.Fatal("validateConfig() = nil, want a refusal")
			}
			assertValueFree(t, "error", err.Error(), tc.wants...)
		})
	}
}

func TestBrowseRoots_UnopenableEntryIsNamedByItsPosition(t *testing.T) {
	logs := captureDefaultLogger(t)
	roots := browseRoots(t.TempDir(), t.TempDir(), ":rel:/missing-"+marker)
	if _, err := filebrowse.New(filebrowse.Sensitive{}, roots); err != nil {
		t.Fatalf("filebrowse.New() error = %v, want the standard mounts opened", err)
	}
	assertValueFree(t, "logs", logs.String(), "MAROTTE_BROWSE_ROOTS entry 3: lstat: no such file or directory")
}

func TestAdditionalDirRoots_LabelsEachByItsStoredPosition(t *testing.T) {
	roots := additionalDirRoots([]string{"/srv/" + marker, "/srv/b"}, []int{2, 4}, nil)
	want := []filebrowse.Root{
		{Dir: "/srv/" + marker, Label: "additional_directories entry 2"},
		{Dir: "/srv/b", Label: "additional_directories entry 4"},
	}
	if len(roots) != len(want) || roots[0] != want[0] || roots[1] != want[1] {
		t.Errorf("additionalDirRoots() = %v, want %v", roots, want)
	}
	if got := additionalDirRoots([]string{"/srv/b"}, []int{1}, os.ErrPermission); got != nil {
		t.Errorf("additionalDirRoots() with a read error = %v, want nil", got)
	}
}

func TestRunPaths_KiroHomeAboveHomeIsNotLogged(t *testing.T) {
	base := t.TempDir()
	kiroHome := filepath.Join(base, "sk-"+marker)
	env := map[string]string{
		"KIRO_CONFIG_DIR": filepath.Join(base, "config"), "HOME": filepath.Join(kiroHome, "home"),
		"KIRO_HOME": kiroHome, "PATH": "/usr/bin",
	}
	var out, errOut bytes.Buffer
	if rc := runPaths(&out, &errOut, func(k string) (string, bool) { v, ok := env[k]; return v, ok }); rc != 0 {
		t.Fatalf("runPaths = %d; stderr: %s", rc, errOut.String())
	}
	assertValueFree(t, "stderr", errOut.String(), "KIRO_HOME", "HOME/.kiro")
	if !strings.Contains(out.String(), "export KIRO_HOME=") {
		t.Errorf("stdout = %q, want the resolved KIRO_HOME assignment", out.String())
	}
}

func TestStartKiroCLI_RejectedPinsAreNamedByVariable(t *testing.T) {
	const goodDigest = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	for _, tc := range []struct {
		name string
		cfg  Config
		want string
	}{
		{"version", Config{KiroCLIVersion: "bad/" + marker, KiroCLISHA256: goodDigest, KiroCLISHA256ARM64: goodDigest}, "KIRO_CLI_VERSION"},
		{"digest", Config{KiroCLIVersion: "1.2.3", KiroCLISHA256: "zz" + marker, KiroCLISHA256ARM64: "zz" + marker}, "KIRO_CLI_SHA256"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureDefaultLogger(t)
			cfg := tc.cfg
			cfg.Tools = toolsRoot{dir: t.TempDir()}
			rt := startKiroCLI(t.Context(), &cfg)
			t.Cleanup(rt.stop)
			if ready, _ := rt.ready(); ready {
				t.Fatal("startKiroCLI over rejected pins is ready")
			}
			assertValueFree(t, "logs", logs.String(), tc.want)
		})
	}
}
