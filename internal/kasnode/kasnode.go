// Package kasnode runs kiro-cli's agent server on its own bundled Node.js with the high throughput flags. kiro-cli
// starts that node from KIRO_KAS_NODE_PATH when it is set, so marotte points the variable at its own binary, which
// re-executes the node kiro-cli unpacked, with Flags ahead of kiro-cli's arguments when it passes verifyNode (Exec).
// The same argv turns on Node's compile cache for that node alone (compileCachePreload), and keeps the API key that
// signs in from everything the node starts (apiKeyPreload).
package kasnode

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/cplieger/marotte/internal/kirorelease"
	"github.com/cplieger/marotte/internal/pathless"
)

const (
	// NodePathVar is read by kiro-cli (undocumented; it sits beside KIRO_KAS_SERVER_PATH in the binary) and names
	// the node it runs the agent server on.
	NodePathVar = "KIRO_KAS_NODE_PATH"
	// LaunchVar carries the sha256 kiro-cli stores for the node it bundles (EmbeddedNodeHash) to the re-executed
	// marotte binary, or Stock; its presence selects Exec.
	LaunchVar = "MAROTTE_KAS_NODE"
	// Stock is LaunchVar's value for a node that runs unchecked, without Flags and the compile cache.
	Stock = "stock"
	// HeapLimitVar carries the JavaScript heap limit in MiB to the launcher, which puts it on node's argv.
	HeapLimitVar = "MAROTTE_KAS_NODE_HEAP_MIB"
	// CacheVar carries the compile cache folder PrepareCompileCache made to the launcher; unset turns the cache off.
	CacheVar = "MAROTTE_KAS_NODE_CACHE"
)

// ServerRel is the agent server's path inside a kiro-cli runtime entry, the folder holding the node kiro-cli extracted.
var ServerRel = filepath.Join("kas", "node_modules", "@kiro", "agent", "dist", "server", "acp-server.js")

// ValidatedNodeVersion is the Node.js Flags were measured on, the one kiro-cli 2.37.1 and 3.0.0 bundle. A kiro-cli bump that
// bundles another fails internal/kascap's TestBundledNodeIsValidated; re-run the tuning harness on the new Node before
// changing it.
const ValidatedNodeVersion = "v22.23.4"

// Flags go on node's argv, never in NODE_OPTIONS: NODE_OPTIONS reaches every program the agent runs, and Node 24
// and later refuse --experimental-async-context-frame there. Validated on Node v22.23.4 only.
var Flags = []string{"--experimental-async-context-frame", "--max-semi-space-size=64"}

// nodeVersionBudget bounds `node --version`, which answers in well under a second.
const nodeVersionBudget = 10 * time.Second

// Fallback is why Exec ran kiro-cli's node as kiro-cli would, without Flags and the compile cache.
type Fallback string

const (
	// NodeUnverified means the node kiro-cli extracted cannot be hashed or is not the node it bundles.
	NodeUnverified Fallback = "node_unverified"
	// NodeVersion means the node is not ValidatedNodeVersion, or cannot say which version it is.
	NodeVersion Fallback = "node_version"
)

// fallbackPrefix opens the one line Exec writes to kiro-cli's stderr before it runs node without the optimizations.
const fallbackPrefix = "marotte: kiro-cli's node runs without the high throughput optimizations: "

func fallbackLine(f Fallback, detail string) string {
	return fallbackPrefix + string(f) + ": " + detail
}

// ParseFallback reads the line Exec writes when it runs node without the optimizations: why, and the detail.
func ParseFallback(line string) (f Fallback, detail string, ok bool) {
	rest, ok := strings.CutPrefix(line, fallbackPrefix)
	if !ok {
		return "", "", false
	}
	code, detail, _ := strings.Cut(rest, ": ")
	switch f = Fallback(code); f {
	case NodeUnverified, NodeVersion:
		return f, detail, true
	}
	return "", "", false
}

