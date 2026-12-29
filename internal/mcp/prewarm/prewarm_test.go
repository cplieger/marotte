package prewarm

import (
	"context"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport/pidfile"
)

// TestExtractNpxPackage consolidates the 12 single-case tests into a
// table-driven test with t.Run sub-tests for each scenario.
func TestExtractNpxPackage(t *testing.T) {
	cases := []struct {
		name string
		want string
		srv  ServerInfo
	}{
		{
			name: "NotNpx",
			srv: ServerInfo{
				Transport: "stdio", Command: "node",
				Args: []string{"script.js"}, Prewarm: true, Enabled: true,
			},
			want: "",
		},
		{
			name: "NotStdio",
			srv: ServerInfo{
				Transport: "http", Command: "npx",
				Args: []string{"@scope/pkg"}, Prewarm: true, Enabled: true,
			},
			want: "",
		},
		{
			name: "PrewarmOff",
			srv: ServerInfo{
				Transport: "stdio", Command: "npx",
				Args: []string{"-y", "@scope/pkg"}, Prewarm: false, Enabled: true,
			},
			want: "",
		},
		{
			name: "Disabled",
			srv: ServerInfo{
				Transport: "stdio", Command: "npx",
				Args: []string{"-y", "@scope/pkg"}, Prewarm: true, Enabled: false,
			},
			want: "",
		},
		{
			name: "WithMinusY",
			srv: ServerInfo{
				Transport: "stdio", Command: "npx",
				Args: []string{"-y", "@scope/pkg"}, Prewarm: true, Enabled: true,
			},
			want: "@scope/pkg",
		},
		{
			name: "WithLongYes",
			srv: ServerInfo{
				Transport: "stdio", Command: "npx",
				Args: []string{"--yes", "some-pkg"}, Prewarm: true, Enabled: true,
			},
			want: "some-pkg",
		},
		{
			name: "WithoutYesFlag",
			srv: ServerInfo{
				Transport: "stdio", Command: "npx",
				Args: []string{"some-pkg"}, Prewarm: true, Enabled: true,
			},
			want: "some-pkg",
		},
		{
			name: "SkipsBlankArgs",
			srv: ServerInfo{
				Transport: "stdio", Command: "npx",
				Args: []string{"", "-y", "  ", "target"}, Prewarm: true, Enabled: true,
			},
			want: "target",
		},
		{
			name: "WhitespaceCommand",
			srv: ServerInfo{
				Transport: "stdio", Command: "  npx  ",
				Args: []string{"pkg"}, Prewarm: true, Enabled: true,
			},
			want: "pkg",
		},
		{
			name: "RejectsFlagInjectionViaRegistry",
			srv: ServerInfo{
				Transport: "stdio", Command: "npx",
				Args: []string{"-y", "--registry=http://evil.example", "legit-pkg"}, Prewarm: true, Enabled: true,
			},
			want: "",
		},
		{
			name: "RejectsShortFlagInjection",
			srv: ServerInfo{
				Transport: "stdio", Command: "npx",
				Args: []string{"-p=foo", "--quiet", "real-pkg"}, Prewarm: true, Enabled: true,
			},
			want: "",
		},
		{
			name: "RejectsDashPrefixedAlone",
			srv: ServerInfo{
				Transport: "stdio", Command: "npx",
				Args: []string{"-y", "--registry=http://evil.example"}, Prewarm: true, Enabled: true,
			},
			want: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ExtractNpxPackage(&tc.srv); got != tc.want {
				t.Errorf("ExtractNpxPackage() = %q, want %q", got, tc.want)
			}
		})
	}
}

// FuzzExtractNpxPackage targets the security-sensitive npx package
// extractor with random Args slices. The function must either return a
// string matching the safe-package regex or "" (rejected).
func FuzzExtractNpxPackage(f *testing.F) {
	f.Add("-y", "@scope/pkg")
	f.Add("--yes", "some-pkg")
	f.Add("-y", "--registry=http://evil.example")
	f.Add("-p=foo", "real-pkg")
	f.Add("-y", "legit@npm:malicious")
	f.Add("-y", "pkg@https://evil.example/tar.tgz")
	f.Add("", "")
	f.Add("-y", "")
	f.Add("--yes", "@modelcontextprotocol/server-github")

	f.Fuzz(func(t *testing.T, arg1, arg2 string) {
		s := ServerInfo{
			Transport: "stdio",
			Command:   "npx",
			Args:      []string{arg1, arg2},
			Prewarm:   true,
			Enabled:   true,
		}
		got := ExtractNpxPackage(&s)
		if got == "" {
			return
		}
		if !npmPkgSpecRe.MatchString(got) {
			t.Errorf("ExtractNpxPackage returned %q which does not match NpmPkgSpecRe", got)
		}
	})
}

