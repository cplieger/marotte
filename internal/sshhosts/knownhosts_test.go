package sshhosts

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const handConfig = "Host borgcube\n  HostName 192.168.1.77\n  User root\n"

// hostKeyFixture is a host public key made by the real ssh-keygen, with ssh-keygen -l's fingerprint as oracle.
type hostKeyFixture struct {
	line string // "type base64", the known_hosts form after the host field
	typ  string
	fp   string
}

func newHostKey(t *testing.T, typ string) hostKeyFixture {
	t.Helper()
	path := filepath.Join(t.TempDir(), "hostkey")
	keygen(t, "-q", "-t", typ, "-N", "", "-C", "", "-f", path)
	f := strings.Fields(readFile(t, path+".pub"))
	return hostKeyFixture{line: f[0] + " " + f[1], typ: f[0], fp: keygenFingerprint(t, path+".pub")}
}

func (k hostKeyFixture) hostKey() HostKey { return HostKey{Type: k.typ, Fingerprint: k.fp} }

// hashedLine is ssh-keygen -H's hashed known_hosts line for host and k.
func hashedLine(t *testing.T, host string, k hostKeyFixture) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "kh")
	writeFile(t, path, host+" "+k.line+"\n", 0o600)
	keygen(t, "-H", "-f", path)
	return strings.TrimSpace(readFile(t, path))
}

// newScanService is a key service whose config holds the hand-written host borgcube.
func newScanService(t *testing.T) (*Service, string, *fakeRunner) {
	t.Helper()
	s, dir, fake := newKeyService(t, Config{})
	writeFile(t, filepath.Join(dir, "config"), handConfig, 0o600)
	return s, dir, fake
}

// resolvedAs is ssh -G output for a host at hostname and port, with extra "keyword value" lines.
func resolvedAs(hostname, port string, extra ...string) string {
	return "user root\nhostname " + hostname + "\nport " + port + "\n" + strings.Join(extra, "\n") + "\n"
}

// scriptSSH answers ssh -G with resolved and passes every other ssh call to rest; a nil rest fails the test on
// any other call. Real ssh -G always prints userknownhostsfile, so a resolved without one lists the test Dir's
// known_hosts, the first allowed directory.
func scriptSSH(fake *fakeRunner, resolved string, rest func(args []string) (Output, error)) {
	if !strings.Contains("\n"+resolved, "\nuserknownhostsfile ") {
		resolved += "userknownhostsfile " + knownHostsPath(fake.allowed[0]) + "\n"
	}
	fake.script[binSSH] = func(args []string) (Output, error) {
		if slices.Contains(args, "-G") {
			return Output{Stdout: []byte(resolved)}, nil
		}
		if rest == nil {
			fake.t.Errorf("unexpected ssh call %q", args)
			return Output{Exit: 255}, nil
		}
		return rest(args)
	}
}

// scriptKeyscan answers ssh-keyscan as it prints for host: one "host type base64" line per key.
func scriptKeyscan(fake *fakeRunner, host string, keys ...hostKeyFixture) {
	fake.script[binKeyscan] = func([]string) (Output, error) {
		var out strings.Builder
		for _, k := range keys {
			out.WriteString(host + " " + k.line + "\n")
		}
		return Output{Stdout: []byte(out.String()), Stderr: []byte("# " + host + ":22 SSH-2.0-OpenSSH_9.6\n")}, nil
	}
}

func knownHostsPath(dir string) string { return filepath.Join(dir, "known_hosts") }

