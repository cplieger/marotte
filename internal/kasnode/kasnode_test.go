package kasnode

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestLaunch_PutsTheFlagsAheadOfKiroCLIsArguments(t *testing.T) {
	tmp := "TMPDIR=" + t.TempDir()
	environ := []string{"PATH=/bin", tmp, LaunchVar + "=/data/kiro-cli/node", NodePathVar + "=/app/marotte", "NODE_OPTIONS=--max-old-space-size=4096"}
	node, argv, env, err := launch(environ, []string{"/app/marotte", "--experimental-wasm-modules", "acp-server.js", "--transport=stdio"})
	if err != nil {
		t.Fatalf("launch: %v", err)
	}
	if node != "/data/kiro-cli/node" {
		t.Errorf("node = %q, want the path %s names", node, LaunchVar)
	}
	want := []string{
		"/data/kiro-cli/node", "--experimental-async-context-frame", "--max-semi-space-size=64",
		"--experimental-wasm-modules", "acp-server.js", "--transport=stdio",
	}
	if rest, _ := cutPreload(t, argv, 3); !slices.Equal(rest, want) {
		t.Errorf("argv = %q, want %q with the compile cache preload after the flags", argv, want)
	}
	// Neither variable may reach what the agent server spawns: a nested kiro-cli would run marotte as its node.
	if wantEnv := []string{"PATH=/bin", tmp, "NODE_OPTIONS=--max-old-space-size=4096"}; !slices.Equal(env, wantEnv) {
		t.Errorf("env = %q, want %q", env, wantEnv)
	}
	for _, kv := range env {
		if strings.Contains(kv, "--experimental-async-context-frame") {
			t.Errorf("env %q carries the async-context flag; Node 24 and later refuse it in NODE_OPTIONS", kv)
		}
	}
}

// The heap limit rides node's argv after Flags, and its variable leaves the environment with the other two.
func TestLaunch_PutsTheHeapLimitOnArgv(t *testing.T) {
	tmp := "TMPDIR=" + t.TempDir()
	environ := []string{"PATH=/bin", tmp, LaunchVar + "=/data/kiro-cli/node", HeapLimitVar + "=2048", "NODE_OPTIONS=--trace-warnings"}
	_, argv, env, err := launch(environ, []string{"/app/marotte", "acp-server.js"})
	if err != nil {
		t.Fatalf("launch: %v", err)
	}
	want := []string{
		"/data/kiro-cli/node", "--experimental-async-context-frame", "--max-semi-space-size=64",
		"--max-old-space-size=2048", "acp-server.js",
	}
	if rest, _ := cutPreload(t, argv, 4); !slices.Equal(rest, want) {
		t.Errorf("argv = %q, want %q with the compile cache preload after the heap limit", argv, want)
	}
	if wantEnv := []string{"PATH=/bin", tmp, "NODE_OPTIONS=--trace-warnings"}; !slices.Equal(env, wantEnv) {
		t.Errorf("env = %q, want %q: NODE_OPTIONS reaches every program the agent runs, so the limit stays out of it", env, wantEnv)
	}
}

// recordSymbol and cacheFolder are KAS 3.5.0's own launcher contract: the global its startup logs as
// kas.server.compile_cache, and the folder its standalone launcher names under os.tmpdir().
const recordSymbol = "kiro.agent.standaloneLauncher.compileCache"

func cacheFolder(tmp string) string {
	return filepath.Join(tmp, "kiro-agent-compile-cache-"+strconv.Itoa(os.Geteuid()))
}

// cutPreload checks that argv[at:at+2] is the compile cache `--import` pair and returns argv without it and the
// preload's source.
func cutPreload(t *testing.T, argv []string, at int) (rest []string, src string) {
	t.Helper()
	if len(argv) < at+2 || argv[at] != "--import" {
		t.Fatalf("argv = %q, want the compile cache --import at index %d", argv, at)
	}
	b64, ok := strings.CutPrefix(argv[at+1], "data:text/javascript;base64,")
	if !ok {
		t.Fatalf("--import %q, want a base64 data:text/javascript URL", argv[at+1])
	}
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		t.Fatalf("decode the preload: %v", err)
	}
	return slices.Delete(slices.Clone(argv), at, at+2), string(raw)
}

