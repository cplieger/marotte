package bridge

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/cplieger/marotte/internal/kasnode"
	"github.com/cplieger/marotte/internal/kirorelease"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/pathless"
)

// selfExecutable is the launcher KIRO_KAS_NODE_PATH names: marotte's own binary, which main re-executes as node
// (kasnode.Exec). A var for tests.
var selfExecutable = os.Executable

// serverPathVar names the agent server kiro-cli runs, outside its runtime entry when set.
const serverPathVar = "KIRO_KAS_SERVER_PATH"

// cliNodeHashes caches kasnode.EmbeddedNodeHash per kiro-cli path: an installed version's binary never changes
// in place, and the scan reads about 220 MB.
var cliNodeHashes = struct {
	m map[string]string
	sync.Mutex
}{m: map[string]string{}}

// withKASNodeLauncher names the high throughput launcher in env when the setting is on and the checks that need no
// runtime entry pass, and returns the node flags the launch adds (nil without the launcher). kiro-cli extracts its
// runtime entry after this, at its own start, so the launcher checks the node it extracted and reports a failed check
// on stderr (noteLauncherFallback). A failed check here starts kiro-cli's stock engine. An engine that signs in with an
// API key runs on the launcher in every case, which keeps the key from what the engine starts (withKeyLauncher).
func (e *Engine) withKASNodeLauncher(env []string) (out, nodeArgs []string, err error) {
	env = slices.DeleteFunc(env, func(kv string) bool {
		return strings.HasPrefix(kv, kasnode.LaunchVar+"=") || strings.HasPrefix(kv, kasnode.HeapLimitVar+"=") ||
			strings.HasPrefix(kv, kasnode.CacheVar+"=")
	})
	if !e.highThroughput {
		out, err = withKeyLauncher(env)
		return out, nil, err
	}
	launcher, want, code, reason := e.kasNodeLaunch(env)
	if code != "" {
		e.throughputOff(code, reason)
		out, err = withKeyLauncher(env)
		return out, nil, err
	}
	env = append(env, kasnode.NodePathVar+"="+launcher, kasnode.LaunchVar+"="+want)
	if e.stateDir != "" {
		if dir, err := kasnode.PrepareCompileCache(e.stateDir); err != nil {
			slog.Warn("engine: starting without the compile cache", "generation", e.generation, "error", err)
		} else {
			env = append(env, kasnode.CacheVar+"="+dir)
		}
	}
	return env, slices.Clone(kasnode.Flags), nil
}

// errKeyUnguarded refuses a start whose node is not ours to choose: every command of the agent would get the key.
var errKeyUnguarded = errors.New("marotte does not start the agent engine with the API key while " + kasnode.NodePathVar + " or " +
	serverPathVar + " is set in its environment, because every command of the agent would get the key; remove the variable, or log out and sign in with an account")

// withKeyLauncher names the launcher in env for the key alone, when env has one.
func withKeyLauncher(env []string) ([]string, error) {
	if _, keyed := envValue(env, kirorelease.KiroAPIKeyVar); !keyed {
		return env, nil
	}
	for _, name := range []string{kasnode.NodePathVar, serverPathVar} {
		if _, set := envValue(env, name); set {
			return nil, errKeyUnguarded
		}
	}
	launcher, err := selfExecutable()
	if err != nil {
		return nil, fmt.Errorf("cannot locate marotte's own binary, which keeps the API key from the agent's commands: %w", err)
	}
	return append(env, kasnode.NodePathVar+"="+launcher, kasnode.LaunchVar+"="+kasnode.Stock), nil
}

// kasNodeLaunch returns the launcher and the hash of the node kiro-cli bundles, which the launcher checks the node
// kiro-cli extracted against, or why the launcher must not be used.
func (e *Engine) kasNodeLaunch(env []string) (launcher, want string, code marotte.ThroughputOff, reason string) {
	if _, ok := envValue(env, kasnode.NodePathVar); ok {
		return "", "", marotte.ThroughputOffNodePathSet, kasnode.NodePathVar + " is already set in marotte's environment"
	}
	if _, ok := envValue(env, serverPathVar); ok {
		return "", "", marotte.ThroughputOffServerPathSet, serverPathVar +
			" is set in marotte's environment, so the agent server is not in kiro-cli's runtime and kiro-cli's node cannot be located"
	}
	want, err := cliNodeHash(e.cliPath)
	if err != nil {
		return "", "", marotte.ThroughputOffCLIUnreadable,
			fmt.Sprintf("cannot read the node hash in kiro-cli: %v", pathless.Cause(err))
	}
	launcher, err = selfExecutable()
	if err != nil {
		return "", "", marotte.ThroughputOffNoLauncher, fmt.Sprintf("cannot locate marotte's own binary: %v", err)
	}
	return launcher, want, "", ""
}

// noteLauncherFallback takes the launcher's line saying it ran kiro-cli's node without the flags
// (kasnode.ParseFallback). Only the first counts, and only while this generation's node args carry the flags. The
// launcher writes it before node starts, so before the agent server can answer initialize: recordStderrLine passes
// only lines written before that answer, and the same prefix from another writer later is not the launcher's.
func (e *Engine) noteLauncherFallback(line string) {
	f, detail, ok := kasnode.ParseFallback(line)
	if !ok {
		return
	}
	e.mu.Lock()
	named := slices.Contains(e.nodeArgs, kasnode.Flags[0])
	if named {
		e.nodeArgs = slices.DeleteFunc(slices.Clone(e.nodeArgs), func(a string) bool {
			return slices.Contains(kasnode.Flags, a)
		})
	}
	e.mu.Unlock()
	if !named {
		return
	}
	var code marotte.ThroughputOff
	switch f {
	case kasnode.NodeUnverified:
		code = marotte.ThroughputOffNodeUnverified
	case kasnode.NodeVersion:
		code = marotte.ThroughputOffNodeVersion
	}
	e.throughputOff(code, logsafe.Field(detail))
}

// throughputOff reports why this generation runs without the high throughput optimizations its setting asks for.
func (e *Engine) throughputOff(code marotte.ThroughputOff, reason string) {
	slog.Warn("engine: starting without the high throughput optimizations",
		"generation", e.generation, "code", string(code), "reason", reason)
	if e.onThroughputOff != nil {
		e.onThroughputOff(code)
	}
}

func cliNodeHash(cliPath string) (string, error) {
	cliNodeHashes.Lock()
	h, ok := cliNodeHashes.m[cliPath]
	cliNodeHashes.Unlock()
	if ok {
		return h, nil
	}
	f, err := os.Open(cliPath)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h, err = kasnode.EmbeddedNodeHash(f)
	if err != nil {
		return "", err
	}
	cliNodeHashes.Lock()
	cliNodeHashes.m[cliPath] = h
	cliNodeHashes.Unlock()
	return h, nil
}

// envValue is env's last value for name, as os/exec resolves a repeated key.
func envValue(env []string, name string) (string, bool) {
	value, found := "", false
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, name+"="); ok {
			value, found = v, true
		}
	}
	return value, found
}
