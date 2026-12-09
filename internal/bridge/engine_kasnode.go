package bridge

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cplieger/marotte/internal/kasnode"
	"github.com/cplieger/marotte/internal/pathless"
	"github.com/cplieger/marotte/internal/workspace"
)

// selfExecutable is the launcher KIRO_KAS_NODE_PATH names: marotte's own binary, which main re-executes as node
// (kasnode.Exec). A var for tests.
var selfExecutable = os.Executable

// nodeVersionBudget bounds `node --version`, which answers in well under a second.
const nodeVersionBudget = 10 * time.Second

// cliNodeHashes caches kasnode.EmbeddedNodeHash per kiro-cli path: an installed version's binary never changes
// in place, and the scan reads about 220 MB.
var cliNodeHashes = struct {
	m map[string]string
	sync.Mutex
}{m: map[string]string{}}

// withKASNodeLauncher adds the high throughput launcher to env when the setting is on and every check passes, and
// returns the node flags the launch adds (nil without the launcher). A failed check starts kiro-cli's stock engine
// with one WARN naming why; the next start checks again.
func (e *Engine) withKASNodeLauncher(env []string) (out, nodeArgs []string) {
	env = slices.DeleteFunc(env, func(kv string) bool {
		return strings.HasPrefix(kv, kasnode.LaunchVar+"=") || strings.HasPrefix(kv, kasnode.HeapLimitVar+"=") ||
			strings.HasPrefix(kv, kasnode.CacheVar+"=")
	})
	if !e.highThroughput {
		return env, nil
	}
	launcher, node, reason := e.kasNodeLaunch(env)
	if reason != "" {
		slog.Warn("engine: starting without the high throughput optimizations",
			"generation", e.generation, "reason", reason)
		return env, nil
	}
	env = append(env, kasnode.NodePathVar+"="+launcher, kasnode.LaunchVar+"="+node)
	if e.stateDir != "" {
		if dir, err := kasnode.PrepareCompileCache(e.stateDir); err != nil {
			slog.Warn("engine: starting without the compile cache", "generation", e.generation, "error", err)
		} else {
			env = append(env, kasnode.CacheVar+"="+dir)
		}
	}
	return env, slices.Clone(kasnode.Flags)
}

// kasNodeLaunch returns the launcher and the node it runs, or why the launcher must not be used. The node is the node
// of the active kiro-cli version's runtime entry (workspace.KASLookup.Entries), checked against the hash embedded in
// the binary, and must report kasnode.ValidatedNodeVersion. Another version's entry is never used, even with the
// same node: this start prunes it.
func (e *Engine) kasNodeLaunch(env []string) (launcher, node, reason string) {
	if _, ok := envValue(env, kasnode.NodePathVar); ok {
		return "", "", kasnode.NodePathVar + " is already set in marotte's environment"
	}
	if e.kiroVersion == "" {
		return "", "", "the active kiro-cli version is unknown (marotte does not manage this kiro-cli), so its node cannot be located"
	}
	lookup := kasLookup(env)
	if len(lookup.Roots()) == 0 {
		return "", "", "neither an absolute KIRO_RUNTIME_DIR, HOME nor XDG_DATA_HOME is set, so kiro-cli's node cannot be located"
	}
	want, err := cliNodeHash(e.cliPath)
	if err != nil {
		return "", "", fmt.Sprintf("cannot read the node hash in kiro-cli: %v", pathless.Cause(err))
	}
	node, reason = bundledNode(lookup.Entries(e.kiroVersion), want)
	if reason != "" {
		return "", "", reason
	}
	version, err := nodeVersion(e.lifecycleCtx, node)
	if err != nil {
		return "", "", err.Error()
	}
	if version != kasnode.ValidatedNodeVersion {
		return "", "", fmt.Sprintf("kiro-cli's node is %s, but the optimizations were validated on %s only",
			version, kasnode.ValidatedNodeVersion)
	}
	launcher, err = selfExecutable()
	if err != nil {
		return "", "", fmt.Sprintf("cannot locate marotte's own binary: %v", err)
	}
	return launcher, node, ""
}

// bundledNode is the node of the first entry whose file hash is want, or why there is none.
func bundledNode(entries []workspace.KASRuntime, want string) (node, reason string) {
	var hashErr error
	extracted := false
	for _, rt := range entries {
		if rt.Node == "" {
			continue
		}
		extracted = true
		got, err := kasnode.FileSHA256(rt.Node)
		if err == nil && got == want {
			return rt.Node, ""
		}
		if err != nil && hashErr == nil {
			hashErr = err
		}
	}
	switch {
	case !extracted:
		return "", "kiro-cli has not extracted its node yet; the next engine start checks again"
	case hashErr != nil:
		return "", fmt.Sprintf("cannot hash kiro-cli's node: %v", pathless.Cause(hashErr))
	}
	return "", "no node kiro-cli extracted is the node this kiro-cli bundles (each file hash differs from kiro-cli's); " +
		"kiro-cli extracts its own at this start and the next start checks again"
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

// nodeVersion runs node --version with no environment, so no NODE_OPTIONS can change or stop it.
func nodeVersion(ctx context.Context, node string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, nodeVersionBudget)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, "--version")
	cmd.Env = []string{}
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("kiro-cli's node --version failed: %w", pathless.Cause(err))
	}
	return strings.TrimSpace(string(out)), nil
}

// kasLookup is the lookup kiro-cli resolves its node from in env, the environment it is started with.
func kasLookup(env []string) workspace.KASLookup {
	var l workspace.KASLookup
	l.RuntimeDir, _ = envValue(env, "KIRO_RUNTIME_DIR")
	l.DataHome, _ = envValue(env, "XDG_DATA_HOME")
	l.Home, _ = envValue(env, "HOME")
	return l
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
