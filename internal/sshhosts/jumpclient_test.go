package sshhosts

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// jumpForced are the settings every hop of a marotte connection must evaluate to, whatever the user's config asks.
var jumpForced = map[string]string{
	"stricthostkeychecking": "true", "updatehostkeys": "false", "checkhostip": "no", "controlmaster": "false",
	"controlpersist": "no", "identityagent": "none", "addkeystoagent": "false", "forwardagent": "no", "batchmode": "yes",
	"verifyhostkeydns": "false",
}

// hostileGateway is a hand-written gateway asking for first-contact trust, key updates, multiplexing and an
// agent; its ProxyCommand fails at once, so no connection leaves the test.
const hostileGateway = "Host gw\n  HostName gw.test\n  ProxyCommand false\n  StrictHostKeyChecking accept-new\n" +
	"  UpdateHostKeys yes\n  CheckHostIP yes\n" +
	"  ControlMaster auto\n  ControlPath /tmp/marotte-cm-%C\n  ControlPersist yes\n  IdentityAgent /tmp/agent.sock\n" +
	"  AddKeysToAgent yes\n  ForwardAgent yes\n" +
	"Host web\n  HostName web.test\n  ProxyJump gw\n  StrictHostKeyChecking accept-new\n  ControlMaster auto\n"

// realSSH runs the real ssh with args under HOME home, bounded at 30 s.
func realSSH(t *testing.T, home string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "ssh", args...)
	cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin", "LC_ALL=C"}
	cmd.WaitDelay = 30 * time.Second
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// dumpOf is the real ssh -G answer for host under the config path conf and the SSH directory dir, as keyword to
// value.
func dumpOf(t *testing.T, dir, conf, host string) map[string]string {
	t.Helper()
	out, err := realSSH(t, filepath.Dir(dir), "-F", conf, "-G", "--", host)
	if err != nil {
		t.Fatalf("ssh -G %s: %v\n%s", host, err, out)
	}
	got := map[string]string{}
	for line := range strings.SplitSeq(out, "\n") {
		if k, v, ok := strings.Cut(line, " "); ok {
			got[k] = v
		}
	}
	return got
}

// TestRunConfForcesOptionsOnEveryHopBoundary runs a capture of a host behind a hostile hand-written gateway. The
// config the capture passes with -F is evaluated by the real ssh: the gateway, which a ProxyJump child evaluates
// from that same -F, prints strict checking, no key updates, no multiplexing and no agent; the real capture argv
// starts the jump child with that same -F.
func TestRunConfForcesOptionsOnEveryHopBoundary(t *testing.T) {
	t.Parallel()
	s, dir, fake := newKeyService(t, Config{})
	writeFile(t, filepath.Join(dir, "config"), hostileGateway, 0o600)
	ran := false
	scriptSSH(fake, resolvedAs("web.test", "22", "proxyjump gw"), func(args []string) (Output, error) {
		ran = true
		conf := args[slices.Index(args, "-F")+1]
		for _, host := range []string{"gw", "web"} {
			got := dumpOf(t, dir, conf, host)
			for key, want := range jumpForced {
				if got[key] != want {
					t.Errorf("%s: ssh -G %s = %q, want %q", host, key, got[key], want)
				}
			}
			if cp, ok := got["controlpath"]; ok {
				t.Errorf("%s: ssh -G controlpath = %q, want none", host, cp)
			}
		}
		out, _ := realSSH(t, filepath.Dir(dir), append([]string{"-v"}, args...)...)
		if want := "exec ssh -F " + conf + " "; !strings.Contains(out, want) {
			t.Errorf("jump child: no %q in\n%s", want, out)
		}
		return Output{Exit: 255}, nil
	})
	if _, err := s.scan(t.Context(), "web"); err != nil {
		t.Fatalf("scan: %v", err)
	}
	if !ran {
		t.Error("no capture ran")
	}
}

// TestCaptureArgvScopesFirstContact checks that first-contact trust is a command-line option, which reaches only
// the destination, writing only the capture's throwaway file, while the -F config names strict checking first and
// still resolves the managed alias and its jump as the user's config does (real ssh -G).
func TestCaptureArgvScopesFirstContact(t *testing.T) {
	t.Parallel()
	s, dir, fake := newJumpService(t)
	var conf string
	var web1 map[string]string
	scriptSSH(fake, resolvedAs("10.0.0.5", "22", "proxyjump borgcube"), func(args []string) (Output, error) {
		path := args[slices.Index(args, "-F")+1]
		b, err := os.ReadFile(path)
		if err != nil {
			t.Errorf("read the -F config: %v", err)
		}
		conf = string(b)
		web1 = dumpOf(t, dir, path, "web1")
		return Output{Exit: 255}, nil
	})
	if _, err := s.scan(t.Context(), "web1"); err != nil {
		t.Fatalf("scan: %v", err)
	}
	calls := loginCalls(fake)
	if len(calls) != 1 {
		t.Fatalf("captures = %q, want one", calls)
	}
	if v, _ := optionValue(calls[0], "StrictHostKeyChecking"); v != "accept-new" {
		t.Errorf("command-line StrictHostKeyChecking = %q, want accept-new", v)
	}
	if kh := knownHostsArg(calls[0]); !strings.HasPrefix(filepath.Base(filepath.Dir(kh)), "marotte-ssh-scan-") {
		t.Errorf("UserKnownHostsFile = %q, want the capture's throwaway file", kh)
	}
	first, _, _ := strings.Cut(conf, "\n")
	if first != "StrictHostKeyChecking yes" {
		t.Errorf("-F config starts %q, want StrictHostKeyChecking yes", first)
	}
	if strings.Contains(conf, "accept-new") {
		t.Errorf("-F config holds accept-new:\n%s", conf)
	}
	for key, want := range map[string]string{"hostname": "10.0.0.5", "user": "deploy", "proxyjump": "borgcube"} {
		if web1[key] != want {
			t.Errorf("ssh -G web1 %s = %q, want %q", key, web1[key], want)
		}
	}
}