// launchPreload runs launch with TMPDIR=tmp and returns the preload's source.
func launchPreload(t *testing.T, tmp string) string {
	t.Helper()
	_, argv, _, err := launch([]string{"TMPDIR=" + tmp, LaunchVar + "=/data/kiro-cli/node"}, []string{"/app/marotte", "acp-server.js"})
	if err != nil {
		t.Fatalf("launch: %v", err)
	}
	_, src := cutPreload(t, argv, 1+len(Flags))
	return src
}

func TestLaunch_ImportsTheCompileCachePreload(t *testing.T) {
	tmp := t.TempDir()
	dir := cacheFolder(tmp)
	quoted, err := json.Marshal(dir)
	if err != nil {
		t.Fatal(err)
	}
	// The second launch finds the folder the first created.
	for _, run := range []string{"first", "second"} {
		src := launchPreload(t, tmp)
		if !strings.Contains(src, "const dir = "+string(quoted)+";") || !strings.Contains(src, "m.enableCompileCache(dir)") {
			t.Errorf("%s launch: preload = %q, want it to enable the compile cache in %s", run, src, dir)
		}
		if !strings.Contains(src, `Symbol.for("`+recordSymbol+`")`) {
			t.Errorf("%s launch: preload = %q, want it to record the result under Symbol.for(%q)", run, src, recordSymbol)
		}
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		t.Fatalf("the cache folder was not created: %v", err)
	}
	if !fi.IsDir() || fi.Mode().Perm() != 0o700 {
		t.Errorf("cache folder mode = %v, want a 0700 directory", fi.Mode())
	}
}

// The cache reaches the engine through argv alone: a variable would reach every MCP server, hook and shell command.
func TestLaunch_SetsNoCompileCacheVariable(t *testing.T) {
	tmp := "TMPDIR=" + t.TempDir()
	environ := []string{"PATH=/bin", tmp, LaunchVar + "=/data/kiro-cli/node", NodePathVar + "=/app/marotte", HeapLimitVar + "=512"}
	_, _, env, err := launch(environ, []string{"/app/marotte"})
	if err != nil {
		t.Fatalf("launch: %v", err)
	}
	if want := []string{"PATH=/bin", tmp}; !slices.Equal(env, want) {
		t.Errorf("env = %q, want %q", env, want)
	}
}

func TestLaunch_RefusesAFolderOthersCanWrite(t *testing.T) {
	for _, tc := range []struct {
		name string
		mode os.FileMode
	}{{"group writable", 0o770}, {"other writable", 0o707}} {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			dir := cacheFolder(tmp)
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(dir, tc.mode); err != nil {
				t.Fatal(err)
			}
			src := launchPreload(t, tmp)
			if !strings.Contains(src, `kind: "refused"`) || strings.Contains(src, "enableCompileCache") {
				t.Errorf("preload = %q, want a refused record and no enableCompileCache call for a %#o folder", src, tc.mode)
			}
		})
	}
}

func TestLaunch_RefusesASymlinkedFolder(t *testing.T) {
	tmp := t.TempDir()
	if err := os.Symlink(t.TempDir(), cacheFolder(tmp)); err != nil {
		t.Fatal(err)
	}
	src := launchPreload(t, tmp)
	if !strings.Contains(src, `kind: "refused"`) || strings.Contains(src, "enableCompileCache") {
		t.Errorf("preload = %q, want a refused record for a symlinked folder", src)
	}
}