func TestScanNewTrustAppends(t *testing.T) {
	t.Parallel()
	s, dir, fake := newScanService(t)
	k, other := newHostKey(t, "ed25519"), newHostKey(t, "ed25519")
	// The last line has no newline, so the append must add one before its own line.
	existing := "other.host " + other.line + "\n" + hashedLine(t, "hashed.host", other)
	writeFile(t, knownHostsPath(dir), existing, 0o644)
	scriptSSH(fake, resolvedAs("192.168.1.77", "22"), nil)
	scriptKeyscan(fake, "192.168.1.77", k)

	scan, err := s.scan(t.Context(), "borgcube")
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if scan.State != ScanNew || scan.HostPattern != "192.168.1.77" || !slices.Equal(scan.Keys, []HostKey{k.hostKey()}) {
		t.Fatalf("scan = %+v, want new 192.168.1.77 with %s", scan, k.fp)
	}
	if got, want := fake.callsOf(binSSH)[0], []string{"-F", dir + "/config", "-G", "--", "borgcube"}; !slices.Equal(got, want) {
		t.Errorf("resolve argv = %q, want %q", got, want)
	}
	wantScan := []string{"-T", "5", "-p", "22", "-t", "ed25519,ecdsa,rsa", "--", "192.168.1.77"}
	if got := fake.callsOf(binKeyscan); len(got) != 1 || !slices.Equal(got[0], wantScan) {
		t.Errorf("keyscan argv = %q, want one %q", got, wantScan)
	}

	pinned, err := s.trust(t.Context(), "borgcube", checkHost, []string{k.fp})
	if err != nil {
		t.Fatalf("trust: %v", err)
	}
	if pinned.State != ScanPinned {
		t.Errorf("trust state = %q, want pinned", pinned.State)
	}
	if got, want := readFile(t, knownHostsPath(dir)), existing+"\n192.168.1.77 "+k.line+"\n"; got != want {
		t.Errorf("known_hosts =\n%s\nwant\n%s", got, want)
	}
	if m := mode(t, knownHostsPath(dir)); m != 0o644 {
		t.Errorf("known_hosts mode = %o, want its existing 644", m)
	}
	if out := keygen(t, "-F", "192.168.1.77", "-f", knownHostsPath(dir)); !strings.Contains(out, k.line) {
		t.Errorf("ssh-keygen -F does not find the pinned key:\n%s", out)
	}

	again, err := s.scan(t.Context(), "borgcube")
	if err != nil || again.State != ScanPinned {
		t.Errorf("second Scan = %+v, %v, want pinned", again, err)
	}
}

func TestTrustCreatesKnownHosts(t *testing.T) {
	t.Parallel()
	s, dir, fake := newScanService(t)
	k := newHostKey(t, "ed25519")
	scriptSSH(fake, resolvedAs("192.168.1.77", "2222"), nil)
	scriptKeyscan(fake, "[192.168.1.77]:2222", k)

	if _, err := s.trust(t.Context(), "borgcube", "[192.168.1.77]:2222", []string{k.fp}); err != nil {
		t.Fatalf("trust: %v", err)
	}
	if got, want := readFile(t, knownHostsPath(dir)), "[192.168.1.77]:2222 "+k.line+"\n"; got != want {
		t.Errorf("known_hosts = %q, want %q", got, want)
	}
	if m := mode(t, knownHostsPath(dir)); m != 0o600 {
		t.Errorf("new known_hosts mode = %o, want 600", m)
	}
}

func TestScanStates(t *testing.T) {
	t.Parallel()
	a, b := newHostKey(t, "ed25519"), newHostKey(t, "ed25519")
	e, e2 := newHostKey(t, "ecdsa"), newHostKey(t, "ecdsa")
	const h = "192.168.1.77"
	cases := []struct {
		name      string
		known     string
		presented []hostKeyFixture
		want      ScanState
	}{
		{"no file", "", []hostKeyFixture{a}, ScanNew},
		{"other host only", "other.host " + a.line + "\n", []hostKeyFixture{a}, ScanNew},
		{"other port only", "[" + h + "]:2222 " + a.line + "\n", []hostKeyFixture{a}, ScanNew},
		{"pinned", h + " " + a.line + "\n", []hostKeyFixture{a}, ScanPinned},
		{"pinned in a pattern list", "borgcube," + h + " " + a.line + "\n", []hostKeyFixture{a}, ScanPinned},
		{"pinned hashed", hashedLine(t, h, a) + "\n", []hostKeyFixture{a}, ScanPinned},
		{"pinned beside an older key of the type", h + " " + b.line + "\n" + h + " " + a.line + "\n", []hostKeyFixture{a}, ScanPinned},
		{"pinned with an unpinned other type", h + " " + a.line + "\n", []hostKeyFixture{a, e}, ScanPinned},
		{"same type changed", h + " " + b.line + "\n", []hostKeyFixture{a}, ScanChanged},
		{"only another type pinned", h + " " + e.line + "\n", []hostKeyFixture{a}, ScanChanged},
		{"one presented type changed", h + " " + a.line + "\n" + h + " " + e2.line + "\n", []hostKeyFixture{a, e}, ScanChanged},
		{"revoked", "@revoked * " + a.line + "\n", []hostKeyFixture{a}, ScanRevoked},
		{"revoked beats a pin", h + " " + a.line + "\n@revoked * " + a.line + "\n", []hostKeyFixture{a}, ScanRevoked},
		{"another key revoked", "@revoked * " + b.line + "\n", []hostKeyFixture{a}, ScanNew},
		{"cert authority ignored", "@cert-authority * " + b.line + "\n", []hostKeyFixture{a}, ScanNew},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, dir, fake := newScanService(t)
			if tc.known != "" {
				writeFile(t, knownHostsPath(dir), tc.known, 0o600)
			}
			scriptSSH(fake, resolvedAs(h, "22"), nil)
			scriptKeyscan(fake, h, tc.presented...)
			scan, err := s.scan(t.Context(), "borgcube")
			if err != nil {
				t.Fatalf("scan: %v", err)
			}
			if scan.State != tc.want {
				t.Errorf("state = %q, want %q", scan.State, tc.want)
			}
			if len(scan.Keys) != len(tc.presented) {
				t.Errorf("keys = %v, want %d presented", scan.Keys, len(tc.presented))
			}
		})
	}
}

