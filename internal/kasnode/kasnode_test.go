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
	"strings"
	"syscall"
	"testing"

	"github.com/cplieger/marotte/internal/kirorelease"
)

// entry is a runtime entry folder; nothing need exist there for launch, which verify stands in for.
const entry = "/data/kiro-cli/runtime/3.10.2-0123456789abcdef"

// entryNodePath is the node of entry, the one kiro-cli extracted for the start.
var entryNodePath = filepath.Join(entry, "node")

// kiroCLIArgs is the argv kiro-cli 3.10 starts the launcher with: the launcher, then its node arguments, naming the
// agent server inside entry.
func kiroCLIArgs(rest ...string) []string {
	return append([]string{"/app/marotte", "--experimental-wasm-modules", filepath.Join(entry, ServerRel)}, rest...)
}

func passes(string, string) (Fallback, string) { return "", "" }

func TestLaunch_PutsTheFlagsAheadOfKiroCLIsArguments(t *testing.T) {
	tmp := "TMPDIR=" + t.TempDir()
	environ := []string{"PATH=/bin", tmp, LaunchVar + "=" + testHash, NodePathVar + "=/app/marotte", "NODE_OPTIONS=--max-old-space-size=4096"}
	var checked []string
	l, err := launch(environ, kiroCLIArgs("--transport=stdio"), func(node, want string) (Fallback, string) {
		checked = append(checked, node, want)
		return "", ""
	})
	if err != nil {
		t.Fatalf("launch: %v", err)
	}
	if l.node != entryNodePath {
		t.Errorf("node = %q, want %s, the node of the entry kiro-cli runs the server from", l.node, entryNodePath)
	}
	if want := []string{entryNodePath, testHash}; !slices.Equal(checked, want) {
		t.Errorf("verify got %q, want %q: the entry's node against the hash %s carries", checked, want, LaunchVar)
	}
	want := []string{
		entryNodePath, "--experimental-async-context-frame", "--max-semi-space-size=64",
		"--experimental-wasm-modules", filepath.Join(entry, ServerRel), "--transport=stdio",
	}
	if rest, _ := cutPreload(t, l.argv, 3); !slices.Equal(rest, want) {
		t.Errorf("argv = %q, want %q with the compile cache preload after the flags", l.argv, want)
	}
	if l.fallback != "" {
		t.Errorf("fallback = %q, want none for a node that passes", l.fallback)
	}
	// Neither variable may reach what the agent server spawns: a nested kiro-cli would run marotte as its node.
	if wantEnv := []string{"PATH=/bin", tmp, "NODE_OPTIONS=--max-old-space-size=4096"}; !slices.Equal(l.env, wantEnv) {
		t.Errorf("env = %q, want %q", l.env, wantEnv)
	}
	for _, kv := range l.env {
		if strings.Contains(kv, "--experimental-async-context-frame") {
			t.Errorf("env %q carries the async-context flag; Node 24 and later refuse it in NODE_OPTIONS", kv)
		}
	}
}

// testHash stands for the hash kiro-cli stores for its bundled node.
var testHash = strings.Repeat("ab", 32)

// The heap limit rides node's argv after Flags, and its variable leaves the environment with the other two.
func TestLaunch_PutsTheHeapLimitOnArgv(t *testing.T) {
	tmp := "TMPDIR=" + t.TempDir()
	environ := []string{"PATH=/bin", tmp, LaunchVar + "=" + testHash, HeapLimitVar + "=2048", "NODE_OPTIONS=--trace-warnings"}
	l, err := launch(environ, kiroCLIArgs(), passes)
	if err != nil {
		t.Fatalf("launch: %v", err)
	}
	want := []string{
		entryNodePath, "--experimental-async-context-frame", "--max-semi-space-size=64",
		"--max-old-space-size=2048", "--experimental-wasm-modules", filepath.Join(entry, ServerRel),
	}
	if rest, _ := cutPreload(t, l.argv, 4); !slices.Equal(rest, want) {
		t.Errorf("argv = %q, want %q with the compile cache preload after the heap limit", l.argv, want)
	}
	if wantEnv := []string{"PATH=/bin", tmp, "NODE_OPTIONS=--trace-warnings"}; !slices.Equal(l.env, wantEnv) {
		t.Errorf("env = %q, want %q: NODE_OPTIONS reaches every program the agent runs, so the limit stays out of it", l.env, wantEnv)
	}
}

