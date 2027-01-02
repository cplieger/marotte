package composition

// A tools folder that is no folder, or leads elsewhere, leaves marotte running without tools; one that others can write
// to only warns.

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/marotte/internal/agent"
	"github.com/cplieger/marotte/internal/chat/archive"
	"github.com/cplieger/marotte/internal/chat/chattest"
	"github.com/cplieger/marotte/internal/mcp/prewarm"
	"github.com/cplieger/toolbelt/v3"
	"golang.org/x/sys/unix"
)

// unfitRootMsg must match logRootIntegrityRefusal's per-finding message. The
// per-path lines ARE the operator-facing contract (the refusal reports which
// root and why, and repairs nothing), so a silent rename is a regression rather
// than a cosmetic edit.
const unfitRootMsg = "tools: this is no folder the tools can be installed in"

// captureDefaultLogger redirects slog's default for one call; toolbelt's own refusal line lands
// here too, since marotte sets no Config.Logger.
func captureDefaultLogger(t *testing.T) *lockedBuffer {
	t.Helper()
	buf := &lockedBuffer{}
	capture.SwapDefault(t, slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	return buf
}

// loggedUnfitPaths returns the paths the refusal named, sorted, and fails the
// test for any finding logged without a reason -- a path with no reason is a
// line an operator cannot act on, which defeats the point of reporting instead
// of repairing.
func loggedUnfitPaths(t *testing.T, logs *lockedBuffer) []string {
	t.Helper()
	var found []string
	dec := json.NewDecoder(bytes.NewReader(logs.Bytes()))
	for {
		var rec struct {
			Msg    string `json:"msg"`
			Path   string `json:"path"`
			Reason string `json:"reason"`
		}
		if err := dec.Decode(&rec); err != nil {
			break
		}
		if rec.Msg != unfitRootMsg {
			continue
		}
		if rec.Reason == "" {
			t.Errorf("finding for %q logged no reason", rec.Path)
		}
		found = append(found, rec.Path)
	}
	slices.Sort(found)
	return found
}

// labelsOf names each path as the refusal log does, by the setting its folder comes from.
func labelsOf(configDir, toolsDir string, paths []string) []string {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		switch {
		case p == toolsDir:
			p = "MAROTTE_TOOLS_DIR"
		case strings.HasPrefix(p, toolsDir+"/"):
			p = "MAROTTE_TOOLS_DIR/" + strings.TrimPrefix(p, toolsDir+"/")
		case p == configDir:
			p = "KIRO_CONFIG_DIR"
		}
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

// fitTree builds the layout production runs -- the tools dir inside the config
// dir -- with both roots fit, so a case's plant() is the only defect present.
func fitTree(t *testing.T) (configDir, toolsDir string) {
	t.Helper()
	configDir = t.TempDir()
	toolsDir = filepath.Join(configDir, "tools")
	if err := os.MkdirAll(toolsDir, 0o750); err != nil {
		t.Fatal(err)
	}
	return configDir, toolsDir
}

// testRuntime is a real agent rather than nil: both failure arms return before the runtime is
// touched, so a nil would hide a regression that reached it.
func testRuntime(t *testing.T) *agent.Runtime {
	t.Helper()
	store, err := chattest.Open(t, filepath.Join(t.TempDir(), "chats"))
	if err != nil {
		t.Fatalf("chat store: %v", err)
	}
	h := agent.New(t.Context(), t.TempDir(), nil, store)
	t.Cleanup(func() {
		if err := h.Shutdown(context.Background()); err != nil {
			t.Errorf("runtime shutdown: %v", err)
		}
	})
	return h
}

// mkdirMode creates a directory at an EXACT mode. MkdirAll applies the process umask, so a
// group-writable fixture has to chmod afterwards or it silently lands at 0755 and the case asserts
// nothing.
func mkdirMode(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(path, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

// TestWireToolsEngineDegradesOnRootIntegrityRefusal asserts that an unfit managed root leaves marotte running
// without the tools subsystem.
func TestWireToolsEngineDegradesOnRootIntegrityRefusal(t *testing.T) {
	tests := map[string]struct {
		// plant introduces the defect and returns the paths the check must
		// name, in any order.
		plant func(t *testing.T, configDir, toolsDir string) []string
	}{
		"a bin that leads out of the tools folder": {
			plant: func(t *testing.T, _, toolsDir string) []string {
				bin := filepath.Join(toolsDir, "bin")
				if err := os.Symlink(t.TempDir(), bin); err != nil {
					t.Fatal(err)
				}
				return []string{bin}
			},
		},
		"a regular file where opt belongs": {
			plant: func(t *testing.T, _, toolsDir string) []string {
				opt := filepath.Join(toolsDir, "opt")
				if err := os.WriteFile(opt, []byte("not a dir"), 0o600); err != nil {
					t.Fatal(err)
				}
				return []string{opt}
			},
		},
		"a symlinked npm redirects its bin out of the tree": {
			plant: func(t *testing.T, _, toolsDir string) []string {
				outside := t.TempDir()
				if err := os.MkdirAll(filepath.Join(outside, "bin"), 0o750); err != nil {
					t.Fatal(err)
				}
				npm := filepath.Join(toolsDir, "npm")
				if err := os.Symlink(outside, npm); err != nil {
					t.Fatal(err)
				}
				return []string{npm, filepath.Join(npm, "bin")}
			},
		},
		"a file where the tools folder belongs": {
			plant: func(t *testing.T, _, toolsDir string) []string {
				if err := os.Remove(toolsDir); err != nil {
					t.Fatal(err)
				}
				writeConfig(t, toolsDir, "not a dir")
				all := []string{toolsDir}
				for _, rel := range []string{
					"bin", "opt", "own", "npm", "npm/bin", "npm/lib", "npm/lib/node_modules",
					"python", "python/bin", "python/tools", "python/interpreters",
				} {
					all = append(all, filepath.Join(toolsDir, filepath.FromSlash(rel)))
				}
				return all
			},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			configDir, toolsDir := fitTree(t)
			want := labelsOf(configDir, toolsDir, tc.plant(t, configDir, toolsDir))

			logs := captureDefaultLogger(t)
			tools, err := wireToolsEngine(&Config{ConfigDir: configDir, Tools: toolsRoot{dir: toolsDir}}, ownCatalog, testRuntime(t), nil)
			if err != nil {
				t.Fatalf("an unfit root stopped the boot; a dev box whose volume drifted cannot be repaired from inside a container that will not start: %v", err)
			}
			engine, reason := tools.Engine()
			if engine != nil {
				t.Fatal("an engine was constructed over an unfit root")
			}
			if !errors.Is(reason, errToolsRootUnfit) {
				t.Errorf("Engine() reason over an unfit root = %v, want %v", reason, errToolsRootUnfit)
			}
			if got := loggedUnfitPaths(t, logs); !slices.Equal(got, want) {
				t.Errorf("findings named %v, want %v; logs:\n%s", got, want, logs.String())
			}
			for line := range strings.SplitSeq(logs.String(), "\n") {
				if strings.Contains(line, unfitRootMsg) && strings.Contains(line, configDir) {
					t.Errorf("marotte's refusal names the operator's path: %s", line)
				}
			}
		})
	}
}

const writableFolderMsg = "tools.folder.writable_by_others"

// Who else can write to the folders is the operator's decision: the engine starts, warns once a tree and names the
// folder, and the rights stay as they are.
func TestBoot_StartsOverFoldersOthersCanWrite(t *testing.T) {
	asRoot := func(t *testing.T) {
		t.Helper()
		if os.Geteuid() != 0 {
			t.Skip("handing a directory to another uid needs root")
		}
	}
	for name, tc := range map[string]struct {
		plant   func(t *testing.T, configDir, toolsDir string)
		dir     string
		account string
	}{
		"every folder is writable by its group": {
			plant: func(t *testing.T, configDir, toolsDir string) {
				t.Helper()
				// The folders toolbelt's docs/configuration.md "Root integrity check" names.
				for _, rel := range []string{
					"", "bin", "opt", "npm", "npm/bin", "npm/lib", "npm/lib/node_modules",
					"python", "python/bin", "python/tools", "python/interpreters",
				} {
					mkdirMode(t, filepath.Join(toolsDir, filepath.FromSlash(rel)), 0o777)
				}
				mkdirMode(t, configDir, 0o777)
			},
			dir: "ConfigDir",
		},
		"another account owns bin": {
			plant: func(t *testing.T, _, toolsDir string) {
				t.Helper()
				asRoot(t)
				bin := filepath.Join(toolsDir, "bin")
				mkdirMode(t, bin, 0o755)
				if err := os.Chown(bin, 65501, -1); err != nil {
					t.Fatal(err)
				}
			},
			dir: "bin", account: "user 65501",
		},
		"an access list lets another account write to bin": {
			plant: func(t *testing.T, _, toolsDir string) {
				t.Helper()
				bin := filepath.Join(toolsDir, "bin")
				mkdirMode(t, bin, 0o755)
				if err := unix.Setxattr(bin, "system.posix_acl_access", posixACLGrant(65501), 0); errors.Is(err, unix.ENOTSUP) {
					t.Skipf("this filesystem takes no POSIX ACL: %v", err)
				} else if err != nil {
					t.Fatalf("writing the ACL fixture: %v", err)
				}
			},
			dir: "bin", account: "user 65501",
		},
	} {
		t.Run(name, func(t *testing.T) {
			configDir, toolsDir := fitTree(t)
			tc.plant(t, configDir, toolsDir)
			before := modesBelow(t, configDir)
			logs := captureDefaultLogger(t)
			cfg := &Config{ConfigDir: configDir, Tools: toolsRoot{dir: toolsDir}, ToolCatalogPath: filepath.Join(t.TempDir(), "absent.json")}

			tools, err := wireToolsEngine(cfg, ownCatalog, testRuntime(t), nil)
			if err != nil {
				t.Fatalf("wireToolsEngine = %v, want the engine", err)
			}
			t.Cleanup(tools.close)

			assertUp(t, tools, "over folders others can write to")
			after := modesBelow(t, configDir)
			for path, mode := range before {
				if after[path] != mode {
					t.Errorf("%s has mode %v after the start, want %v kept", path, after[path], mode)
				}
			}
			var warned []string
			dec := json.NewDecoder(bytes.NewReader(logs.Bytes()))
			for {
				var rec struct{ Level, Msg, Dir, Account string }
				if dec.Decode(&rec) != nil {
					break
				}
				if rec.Level == "WARN" && strings.HasPrefix(rec.Msg, writableFolderMsg) && (tc.account == "" || rec.Account == tc.account) {
					warned = append(warned, rec.Dir)
				}
			}
			if !slices.Equal(warned, []string{tc.dir}) {
				t.Errorf("warned of the folders %q, want %q; logs:\n%s", warned, tc.dir, logs)
			}
		})
	}
}

func modesBelow(t *testing.T, root string) map[string]fs.FileMode {
	t.Helper()
	modes := map[string]fs.FileMode{}
	if err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err == nil {
			modes[path] = info.Mode()
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return modes
}

// posixACLGrant is a POSIX access ACL (user::rwx user:<uid>:rwx group::r-x mask::rwx other::r-x)
// in the kernel's system.posix_acl_access encoding.
func posixACLGrant(uid uint32) []byte {
	b := binary.LittleEndian.AppendUint32(nil, 2)
	for _, e := range []struct {
		tag, perm uint16
		id        uint32
	}{{1, 7, ^uint32(0)}, {2, 7, uid}, {4, 5, ^uint32(0)}, {0x10, 7, ^uint32(0)}, {0x20, 5, ^uint32(0)}} {
		b = binary.LittleEndian.AppendUint16(b, e.tag)
		b = binary.LittleEndian.AppendUint16(b, e.perm)
		b = binary.LittleEndian.AppendUint32(b, e.id)
	}
	return b
}

// TestAppShutdownToleratesTheDegradedEngine asserts that no toolbelt method is nil-receiver safe, so Shutdown
// must skip the nil engine.
func TestAppShutdownToleratesTheDegradedEngine(t *testing.T) {
	configDir, toolsDir := fitTree(t)
	if err := os.Symlink(t.TempDir(), filepath.Join(toolsDir, "bin")); err != nil {
		t.Fatal(err)
	}
	captureDefaultLogger(t)

	tools, err := wireToolsEngine(&Config{ConfigDir: configDir, Tools: toolsRoot{dir: toolsDir}}, ownCatalog, testRuntime(t), nil)
	if err != nil {
		t.Fatalf("wireToolsEngine over an unfit root = %v, want the degraded slot", err)
	}
	if engine, _ := tools.Engine(); engine != nil {
		t.Fatal("Setup: an engine came up over an unfit root")
	}

	chatStore, err := chattest.Open(t, filepath.Join(t.TempDir(), "chats"))
	if err != nil {
		t.Fatal(err)
	}
	purgeScheduler := archive.NewPurgeScheduler(&archive.Config{Chats: chatStore, Retention: func() time.Duration { return 0 }})
	app := &App{
		Runtime:        agent.New(t.Context(), t.TempDir(), nil, chatStore),
		purgeScheduler: purgeScheduler,
		mcpPrewarm:     prewarm.NewRunner(t.Context(), nil),
		tools:          tools,
		stopKiro:       func() {},
	}
	app.Shutdown()
}

// TestWireToolsEngineKeepsOtherFailuresFatal asserts that degrading on any New error would turn an
// unrelated regression into a tool-less boot.
func TestWireToolsEngineKeepsOtherFailuresFatal(t *testing.T) {
	configDir, _ := fitTree(t)
	logs := captureDefaultLogger(t)

	tools, err := wireToolsEngine(&Config{ConfigDir: configDir}, ownCatalog, testRuntime(t), nil)

	if err == nil {
		t.Fatal("a missing tools dir was absorbed into a tool-less boot; only an unfit root or an unusable tools.json may degrade")
	}
	if tools != nil {
		t.Error("a slot was returned alongside a fatal error")
	}
	if errors.Is(err, toolbelt.ErrRootIntegrity) {
		t.Errorf("a configuration failure classified as a root-integrity refusal: %v", err)
	}
	if !strings.Contains(err.Error(), "tools engine:") {
		t.Errorf("error wrapping changed to %q; callers and logs read this prefix", err)
	}
	if got := loggedUnfitPaths(t, logs); len(got) != 0 {
		t.Errorf("a non-integrity failure logged root findings %v", got)
	}
}