func TestScanHostPattern(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, resolved, wantPattern string
		wantArgs                    []string
	}{
		{"port 22", resolvedAs("192.168.1.77", "22"), "192.168.1.77", []string{"-p", "22", "--", "192.168.1.77"}},
		{"other port", resolvedAs("192.168.1.77", "2222"), "[192.168.1.77]:2222", []string{"-p", "2222", "--", "192.168.1.77"}},
		{"host key alias", resolvedAs("192.168.1.77", "2222", "hostkeyalias kbox"), "kbox", []string{"-p", "2222", "--", "192.168.1.77"}},
		{"ipv6", resolvedAs("2001:DB8::1", "2222"), "[2001:db8::1]:2222", []string{"-p", "2222", "--", "2001:db8::1"}},
		{"name lowercased", resolvedAs("Box.Example.COM", "22"), "box.example.com", []string{"-p", "22", "--", "box.example.com"}},
		{"proxy none", resolvedAs("192.168.1.77", "22", "proxycommand none"), "192.168.1.77", []string{"-p", "22", "--", "192.168.1.77"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, _, fake := newScanService(t)
			scriptSSH(fake, tc.resolved, nil)
			scriptKeyscan(fake, "x")
			scan, err := s.scan(t.Context(), "borgcube")
			if err != nil {
				t.Fatalf("scan: %v", err)
			}
			if scan.HostPattern != tc.wantPattern {
				t.Errorf("pattern = %q, want %q", scan.HostPattern, tc.wantPattern)
			}
			calls := fake.callsOf(binKeyscan)
			if len(calls) != 1 || !slices.Equal(calls[0][2:4], tc.wantArgs[:2]) || !slices.Equal(calls[0][len(calls[0])-2:], tc.wantArgs[2:]) {
				t.Errorf("keyscan argv = %q, want port and destination %q", calls, tc.wantArgs)
			}
		})
	}
}

func TestScanResolveFailed(t *testing.T) {
	t.Parallel()
	cases := map[string]Output{
		"ssh -G fails":         {Exit: 255, Stderr: []byte("Bad configuration option\n")},
		"token in hostname":    {Stdout: []byte(resolvedAs("bad%hname", "22"))},
		"space in hostname":    {Stdout: []byte("hostname a b\nport 22\n")},
		"no hostname":          {Stdout: []byte("port 22\n")},
		"port zero":            {Stdout: []byte(resolvedAs("192.168.1.77", "0"))},
		"port missing":         {Stdout: []byte("hostname 192.168.1.77\n")},
		"host key alias list":  {Stdout: []byte(resolvedAs("192.168.1.77", "22", "hostkeyalias a,b"))},
		"host key alias token": {Stdout: []byte(resolvedAs("192.168.1.77", "22", "hostkeyalias %h"))},
	}
	for name, out := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, _, fake := newScanService(t)
			fake.script[binSSH] = func([]string) (Output, error) { return out, nil }
			if _, err := s.scan(t.Context(), "borgcube"); !errors.Is(err, errResolveFailed) {
				t.Errorf("scan err = %v, want errResolveFailed", err)
			}
			if _, err := s.trust(t.Context(), "borgcube", checkHost, []string{newHostKeyFP}); !errors.Is(err, errResolveFailed) {
				t.Errorf("trust err = %v, want errResolveFailed", err)
			}
		})
	}
}