// A node that fails its check runs as kiro-cli would have run it, keeping only the heap limit marotte would otherwise
// have put in NODE_OPTIONS, and the one stderr line the engine reads names why.
func TestLaunch_AFailedCheckRunsTheNodeAsKiroCLIWould(t *testing.T) {
	for _, f := range []Fallback{NodeUnverified, NodeVersion} {
		t.Run(string(f), func(t *testing.T) {
			environ := []string{LaunchVar + "=" + testHash, HeapLimitVar + "=2048", CacheVar + "=/state/c", "PATH=/bin"}
			l, err := launch(environ, kiroCLIArgs("--transport=stdio"), func(string, string) (Fallback, string) {
				return f, "the detail"
			})
			if err != nil {
				t.Fatalf("launch: %v", err)
			}
			want := []string{
				entryNodePath, "--max-old-space-size=2048", "--experimental-wasm-modules", filepath.Join(entry, ServerRel),
				"--transport=stdio",
			}
			if !slices.Equal(l.argv, want) {
				t.Errorf("argv = %q, want %q: no flags and no compile cache", l.argv, want)
			}
			if wantEnv := []string{"PATH=/bin"}; !slices.Equal(l.env, wantEnv) {
				t.Errorf("env = %q, want %q", l.env, wantEnv)
			}
			if strings.Contains(l.fallback, "\n") {
				t.Errorf("fallback = %q, want one line", l.fallback)
			}
			got, detail, ok := ParseFallback(l.fallback)
			if !ok || got != f || detail != "the detail" {
				t.Errorf("ParseFallback(%q) = %q, %q, %v; want %q, the detail, true", l.fallback, got, detail, ok, f)
			}
		})
	}
}

// kiro-cli runs the server out of the entry it extracted for this start, so the launcher runs that entry's node
// wherever the runtime lives, and cannot start without one.
func TestLaunch_RunsTheNodeOfTheEntryKiroCLINames(t *testing.T) {
	runtimeDir := filepath.Join("/srv/runtime", "3.10.2-fedcba9876543210")
	args := []string{"/app/marotte", "--experimental-wasm-modules", filepath.Join(runtimeDir, ServerRel), "--transport=stdio"}
	l, err := launch([]string{LaunchVar + "=" + testHash}, args, passes)
	if err != nil {
		t.Fatalf("launch: %v", err)
	}
	if want := filepath.Join(runtimeDir, "node"); l.node != want || l.argv[0] != want {
		t.Errorf("node = %q, argv[0] = %q; want %s", l.node, l.argv[0], want)
	}
	for name, args := range map[string][]string{
		"no server":          {"/app/marotte", "--experimental-wasm-modules", "--transport=stdio"},
		"a server elsewhere": {"/app/marotte", "/opt/acp-server.js"},
		"a relative entry":   {"/app/marotte", ServerRel},
		"only argv[0]":       {filepath.Join(entry, ServerRel)},
	} {
		if l, err := launch([]string{LaunchVar + "=" + testHash}, args, passes); err == nil {
			t.Errorf("%s: launch = %q, nil error; want a refusal", name, l.argv)
		}
	}
}