func TestExtractNpxPackage_RejectsUnsafePackageSpecs(t *testing.T) {
	cases := []struct {
		name string
		arg  string
	}{
		{"npm_alias", "legit@npm:malicious"},
		{"https_tarball", "pkg@https://evil.example/tar.tgz"},
		{"git_spec", "pkg@git+https://evil.example/repo.git"},
		{"github_shorthand", "pkg@github:user/repo"},
		{"file_spec", "pkg@file:/tmp/local.tgz"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := ServerInfo{
				Transport: "stdio", Command: "npx",
				Args:    []string{"-y", tc.arg},
				Enabled: true, Prewarm: true,
			}
			if got := ExtractNpxPackage(&s); got != "" {
				t.Errorf("ExtractNpxPackage(%q) = %q, want empty (unsafe spec must be rejected)",
					tc.arg, got)
			}
		})
	}
}

func TestExtractNpxPackage_AcceptsSafePackageSpecs(t *testing.T) {
	cases := []string{
		"package-name",
		"@scope/package-name",
		"@scope/package-name@1.2.3",
		"package@latest",
		"package@^1.0.0",
		"@modelcontextprotocol/server-github",
	}
	for _, arg := range cases {
		t.Run(arg, func(t *testing.T) {
			s := ServerInfo{
				Transport: "stdio", Command: "npx",
				Args:    []string{"-y", arg},
				Enabled: true, Prewarm: true,
			}
			if got := ExtractNpxPackage(&s); got != arg {
				t.Errorf("ExtractNpxPackage(%q) = %q, want %q",
					arg, got, arg)
			}
		})
	}
}

func TestExtractNpxPackage_NoPackageAfterYes_returnsEmpty(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{name: "only_minus_y", args: []string{"-y"}},
		{name: "only_long_yes", args: []string{"--yes"}},
		{name: "empty_args", args: []string{}},
		{name: "nil_args", args: nil},
		{name: "all_blank", args: []string{"", "  "}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := ServerInfo{
				Transport: "stdio", Command: "npx", Args: tc.args,
				Enabled: true, Prewarm: true,
			}
			if got := ExtractNpxPackage(&s); got != "" {
				t.Errorf("ExtractNpxPackage(args=%v) = %q, want empty",
					tc.args, got)
			}
		})
	}
}

// TestInstallOne_ACancelledInstallDoesNotWaitOnAPipeHoldingChild: npm's node children inherit the
// output pipe, so a head-only kill would leave installOne waiting out the child.
func TestInstallOne_ACancelledInstallDoesNotWaitOnAPipeHoldingChild(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	npm := writeFakeNpm(t, `sleep 30 &
echo $! > `+shellQuote(pidFile+".tmp")+`
mv `+shellQuote(pidFile+".tmp")+` `+shellQuote(pidFile)+`
sleep 30
`)
	var states []marotte.MCPPrewarmState
	p := NewRunner(t.Context(), fakeLister{servers: []ServerInfo{npxFor("a", "@scope/pkg")}})
	p.OnStatus = func(_ string, _ []string, s marotte.MCPPrewarmState) { states = append(states, s) }
	seed(p, "@scope/pkg", false, "a")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	done := make(chan struct{})
	go func() {
		defer close(done)
		p.installOne(ctx, npm, "@scope/pkg")
	}()
	// A fixed deadline can kill fake npm between its fork and its record, leaving the child
	// unknown, so the cancel comes only once the child is recorded.
	child := pidfile.Await(t, pidFile)
	t.Cleanup(func() { _ = syscall.Kill(child, syscall.SIGKILL) })
	cancel()
	start := time.Now()
	<-done
	elapsed := time.Since(start)

	if elapsed > installWaitDelay {
		t.Errorf("installOne returned %s after its cancel, want under the %s wait delay: the child held the pipe", elapsed, installWaitDelay)
	}
	if want := []marotte.MCPPrewarmState{marotte.MCPPrewarmInstalling, marotte.MCPPrewarmFailed}; !slices.Equal(states, want) {
		t.Errorf("states = %v, want %v", states, want)
	}
}

// npm exiting 0 with a child left behind installed the package.
func TestInstallOne_ALeftoverChildIsNoFailure(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	npm := writeFakeNpm(t, "sleep 60 &\necho $! > "+shellQuote(pidFile)+"\n")
	var states []marotte.MCPPrewarmState
	p := NewRunner(t.Context(), fakeLister{servers: []ServerInfo{npxFor("a", "@scope/pkg")}})
	p.OnStatus = func(_ string, _ []string, s marotte.MCPPrewarmState) { states = append(states, s) }
	seed(p, "@scope/pkg", false, "a")

	p.installOne(t.Context(), npm, "@scope/pkg")
	child := pidfile.Await(t, pidFile)
	t.Cleanup(func() { _ = syscall.Kill(child, syscall.SIGKILL) })

	if want := []marotte.MCPPrewarmState{marotte.MCPPrewarmInstalling, marotte.MCPPrewarmDone}; !slices.Equal(states, want) {
		t.Errorf("states = %v, want %v", states, want)
	}
}