// newHostKeyFP is a well-formed fingerprint no fixture key has.
const newHostKeyFP = "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

func TestScanUnknownAlias(t *testing.T) {
	t.Parallel()
	s, _, fake := newScanService(t)
	writeFile(t, filepath.Join(s.dir, "config"), handConfig+"Host *\n  User x\n", 0o600)
	for _, alias := range []string{"nope", "*", ""} {
		if _, err := s.scan(t.Context(), alias); !errors.Is(err, errUnknownAlias) {
			t.Errorf("scan(%q) err = %v, want errUnknownAlias", alias, err)
		}
		if _, err := s.trust(t.Context(), alias, checkHost, []string{newHostKeyFP}); !errors.Is(err, errUnknownAlias) {
			t.Errorf("trust(%q) err = %v, want errUnknownAlias", alias, err)
		}
		if _, err := s.check(t.Context(), alias, checkHost); !errors.Is(err, errUnknownAlias) {
			t.Errorf("check(%q) err = %v, want errUnknownAlias", alias, err)
		}
	}
	if calls := fake.callsOf(binSSH); len(calls) != 0 {
		t.Errorf("ssh ran for an unknown alias: %q", calls)
	}
}

func TestScanChangedRefused(t *testing.T) {
	t.Parallel()
	s, dir, fake := newScanService(t)
	a, b := newHostKey(t, "ed25519"), newHostKey(t, "ed25519")
	known := "192.168.1.77 " + b.line + "\n"
	writeFile(t, knownHostsPath(dir), known, 0o600)
	scriptSSH(fake, resolvedAs("192.168.1.77", "22"), nil)
	scriptKeyscan(fake, "192.168.1.77", a)

	if scan, err := s.scan(t.Context(), "borgcube"); err != nil || scan.State != ScanChanged {
		t.Fatalf("scan = %+v, %v, want changed", scan, err)
	}
	_, err := s.trust(t.Context(), "borgcube", checkHost, []string{a.fp})
	var moved *stateMovedError
	if !errors.Is(err, errStateMoved) || !errors.As(err, &moved) || moved.Scan.State != ScanChanged {
		t.Errorf("trust err = %v, want errStateMoved carrying the changed scan", err)
	}
	if got := readFile(t, knownHostsPath(dir)); got != known {
		t.Errorf("known_hosts changed to %q", got)
	}
}

func TestScanRevokedRefused(t *testing.T) {
	t.Parallel()
	s, dir, fake := newScanService(t)
	a := newHostKey(t, "ed25519")
	known := "@revoked * " + a.line + "\n"
	writeFile(t, knownHostsPath(dir), known, 0o600)
	scriptSSH(fake, resolvedAs("192.168.1.77", "22"), nil)
	scriptKeyscan(fake, "192.168.1.77", a)

	if _, err := s.trust(t.Context(), "borgcube", checkHost, []string{a.fp}); !errors.Is(err, errStateMoved) {
		t.Errorf("trust err = %v, want errStateMoved", err)
	}
	if got := readFile(t, knownHostsPath(dir)); got != known {
		t.Errorf("known_hosts changed to %q", got)
	}
}

func TestTrustRefusesMovedKey(t *testing.T) {
	t.Parallel()
	a, b, e := newHostKey(t, "ed25519"), newHostKey(t, "ed25519"), newHostKey(t, "ecdsa")
	cases := []struct {
		name      string
		presented []hostKeyFixture
		confirmed []string
	}{
		{"another key", []hostKeyFixture{a}, []string{b.fp}},
		{"a subset", []hostKeyFixture{a, e}, []string{a.fp}},
		{"a superset", []hostKeyFixture{a}, []string{a.fp, e.fp}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, dir, fake := newScanService(t)
			scriptSSH(fake, resolvedAs("192.168.1.77", "22"), nil)
			scriptKeyscan(fake, "192.168.1.77", tc.presented...)
			if _, err := s.trust(t.Context(), "borgcube", checkHost, tc.confirmed); !errors.Is(err, errKeyMoved) {
				t.Errorf("trust err = %v, want errKeyMoved", err)
			}
			if _, err := os.Lstat(knownHostsPath(dir)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("known_hosts written: %v", err)
			}
		})
	}
}