// Exec replaces the process with the node of the runtime entry kiro-cli runs the agent server from. A node that
// passes verifyNode gets Flags, the heap limit and the compile cache preload, then args; one that fails gets the heap
// limit and args alone, after one ParseFallback line on stderr. It returns only on failure.
func Exec(environ, args []string, stderr io.Writer) error {
	l, err := launch(environ, args, verifyNode)
	if err != nil {
		return err
	}
	if l.fallback != "" {
		_, _ = io.WriteString(stderr, l.fallback+"\n")
	}
	return syscall.Exec(l.node, l.argv, l.env) //nolint:gosec // G204: kiro-cli's node and arguments, as kiro-cli runs them
}

// HeapLimitArg is the node flag that sets the JavaScript heap limit to mib MiB.
func HeapLimitArg(mib int) string {
	return "--max-old-space-size=" + strconv.Itoa(mib)
}

// launchCall is Exec's call: the node, its argv and environment, and the fallback line, "" when node gets the flags.
type launchCall struct {
	node     string
	fallback string
	argv     []string
	env      []string
}

// launch builds Exec's call. kiro-cli has extracted its runtime entry by the time it starts the launcher, so the node
// is the one args name the server beside (EntryNode), checked by verify. Every variable leaves the environment and
// none is added, so nothing the agent server spawns (a nested kiro-cli in a shell command) starts marotte as its node
// or inherits the engine's heap limit or compile cache.
func launch(environ, args []string, verify func(node, want string) (Fallback, string)) (launchCall, error) {
	want, _ := lookup(environ, LaunchVar)
	heap, heapSet := lookup(environ, HeapLimitVar)
	cache, _ := lookup(environ, CacheVar)
	if want == "" {
		return launchCall{}, fmt.Errorf("%s is empty: no node hash to check", LaunchVar)
	}
	heapArg, err := heapLimitArgs(heap, heapSet)
	if err != nil {
		return launchCall{}, err
	}
	node, ok := EntryNode(args)
	if !ok {
		return launchCall{}, errors.New("kiro-cli named no agent server inside its runtime entry, so its node cannot be located")
	}
	l := launchCall{node: node, argv: []string{node}}
	stock := want == Stock
	if !stock {
		if f, detail := verify(node, want); f != "" {
			stock, l.fallback = true, fallbackLine(f, detail)
		}
	}
	if stock {
		l.argv = append(l.argv, heapArg...)
	} else {
		l.argv = slices.Concat(l.argv, Flags, heapArg, []string{"--import", compileCachePreload(cache)})
	}
	if _, keyed := lookup(environ, kirorelease.KiroAPIKeyVar); keyed {
		l.argv = append(l.argv, "--import", apiKeyPreload)
	}
	l.argv = append(l.argv, args[1:]...)
	l.env = slices.DeleteFunc(slices.Clone(environ), func(kv string) bool {
		return strings.HasPrefix(kv, LaunchVar+"=") || strings.HasPrefix(kv, NodePathVar+"=") ||
			strings.HasPrefix(kv, HeapLimitVar+"=") || strings.HasPrefix(kv, CacheVar+"=")
	})
	return l, nil
}

// lookup is environ's last value for name.
func lookup(environ []string, name string) (value string, set bool) {
	for _, kv := range environ {
		if v, ok := strings.CutPrefix(kv, name+"="); ok {
			value, set = v, true
		}
	}
	return value, set
}

// heapLimitArgs is the heap limit flag for HeapLimitVar's value heap, none when it is not set.
func heapLimitArgs(heap string, set bool) ([]string, error) {
	if !set {
		return nil, nil
	}
	mib, err := strconv.Atoi(heap)
	if err != nil || mib <= 0 || strings.Trim(heap, "0123456789") != "" {
		return nil, fmt.Errorf("%s is not a heap limit in MiB", HeapLimitVar)
	}
	return []string{HeapLimitArg(mib)}, nil
}

