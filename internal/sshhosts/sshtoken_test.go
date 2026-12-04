package sshhosts

import (
	"errors"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// sshG is real `ssh -F file -G -- alias` in a scratch HOME: each "key value" line it prints, keyed by key.
func sshG(t *testing.T, file, alias string) map[string][]string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "ssh", "-F", file, "-G", "--", alias)
	cmd.Env = []string{"HOME=" + t.TempDir(), "PATH=/usr/bin:/bin", "LC_ALL=C"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("ssh -G %s: %v\n%s", alias, err, out)
	}
	got := map[string][]string{}
	for line := range strings.SplitSeq(string(out), "\n") {
		if k, v, ok := strings.Cut(line, " "); ok {
			got[k] = append(got[k], v)
		}
	}
	return got
}

// TestTokenizerMatchesSSHBoundary compares the parser's hostname and user with the real ssh -G's on a corpus of
// quoted, escaped, '='-joined and commented lines.
func TestTokenizerMatchesSSHBoundary(t *testing.T) {
	t.Parallel()
	corpus := strings.Join([]string{
		`Host "prod"`,
		`  HostName "Prod.example.org"`,
		`  User 'deploy'`,
		`Host=eq1`,
		`  HostName=10.0.0.1`,
		`  User = root`,
		`Host esc`,
		`  HostName esc.example # trailing comment`,
		`  User a\"b`,
		"Host\ttab   second",
		"  HostName\ttab.example",
		`  User "sp ace"`,
		`Host hash`,
		`  HostName x#y`,
		`  User u#1`,
		`Host bs`,
		`  User a\b\\c`,
		`  HostName h\ost`,
		`Host 'q1' "q2"`,
		`  HostName "q.example"`,
		`  User "a'b"`,
		`Host esc2`,
		`  User a\ b`,
		`  HostName "e2.example"#x`,
		"",
	}, "\n")
	dir := t.TempDir()
	file := filepath.Join(dir, "config")
	writeFile(t, file, corpus, 0o600)
	hosts := parseHandWritten([]byte(corpus))
	want := []string{"prod", "eq1", "esc", "tab", "second", "hash", "bs", "q1", "q2", "esc2"}
	if got := aliases(hosts); !slices.Equal(got, want) {
		t.Fatalf("aliases = %q, want %q", got, want)
	}
	for _, h := range hosts {
		t.Run(h.Alias, func(t *testing.T) {
			t.Parallel()
			g := sshG(t, file, h.Alias)
			if !strings.EqualFold(h.HostName, g["hostname"][0]) {
				t.Errorf("hostname = %q, ssh -G = %q", h.HostName, g["hostname"][0])
			}
			if h.User != g["user"][0] {
				t.Errorf("user = %q, ssh -G = %q", h.User, g["user"][0])
			}
		})
	}
}

func TestSplitLineUnterminatedQuote(t *testing.T) {
	t.Parallel()
	if _, _, ok := splitLine(`User "deploy`); ok {
		t.Error(`splitLine accepted an unterminated quote, which ssh refuses as "invalid quotes"`)
	}
	kw, args, ok := splitLine(`  HostName = "a b" c # d`)
	if !ok || kw != "hostname" || !slices.Equal(args, []string{"a b", "c"}) {
		t.Errorf("splitLine = %q %q %v", kw, args, ok)
	}
}

func TestQuotedHandWrittenAlias(t *testing.T) {
	t.Parallel()
	s, dir := newTestService(t, Config{})
	plantKeyFiles(t, dir, "web1_ed25519")
	writeFile(t, filepath.Join(dir, "config"), "Host \"prod\"\n  HostName 192.168.1.77\n", 0o600)
	v, err := s.list(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if h := findHost(t, v, "prod"); !h.HandWritten {
		t.Errorf("prod = %+v, want a hand-written row", h)
	}
	in := web1()
	in.Alias = "prod"
	if _, err := s.SaveHost(t.Context(), in); !errors.Is(err, errAliasTaken) {
		t.Errorf("create prod err = %v, want errAliasTaken", err)
	}
}

func TestNoneIsReserved(t *testing.T) {
	t.Parallel()
	s, dir := newTestService(t, Config{})
	plantKeyFiles(t, dir, "web1_ed25519")
	writeFile(t, filepath.Join(dir, "config"), "Host none NONE\n  HostName 192.168.1.77\n", 0o600)
	in := web1()
	in.Alias = "none"
	if _, err := s.SaveHost(t.Context(), in); fieldsOf(t, err)["alias"] == "" {
		t.Errorf("alias none: err = %v, want an alias field error", err)
	}
	for _, jump := range []string{"none", "NONE", "None"} {
		in := web1()
		in.ProxyJump = jump
		if _, err := s.SaveHost(t.Context(), in); fieldsOf(t, err)["proxy_jump"] != "none is reserved by ssh" {
			t.Errorf("proxy_jump %q: err = %v, want none is reserved by ssh", jump, err)
		}
	}
}

// TestManagedBlockDisablesAgent reads a saved marotte.conf with the real ssh -G: only the listed key, no agent.
func TestManagedBlockDisablesAgent(t *testing.T) {
	t.Parallel()
	s, dir := newTestService(t, Config{})
	plantKeyFiles(t, dir, "web1_ed25519")
	if _, err := s.SaveHost(t.Context(), web1()); err != nil {
		t.Fatalf("SaveHost: %v", err)
	}
	conf := readFile(t, filepath.Join(dir, managedName))
	if want := "  IdentityFile \"" + dir + "/web1_ed25519\"\n"; !strings.Contains(conf, want) {
		t.Errorf("marotte.conf lacks %q:\n%s", want, conf)
	}
	g := sshG(t, filepath.Join(dir, managedName), "web1")
	for key, want := range map[string][]string{
		"identityagent":  {"none"},
		"addkeystoagent": {"false"},
		"identitiesonly": {"yes"},
		"identityfile":   {dir + "/web1_ed25519"},
		"user":           {"deploy"},
	} {
		if !slices.Equal(g[key], want) {
			t.Errorf("ssh -G %s = %q, want %q", key, g[key], want)
		}
	}
}