func TestTrustStateMovedSinceScan(t *testing.T) {
	t.Parallel()
	s, dir, fake := newScanService(t)
	a := newHostKey(t, "ed25519")
	scriptSSH(fake, resolvedAs("192.168.1.77", "22"), nil)
	scriptKeyscan(fake, "192.168.1.77", a)
	if scan, err := s.scan(t.Context(), "borgcube"); err != nil || scan.State != ScanNew {
		t.Fatalf("scan = %+v, %v, want new", scan, err)
	}
	// ssh pinned the key itself between the person's scan and confirm.
	known := "192.168.1.77 " + a.line + "\n"
	writeFile(t, knownHostsPath(dir), known, 0o600)

	_, err := s.trust(t.Context(), "borgcube", checkHost, []string{a.fp})
	var moved *stateMovedError
	if !errors.As(err, &moved) || moved.Scan.State != ScanPinned {
		t.Errorf("trust err = %v, want stateMovedError with a pinned scan", err)
	}
	if got := readFile(t, knownHostsPath(dir)); got != known {
		t.Errorf("known_hosts = %q, want it unchanged", got)
	}
}

func TestTrustRefusesBadFingerprints(t *testing.T) {
	t.Parallel()
	s, _, fake := newScanService(t)
	nine := slices.Repeat([]string{newHostKeyFP}, 9)
	for name, fps := range map[string][]string{
		"none":        nil,
		"nine":        nine,
		"short":       {"SHA256:abc"},
		"md5":         {"MD5:16:27:ac:a5:76:28:2d:36:63:1b:56:4d:eb:df:a6:48"},
		"newline":     {newHostKeyFP + "\n"},
		"one invalid": {newHostKeyFP, "SHA256:" + strings.Repeat("A", 42) + "-"},
	} {
		if _, err := s.trust(t.Context(), "borgcube", checkHost, fps); fieldsOf(t, err)["fingerprints"] == "" {
			t.Errorf("trust(%s): want a fingerprints field error", name)
		}
	}
	if calls := fake.callsOf(binSSH); len(calls) != 0 {
		t.Errorf("ssh ran for refused fingerprints: %q", calls)
	}
}

func TestTrustRefusesSymlinkedKnownHosts(t *testing.T) {
	t.Parallel()
	s, dir, fake := newScanService(t)
	a := newHostKey(t, "ed25519")
	target := filepath.Join(dir, "elsewhere")
	writeFile(t, target, "", 0o600)
	if err := os.Symlink("elsewhere", knownHostsPath(dir)); err != nil {
		t.Fatal(err)
	}
	scriptSSH(fake, resolvedAs("192.168.1.77", "22"), nil)
	scriptKeyscan(fake, "192.168.1.77", a)
	if _, err := s.trust(t.Context(), "borgcube", checkHost, []string{a.fp}); err == nil {
		t.Error("Trust appended through a symlinked known_hosts")
	}
	if got := readFile(t, target); got != "" {
		t.Errorf("symlink target written: %q", got)
	}
}

// newJumpService adds the managed host web1, which jumps through the hand-written borgcube.
func newJumpService(t *testing.T) (*Service, string, *fakeRunner) {
	t.Helper()
	s, dir, fake := newScanService(t)
	plantKeyFiles(t, dir, "web1_ed25519")
	in := &HostInput{Alias: "web1", HostName: "10.0.0.5", User: "deploy", Port: 22, Key: "web1_ed25519", ProxyJump: "borgcube"}
	if _, err := s.SaveHost(t.Context(), in); err != nil {
		t.Fatalf("SaveHost: %v", err)
	}
	return s, dir, fake
}

// knownHostsArg returns the file named by a -o UserKnownHostsFile= argument.
func knownHostsArg(args []string) string {
	for _, a := range args {
		if v, ok := strings.CutPrefix(a, "UserKnownHostsFile="); ok {
			return v
		}
	}
	return ""
}