// EntryNode is the node of the runtime entry whose agent server args, kiro-cli's node arguments with the launcher's
// own path first, name at an absolute <entry>/ServerRel; false when no argument does. internal/kascap's
// TestLauncherFindsTheBundledNode runs the pinned kiro-cli through it.
func EntryNode(args []string) (string, bool) {
	suffix := string(filepath.Separator) + ServerRel
	for _, a := range args[min(1, len(args)):] {
		if entry, ok := strings.CutSuffix(a, suffix); ok && filepath.IsAbs(entry) {
			return filepath.Join(entry, "node"), true
		}
	}
	return "", false
}

// verifyNode checks node against want, the hash kiro-cli stores for the node it bundles, and against
// ValidatedNodeVersion, and returns why it fails, or "" when it passes.
func verifyNode(node, want string) (f Fallback, detail string) {
	got, err := FileSHA256(node)
	switch {
	case err != nil:
		return NodeUnverified, fmt.Sprintf("cannot hash kiro-cli's node: %v", pathless.Cause(err))
	case got != want:
		return NodeUnverified, "kiro-cli's node is not the node it bundles (its file hash differs from the one kiro-cli stores)"
	}
	version, err := nodeVersion(node)
	if err != nil {
		return NodeVersion, err.Error()
	}
	if version != ValidatedNodeVersion {
		return NodeVersion, fmt.Sprintf("kiro-cli's node is %s, but the optimizations were validated on %s only",
			version, ValidatedNodeVersion)
	}
	return "", ""
}

// nodeVersion runs node --version with no environment, so no NODE_OPTIONS can change or stop it.
func nodeVersion(node string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), nodeVersionBudget)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, "--version")
	cmd.Env = []string{}
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("kiro-cli's node --version failed: %w", pathless.Cause(err))
	}
	return strings.TrimSpace(string(out)), nil
}

// apiKeyPreload is the `--import` module that takes the API key out of the agent server's environment before any of its
// code runs, so nothing it starts or expands from that environment has it: commands, hooks, tool servers, git. It gives
// the key to the first read by name, which is the server's own at its start (internal/kascap's
// TestBundleReadsTheAPIKeyOnce), and to none after it. process.env takes no getter, so a Proxy stands for it until then.
var apiKeyPreload = dataModule(fmt.Sprintf(`const env = process.env, name = %q;
let key = env[name];
if (key !== undefined) {
	delete env[name];
	process.env = new Proxy(env, {
		get(target, prop) {
			if (prop !== name || key === undefined) return target[prop];
			const once = key;
			key = undefined;
			process.env = env;
			return once;
		},
		set(target, prop, value) {
			target[prop] = value;
			return true;
		},
	});
}
`, kirorelease.KiroAPIKeyVar))

// dataModule is src as an address --import takes.
func dataModule(src string) string {
	return "data:text/javascript;base64," + base64.StdEncoding.EncodeToString([]byte(src))
}

// compileCacheRecordSymbol is the global KAS's startup reads to log kas.server.compile_cache (only kind and reason).
// internal/kascap's TestBundleReadsTheLauncherCompileCacheRecord fails a kiro-cli bump that stops reading it.
const compileCacheRecordSymbol = "kiro.agent.standaloneLauncher.compileCache"

// compileCacheDirName is the compile cache folder's name under marotte's state directory.
const compileCacheDirName = "kas-compile-cache"

// PrepareCompileCache makes the compile cache folder under stateDir, marotte's own state directory, and returns it,
// or why the cache stays off. Node runs whatever compiled code it finds there, so the folder lives only where marotte
// is the sole writer, never in a shared directory such as /tmp, and must be a real 0700 folder euid owns.
func PrepareCompileCache(stateDir string) (string, error) {
	if !filepath.IsAbs(stateDir) {
		return "", fmt.Errorf("the state directory %q is not absolute", stateDir)
	}
	dir := filepath.Join(stateDir, compileCacheDirName)
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	if !privateDir(dir, os.Geteuid()) {
		return "", fmt.Errorf("%s is not a folder only this account can write", dir)
	}
	return dir, nil
}

