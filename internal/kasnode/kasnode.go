// Package kasnode runs kiro-cli's agent server on its own bundled Node.js with the high throughput flags. kiro-cli
// starts that node from KIRO_KAS_NODE_PATH when it is set, so marotte points the variable at its own binary, which
// re-executes the real node with Flags ahead of kiro-cli's arguments (Exec). The same argv turns on Node's compile
// cache for that node alone (compileCachePreload).
package kasnode

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

const (
	// NodePathVar is read by kiro-cli (undocumented; it sits beside KIRO_KAS_SERVER_PATH in the binary) and names
	// the node it runs the agent server on. While it is set, kiro-cli does not extract its embedded node.
	NodePathVar = "KIRO_KAS_NODE_PATH"
	// LaunchVar carries the real node's path to the re-executed marotte binary; its presence selects Exec.
	LaunchVar = "MAROTTE_KAS_NODE"
	// HeapLimitVar carries the JavaScript heap limit in MiB to the launcher, which puts it on node's argv.
	HeapLimitVar = "MAROTTE_KAS_NODE_HEAP_MIB"
)

// ValidatedNodeVersion is the Node.js Flags were measured on, the one kiro-cli 2.37.1 and 3.0.0 bundle. A kiro-cli bump that
// bundles another fails internal/kascap's TestBundledNodeIsValidated; re-run the tuning harness on the new Node before
// changing it.
const ValidatedNodeVersion = "v22.23.4"

// Flags go on node's argv, never in NODE_OPTIONS: NODE_OPTIONS reaches every program the agent runs, and Node 24
// and later refuse --experimental-async-context-frame there. Validated on Node v22.23.4 only.
var Flags = []string{"--experimental-async-context-frame", "--max-semi-space-size=64"}

// Exec replaces the process with the node LaunchVar names, Flags, the heap limit, the compile cache preload, then
// args. It returns only on failure.
func Exec(environ, args []string) error {
	node, argv, env, err := launch(environ, args)
	if err != nil {
		return err
	}
	return syscall.Exec(node, argv, env)
}

// HeapLimitArg is the node flag that sets the JavaScript heap limit to mib MiB.
func HeapLimitArg(mib int) string {
	return "--max-old-space-size=" + strconv.Itoa(mib)
}

// launch builds Exec's call. Every variable leaves the environment and none is added, so nothing the agent server
// spawns (a nested kiro-cli in a shell command) starts marotte as its node or inherits the engine's heap limit or
// compile cache.
func launch(environ, args []string) (node string, argv, env []string, err error) {
	heap, heapSet := "", false
	for _, kv := range environ {
		if v, ok := strings.CutPrefix(kv, LaunchVar+"="); ok {
			node = v
		}
		if v, ok := strings.CutPrefix(kv, HeapLimitVar+"="); ok {
			heap, heapSet = v, true
		}
	}
	if node == "" {
		return "", nil, nil, fmt.Errorf("%s is empty: no node to run", LaunchVar)
	}
	argv = append([]string{node}, Flags...)
	if heapSet {
		mib, convErr := strconv.Atoi(heap)
		if convErr != nil || mib <= 0 || strings.Trim(heap, "0123456789") != "" {
			return "", nil, nil, fmt.Errorf("%s=%q is not a heap limit in MiB", HeapLimitVar, heap)
		}
		argv = append(argv, HeapLimitArg(mib))
	}
	argv = append(argv, "--import", compileCachePreload(compileCacheFolder(environ, os.Geteuid())))
	env = slices.DeleteFunc(slices.Clone(environ), func(kv string) bool {
		return strings.HasPrefix(kv, LaunchVar+"=") || strings.HasPrefix(kv, NodePathVar+"=") ||
			strings.HasPrefix(kv, HeapLimitVar+"=")
	})
	if len(args) > 1 {
		argv = append(argv, args[1:]...)
	}
	return node, argv, env, nil
}

// The folder KAS's own standalone launcher picks, and the global KAS's startup reads to log kas.server.compile_cache
// (only kind and reason). internal/kascap's TestBundleReadsTheLauncherCompileCacheRecord fails a kiro-cli bump that
// stops reading it.
const (
	compileCacheDirPrefix    = "kiro-agent-compile-cache-"
	compileCacheRecordSymbol = "kiro.agent.standaloneLauncher.compileCache"
)