func TestScanViaJumpCaptures(t *testing.T) {
	t.Parallel()
	for name, extra := range map[string]string{"proxy jump": "proxyjump borgcube", "proxy command": "proxycommand nc %h %p"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, dir, fake := newJumpService(t)
			a := newHostKey(t, "ed25519")
			var captureDir, conf string
			scriptSSH(fake, resolvedAs("10.0.0.5", "22", extra), func(args []string) (Output, error) {
				conf = args[slices.Index(args, "-F")+1]
				kh := knownHostsArg(args)
				captureDir = filepath.Dir(kh)
				if fi, err := os.Stat(captureDir); err != nil || fi.Mode().Perm() != 0o700 {
					t.Errorf("capture directory %s: %v, want mode 700", captureDir, err)
				}
				writeFile(t, kh, "10.0.0.5 "+a.line+"\n", 0o600)
				return Output{Exit: 255, Stderr: []byte("deploy@10.0.0.5: Permission denied (publickey).\n")}, nil
			})

			scan, err := s.scan(t.Context(), "web1")
			if err != nil {
				t.Fatalf("scan: %v", err)
			}
			if scan.State != ScanNew || scan.HostPattern != "10.0.0.5" || !slices.Equal(scan.Keys, []HostKey{a.hostKey()}) {
				t.Errorf("scan = %+v, want new 10.0.0.5 with %s", scan, a.fp)
			}
			if calls := fake.callsOf(binKeyscan); len(calls) != 0 {
				t.Errorf("ssh-keyscan ran behind a proxy: %q", calls)
			}
			calls := loginCalls(fake)
			want := []string{
				"-F", conf, "-o", "StrictHostKeyChecking=accept-new", "-o", "UserKnownHostsFile=" + captureDir + "/kh", "-o", "GlobalKnownHostsFile=/dev/null", "-o", "HashKnownHosts=no",
				"-o", "PubkeyAuthentication=no", "-o", "PasswordAuthentication=no",
				"-o", "KbdInteractiveAuthentication=no", "-o", "GSSAPIAuthentication=no", "-o", "HostbasedAuthentication=no",
				"--", "web1", "true",
			}
			if len(calls) != 1 || !slices.Equal(calls[0], want) {
				t.Errorf("capture argv = %q, want %q", calls, want)
			}
			if strings.HasPrefix(captureDir, dir) {
				t.Errorf("capture directory %s is inside the SSH directory", captureDir)
			}
			if _, err := os.Stat(captureDir); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("capture directory left behind: %v", err)
			}
		})
	}
}

func TestScanViaJumpUnpinnedJump(t *testing.T) {
	t.Parallel()
	s, _, fake := newJumpService(t)
	scriptSSH(fake, resolvedAs("10.0.0.5", "22", "proxyjump borgcube"), func([]string) (Output, error) {
		return Output{Exit: 255, Stderr: []byte("Host key verification failed.\r\nConnection closed by UNKNOWN port 65535\r\n")}, nil
	})
	scan, err := s.scan(t.Context(), "web1")
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if scan.State != ScanUnreachable || len(scan.Keys) != 0 || !strings.Contains(scan.Detail, "borgcube") {
		t.Errorf("scan = %+v, want unreachable naming the jump host", scan)
	}
}

func TestScanUnreachable(t *testing.T) {
	t.Parallel()
	cases := map[string]func([]string) (Output, error){
		"no key":  func([]string) (Output, error) { return Output{Exit: 1}, nil },
		"timeout": func([]string) (Output, error) { return Output{}, context.DeadlineExceeded },
	}
	for name, keyscan := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, _, fake := newScanService(t)
			scriptSSH(fake, resolvedAs("192.168.1.77", "22"), nil)
			fake.script[binKeyscan] = keyscan
			scan, err := s.scan(t.Context(), "borgcube")
			if err != nil {
				t.Fatalf("scan: %v", err)
			}
			if scan.State != ScanUnreachable || scan.HostPattern != "192.168.1.77" || scan.Keys == nil || len(scan.Keys) != 0 {
				t.Errorf("scan = %+v, want unreachable with no keys", scan)
			}
		})
	}
}

func TestScanSSHUnavailable(t *testing.T) {
	t.Parallel()
	s, _, fake := newScanService(t)
	fake.script[binSSH] = func([]string) (Output, error) { return Output{}, errSSHUnavailable }
	if _, err := s.scan(t.Context(), "borgcube"); !errors.Is(err, errSSHUnavailable) {
		t.Errorf("scan err = %v, want errSSHUnavailable", err)
	}
	if _, err := s.check(t.Context(), "borgcube", checkHost); !errors.Is(err, errSSHUnavailable) {
		t.Errorf("check err = %v, want errSSHUnavailable", err)
	}
}

