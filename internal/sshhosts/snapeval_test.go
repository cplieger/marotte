package sshhosts

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// homeRunner runs the real binary with HOME set to a scratch home, so no run reads the account's own ~/.ssh.
type homeRunner struct{ home string }

func (r homeRunner) Run(ctx context.Context, c *Cmd) (Output, error) {
	cmd := exec.CommandContext(ctx, string(c.Bin), c.Args...)
	cmd.Env = []string{"HOME=" + r.home, "PATH=/usr/bin:/bin", "LC_ALL=C"}
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	out := Output{Stdout: []byte(stdout.String()), Stderr: []byte(stderr.String())}
	if exit := (*exec.ExitError)(nil); errors.As(err, &exit) {
		out.Exit = exit.ExitCode()
		return out, nil
	}
	return out, err
}

func sortedLines(b []byte) []string {
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	slices.Sort(lines)
	return lines
}

// TestSnapshotMatchesNativeBoundary evaluates the memfd copies with real ssh and compares each alias with ssh -G on
// the originals. Every Include is absolute: a relative one under -F resolves under the passwd home, not $HOME.
func TestSnapshotMatchesNativeBoundary(t *testing.T) {
	t.Parallel()
	f := newWalkFixture(t)
	files := map[string]string{
		"config": strings.Join([]string{
			"Include @/config.d/*.conf",
			"Include @/missing.d/*.conf",
			"Host web1",
			"  Include @/br/[ab].conf",
			"Match host web2",
			"  User matched",
			"Match user nobody-here",
			"  Port 2200",
			"Host web1 web2",
			"  HostName H.Example",
			"Host trailing",
			"",
		}, "\n"),
		"config.d/B.conf":     "Host web2\n  Port 2022\n",
		"config.d/b.conf":     "Host web2\n  Port 3033\n  Include @/nested/n.conf\n",
		"config.d/.web1.conf": "Host web1\n  User dotfile\n",
		"config.d/notes.txt":  "Host web1\n  User notes\n",
		"nested/n.conf":       "Host web2\n  IdentityFile \"/x/a%%b c\"\n  ProxyJump gw\n",
		"br/a.conf":           "  User fromglob\n",
		"br/c.conf":           "  User notmatched\n",
	}
	for name, body := range files {
		writeFile(t, filepath.Join(f.dir, name), strings.ReplaceAll(body, "@", f.dir), 0o600)
	}
	s, err := f.walk(t)
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.copies()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	r := homeRunner{home: f.home}
	for _, alias := range []string{"web1", "web2", "trailing", "x.invalid"} {
		t.Run(alias, func(t *testing.T) {
			got, err := r.Run(t.Context(), &Cmd{Bin: binSSH, Args: []string{"-F", c.evalPath(), "-G", "--", alias}})
			if err != nil || got.Exit != 0 {
				t.Fatalf("copies -G: %v exit %d: %s", err, got.Exit, got.Stderr)
			}
			native, err := r.Run(t.Context(), &Cmd{Bin: binSSH, Args: []string{"-F", filepath.Join(f.dir, "config"), "-G", "--", alias}})
			if err != nil || native.Exit != 0 {
				t.Fatalf("native -G: %v exit %d: %s", err, native.Exit, native.Stderr)
			}
			if g, n := sortedLines(got.Stdout), sortedLines(native.Stdout); !slices.Equal(g, n) {
				t.Errorf("copies -G differs from native:\ngot  %q\nwant %q", g, n)
			}
		})
	}
	g, err := c.evalAlias(t.Context(), r, "web1")
	if err != nil {
		t.Fatal(err)
	}
	if g.values["user"] != "fromglob" || g.values["hostname"] != "h.example" {
		t.Errorf("web1 = user %q hostname %q, want fromglob, h.example", g.values["user"], g.values["hostname"])
	}
}

// TestSnapshotEvalMatchAll keeps a trailing Host block of the user file from capturing the system file's lines.
func TestSnapshotEvalMatchAll(t *testing.T) {
	t.Parallel()
	f := newWalkFixture(t)
	writeFile(t, filepath.Join(f.dir, "config"), "Host other\n  User o", 0o600)
	writeFile(t, filepath.Join(f.sys, "ssh_config"), "User sysuser\n", 0o644)
	s, err := f.walk(t)
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.copies()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	g, err := c.evalAlias(t.Context(), homeRunner{home: f.home}, "a")
	if err != nil {
		t.Fatal(err)
	}
	if got := g.values["user"]; got != "sysuser" {
		t.Errorf("user = %q, want sysuser", got)
	}
}

