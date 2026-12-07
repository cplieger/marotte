package sshhosts

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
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
			if _, err := s.check(t.Context(), "borgcube", checkHost); !errors.Is(err, errNotPinned) {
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
	got, err := s.check(t.Context(), "borgcube", checkHost)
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
	var dump map[string]string
	scriptSSH(fake, resolvedAs(checkHost, "22", "globalknownhostsfile "+global), func(args []string) (Output, error) {
		dump = dumpOf(t, dir, args[slices.Index(args, "-F")+1], "borgcube")
		if path, ok := optionValue(args, "GlobalKnownHostsFile"); ok {
			b, err := os.ReadFile(path)
			if err != nil {
				t.Errorf("read the global copy: %v", err)
			}
			copied = string(b)
		}
		return Output{}, nil
	})
	if _, err := s.check(t.Context(), "borgcube", checkHost); err != nil {
		t.Fatalf("check: %v", err)
	}
	calls := loginCalls(fake)
	if len(calls) != 1 {
		t.Fatalf("logins = %q, want one", calls)
	}
	if got, _ := optionValue(calls[0], "UserKnownHostsFile"); got != knownHostsPath(dir) {
		t.Errorf("UserKnownHostsFile = %q, want %q", got, knownHostsPath(dir))
	}
	if got, ok := optionValue(calls[0], "StrictHostKeyChecking"); ok {
		t.Errorf("command-line StrictHostKeyChecking = %q, want the -F config's", got)
	}
	for key, want := range jumpForced {
		if dump[key] != want {
			t.Errorf("ssh -G %s = %q, want %q", key, dump[key], want)
		}
	}
	if dump["hostname"] != checkHost {
		t.Errorf("ssh -G hostname = %q, want %q", dump["hostname"], checkHost)
	}
	if want := "@revoked * " + revoked.line + "\n"; copied != want {
		t.Errorf("global copy = %q, want only the revocation %q", copied, want)
	}
	if got := readFile(t, knownHostsPath(dir)); got != personal {
		t.Errorf("known_hosts = %q, want it unchanged", got)
	}
}

// TestFreshClientOptionsWinBoundary checks with the real ssh -G that the config a login reads overrides a user
// config asking for a control master, key updates, host IP checks and an agent. ssh -G prints no controlpath line
// for ControlPath none.
func TestFreshClientOptionsWinBoundary(t *testing.T) {
	t.Parallel()
	s, dir, _ := newKeyService(t, Config{})
	writeFile(t, filepath.Join(dir, "config"), "Host *\n  ControlMaster auto\n  ControlPath /tmp/marotte-cm-%C\n"+
		"  ControlPersist yes\n  UpdateHostKeys yes\n  CheckHostIP yes\n  IdentityAgent /tmp/agent.sock\n"+
		"  AddKeysToAgent yes\n  StrictHostKeyChecking no\n  BatchMode no\n", 0o600)
	conf, err := s.loginConfig()
	if err != nil {
		t.Fatalf("loginConfig: %v", err)
	}
	defer func() { _ = unix.Close(conf) }()
	got := dumpOf(t, dir, procFdPath(conf), "borgcube")
	for key, want := range jumpForced {
		if got[key] != want {
			t.Errorf("ssh -G %s = %q, want %q", key, got[key], want)
		}
	}
	if cp, ok := got["controlpath"]; ok {
		t.Errorf("ssh -G controlpath = %q, want none", cp)
	}
}

// TestLoginConfigRefusesOtherTrustSourcesBoundary runs the real ssh -G over a user config naming a
// KnownHostsCommand and VerifyHostKeyDNS yes: either would vouch for a host key known_hosts does not hold.
func TestLoginConfigRefusesOtherTrustSourcesBoundary(t *testing.T) {
	t.Parallel()
	s, dir, _ := newKeyService(t, Config{})
	writeFile(t, filepath.Join(dir, "config"), "Host *\n  KnownHostsCommand /bin/echo %H\n  VerifyHostKeyDNS yes\n", 0o600)
	conf, err := s.loginConfig()
	if err != nil {
		t.Fatalf("loginConfig: %v", err)
	}
	defer func() { _ = unix.Close(conf) }()
	got := dumpOf(t, dir, procFdPath(conf), "borgcube")
	if kc, ok := got["knownhostscommand"]; ok {
		t.Errorf("ssh -G knownhostscommand = %q, want none", kc)
	}
	if got["verifyhostkeydns"] != "false" {
		t.Errorf("ssh -G verifyhostkeydns = %q, want false", got["verifyhostkeydns"])
	}
}
