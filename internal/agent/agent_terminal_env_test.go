package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport"
)

// Both forms carry KIRO_NO_AUTO_UPDATE=1 from kirorelease.SpawnEnv under an `env -i` parent, over a parent opt-out and over the agent's
// own vars.
func TestAgentCommand_RunsWithKiroCLISelfUpdateOff(t *testing.T) {
	parents := map[string]struct {
		parent string
		vars   []termEnvVar
	}{
		"an env -i parent":              {},
		"a parent that opts back in":    {parent: "0"},
		"agent vars that opt back in":   {vars: []termEnvVar{{Name: "KIRO_NO_AUTO_UPDATE", Value: "0"}}},
		"agent vars beside the opt-out": {parent: "0", vars: []termEnvVar{{Name: "KIRO_SESSION_ID", Value: "s"}}},
	}
	for name, tc := range parents {
		for form, args := range map[string]*[]string{"shell": nil, "argv": {}} {
			t.Run(name+", "+form, func(t *testing.T) {
				testsupport.EmptyEnv(t)
				if tc.parent != "" {
					t.Setenv("KIRO_NO_AUTO_UPDATE", tc.parent)
				}
				cli, seen := testsupport.EnvRecorder(t, "KIRO_NO_AUTO_UPDATE")
				line := cli
				if args == nil {
					line = "'" + cli + "'"
				}
				if out, err := agentCommand(t.Context(), "", 0, line, args, "", tc.vars, nil).CombinedOutput(); err != nil {
					t.Fatalf("agent command: %v: %s", err, out)
				}
				if got := seen(); got != "1" {
					t.Errorf("kiro-cli saw KIRO_NO_AUTO_UPDATE %q, want 1", got)
				}
			})
		}
	}
}

// Both cwd sources, with and without agent vars, under a parent PWD that names another directory.
func TestTermCreate_CommandSeesItsCwdAsPWD(t *testing.T) {
	for _, withVars := range []bool{false, true} {
		for _, cwd := range []string{"", "sub"} {
			t.Run(fmt.Sprintf("vars=%v cwd=%q", withVars, cwd), func(t *testing.T) {
				t.Setenv("PWD", "/marotte-own-pwd")
				work := t.TempDir()
				if err := os.Mkdir(filepath.Join(work, "sub"), 0o750); err != nil {
					t.Fatal(err)
				}
				h := hubWithBridge(t, work, newRecordingTermBridge())
				id := int64(1)
				params := map[string]any{"command": "printenv", "args": []string{"PWD"}}
				if cwd != "" {
					params["cwd"] = filepath.Join(work, cwd)
				}
				if withVars {
					params["env"] = []map[string]string{{"name": "KIRO_SESSION_ID", "value": "s"}}
				}
				msg := &marotte.RPCResponse{ID: &id, Method: methodTermCreate, Params: mustJSON(t, params)}
				got := strings.TrimSuffix(waitForTermExit(t, h, msg), "\n")
				dir := singleTerm(t, h).cmd.Dir
				if want := filepath.Join(work, cwd); dir != want {
					t.Fatalf("command ran in %q, want %q", dir, want)
				}
				if got != dir {
					t.Errorf("command saw PWD %q, want its cwd %q", got, dir)
				}
			})
		}
	}
}

// An agent terminal's ssh resolves the uid's home through the same nss_wrapper mapping as the server.
func TestTermEnv_KeepsTheIdentityMapping(t *testing.T) {
	testsupport.EmptyEnv(t)
	want := map[string]string{
		"LD_PRELOAD":         "/opt/marotte/libnss_wrapper.so",
		"NSS_WRAPPER_PASSWD": "/data/home/.cache/marotte/nss/passwd",
		"NSS_WRAPPER_GROUP":  "/data/home/.cache/marotte/nss/group",
	}
	for k, v := range want {
		t.Setenv(k, v)
	}
	env := termEnv([]termEnvVar{{Name: "KIRO_SESSION_ID", Value: "s"}}, nil)
	for k, v := range want {
		if !slices.Contains(env, k+"="+v) {
			t.Errorf("termEnv lacks %s=%s: %q", k, v, env)
		}
	}
}

// rg reads flags from the file RIPGREP_CONFIG_PATH names, so a server environment that sets it must not reach a
// read the shell guard judged by its argv.
func TestTermEnv_DropsTheRipgrepConfig(t *testing.T) {
	testsupport.EmptyEnv(t)
	t.Setenv("RIPGREP_CONFIG_PATH", "/tmp/rgrc")
	t.Setenv("MAROTTE_A", "1")
	env := termEnv([]termEnvVar{{Name: "KIRO_SESSION_ID", Value: "s"}}, nil)
	if got := lastValueFor(env, "RIPGREP_CONFIG_PATH"); got != "" || !slices.Contains(env, "MAROTTE_A=1") {
		t.Errorf("termEnv = %q, want MAROTTE_A kept and no RIPGREP_CONFIG_PATH", env)
	}
}

// An agent command starts without the credential-shaped names the engine spawn drops, and keeps the rest of the
// environment, KAS's own vars and the locale pin last.
func TestTermEnv_ScreensCredentialShapedNames(t *testing.T) {
	testsupport.EmptyEnv(t)
	screened := []string{"GITHUB_TOKEN", "X_SECRET", "KIRO_API_KEY", "AWS_SECRET_ACCESS_KEY"}
	for _, name := range screened {
		t.Setenv(name, "leak")
	}
	t.Setenv("MAROTTE_A", "1")
	env := termEnv([]termEnvVar{{Name: "KIRO_SESSION_ID", Value: "s"}}, nil)
	for _, name := range screened {
		if slices.Contains(env, name+"=leak") {
			t.Errorf("termEnv carries %s: %q", name, env)
		}
	}
	if !slices.Contains(env, "MAROTTE_A=1") || !slices.Contains(env, "KIRO_SESSION_ID=s") {
		t.Errorf("termEnv = %q, want MAROTTE_A and the requested KIRO_SESSION_ID kept", env)
	}
	if env[len(env)-1] != termLocaleEnv()[0] {
		t.Errorf("termEnv ends with %q, want the locale pin %q last", env[len(env)-1], termLocaleEnv()[0])
	}
}

// The operator's allowlist reaches agent commands as it reaches the engine.
func TestTermEnv_AllowlistPassesANameThrough(t *testing.T) {
	testsupport.EmptyEnv(t)
	t.Setenv("GITHUB_TOKEN", "needed")
	env := termEnv(nil, func(name string) bool { return name == "GITHUB_TOKEN" })
	if !slices.Contains(env, "GITHUB_TOKEN=needed") {
		t.Errorf("termEnv with GITHUB_TOKEN allowed = %q, want it kept", env)
	}
}

// A shell the agent starts cannot print a screened credential, in either command form.
func TestAgentCommand_ShellSeesNoScreenedCredential(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "ghp_leak")
	for form, args := range map[string]*[]string{"shell": nil, "argv": {"GITHUB_TOKEN"}} {
		t.Run(form, func(t *testing.T) {
			line := "printenv GITHUB_TOKEN"
			if args != nil {
				line = "printenv"
			}
			out, _ := agentCommand(t.Context(), "", 0, line, args, "", nil, nil).CombinedOutput()
			if strings.Contains(string(out), "ghp_leak") {
				t.Errorf("the agent's command printed the screened GITHUB_TOKEN: %q", out)
			}
		})
	}
}
