package sshhosts

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const checkHost = "192.168.1.77"

// optionValue is the value of the first "-o Name=value" in args, and whether one is there.
func optionValue(args []string, name string) (string, bool) {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "-o" {
			if v, ok := strings.CutPrefix(args[i+1], name+"="); ok {
				return v, true
			}
		}
	}
	return "", false
}

// loginCalls are the fake's ssh calls other than ssh -G.
func loginCalls(fake *fakeRunner) [][]string {
	return slices.DeleteFunc(fake.callsOf(binSSH), func(c []string) bool { return slices.Contains(c, "-G") })
}

// TestCheckRequiresPersonalPin checks that Check logs in only when ~/.ssh/known_hosts holds a non-revoked pin for
// the host: a pin only the system database holds, no pin at all, or a personal pin the system database revokes
// answers not_pinned with no login.
func TestCheckRequiresPersonalPin(t *testing.T) {
	t.Parallel()
	k := newHostKey(t, "ed25519")
	cases := []struct {
		name, personal, global string
	}{
		{name: "system pin only", global: checkHost + " " + k.line + "\n"},
		{name: "no pin"},
		{name: "personal pin revoked by the system", personal: checkHost + " " + k.line + "\n", global: "@revoked * " + k.line + "\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sys := t.TempDir()
			s, dir, fake := newKeyService(t, Config{}, sys)
			writeFile(t, filepath.Join(dir, "config"), handConfig, 0o600)
			global := filepath.Join(sys, "ssh_known_hosts")
			writeFile(t, global, tc.global, 0o644)
			if tc.personal != "" {
				writeFile(t, knownHostsPath(dir), tc.personal, 0o600)
			}
			scriptSSH(fake, resolvedAs(checkHost, "22", "globalknownhostsfile "+global), nil)
			if _, err := s.check(t.Context(), "borgcube"); !errors.Is(err, errNotPinned) {
				t.Errorf("check = %v, want %v", err, errNotPinned)
			}
			if calls := loginCalls(fake); len(calls) != 0 {
				t.Errorf("logins = %q, want none", calls)
			}
		})
	}
}

// TestCheckAcceptsHashedPin checks that a hashed personal line counts as the host's pin.
func TestCheckAcceptsHashedPin(t *testing.T) {
	t.Parallel()
	s, dir, fake := newScanService(t)
	k := newHostKey(t, "ed25519")
	writeFile(t, knownHostsPath(dir), checkHost+" "+k.line+"\n", 0o600)
	keygen(t, "-H", "-f", knownHostsPath(dir))
	if err := os.Remove(knownHostsPath(dir) + ".old"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(readFile(t, knownHostsPath(dir)), checkHost) {
		t.Fatal("known_hosts is not hashed")
	}
	scriptSSH(fake, resolvedAs(checkHost, "22"), func([]string) (Output, error) { return Output{}, nil })
	got, err := s.check(t.Context(), "borgcube")
	if err != nil || got.Code != CheckOK {
		t.Errorf("check = %v, %v, want ok", got, err)
	}
}

// TestCheckForcesFreshConnection checks the login's options: a new connection that neither reuses nor leaves a
// multiplexed one, no agent, no known_hosts rewrite, the personal file the only source of positive trust, and every
// revocation ssh reads kept in the global list's place. known_hosts stays byte for byte.
func TestCheckForcesFreshConnection(t *testing.T) {
	t.Parallel()
	sys := t.TempDir()
	s, dir, fake := newKeyService(t, Config{}, sys)
	writeFile(t, filepath.Join(dir, "config"), handConfig, 0o600)
	k, sysPin, revoked := newHostKey(t, "ed25519"), newHostKey(t, "ecdsa"), newHostKey(t, "ed25519")
	personal := checkHost + " " + k.line + "\n"
	writeFile(t, knownHostsPath(dir), personal, 0o600)
	global := filepath.Join(sys, "ssh_known_hosts")
	writeFile(t, global, checkHost+" "+sysPin.line+"\n@revoked "+checkHost+" "+revoked.line+"\n", 0o644)
	var copied string
	scriptSSH(fake, resolvedAs(checkHost, "22", "globalknownhostsfile "+global), func(args []string) (Output, error) {
		if path, ok := optionValue(args, "GlobalKnownHostsFile"); ok {
			b, err := os.ReadFile(path)
			if err != nil {
				t.Errorf("read the global copy: %v", err)
			}
			copied = string(b)
		}
		return Output{}, nil
	})
	if _, err := s.check(t.Context(), "borgcube"); err != nil {
		t.Fatalf("check: %v", err)
	}
	calls := loginCalls(fake)
	if len(calls) != 1 {
		t.Fatalf("logins = %q, want one", calls)
	}
	for name, want := range map[string]string{
		"BatchMode": "yes", "StrictHostKeyChecking": "yes", "UserKnownHostsFile": knownHostsPath(dir),
		"ControlMaster": "no", "ControlPath": "none", "UpdateHostKeys": "no", "CheckHostIP": "no",
		"IdentityAgent": "none", "AddKeysToAgent": "no",
	} {
		if got, _ := optionValue(calls[0], name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if want := "@revoked * " + revoked.line + "\n"; copied != want {
		t.Errorf("global copy = %q, want only the revocation %q", copied, want)
	}
	if got := readFile(t, knownHostsPath(dir)); got != personal {
		t.Errorf("known_hosts = %q, want it unchanged", got)
	}
}

// TestFreshClientOptionsWinBoundary checks with the real ssh -G that the options Check and the capture pass override
// a config asking for a control master, key updates, host IP checks and an agent. ssh -G prints no controlpath line
// for ControlPath none.
func TestFreshClientOptionsWinBoundary(t *testing.T) {
	t.Parallel()
	conf := filepath.Join(t.TempDir(), "config")
	writeFile(t, conf, "Host *\n  ControlMaster auto\n  ControlPath /tmp/marotte-cm-%C\n  ControlPersist yes\n"+
		"  UpdateHostKeys yes\n  CheckHostIP yes\n  IdentityAgent /tmp/agent.sock\n  AddKeysToAgent yes\n", 0o600)
	args := append([]string{"-F", conf}, freshClient...)
	cmd := exec.CommandContext(t.Context(), "ssh", append(args, "-G", "--", "borgcube")...)
	cmd.Env = []string{"HOME=" + t.TempDir(), "PATH=/usr/bin:/bin", "LC_ALL=C"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("ssh -G: %v\n%s", err, out)
	}
	got := map[string]string{}
	for line := range strings.SplitSeq(string(out), "\n") {
		if k, v, ok := strings.Cut(line, " "); ok {
			got[k] = v
		}
	}
	for key, want := range map[string]string{
		"controlmaster": "false", "controlpath": "", "updatehostkeys": "false", "checkhostip": "no",
		"identityagent": "none", "addkeystoagent": "false",
	} {
		if got[key] != want {
			t.Errorf("ssh -G %s = %q, want %q", key, got[key], want)
		}
	}
}