// A real node stands in for kiro-cli's: verifyNode passes the node whose hash and version match and names why another
// fails, quoting no path.
func TestVerifyNode(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "s3cr3t-entry")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	script := func(name, body string) (node, hash string) {
		t.Helper()
		node = filepath.Join(dir, name)
		syscall.ForkLock.RLock()
		err := os.WriteFile(node, []byte("#!/bin/sh\n"+body+"\n"), 0o700)
		syscall.ForkLock.RUnlock()
		if err != nil {
			t.Fatal(err)
		}
		h, err := FileSHA256(node)
		if err != nil {
			t.Fatal(err)
		}
		return node, h
	}
	validated, validatedHash := script("validated", "echo "+ValidatedNodeVersion)
	newer, newerHash := script("newer", "echo v24.11.0")
	broken, brokenHash := script("broken", "exit 3")
	for _, tc := range []struct {
		name, node, want string
		f                Fallback
		detail           []string
	}{
		{name: "the bundled node", node: validated, want: validatedHash},
		{name: "another node", node: validated, want: newerHash, f: NodeUnverified, detail: []string{"not the node it bundles"}},
		{
			name: "a missing node", node: filepath.Join(dir, "gone"), want: validatedHash, f: NodeUnverified,
			detail: []string{"cannot hash kiro-cli's node"},
		},
		{
			name: "another version", node: newer, want: newerHash, f: NodeVersion,
			detail: []string{"v24.11.0", ValidatedNodeVersion},
		},
		{name: "a failing --version", node: broken, want: brokenHash, f: NodeVersion, detail: []string{"--version failed"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, detail := verifyNode(tc.node, tc.want)
			if f != tc.f {
				t.Errorf("verifyNode = %q (%q), want %q", f, detail, tc.f)
			}
			for _, sub := range tc.detail {
				if !strings.Contains(detail, sub) {
					t.Errorf("detail %q does not name %q", detail, sub)
				}
			}
			if strings.Contains(detail, "s3cr3t") {
				t.Errorf("detail %q quotes the node's path", detail)
			}
		})
	}
}

func TestParseFallback_RefusesAnythingButTheLaunchersLine(t *testing.T) {
	for _, line := range []string{
		"",
		"kas exit code=1 reason=" + fallbackLine(NodeVersion, "x"),
		fallbackPrefix + "node_missing: x",
		strings.TrimSuffix(fallbackPrefix, ": "),
	} {
		if f, detail, ok := ParseFallback(line); ok {
			t.Errorf("ParseFallback(%q) = %q, %q, true; want false", line, f, detail)
		}
	}
}

// recordSymbol is KAS 3.5.0's own launcher contract: the global its startup logs as kas.server.compile_cache.
const recordSymbol = "kiro.agent.standaloneLauncher.compileCache"

