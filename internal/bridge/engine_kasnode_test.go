package bridge

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/marotte/internal/kasnode"
	"github.com/cplieger/marotte/internal/kirorelease"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport/testhome"
)

const fakeLauncher = "/app/marotte"

// fixtureVersion is the kiro-cli version kasNodeFixture's entry belongs to.
const fixtureVersion = "9.9.9"

// kasNodeFixture is a HOME whose data-dir runtime holds one complete entry with kiro-cli's extracted node (a script
// answering --version), and a kiro-cli embedding the node's hash before KIRO_KAS_NODE_PATH, as 3.0.0 does. It returns
// the cli and node paths. Not parallel: it sets HOME and the launcher variables and swaps selfExecutable.
func kasNodeFixture(t *testing.T, version string) (cli, node string) {
	t.Helper()
	home := t.TempDir()
	testhome.SetVar(t, "HOME", home)
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("KIRO_RUNTIME_DIR", "")
	for _, name := range []string{kasnode.NodePathVar, kasnode.LaunchVar, serverPathVar} {
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	prev := selfExecutable
	selfExecutable = func() (string, error) { return fakeLauncher, nil }
	t.Cleanup(func() { selfExecutable = prev })

	script := []byte("#!/bin/sh\necho " + version + "\n")
	node = runtimeEntryNode(t, filepath.Join(home, ".local", "share", "kiro-cli", "runtime", fixtureVersion+"-0000000000000000"), script)
	sum := sha256.Sum256(script)
	hash := hex.EncodeToString(sum[:])
	cli = filepath.Join(t.TempDir(), "kiro-cli")
	if err := os.WriteFile(cli, []byte("\x7fELF..."+hash+kasnode.NodePathVar+"KIRO_KAS_SERVER_PATH"), 0o600); err != nil {
		t.Fatal(err)
	}
	return cli, node
}

// runtimeEntryNode lays out a complete runtime entry at dir whose node is script, and returns the node.
func runtimeEntryNode(t *testing.T, dir string, script []byte) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	node := filepath.Join(dir, "node")
	writeNode(t, node, script)
	if err := os.WriteFile(filepath.Join(dir, ".complete"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return node
}

// writeNode writes an executable under ForkLock, so no concurrent fork inherits its write descriptor (ETXTBSY).
func writeNode(t *testing.T, node string, script []byte) {
	t.Helper()
	syscall.ForkLock.RLock()
	err := os.WriteFile(node, script, 0o700)
	syscall.ForkLock.RUnlock()
	if err != nil {
		t.Fatal(err)
	}
}

// kasNodeEngine is an engine on cli with the setting on or off.
func kasNodeEngine(t *testing.T, cli string, on bool) *Engine {
	t.Helper()
	e, _ := kasNodeEngineReports(t, cli, on)
	return e
}

// kasNodeEngineReports is kasNodeEngine with the codes its WithThroughputHook receives.
func kasNodeEngineReports(t *testing.T, cli string, on bool) (*Engine, *[]marotte.ThroughputOff) {
	t.Helper()
	var reports []marotte.ThroughputOff
	e := NewEngine(cli, t.TempDir(), WithThroughputHook(func(c marotte.ThroughputOff) { reports = append(reports, c) }))
	e.lifecycleCtx = t.Context()
	e.highThroughput = on
	return e, &reports
}

// nodeHash is the sha256 of node, the hash kasNodeFixture's kiro-cli embeds.
func nodeHash(t *testing.T, node string) string {
	t.Helper()
	h, err := kasnode.FileSHA256(node)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func launcherEnv(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		return !strings.HasPrefix(kv, kasnode.NodePathVar+"=") && !strings.HasPrefix(kv, kasnode.LaunchVar+"=")
	})
}

func TestProcessEnv_TheSettingNamesTheLauncher(t *testing.T) {
	cli, node := kasNodeFixture(t, kasnode.ValidatedNodeVersion)
	t.Setenv(nodeOptionsVar, "--max-semi-space-size=64")
	logs := capture.Default(t)

	t.Run("on", func(t *testing.T) {
		e, reports := kasNodeEngineReports(t, cli, true)
		e.heapMiB = 4096
		env, _ := e.processEnv()
		want := []string{kasnode.NodePathVar + "=" + fakeLauncher, kasnode.LaunchVar + "=" + nodeHash(t, node)}
		if got := launcherEnv(env); !slices.Equal(got, want) {
			t.Errorf("launcher variables = %q, want %q: the launcher checks kiro-cli's node against its hash", got, want)
		}
		if want := append(slices.Clone(kasnode.Flags), "--max-old-space-size=4096"); !slices.Equal(e.nodeArgs, want) {
			t.Errorf("nodeArgs = %q, want %q", e.nodeArgs, want)
		}
		if v, _ := envValue(env, kasnode.HeapLimitVar); v != "4096" {
			t.Errorf("%s = %q, want 4096 for the launcher", kasnode.HeapLimitVar, v)
		}
		// The flags and the heap limit ride the launcher's argv; NODE_OPTIONS, which every program the agent runs
		// inherits, stays as inherited.
		if opts, _ := envValue(env, nodeOptionsVar); opts != "--max-semi-space-size=64" {
			t.Errorf("NODE_OPTIONS = %q, want the inherited value only", opts)
		}
		for _, kv := range env {
			if strings.Contains(kv, "--experimental-async-context-frame") {
				t.Errorf("the engine environment carries %q; every program the agent runs would inherit it", kv)
			}
		}
		if len(*reports) != 0 {
			t.Errorf("throughput reports = %q, want none when every check passes", *reports)
		}
	})
	t.Run("off", func(t *testing.T) {
		t.Setenv(kasnode.LaunchVar, "inherited")
		e, reports := kasNodeEngineReports(t, cli, false)
		e.heapMiB = 4096
		env, _ := e.processEnv()
		if got := launcherEnv(env); len(got) != 0 {
			t.Errorf("launcher variables = %q, want none: off is kiro-cli's stock launch", got)
		}
		// kiro-cli starts node itself, so NODE_OPTIONS is the only way in.
		if opts, _ := envValue(env, nodeOptionsVar); opts != "--max-semi-space-size=64 --max-old-space-size=4096" {
			t.Errorf("NODE_OPTIONS = %q, want the inherited value and the heap limit", opts)
		}
		if e.nodeArgs != nil {
			t.Errorf("nodeArgs = %q, want nil", e.nodeArgs)
		}
		if len(*reports) != 0 {
			t.Errorf("throughput reports = %q, want none with the setting off", *reports)
		}
	})
	t.Run("on with no heap limit", func(t *testing.T) {
		t.Setenv(kasnode.HeapLimitVar, "2048")
		e := kasNodeEngine(t, cli, true)
		env, _ := e.processEnv()
		if v, ok := envValue(env, kasnode.HeapLimitVar); ok {
			t.Errorf("%s = %q, want unset with no limit configured", kasnode.HeapLimitVar, v)
		}
		if !slices.Equal(e.nodeArgs, kasnode.Flags) {
			t.Errorf("nodeArgs = %q, want kasnode.Flags %q", e.nodeArgs, kasnode.Flags)
		}
	})
	if n := logs.CountLevel(slog.LevelWarn, "high throughput"); n != 0 {
		t.Errorf("%d high throughput warnings, want none when every check passes", n)
	}
}

// kiro-cli extracts its runtime entry at its own start, after processEnv ran, so a start with no entry yet (a first
// start, or one after another version's start pruned it) still names the launcher, which checks the node kiro-cli
// extracted.
func TestProcessEnv_AStartBeforeKiroCLIExtractsItsNodeNamesTheLauncher(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(t *testing.T, node string)
	}{
		{name: "no entry", mutate: func(t *testing.T, node string) {
			if err := os.RemoveAll(filepath.Dir(node)); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "an entry still unpacking", mutate: func(t *testing.T, node string) {
			if err := os.Remove(filepath.Join(filepath.Dir(node), ".complete")); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cli, node := kasNodeFixture(t, kasnode.ValidatedNodeVersion)
			tc.mutate(t, node)
			logs := capture.Default(t)
			e := kasNodeEngine(t, cli, true)
			env := mustProcessEnv(t, e)
			if v, _ := envValue(env, kasnode.NodePathVar); v != fakeLauncher {
				t.Errorf("%s = %q, want the launcher %q", kasnode.NodePathVar, v, fakeLauncher)
			}
			if _, ok := envValue(env, kasnode.LaunchVar); !ok {
				t.Errorf("%s is unset, want it set for the launcher", kasnode.LaunchVar)
			}
			if !slices.Equal(e.nodeArgs, kasnode.Flags) {
				t.Errorf("nodeArgs = %q, want kasnode.Flags %q", e.nodeArgs, kasnode.Flags)
			}
			if n := logs.CountLevel(slog.LevelWarn, "high throughput"); n != 0 {
				t.Errorf("%d high throughput warnings, want none before kiro-cli extracted its node", n)
			}
		})
	}
}

// Node ranks a NODE_OPTIONS heap percentage above a heap size on its argv, so the limit then goes into NODE_OPTIONS,
// replacing the percentage, as it does without the launcher.
func TestProcessEnv_AnInheritedHeapPercentageKeepsTheLimitInNodeOptions(t *testing.T) {
	cli, _ := kasNodeFixture(t, kasnode.ValidatedNodeVersion)
	t.Setenv(nodeOptionsVar, "--max-old-space-size-percentage=50 --trace-warnings")
	e := kasNodeEngine(t, cli, true)
	e.heapMiB = 4096
	env, _ := e.processEnv()
	if opts, _ := envValue(env, nodeOptionsVar); opts != "--trace-warnings --max-old-space-size=4096" {
		t.Errorf("NODE_OPTIONS = %q, want the percentage replaced by the limit", opts)
	}
	if v, ok := envValue(env, kasnode.HeapLimitVar); ok {
		t.Errorf("%s = %q, want unset: the limit is in NODE_OPTIONS", kasnode.HeapLimitVar, v)
	}
	if !slices.Equal(e.nodeArgs, kasnode.Flags) {
		t.Errorf("nodeArgs = %q, want kasnode.Flags %q", e.nodeArgs, kasnode.Flags)
	}
}

// Each failed check that needs no runtime entry starts the stock engine, logs one WARN naming why and reports its code.
func TestProcessEnv_AFailedCheckStartsTheStockEngine(t *testing.T) {
	for _, tc := range []struct {
		mutate func(t *testing.T, cli string)
		name   string
		code   marotte.ThroughputOff
		reason []string
		forbid []string
	}{
		{
			name: "a kiro-cli with no node hash", code: marotte.ThroughputOffCLIUnreadable,
			mutate: func(t *testing.T, cli string) {
				if err := os.WriteFile(cli, []byte("KIRO_KAS_SERVER_PATH"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			reason: []string{"cannot read the node hash"},
		},
		{
			name: "an operator's own KIRO_KAS_NODE_PATH", code: marotte.ThroughputOffNodePathSet,
			mutate: func(t *testing.T, _ string) { t.Setenv(kasnode.NodePathVar, "/opt/s3cr3t-node") },
			reason: []string{kasnode.NodePathVar, "is already set"},
			forbid: []string{"s3cr3t"},
		},
		{
			// kiro-cli then runs that server on its entry's node, which no argument names.
			name: "an operator's own KIRO_KAS_SERVER_PATH", code: marotte.ThroughputOffServerPathSet,
			mutate: func(t *testing.T, _ string) { t.Setenv(serverPathVar, "/opt/s3cr3t-server.js") },
			reason: []string{serverPathVar, "is set"},
			forbid: []string{"s3cr3t"},
		},
		{
			name: "marotte's own binary cannot be located", code: marotte.ThroughputOffNoLauncher,
			mutate: func(t *testing.T, _ string) {
				selfExecutable = func() (string, error) { return "", errors.New("no /proc/self/exe") }
			},
			reason: []string{"cannot locate marotte's own binary"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cli, _ := kasNodeFixture(t, kasnode.ValidatedNodeVersion)
			cliNodeHashes.Lock()
			delete(cliNodeHashes.m, cli)
			cliNodeHashes.Unlock()
			tc.mutate(t, cli)
			logs := capture.Default(t)
			e, reports := kasNodeEngineReports(t, cli, true)
			env, _ := e.processEnv()
			if v, ok := envValue(env, kasnode.LaunchVar); ok {
				t.Errorf("%s = %q, want unset: the check failed", kasnode.LaunchVar, v)
			}
			if v, _ := envValue(env, kasnode.NodePathVar); v == fakeLauncher {
				t.Errorf("%s names the launcher, want kiro-cli's own node", kasnode.NodePathVar)
			}
			if e.nodeArgs != nil {
				t.Errorf("nodeArgs = %q, want nil", e.nodeArgs)
			}
			if !slices.Equal(*reports, []marotte.ThroughputOff{tc.code}) {
				t.Errorf("throughput reports = %q, want [%s]", *reports, tc.code)
			}
			if n := logs.CountLevel(slog.LevelWarn, "starting without the high throughput optimizations"); n != 1 {
				t.Fatalf("%d warnings, want one", n)
			}
			for _, sub := range tc.reason {
				if !logs.AttrContains("starting without the high throughput optimizations", "reason", sub) {
					t.Errorf("the warning's reason does not name %q", sub)
				}
			}
			reason, _ := logs.AttrValue("starting without the high throughput optimizations", "reason")
			for _, sub := range tc.forbid {
				if strings.Contains(reason, sub) {
					t.Errorf("the warning's reason %q quotes %q", reason, sub)
				}
			}
		})
	}
}

// launcherFallbackPrefix opens the line kasnode.Exec writes to kiro-cli's stderr when it ran the node without the
// flags; kasnode's TestLaunch_AFailedCheckRunsTheNodeAsKiroCLIWould binds the launcher's line to kasnode.ParseFallback.
const launcherFallbackPrefix = "marotte: kiro-cli's node runs without the high throughput optimizations: "

var launcherFallbackLine = launcherFallbackPrefix + "node_version: kiro-cli's node is v24.11.0, but the optimizations " +
	"were validated on " + kasnode.ValidatedNodeVersion + " only"

// The launcher checks the node kiro-cli extracted and says on stderr when it ran it without the flags: the engine then
// drops the flags from its node args, logs one WARN and reports the code once.
func TestEngine_TheLauncherFallbackLineTurnsTheOptimizationsOff(t *testing.T) {
	for _, tc := range []struct {
		line, detail string
		code         marotte.ThroughputOff
	}{
		{line: launcherFallbackLine, detail: "v24.11.0", code: marotte.ThroughputOffNodeVersion},
		{
			line:   launcherFallbackPrefix + "node_unverified: kiro-cli's node is not the node it bundles",
			detail: "not the node it bundles", code: marotte.ThroughputOffNodeUnverified,
		},
	} {
		t.Run(string(tc.code), func(t *testing.T) {
			cli, _ := kasNodeFixture(t, kasnode.ValidatedNodeVersion)
			logs := capture.Default(t)
			e, reports := kasNodeEngineReports(t, cli, true)
			e.heapMiB = 2048
			mustProcessEnv(t, e)
			e.recordStderrLine([]byte(tc.line), true)
			e.recordStderrLine([]byte(tc.line), true)
			if want := []string{"--max-old-space-size=2048"}; !slices.Equal(e.nodeArgs, want) {
				t.Errorf("nodeArgs = %q, want %q: the heap limit stays on argv, the flags do not", e.nodeArgs, want)
			}
			if want := []marotte.ThroughputOff{tc.code}; !slices.Equal(*reports, want) {
				t.Errorf("throughput reports = %q, want %q once", *reports, want)
			}
			if n := logs.CountLevel(slog.LevelWarn, "starting without the high throughput optimizations"); n != 1 {
				t.Errorf("%d warnings, want one", n)
			}
			if !logs.AttrContains("starting without the high throughput optimizations", "reason", tc.detail) {
				t.Error("the warning's reason does not carry the launcher's detail")
			}
		})
	}
	t.Run("no launcher", func(t *testing.T) {
		cli, _ := kasNodeFixture(t, kasnode.ValidatedNodeVersion)
		e, reports := kasNodeEngineReports(t, cli, false)
		mustProcessEnv(t, e)
		e.recordStderrLine([]byte(launcherFallbackLine), true)
		if len(*reports) != 0 {
			t.Errorf("throughput reports = %q, want none: this engine named no launcher", *reports)
		}
	})
	t.Run("another line", func(t *testing.T) {
		cli, _ := kasNodeFixture(t, kasnode.ValidatedNodeVersion)
		e, reports := kasNodeEngineReports(t, cli, true)
		mustProcessEnv(t, e)
		e.recordStderrLine([]byte("kas exit code=1 reason="+launcherFallbackLine), true)
		if len(*reports) != 0 || !slices.Equal(e.nodeArgs, kasnode.Flags) {
			t.Errorf("reports = %q, nodeArgs = %q; want none and the flags kept for a line that only quotes it",
				*reports, e.nodeArgs)
		}
	})
	t.Run("a line after the initialize reply", func(t *testing.T) {
		cli, _ := kasNodeFixture(t, kasnode.ValidatedNodeVersion)
		e, reports := kasNodeEngineReports(t, cli, true)
		mustProcessEnv(t, e)
		e.recordStderrLine([]byte(launcherFallbackLine), false)
		if len(*reports) != 0 || !slices.Equal(e.nodeArgs, kasnode.Flags) {
			t.Errorf("reports = %q, nodeArgs = %q; want none and the flags kept: the launcher writes before node starts",
				*reports, e.nodeArgs)
		}
	})
	t.Run("an unsafe detail", func(t *testing.T) {
		cli, _ := kasNodeFixture(t, kasnode.ValidatedNodeVersion)
		logs := capture.Default(t)
		e, _ := kasNodeEngineReports(t, cli, true)
		mustProcessEnv(t, e)
		e.recordStderrLine([]byte(launcherFallbackPrefix+"node_version: \x1b[2J"+strings.Repeat("v", 4096)), true)
		reason, _ := logs.AttrValue("starting without the high throughput optimizations", "reason")
		if strings.ContainsRune(reason, '\x1b') || len(reason) >= 2*logsafe.MaxFieldBytes {
			t.Errorf("the warning's reason is %d bytes and keeps its escape (%t); want it sanitised and capped near %d bytes",
				len(reason), strings.ContainsRune(reason, '\x1b'), logsafe.MaxFieldBytes)
		}
	})
}

// The launcher is what keeps the key from the agent's commands, so an engine with a key never starts without it.
func TestProcessEnv_AnAPIKeyAlwaysRunsOnTheLauncher(t *testing.T) {
	cli, _ := kasNodeFixture(t, kasnode.ValidatedNodeVersion)
	key := kirorelease.KiroAPIKeyVar + "=made-up-key"
	stock := []string{kasnode.NodePathVar + "=" + fakeLauncher, kasnode.LaunchVar + "=" + kasnode.Stock}
	unreadable := filepath.Join(t.TempDir(), "kiro-cli")
	for name, tc := range map[string]struct {
		cli  string
		on   bool
		set  string
		want []string
	}{
		"optimizations off":             {cli: cli, want: stock},
		"a kiro-cli that names no node": {cli: unreadable, on: true, want: stock},
		"a node of the container":       {cli: cli, on: true, set: kasnode.NodePathVar},
		"a server of the container":     {cli: cli, set: serverPathVar},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.set != "" {
				t.Setenv(tc.set, "/elsewhere")
			}
			e := kasNodeEngine(t, tc.cli, tc.on)
			e.extraEnv = []string{key}
			env, err := e.processEnv()
			if tc.want == nil {
				if !errors.Is(err, errKeyUnguarded) {
					t.Errorf("processEnv = %v, want the refusal", err)
				}
				return
			}
			if got := launcherEnv(env); err != nil || !slices.Equal(got, tc.want) {
				t.Errorf("launcher variables = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}