func TestCheckClassifies(t *testing.T) {
	t.Parallel()
	pin := newHostKey(t, "ed25519")
	const changed = "@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@\r\n" +
		"@    WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED!     @\r\n" +
		"@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@\r\n" +
		"Host key for 192.168.1.77 has changed and you have requested strict checking.\r\nHost key verification failed.\r\n"
	cases := []struct {
		name   string
		out    Output
		err    error
		want   CheckCode
		detail string
	}{
		{"ok", Output{}, nil, CheckOK, ""},
		{"key refused", Output{Exit: 255, Stderr: []byte("root@192.168.1.77: Permission denied (publickey).\r\n")}, nil, CheckAuthRefused, "root@192.168.1.77: Permission denied (publickey)."},
		{"no methods", Output{Exit: 255, Stderr: []byte("Received disconnect from 192.168.1.77 port 22:2: No more authentication methods available\r\n")}, nil, CheckAuthRefused, ""},
		{"key changed", Output{Exit: 255, Stderr: []byte(changed)}, nil, CheckHostKeyChanged, "Host key verification failed."},
		{"key revoked", Output{Exit: 255, Stderr: []byte("@       WARNING: REVOKED HOST KEY DETECTED!               @\r\nHost key verification failed.\r\n")}, nil, CheckHostKeyChanged, ""},
		{"key unknown", Output{Exit: 255, Stderr: []byte("No ED25519 host key is known for 192.168.1.77 and you have requested strict checking.\r\nHost key verification failed.\r\n")}, nil, CheckHostKeyUnknown, ""},
		{"verification failed", Output{Exit: 255, Stderr: []byte("Host key verification failed.\r\n")}, nil, CheckHostKeyUnknown, ""},
		{"timed out", Output{Exit: 255, Stderr: []byte("ssh: connect to host 192.168.1.77 port 22: Connection timed out\r\n")}, nil, CheckUnreachable, ""},
		{"refused", Output{Exit: 255, Stderr: []byte("ssh: connect to host 192.168.1.77 port 22: Connection refused\r\n")}, nil, CheckUnreachable, ""},
		{"no route", Output{Exit: 255, Stderr: []byte("ssh: connect to host 192.168.1.77 port 22: No route to host\r\n")}, nil, CheckUnreachable, ""},
		{"no name", Output{Exit: 255, Stderr: []byte("ssh: Could not resolve hostname box: Name or service not known\r\n")}, nil, CheckUnreachable, ""},
		{"no network", Output{Exit: 255, Stderr: []byte("ssh: connect to host 192.168.1.77 port 22: Network is unreachable\r\n")}, nil, CheckUnreachable, ""},
		{"deadline", Output{}, context.DeadlineExceeded, CheckUnreachable, ""},
		{"reset", Output{Exit: 255, Stderr: []byte("kex_exchange_identification: read: Connection reset by peer\r\n")}, nil, CheckFailed, "kex_exchange_identification: read: Connection reset by peer"},
		{"remote exit", Output{Exit: 1}, nil, CheckFailed, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, dir, fake := newScanService(t)
			writeFile(t, knownHostsPath(dir), "192.168.1.77 "+pin.line+"\n", 0o600)
			viaLogin := false
			scriptSSH(fake, resolvedAs("192.168.1.77", "22"), func(args []string) (Output, error) {
				viaLogin = args[0] == "-F" && isOwnMemfd(args[1])
				return tc.out, tc.err
			})
			got, err := s.check(t.Context(), "borgcube", checkHost)
			if err != nil {
				t.Fatalf("check: %v", err)
			}
			if got.Code != tc.want {
				t.Errorf("code = %q, want %q", got.Code, tc.want)
			}
			if tc.detail != "" && got.Detail != tc.detail {
				t.Errorf("detail = %q, want %q", got.Detail, tc.detail)
			}
			calls := loginCalls(fake)
			if len(calls) != 1 || !viaLogin || !slices.Equal(calls[0][len(calls[0])-3:], []string{"--", "borgcube", "true"}) {
				t.Errorf("check argv = %q, want one login to borgcube through the login config", calls)
			}
		})
	}
}

