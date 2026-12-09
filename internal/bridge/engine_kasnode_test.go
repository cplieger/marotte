package bridge

import (
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/marotte/internal/kasnode"
	"github.com/cplieger/marotte/internal/testsupport/testhome"
)

const fakeLauncher = "/app/marotte"

// fixtureVersion is the active kiro-cli version kasNodeFixture's entry belongs to.
const fixtureVersion = "9.9.9"

// kasNodeFixture is a HOME whose data-dir runtime holds one complete entry with kiro-cli's extracted node (a script
// answering --version), and a kiro-cli embedding the node's hash before KIRO_KAS_NODE_PATH, as 3.0.0 does. It returns
// the cli and node paths. Not parallel: it sets HOME and swaps selfExecutable.
func kasNodeFixture(t *testing.T, version string) (cli, node string) {
	t.Helper()
	home := t.TempDir()
	testhome.SetVar(t, "HOME", home)
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("KIRO_RUNTIME_DIR", "")
	for _, name := range []string{kasnode.NodePathVar, kasnode.LaunchVar} {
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

func kasNodeEngine(t *testing.T, cli string, on bool) *Engine {
	t.Helper()
	e := NewEngine(cli, t.TempDir(), WithKiroVersion(fixtureVersion))
	e.lifecycleCtx = t.Context()
	e.highThroughput = on
	return e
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
		e := kasNodeEngine(t, cli, true)
		e.heapMiB = 4096
		env, _ := e.processEnv()
		want := []string{kasnode.NodePathVar + "=" + fakeLauncher, kasnode.LaunchVar + "=" + node}
		if got := launcherEnv(env); !slices.Equal(got, want) {
			t.Errorf("launcher variables = %q, want %q", got, want)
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
	})
	t.Run("off", func(t *testing.T) {
		t.Setenv(kasnode.LaunchVar, "/inherited/node")
		e := kasNodeEngine(t, cli, false)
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

// runtimeDirFixture moves kasNodeFixture's entry into a KIRO_RUNTIME_DIR, keeping its .complete marker only when
// complete is set. It returns the node.
func runtimeDirFixture(t *testing.T, dataNode string, complete bool) string {
	t.Helper()
	rt := t.TempDir()
	t.Setenv("KIRO_RUNTIME_DIR", rt)
	entry := filepath.Join(rt, fixtureVersion+"-0123456789abcdef")
	if err := os.Rename(filepath.Dir(dataNode), entry); err != nil {
		t.Fatal(err)
	}
	if !complete {
		if err := os.Remove(filepath.Join(entry, ".complete")); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(entry, "node")
}

// With KIRO_RUNTIME_DIR set kiro-cli runs the node of its entry there; the launch checks that node against the hash in
// the binary.
func TestProcessEnv_TheLauncherRunsTheRuntimeDirNode(t *testing.T) {
	t.Run("a complete entry", func(t *testing.T) {
		cli, dataNode := kasNodeFixture(t, kasnode.ValidatedNodeVersion)
		node := runtimeDirFixture(t, dataNode, true)
		logs := capture.Default(t)
		e := kasNodeEngine(t, cli, true)
		want := []string{kasnode.NodePathVar + "=" + fakeLauncher, kasnode.LaunchVar + "=" + node}
		if got := launcherEnv(mustProcessEnv(t, e)); !slices.Equal(got, want) {
			t.Errorf("launcher variables = %q, want %q", got, want)
		}
		if n := logs.CountLevel(slog.LevelWarn, "high throughput"); n != 0 {
			t.Errorf("%d high throughput warnings, want none", n)
		}
	})
	t.Run("an entry still unpacking", func(t *testing.T) {
		cli, dataNode := kasNodeFixture(t, kasnode.ValidatedNodeVersion)
		runtimeDirFixture(t, dataNode, false)
		logs := capture.Default(t)
		e := kasNodeEngine(t, cli, true)
		if got := launcherEnv(mustProcessEnv(t, e)); len(got) != 0 {
			t.Errorf("launcher variables = %q, want none before the entry is complete", got)
		}
		if !logs.AttrContains("starting without the high throughput optimizations", "reason", "has not extracted its node yet") {
			t.Error("the warning's reason does not say the node is not extracted yet")
		}
	})
	t.Run("another kiro-cli's entry", func(t *testing.T) {
		cli, dataNode := kasNodeFixture(t, kasnode.ValidatedNodeVersion)
		runtimeDirFixture(t, dataNode, true)
		if err := os.WriteFile(cli, []byte(strings.Repeat("a", 64)+kasnode.NodePathVar+"KIRO_KAS_SERVER_PATH"), 0o600); err != nil {
			t.Fatal(err)
		}
		cliNodeHashes.Lock()
		delete(cliNodeHashes.m, cli)
		cliNodeHashes.Unlock()
		logs := capture.Default(t)
		e := kasNodeEngine(t, cli, true)
		if got := launcherEnv(mustProcessEnv(t, e)); len(got) != 0 {
			t.Errorf("launcher variables = %q, want none for a node this kiro-cli does not bundle", got)
		}
		if !logs.AttrContains("starting without the high throughput optimizations", "reason", "is the node this kiro-cli bundles") {
			t.Error("the warning's reason does not say the node is not this kiro-cli's")
		}
		if logs.AttrContains("starting without the high throughput optimizations", "reason", "node.sha256") {
			t.Error("the warning's reason quotes a node.sha256, which no runtime entry has")
		}
	})
}

// Each failed check starts the stock engine and logs one WARN naming why.
func TestProcessEnv_AFailedCheckStartsTheStockEngine(t *testing.T) {
	for _, tc := range []struct {
		name    string
		version string
		mutate  func(t *testing.T, cli, node string)
		reason  []string
		forbid  []string
	}{
		{
			name: "another node version", version: "v24.11.0",
			reason: []string{"v24.11.0", kasnode.ValidatedNodeVersion},
		},
		{
			name: "a node kiro-cli did not extract", version: kasnode.ValidatedNodeVersion,
			mutate: func(t *testing.T, _, node string) {
				writeNode(t, node, []byte("#!/bin/sh\necho "+kasnode.ValidatedNodeVersion+"\n# patched\n"))
			},
			reason: []string{"is the node this kiro-cli bundles"},
			forbid: []string{"node.sha256", "/node", "has not extracted"},
		},
		{
			name: "no node extracted yet", version: kasnode.ValidatedNodeVersion,
			mutate: func(t *testing.T, _, node string) {
				if err := os.Remove(filepath.Join(filepath.Dir(node), ".complete")); err != nil {
					t.Fatal(err)
				}
			},
			reason: []string{"has not extracted its node yet"},
		},
		{
			name: "a kiro-cli with no node hash", version: kasnode.ValidatedNodeVersion,
			mutate: func(t *testing.T, cli, _ string) {
				if err := os.WriteFile(cli, []byte("KIRO_KAS_SERVER_PATH"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			reason: []string{"cannot read the node hash"},
		},
		{
			name: "an operator's own KIRO_KAS_NODE_PATH", version: kasnode.ValidatedNodeVersion,
			mutate: func(t *testing.T, _, _ string) { t.Setenv(kasnode.NodePathVar, "/opt/s3cr3t-node") },
			reason: []string{kasnode.NodePathVar, "is already set"},
			forbid: []string{"s3cr3t"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cli, node := kasNodeFixture(t, tc.version)
			if tc.mutate != nil {
				tc.mutate(t, cli, node)
			}
			logs := capture.Default(t)
			e := kasNodeEngine(t, cli, true)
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

// A start spares another version's entry while a kiro-cli of that version runs, so the runtime can hold two complete
// entries: the launch runs the active version's entry, whichever its name sorts, and never another version's, which
// this start prunes even when its node is the same.
func TestProcessEnv_TheLauncherPicksTheEntryHoldingTheBundledNode(t *testing.T) {
	spare := func(t *testing.T, node string) {
		t.Helper()
		runtimeEntryNode(t, filepath.Join(filepath.Dir(filepath.Dir(node)), "3.9.0-1111111111111111"),
			[]byte("#!/bin/sh\necho v22.0.0\n"))
	}
	t.Run("the second-named entry holds it", func(t *testing.T) {
		cli, node := kasNodeFixture(t, kasnode.ValidatedNodeVersion)
		spare(t, node)
		logs := capture.Default(t)
		e := kasNodeEngine(t, cli, true)
		want := []string{kasnode.NodePathVar + "=" + fakeLauncher, kasnode.LaunchVar + "=" + node}
		if got := launcherEnv(mustProcessEnv(t, e)); !slices.Equal(got, want) {
			t.Errorf("launcher variables = %q, want %q", got, want)
		}
		if n := logs.CountLevel(slog.LevelWarn, "high throughput"); n != 0 {
			t.Errorf("%d high throughput warnings, want none", n)
		}
	})
	t.Run("no entry holds it", func(t *testing.T) {
		cli, node := kasNodeFixture(t, kasnode.ValidatedNodeVersion)
		spare(t, node)
		writeNode(t, node, []byte("#!/bin/sh\necho "+kasnode.ValidatedNodeVersion+"\n# patched\n"))
		logs := capture.Default(t)
		e := kasNodeEngine(t, cli, true)
		if got := launcherEnv(mustProcessEnv(t, e)); len(got) != 0 {
			t.Errorf("launcher variables = %q, want none for a node this kiro-cli does not bundle", got)
		}
		if !logs.AttrContains("starting without the high throughput optimizations", "reason", "is the node this kiro-cli bundles") {
			t.Error("the warning's reason does not say no extracted node is this kiro-cli's")
		}
		if logs.AttrContains("starting without the high throughput optimizations", "reason", "has not extracted") {
			t.Error("the warning's reason says kiro-cli has not extracted its node, but two entries hold one")
		}
	})
	t.Run("only another version's entry holds the same node", func(t *testing.T) {
		cli, node := kasNodeFixture(t, kasnode.ValidatedNodeVersion)
		entry := filepath.Dir(node)
		if err := os.Rename(entry, filepath.Join(filepath.Dir(entry), "3.10.0-2222222222222222")); err != nil {
			t.Fatal(err)
		}
		logs := capture.Default(t)
		e := kasNodeEngine(t, cli, true)
		if got := launcherEnv(mustProcessEnv(t, e)); len(got) != 0 {
			t.Errorf("launcher variables = %q, want none: the only entry is another version's, which this start prunes", got)
		}
		if !logs.AttrContains("starting without the high throughput optimizations", "reason", "has not extracted its node yet") {
			t.Error("the warning's reason does not say the active version's node is not extracted yet")
		}
	})
	t.Run("an unknown active version", func(t *testing.T) {
		cli, _ := kasNodeFixture(t, kasnode.ValidatedNodeVersion)
		logs := capture.Default(t)
		e := kasNodeEngine(t, cli, true)
		e.kiroVersion = ""
		if got := launcherEnv(mustProcessEnv(t, e)); len(got) != 0 {
			t.Errorf("launcher variables = %q, want none without the active version", got)
		}
		if !logs.AttrContains("starting without the high throughput optimizations", "reason", "version is unknown") {
			t.Error("the warning's reason does not say the active version is unknown")
		}
	})
}