// The folder is named for the uid it must belong to, so a fake euid stands in for a folder another user created.
func TestCompileCacheFolder_RefusesAFolderAnotherUserOwns(t *testing.T) {
	tmp := t.TempDir()
	other := os.Geteuid() + 1
	dir, ok := compileCacheFolder([]string{"TMPDIR=" + tmp}, other)
	if want := filepath.Join(tmp, "kiro-agent-compile-cache-"+strconv.Itoa(other)); dir != want {
		t.Errorf("dir = %q, want %q", dir, want)
	}
	if ok {
		t.Errorf("compileCacheFolder accepted %s, owned by uid %d, for uid %d", dir, os.Geteuid(), other)
	}
}

// A parent another account may write without the sticky bit lets it swap the folder after the check.
func TestCompileCacheFolder_RefusesASharedNonStickyParent(t *testing.T) {
	shared := filepath.Join(t.TempDir(), "shared")
	if err := os.Mkdir(shared, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(shared, 0o777); err != nil {
		t.Fatal(err)
	}
	if dir, ok := compileCacheFolder([]string{"TMPDIR=" + shared}, os.Geteuid()); ok {
		t.Errorf("compileCacheFolder accepted %s under a world-writable, non-sticky parent", dir)
	}
	if err := os.Chmod(shared, 0o777|os.ModeSticky); err != nil {
		t.Fatal(err)
	}
	if dir, ok := compileCacheFolder([]string{"TMPDIR=" + shared}, os.Geteuid()); !ok {
		t.Errorf("compileCacheFolder refused %s under a sticky parent", dir)
	}
}

// A symlink in TMPDIR is resolved before the check, and the folder is named under its target, so repointing the link
// after the check moves nothing node opens.
func TestCompileCacheFolder_NamesTheFolderUnderTMPDIRsRealPath(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "real")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	shared := filepath.Join(root, "shared")
	if err := os.Mkdir(shared, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(shared, 0o777); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(shared, "tmp")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	dir, ok := compileCacheFolder([]string{"TMPDIR=" + link}, os.Geteuid())
	if want := cacheFolder(real); dir != want || !ok {
		t.Errorf("compileCacheFolder(TMPDIR=%s) = %q, %v, want %q, true", link, dir, ok, want)
	}
	if dir, ok := compileCacheFolder([]string{"TMPDIR=" + filepath.Join(root, "missing")}, os.Geteuid()); ok {
		t.Errorf("compileCacheFolder accepted %s under a TMPDIR that does not resolve", dir)
	}
}

// A parent replaced while the folder is judged leaves the folder and its ancestry checked in different trees: refused.
func TestCompileCacheFolder_RefusesAParentReplacedDuringTheCheck(t *testing.T) {
	root := t.TempDir()
	tmp := filepath.Join(root, "a", "b")
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		t.Fatal(err)
	}
	orig := afterLeafCheck
	t.Cleanup(func() { afterLeafCheck = orig })
	afterLeafCheck = func() {
		if err := os.Rename(filepath.Join(root, "a"), filepath.Join(root, "a-old")); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(tmp, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if dir, ok := compileCacheFolder([]string{"TMPDIR=" + tmp}, os.Geteuid()); ok {
		t.Errorf("compileCacheFolder accepted %s after its parent was replaced during the check", dir)
	}
}

// A tree swapped for a scratch one after the ancestry is judged and restored after the folder is judged leaves the
// path naming the original folder: the folder is judged through the held parent, so the original's mode decides.
func TestCompileCacheFolder_JudgesTheFolderInTheTreeItsAncestryWasJudgedIn(t *testing.T) {
	root := t.TempDir()
	tmp := filepath.Join(root, "a", "b")
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(cacheFolder(tmp), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(cacheFolder(tmp), 0o777); err != nil {
		t.Fatal(err)
	}
	origAncestry, origLeaf := afterAncestryCheck, afterLeafCheck
	t.Cleanup(func() { afterAncestryCheck, afterLeafCheck = origAncestry, origLeaf })
	rename := func(from, to string) {
		if err := os.Rename(filepath.Join(root, from), filepath.Join(root, to)); err != nil {
			t.Fatal(err)
		}
	}
	afterAncestryCheck = func() {
		rename("a", "a-orig")
		if err := os.MkdirAll(tmp, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	afterLeafCheck = func() {
		rename("a", "a-scratch")
		rename("a-orig", "a")
	}
	if dir, ok := compileCacheFolder([]string{"TMPDIR=" + tmp}, os.Geteuid()); ok {
		t.Errorf("compileCacheFolder accepted %s, a 0777 folder, after its tree was swapped and restored", dir)
	}
}

// An ancestry refused before the folder exists gets no folder made in it.
func TestCompileCacheFolder_MakesNoFolderUnderARefusedAncestry(t *testing.T) {
	shared := filepath.Join(t.TempDir(), "shared")
	if err := os.Mkdir(shared, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(shared, 0o777); err != nil {
		t.Fatal(err)
	}
	dir, ok := compileCacheFolder([]string{"TMPDIR=" + shared}, os.Geteuid())
	if _, err := os.Lstat(dir); ok || !errors.Is(err, os.ErrNotExist) {
		t.Errorf("compileCacheFolder = %v and made %s (%v), want refused with no folder", ok, dir, err)
	}
}

func TestCompileCacheFolder_DefaultsToTmp(t *testing.T) {
	for _, environ := range [][]string{nil, {"TMPDIR="}} {
		if dir, _ := compileCacheFolder(environ, os.Geteuid()); dir != cacheFolder("/tmp") {
			t.Errorf("compileCacheFolder(%q) = %q, want %q", environ, dir, cacheFolder("/tmp"))
		}
	}
}

// TestPreload_EnablesTheCacheOnlyInTheEngine runs the preload on a real node: the cache is on in that process, in a
// per-version subfolder of the folder, and neither a variable nor the cache reaches a child node.
func TestPreload_EnablesTheCacheOnlyInTheEngine(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node on PATH")
	}
	tmp := t.TempDir()
	_, argv, _, err := launch([]string{"TMPDIR=" + tmp, LaunchVar + "=" + node}, []string{"/app/marotte"})
	if err != nil {
		t.Fatalf("launch: %v", err)
	}
	cutPreload(t, argv, 1+len(Flags))
	const script = `const m = require("node:module");
const api = typeof m.getCompileCacheDir === "function";
const child = require("node:child_process").execFileSync(process.execPath,
	["-p", "String(require('node:module').getCompileCacheDir?.())"]).toString().trim();
console.log(JSON.stringify({api, dir: api ? m.getCompileCacheDir() ?? "" : "", env: process.env.NODE_COMPILE_CACHE ?? "",
	rec: globalThis[Symbol.for("` + recordSymbol + `")] ?? null, child, version: process.version}));`
	cmd := exec.CommandContext(t.Context(), node, "--import", argv[2+len(Flags)], "-e", script)
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "NODE_COMPILE_CACHE=") || strings.HasPrefix(kv, "NODE_DISABLE_COMPILE_CACHE=") ||
			strings.HasPrefix(kv, "NODE_OPTIONS=")
	})
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("node with the preload: %v\n%s", err, stderr.String())
	}
	var got struct {
		Rec *struct {
			Kind      string `json:"kind"`
			Directory string `json:"directory"`
		} `json:"rec"`
		Dir     string `json:"dir"`
		Env     string `json:"env"`
		Child   string `json:"child"`
		Version string `json:"version"`
		API     bool   `json:"api"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("decode %q: %v", out, err)
	}
	if got.Rec == nil {
		t.Fatalf("node %s: no record under Symbol.for(%q)", got.Version, recordSymbol)
	}
	if got.Rec.Kind == "unavailable" || !got.API {
		t.Skipf("node %s has no compile cache API", got.Version)
	}
	dir := cacheFolder(tmp)
	if got.Rec.Kind != "enabled" || got.Rec.Directory != dir {
		t.Errorf("record = %+v, want enabled in %s", *got.Rec, dir)
	}
	if filepath.Dir(got.Dir) != dir || !strings.HasPrefix(filepath.Base(got.Dir), got.Version+"-") {
		t.Errorf("getCompileCacheDir() = %q, want a %s-* subfolder of %s", got.Dir, got.Version, dir)
	}
	if got.Env != "" {
		t.Errorf("NODE_COMPILE_CACHE = %q in the engine, want it unset", got.Env)
	}
	if got.Child != "undefined" {
		t.Errorf("a child node's getCompileCacheDir() = %q, want undefined: the cache must stay in the engine", got.Child)
	}
}

func TestLaunch_RefusesAHeapLimitThatIsNotAWholeNumber(t *testing.T) {
	for _, v := range []string{"", "big", "-1", "0", "1024 --inspect"} {
		environ := []string{LaunchVar + "=/data/kiro-cli/node", HeapLimitVar + "=" + v}
		if _, argv, _, err := launch(environ, []string{"/app/marotte"}); err == nil {
			t.Errorf("launch(%s=%q) = %q, nil error; want a refusal", HeapLimitVar, v, argv)
		}
	}
}

func TestLaunch_RefusesAnEmptyNodePath(t *testing.T) {
	if _, _, _, err := launch([]string{LaunchVar + "="}, []string{"/app/marotte"}); err == nil {
		t.Error("launch(empty node) = nil error, want a refusal")
	}
}

func TestEmbeddedNodeHash(t *testing.T) {
	hash := strings.Repeat("0123456789abcdef", 4)
	for _, tc := range []struct {
		name string
		bin  []byte
		want string
	}{
		{"hash right before the name", []byte("\x7fELF..." + hash + NodePathVar + "KIRO_KAS_SERVER_PATH"), hash},
		{"a later occurrence when the first has no hash", []byte(NodePathVar + "...." + hash + NodePathVar), hash},
		// A name straddling the scanner's 1 MiB read boundary is still found.
		{"across a read boundary", append(bytes.Repeat([]byte{0}, 1<<20-40), hash+NodePathVar...), hash},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := EmbeddedNodeHash(bytes.NewReader(tc.bin))
			if err != nil || got != tc.want {
				t.Errorf("EmbeddedNodeHash = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
	for _, tc := range []struct {
		name string
		bin  []byte
	}{
		{"no name", []byte(hash + "KIRO_KAS_SERVER_PATH")},
		{"uppercase hex", []byte(strings.ToUpper(hash) + NodePathVar)},
		{"too short", []byte(hash[:63] + NodePathVar)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := EmbeddedNodeHash(bytes.NewReader(tc.bin)); !errors.Is(err, errNoNodeHash) {
				t.Errorf("EmbeddedNodeHash = %q, %v; want the no-hash error", got, err)
			}
		})
	}
}

func TestEmbeddedNodePath(t *testing.T) {
	for _, tc := range []struct{ name, dataHome, home, want string }{
		{"XDG_DATA_HOME wins", "/xdg", "/home/u", "/xdg/kiro-cli/node"},
		{"HOME's .local/share", "", "/home/u", "/home/u/.local/share/kiro-cli/node"},
		{"neither", "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := EmbeddedNodePath(tc.dataHome, tc.home); got != tc.want {
				t.Errorf("EmbeddedNodePath(%q, %q) = %q, want %q", tc.dataHome, tc.home, got, tc.want)
			}
		})
	}
}

func TestFileSHA256(t *testing.T) {
	path := filepath.Join(t.TempDir(), "node")
	if err := os.WriteFile(path, []byte("node bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("node bytes"))
	if got, err := FileSHA256(path); err != nil || got != hex.EncodeToString(sum[:]) {
		t.Errorf("FileSHA256 = %q, %v; want %x", got, err, sum)
	}
}