// TestTrustAppendSurvivesPowerLoss trusts a host and drops every change not yet synced: the pin must survive,
// in a known_hosts Trust created and in one that already held a line.
func TestTrustAppendSurvivesPowerLoss(t *testing.T) {
	t.Parallel()
	for _, existing := range []bool{false, true} {
		t.Run(strconv.FormatBool(existing), func(t *testing.T) {
			t.Parallel()
			s, dir, fake := newScanService(t)
			before := ""
			if existing {
				before = "other.host " + newHostKey(t, "ed25519").line + "\n"
				writeFile(t, knownHostsPath(dir), before, 0o600)
			}
			k := newHostKey(t, "ed25519")
			scriptSSH(fake, resolvedAs("192.168.1.77", "2222"), nil)
			scriptKeyscan(fake, "[192.168.1.77]:2222", k)
			c := newCrashFS(t, dir)
			s.fs = c
			if _, err := s.trust(t.Context(), "borgcube", "[192.168.1.77]:2222", []string{k.fp}); err != nil {
				t.Fatalf("trust: %v", err)
			}
			tree := c.PowerLoss(func(int) bool { return false })
			got, err := os.ReadFile(filepath.Join(tree, "known_hosts"))
			if want := before + "[192.168.1.77]:2222 " + k.line + "\n"; err != nil || string(got) != want {
				t.Errorf("known_hosts after a power loss = %q (%v), want %q", got, err, want)
			}
		})
	}
}

// stopBeforeSyncFS is a crashFS on which marotte stops at its first fsync before syncing anything: the append stays
// in the page cache, as after a process death, and every later call (the restarted process's) goes through.
type stopBeforeSyncFS struct {
	*crashFS
	stopped bool
}

func (f *stopBeforeSyncFS) Fsync(fd int) error {
	if !f.stopped {
		f.stopped = true
		return errCrash
	}
	return f.crashFS.Fsync(fd)
}

// trustStoppedBeforeSync trusts a host on a Service that stops before its known_hosts sync, so the pin is visible but
// unsynced, and returns the crashFS that records it.
func trustStoppedBeforeSync(t *testing.T) (*Service, *crashFS, hostKeyFixture) {
	t.Helper()
	s, dir, fake := newScanService(t)
	k := newHostKey(t, "ed25519")
	scriptSSH(fake, resolvedAs("192.168.1.77", "2222"), nil)
	scriptKeyscan(fake, "[192.168.1.77]:2222", k)
	c := newCrashFS(t, dir)
	s.fs = &stopBeforeSyncFS{crashFS: c}
	if _, err := s.trust(t.Context(), "borgcube", "[192.168.1.77]:2222", []string{k.fp}); err == nil {
		t.Fatal("trust stopped before its sync answered success")
	}
	return s, c, k
}

// TestTrustRetrySyncsVisiblePin retries a Trust that stopped before its sync: the retry finds the key pinned and must
// make that pin durable before answering, so a power loss keeps it.
func TestTrustRetrySyncsVisiblePin(t *testing.T) {
	t.Parallel()
	s, c, k := trustStoppedBeforeSync(t)
	_, err := s.trust(t.Context(), "borgcube", "[192.168.1.77]:2222", []string{k.fp})
	if sm, ok := errors.AsType[*stateMovedError](err); !ok || sm.Scan.State != ScanPinned {
		t.Fatalf("retry = %v, want state_moved pinned", err)
	}
	tree := c.PowerLoss(func(int) bool { return false })
	got, rerr := os.ReadFile(filepath.Join(tree, "known_hosts"))
	if want := "[192.168.1.77]:2222 " + k.line + "\n"; rerr != nil || string(got) != want {
		t.Errorf("known_hosts after a power loss = %q (%v), want %q", got, rerr, want)
	}
}

// TestScanSyncsVisiblePin tests the connection again after a Trust that stopped before its sync, the client's retry:
// Scan answers pinned, on which the client connects, so the pin must be durable first.
func TestScanSyncsVisiblePin(t *testing.T) {
	t.Parallel()
	s, c, k := trustStoppedBeforeSync(t)
	scan, err := s.scan(t.Context(), "borgcube")
	if err != nil || scan.State != ScanPinned {
		t.Fatalf("scan = %v, %v, want pinned", scan.State, err)
	}
	tree := c.PowerLoss(func(int) bool { return false })
	got, rerr := os.ReadFile(filepath.Join(tree, "known_hosts"))
	if want := "[192.168.1.77]:2222 " + k.line + "\n"; rerr != nil || string(got) != want {
		t.Errorf("known_hosts after a power loss = %q (%v), want %q", got, rerr, want)
	}
}