// cacheFolder is PrepareCompileCache's folder under a fresh state directory.
func cacheFolder(t *testing.T) string {
	t.Helper()
	dir, err := PrepareCompileCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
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

// launchPreload runs launch with the cache folder dir and returns the preload's source.
func launchPreload(t *testing.T, dir string) string {
	t.Helper()
	l, err := launch([]string{CacheVar + "=" + dir, LaunchVar + "=" + testHash}, kiroCLIArgs(), passes)
	if err != nil {
		t.Fatalf("launch: %v", err)
	}
	_, src := cutPreload(t, l.argv, 1+len(Flags))
	return src
}

func TestLaunch_ImportsTheCompileCachePreload(t *testing.T) {
	state := t.TempDir()
	encoded := base64.StdEncoding.EncodeToString([]byte(filepath.Join(state, compileCacheDirName)))
	// The second start finds the folder the first created.
	for _, run := range []string{"first", "second"} {
		dir, err := PrepareCompileCache(state)
		if err != nil {
			t.Fatalf("%s start: %v", run, err)
		}
		src := launchPreload(t, dir)
		if !strings.Contains(src, `const dir = Buffer.from("`+encoded+`", "base64").toString("utf8");`) || !strings.Contains(src, "m.enableCompileCache(dir)") {
			t.Errorf("%s launch: preload = %q, want it to enable the compile cache in %s", run, src, dir)
		}
		if !strings.Contains(src, `Symbol.for("`+recordSymbol+`")`) {
			t.Errorf("%s launch: preload = %q, want it to record the result under Symbol.for(%q)", run, src, recordSymbol)
		}
	}
	fi, err := os.Lstat(filepath.Join(state, compileCacheDirName))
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
	environ := []string{"PATH=/bin", tmp, LaunchVar + "=" + testHash, NodePathVar + "=/app/marotte", HeapLimitVar + "=512", CacheVar + "=/state/c"}
	l, err := launch(environ, kiroCLIArgs(), passes)
	if err != nil {
		t.Fatalf("launch: %v", err)
	}
	if want := []string{"PATH=/bin", tmp}; !slices.Equal(l.env, want) {
		t.Errorf("env = %q, want %q", l.env, want)
	}
}

// The folder is named for the uid it must belong to, so a fake euid stands in for a folder another user created.
// The cache folder is made only under an absolute state directory, and an existing one any other account can write
// or that is a symlink keeps the cache off.
func TestPrepareCompileCache(t *testing.T) {
	if _, err := PrepareCompileCache("state"); err == nil {
		t.Error("PrepareCompileCache(relative) = nil error, want a refusal")
	}
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, dir string)
	}{
		{"group writable", func(t *testing.T, dir string) { mkdirMode(t, dir, 0o770) }},
		{"a symlink", func(t *testing.T, dir string) {
			if err := os.Symlink(t.TempDir(), dir); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := t.TempDir()
			tc.setup(t, filepath.Join(state, compileCacheDirName))
			if dir, err := PrepareCompileCache(state); err == nil {
				t.Errorf("PrepareCompileCache = %q, nil error; want the cache off", dir)
			}
		})
	}
}

func mkdirMode(t *testing.T, dir string, mode os.FileMode) {
	t.Helper()
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, mode); err != nil {
		t.Fatal(err)
	}
}

// With no folder named, the preload records the cache unavailable and enables nothing.
func TestLaunch_WithNoCacheFolderTheCacheIsOff(t *testing.T) {
	l, err := launch([]string{LaunchVar + "=" + testHash}, kiroCLIArgs(), passes)
	if err != nil {
		t.Fatalf("launch: %v", err)
	}
	if _, src := cutPreload(t, l.argv, 1+len(Flags)); !strings.Contains(src, `kind: "unavailable"`) || strings.Contains(src, "enableCompileCache") {
		t.Errorf("preload = %q, want an unavailable record and no enableCompileCache call", src)
	}
}

// TestPreload_EnablesTheCacheOnlyInTheEngine runs the preload on a real node: the cache is on in that process, in a
// per-version subfolder of the folder, and neither a variable nor the cache reaches a child node.
func TestPreload_EnablesTheCacheOnlyInTheEngine(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node on PATH")
	}
	dir := cacheFolder(t)
	l, err := launch([]string{CacheVar + "=" + dir, LaunchVar + "=" + testHash}, kiroCLIArgs(), passes)
	if err != nil {
		t.Fatalf("launch: %v", err)
	}
	argv := l.argv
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
	for _, v := range []string{"", "big", "-1", "0", "1024 --inspect", "ghp_s3cr3t"} {
		environ := []string{LaunchVar + "=" + testHash, HeapLimitVar + "=" + v}
		l, err := launch(environ, kiroCLIArgs(), passes)
		if err == nil {
			t.Errorf("launch(%s=%q) = %q, nil error; want a refusal", HeapLimitVar, v, l.argv)
			continue
		}
		if v != "" && strings.Contains(err.Error(), v) {
			t.Errorf("launch(%s=%q) error = %q, must not quote the value", HeapLimitVar, v, err)
		}
	}
}