// privateDir reports whether dir is a directory, not a symlink, that euid owns and no other account can write.
func privateDir(dir string, euid int) bool {
	var st syscall.Stat_t
	if syscall.Lstat(dir, &st) != nil {
		return false
	}
	return st.Mode&syscall.S_IFMT == syscall.S_IFDIR && int(st.Uid) == euid && st.Mode&0o022 == 0
}

// compileCachePreload is the `--import` module that turns on Node's compile cache in dir, the folder
// PrepareCompileCache checked, or records it off when dir is empty. module.enableCompileCache affects only the calling
// process, so nothing the engine spawns inherits the cache, and an operator's NODE_COMPILE_CACHE or
// NODE_DISABLE_COMPILE_CACHE wins: the call answers ALREADY_ENABLED or DISABLED.
func compileCachePreload(dir string) string {
	// A JSON string is a JavaScript string literal; the folder, which is not a constant, travels as base64, whose
	// alphabet holds no quote.
	encodedDir := base64.StdEncoding.EncodeToString([]byte(dir))
	quotedSymbol, _ := json.Marshal(compileCacheRecordSymbol)
	src := fmt.Sprintf(`Reflect.set(globalThis, Symbol.for(%s), {kind: "unavailable"});`, quotedSymbol)
	if dir != "" {
		src = fmt.Sprintf(`import * as m from "node:module";
const dir = Buffer.from("%s", "base64").toString("utf8");
let rec = {kind: "unavailable"};
if (typeof m.enableCompileCache === "function") {
	try {
		const r = m.enableCompileCache(dir);
		const s = m.constants.compileCacheStatus;
		rec = r.status === s.ENABLED || r.status === s.ALREADY_ENABLED
			? {kind: "enabled", directory: r.directory ?? dir}
			: {kind: "failed", directory: dir, reason: r.message ?? "disabled"};
	} catch (e) {
		rec = {kind: "failed", directory: dir, reason: String(e?.message ?? e)};
	}
}
Reflect.set(globalThis, Symbol.for(%s), rec);
`, encodedDir, quotedSymbol)
	}
	return dataModule(src)
}

// errNoNodeHash means the binary does not contain the variable name with a hash before it.
var errNoNodeHash = errors.New("no KIRO_KAS_NODE_PATH string preceded by a node sha256")

// EmbeddedNodeHash returns the sha256 of the node kiro-cli embeds: in 3.0.0 its 64 lowercase hex digits sit
// immediately before the first NodePathVar string. An absence is errNoNodeHash.
func EmbeddedNodeHash(r io.Reader) (string, error) {
	const chunk = 1 << 20
	needle := []byte(NodePathVar)
	keep := len(needle) + sha256.Size*2
	var window []byte
	buf := make([]byte, chunk)
	for {
		n, readErr := r.Read(buf)
		window = append(window, buf[:n]...)
		if h, ok := hashBefore(window, needle); ok {
			return h, nil
		}
		if errors.Is(readErr, io.EOF) {
			return "", errNoNodeHash
		}
		if readErr != nil {
			return "", readErr
		}
		if len(window) > keep {
			window = append(window[:0], window[len(window)-keep:]...)
		}
	}
}

// hashBefore returns the first 64 lowercase hex digits that immediately precede needle in window.
func hashBefore(window, needle []byte) (string, bool) {
	const width = sha256.Size * 2
	for off := 0; ; {
		i := bytes.Index(window[off:], needle)
		if i < 0 {
			return "", false
		}
		at := off + i
		if at >= width && isLowerHex(window[at-width:at]) {
			return string(window[at-width : at]), true
		}
		off = at + 1
	}
}

func isLowerHex(b []byte) bool {
	for _, c := range b {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// FileSHA256 returns the lowercase hex sha256 of the file at path.
func FileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