// TestMappingRule compares an evaluation with a row field by field, naming the value ssh uses and its file.
func TestMappingRule(t *testing.T) {
	t.Parallel()
	const home, dir = "/h", "/h/.ssh"
	row := Host{
		Alias: "web1", HostName: "h.example", User: "deploy", Port: 22, IdentityFile: dir + "/marotte-keys/k/id",
		ProxyJump: "gw",
	}
	base := func() gValues {
		return gValues{
			values: map[string]string{
				"hostname": "H.EXAMPLE", "user": "deploy", "port": "22", "identitiesonly": "yes",
				"identityagent": "none", "proxyjump": "gw", "identityfile": "~/.ssh/marotte-keys/k/id",
			},
			identities: []string{"~/.ssh/marotte-keys/k/id"},
		}
	}
	noWinner := func(string) string { return "" }
	cases := map[string]struct {
		edit   func(*gValues)
		fields []string
	}{
		"equal":    {edit: func(*gValues) {}},
		"user":     {edit: func(g *gValues) { g.values["user"] = "backup" }, fields: []string{"user"}},
		"port":     {edit: func(g *gValues) { g.values["port"] = "2222" }, fields: []string{"port"}},
		"hostname": {edit: func(g *gValues) { g.values["hostname"] = "other" }, fields: []string{"hostname"}},
		"second identity": {
			edit:   func(g *gValues) { g.identities = append(g.identities, "~/.ssh/id_ed25519") },
			fields: []string{"key"},
		},
		"token identity": {edit: func(g *gValues) { g.identities = []string{"%d/.ssh/marotte-keys/k/id"} }, fields: []string{"key"}},
		"agent":          {edit: func(g *gValues) { g.values["identityagent"] = "/run/agent" }, fields: []string{"key"}},
		"no jump":        {edit: func(g *gValues) { delete(g.values, "proxyjump") }, fields: []string{"proxy_jump"}},
		"other jump":     {edit: func(g *gValues) { g.values["proxyjump"] = "bastion" }, fields: []string{"proxy_jump"}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g := base()
			c.edit(&g)
			var got []string
			for _, fe := range mappingMismatches(&row, g, home, noWinner) {
				got = append(got, fe.Field)
			}
			if !slices.Equal(got, c.fields) {
				t.Errorf("fields = %q, want %q", got, c.fields)
			}
		})
	}
}

// ssh compares host names byte for byte after an ASCII tolower, so a Kelvin sign
// is another host name, which strings.EqualFold reads as "k".
func TestMappingRule_AUnicodeFoldIsAnotherHostName(t *testing.T) {
	t.Parallel()
	row := Host{Alias: "web1", HostName: "kite.example", User: "deploy", Port: 22}
	g := gValues{values: map[string]string{
		"hostname": "\u212Aite.example", "user": "deploy", "port": "22", "identitiesonly": "yes", "identityagent": "none",
	}}
	var got []string
	for _, fe := range mappingMismatches(&row, g, "/h", func(string) string { return "" }) {
		got = append(got, fe.Field)
	}
	if !slices.Contains(got, "hostname") {
		t.Errorf("fields = %q, want hostname: ssh does not read U+212A as k", got)
	}
}

// ssh matches a Host pattern after an ASCII tolower, so "Host G\u0130THUB" does
// not select the alias github, though strings.ToLower folds U+0130 to "i".
func TestHostLineMatches_FoldsASCIIOnly(t *testing.T) {
	t.Parallel()
	if !hostLineMatches([]string{"GITHUB"}, "github") {
		t.Error(`hostLineMatches("GITHUB", "github") = false, want an ASCII case fold`)
	}
	if hostLineMatches([]string{"G\u0130THUB"}, "github") {
		t.Error(`hostLineMatches("G\u0130THUB", "github") = true, want no Unicode fold`)
	}
}

// TestMappingNamesWinningFile: a Host * default sorted before marotte.conf wins the user field, and the
// error names the file ssh read it from.
func TestMappingNamesWinningFile(t *testing.T) {
	t.Parallel()
	f := newWalkFixture(t)
	writeFile(t, filepath.Join(f.dir, "config"), "Include "+f.dir+"/config.d/*.conf\n", 0o600)
	writeFile(t, filepath.Join(f.dir, "config.d/00-defaults.conf"), "Host *\n  User backup\n", 0o600)
	writeFile(t, filepath.Join(f.dir, "config.d/marotte.conf"), "Host web1\n  User deploy\n", 0o600)
	s, err := f.walk(t)
	if err != nil {
		t.Fatal(err)
	}
	row := Host{Alias: "web1", HostName: "web1", User: "deploy", Port: 22}
	g := gValues{values: map[string]string{"hostname": "web1", "user": "backup", "port": "22"}}
	winner := func(kw string) string { return s.winnerFile("web1", kw, f.dir) }
	var userErr string
	for _, fe := range mappingMismatches(&row, g, f.home, winner) {
		if fe.Field == "user" {
			userErr = fe.Error
		}
	}
	if want := "ssh uses user backup from config.d/00-defaults.conf"; userErr != want {
		t.Errorf("user error = %q, want %q", userErr, want)
	}
}