func TestLaunch_RefusesAnEmptyNodeHash(t *testing.T) {
	if _, err := launch([]string{LaunchVar + "="}, kiroCLIArgs(), passes); err == nil {
		t.Error("launch(empty node hash) = nil error, want a refusal")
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

// The key reaches the server's own read at its start and nothing else: no program the engine starts, by whatever way it
// passes its environment on, and no later look at a variable of that name, as for ${KIRO_API_KEY} in an mcp.json.
func TestLaunch_TheAPIKeyReachesTheServerAlone(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node on PATH")
	}
	const key = "made-up-key-0123456789abcdef"
	for name, want := range map[string]string{"with the flags": testHash, "stock": Stock} {
		t.Run(name, func(t *testing.T) {
			l, err := launch([]string{LaunchVar + "=" + want, kirorelease.KiroAPIKeyVar + "=" + key}, kiroCLIArgs(), passes)
			if err != nil {
				t.Fatalf("launch: %v", err)
			}
			at := slices.Index(l.argv, "--experimental-wasm-modules")
			if name == "stock" && (at != 3 || l.fallback != "" || strings.Contains(strings.Join(l.argv, " "), Flags[0])) {
				t.Errorf("argv = %q, fallback %q; want the key's module alone ahead of kiro-cli's arguments", l.argv, l.fallback)
			}
			const script = `const early = {...process.env}, held = process.env;
held.SET_EARLY = "1";
const key = process.env.KIRO_API_KEY?.trim();
const {execFileSync, execSync, fork} = require("node:child_process");
const {Worker} = require("node:worker_threads");
const env = {
	early: JSON.stringify(early),
	command: execSync("env").toString(),
	spread: execFileSync("env", [], {env: {...process.env}}).toString(),
	tool: execFileSync("sh", ["-c", "env"], {env: Object.assign({}, held)}).toString(),
	git: execFileSync("git", ["-c", "alias.show-env=!env", "show-env"]).toString(),
	node: execFileSync(process.execPath, ["-p", "JSON.stringify(process.env)"]).toString(),
	again: String(process.env["KIRO_API_KEY"]) + String(held.KIRO_API_KEY) + String("KIRO_API_KEY" in process.env),
};
new Worker("require('node:worker_threads').parentPort.postMessage(JSON.stringify(process.env))", {eval: true})
	.on("message", (m) => { env.worker = m; console.log(JSON.stringify({key, set: process.env.SET_EARLY, env})); });`
			cmd := exec.CommandContext(t.Context(), node, append(importsOf(l.argv), "-e", script)...)
			cmd.Env = append(slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "NODE_OPTIONS=") }),
				kirorelease.KiroAPIKeyVar+"="+key)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("node with the preload: %v\n%s", err, stderr.String())
			}
			var got struct {
				Env map[string]string `json:"env"`
				Key string            `json:"key"`
				Set string            `json:"set"`
			}
			if err := json.Unmarshal(out, &got); err != nil {
				t.Fatalf("decode %q: %v", out, err)
			}
			if got.Key != key || got.Set != "1" {
				t.Errorf("the server reads %q, and its own variable %q; want the key and 1", got.Key, got.Set)
			}
			if len(got.Env) != 8 {
				t.Errorf("Setup: %d environments, want 8", len(got.Env))
			}
			for who, text := range got.Env {
				if strings.Contains(text, key) {
					t.Errorf("%s has the key", who)
				}
			}
		})
	}
	l, err := launch([]string{LaunchVar + "=" + Stock}, kiroCLIArgs(), passes)
	if err != nil || len(importsOf(l.argv)) != 0 {
		t.Errorf("without a key argv = %q, %v; want nothing of marotte's", l.argv, err)
	}
}

// importsOf are the --import pairs of argv.
func importsOf(argv []string) (out []string) {
	for i, a := range argv {
		if a == "--import" {
			out = append(out, a, argv[i+1])
		}
	}
	return out
}