// compileCacheFolder returns <TMPDIR's real path, else /tmp's>/kiro-agent-compile-cache-<euid>, created 0700 when
// missing, and whether node may use it: a real directory, not a symlink, owned by euid and writable by no one else,
// under ancestors no other account can rename (trustedDir), since node runs whatever compiled code it finds there.
// The folder is named under the resolved path: a symlink in TMPDIR is never checked, and its owner could repoint it
// between the check and node's open. The walk goes down from the root through held, no-follow descriptors and makes
// and judges the folder relative to its judged parent, so every check describes one tree; the path is then resolved
// once more and must name the folder judged. An unresolvable TMPDIR answers its unresolved folder, refused.
func compileCacheFolder(environ []string, euid int) (string, bool) {
	tmp := "/tmp"
	for _, kv := range environ {
		if v, ok := strings.CutPrefix(kv, "TMPDIR="); ok && v != "" {
			tmp = v
			break
		}
	}
	name := compileCacheDirPrefix + strconv.Itoa(euid)
	resolved, err := filepath.EvalSymlinks(tmp)
	if err == nil {
		resolved, err = filepath.Abs(resolved)
	}
	if err != nil {
		return filepath.Join(tmp, name), false
	}
	dir := filepath.Join(resolved, name)
	parent, ok := openTrustedAncestry(resolved, euid)
	if !ok {
		return dir, false
	}
	defer unix.Close(parent)
	afterAncestryCheck()
	_ = unix.Mkdirat(parent, name, 0o700) // an existing folder is judged below like a new one
	leaf, ok := openDir(parent, name)
	if !ok {
		return dir, false
	}
	defer unix.Close(leaf)
	var st unix.Stat_t
	if unix.Fstat(leaf, &st) != nil || int(st.Uid) != euid || st.Mode&0o022 != 0 {
		return dir, false
	}
	afterLeafCheck()
	var named unix.Stat_t
	if unix.Lstat(dir, &named) != nil || named.Dev != st.Dev || named.Ino != st.Ino {
		return dir, false
	}
	return dir, true
}

// afterAncestryCheck runs once the ancestry is judged and held, afterLeafCheck once the folder is; a test swaps a
// directory at each.
var (
	afterAncestryCheck = func() {}
	afterLeafCheck     = func() {}
)

// openTrustedAncestry walks the absolute, symlink-free path dir down from the root, holding each directory by an
// O_PATH, no-follow descriptor, and answers dir's descriptor when every directory passes trustedDir.
func openTrustedAncestry(dir string, euid int) (int, bool) {
	fd, err := unix.Open("/", unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, false
	}
	if !trustedDir(fd, euid) {
		unix.Close(fd)
		return -1, false
	}
	for name := range strings.SplitSeq(strings.Trim(dir, "/"), "/") {
		if name == "" {
			continue
		}
		next, ok := openDir(fd, name)
		unix.Close(fd)
		if !ok || !trustedDir(next, euid) {
			if ok {
				unix.Close(next)
			}
			return -1, false
		}
		fd = next
	}
	return fd, true
}

// openDir opens the directory name in parent without following a symlink.
func openDir(parent int, name string) (int, bool) {
	fd, err := unix.Openat(parent, name, unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	return fd, err == nil
}

// trustedDir reports whether the directory fd holds is owned by root or euid and, when another account may write
// it, sticky: otherwise that account can rename a path component between the check and node's open.
func trustedDir(fd, euid int) bool {
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return false
	}
	return (st.Uid == 0 || int(st.Uid) == euid) && (st.Mode&0o022 == 0 || st.Mode&unix.S_ISVTX != 0)
}

// compileCachePreload is the `--import` module that turns on Node's compile cache in dir, or records the refusal.
// module.enableCompileCache affects only the calling process, so nothing the engine spawns inherits the cache, and an
// operator's NODE_COMPILE_CACHE or NODE_DISABLE_COMPILE_CACHE wins: the call answers ALREADY_ENABLED or DISABLED.
func compileCachePreload(dir string, ok bool) string {
	// A JSON string is a JavaScript string literal.
	quotedDir, _ := json.Marshal(dir)
	quotedSymbol, _ := json.Marshal(compileCacheRecordSymbol)
	src := fmt.Sprintf(`Reflect.set(globalThis, Symbol.for(%s), {kind: "refused", directory: %s});`, quotedSymbol, quotedDir)
	if ok {
		src = fmt.Sprintf(`import * as m from "node:module";
const dir = %s;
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
`, quotedDir, quotedSymbol)
	}
	return "data:text/javascript;base64," + base64.StdEncoding.EncodeToString([]byte(src))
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

// EmbeddedNodePath is where kiro-cli extracts the node it runs the agent server on: its data dir is
// $XDG_DATA_HOME/kiro-cli, else $HOME/.local/share/kiro-cli. "" when neither is set. The node's sha256 is written
// beside it, in node.sha256.
func EmbeddedNodePath(dataHome, home string) string {
	if dataHome == "" {
		if home == "" {
			return ""
		}
		dataHome = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(dataHome, "kiro-cli", "node")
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
