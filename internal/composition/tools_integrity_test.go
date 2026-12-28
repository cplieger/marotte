package composition

// marotte turns toolbelt's root-integrity check ON and answers a refusal by running tool-less
// rather than refusing to boot; both halves are pinned.

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/marotte/internal/agent"
	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/chat/chattest"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/mcp/prewarm"
	"github.com/cplieger/toolbelt/v3"
	"golang.org/x/sys/unix"
)

// unfitRootMsg must match logRootIntegrityRefusal's per-finding message. The
// per-path lines ARE the operator-facing contract (the refusal reports which
// root and why, and repairs nothing), so a silent rename is a regression rather
// than a cosmetic edit.
const unfitRootMsg = "tools: managed root is not fit to execute from"

// captureDefaultLogger redirects slog's default for one call; toolbelt's own refusal line lands
// here too, since marotte sets no Config.Logger.
func captureDefaultLogger(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	capture.SwapDefault(t, slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	return &buf
}

// loggedUnfitPaths returns the paths the refusal named, sorted, and fails the
// test for any finding logged without a reason -- a path with no reason is a
// line an operator cannot act on, which defeats the point of reporting instead
// of repairing.
func loggedUnfitPaths(t *testing.T, logs *bytes.Buffer) []string {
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
		"a symlinked bin is the launcher dir the install probe executes": {
			plant: func(t *testing.T, _, toolsDir string) []string {
				bin := filepath.Join(toolsDir, "bin")
				if err := os.Symlink(t.TempDir(), bin); err != nil {
					t.Fatal(err)
				}
				return []string{bin}
			},
		},
		"a group-writable npm/bin lets a non-owner plant a launcher": {
			plant: func(t *testing.T, _, toolsDir string) []string {
				npmBin := filepath.Join(toolsDir, "npm", "bin")
				mkdirMode(t, npmBin, 0o775)
				return []string{npmBin}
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
		"a group-writable tools dir": {
			plant: func(t *testing.T, _, toolsDir string) []string {
				if err := os.Chmod(toolsDir, 0o775); err != nil {
					t.Fatal(err)
				}
				return []string{toolsDir}
			},
		},
		// The engine judges every directory above a managed root, so the tools dir below the
		// config dir is unfit too.
		"a group-writable config dir": {
			plant: func(t *testing.T, configDir, toolsDir string) []string {
				if err := os.Chmod(configDir, 0o775); err != nil {
					t.Fatal(err)
				}
				return []string{configDir, toolsDir}
			},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			configDir, toolsDir := fitTree(t)
			want := labelsOf(configDir, toolsDir, tc.plant(t, configDir, toolsDir))

			logs := captureDefaultLogger(t)
			tools, err := wireToolsEngine(&Config{ConfigDir: configDir, Tools: toolsRoot{dir: toolsDir}}, testRuntime(t), nil)
			if err != nil {
				t.Fatalf("an unfit root stopped the boot; a dev box whose volume drifted cannot be repaired from inside a container that will not start: %v", err)
			}
			engine, reason := tools.Engine()
			if engine != nil {
				t.Fatal("an engine was constructed over an unfit root; the integrity check is not enabled on the real config literal")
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

// TestBootTightensEveryRootTheEngineJudges plants every directory toolbelt documents its
// root-integrity check judging (docs/configuration.md "Root integrity check", v3.12.0)
// group-writable: the engine refuses exactly those, and comes up once healBootModes has run.
func TestBootTightensEveryRootTheEngineJudges(t *testing.T) {
	configDir, toolsDir := fitTree(t)
	documented := []string{configDir, toolsDir}
	for _, rel := range []string{
		"bin", "opt", "npm", "npm/bin", "npm/lib", "npm/lib/node_modules",
		"python", "python/bin", "python/tools", "python/interpreters",
	} {
		documented = append(documented, filepath.Join(toolsDir, filepath.FromSlash(rel)))
	}
	slices.Sort(documented)
	for _, dir := range documented {
		mkdirMode(t, dir, 0o775)
	}
	cfg := &Config{ConfigDir: configDir, Tools: toolsRoot{dir: toolsDir}, ToolCatalogPath: filepath.Join(t.TempDir(), "absent.json")}

	logs := captureDefaultLogger(t)
	tools, err := wireToolsEngine(cfg, testRuntime(t), nil)
	if err != nil {
		t.Fatalf("wireToolsEngine over group-writable roots = %v, want the degraded slot", err)
	}
	if engine, _ := tools.Engine(); engine != nil {
		t.Fatal("an engine came up over group-writable roots; the integrity check is off")
	}
	if got, want := loggedUnfitPaths(t, logs), labelsOf(configDir, toolsDir, documented); !slices.Equal(got, want) {
		t.Errorf("the engine refused %v; toolbelt documents %v", got, want)
	}

	healBootModes(configDir, toolsDir, "", "")
	healed, err := wireToolsEngine(cfg, testRuntime(t), nil)
	if err != nil {
		t.Fatalf("wireToolsEngine after the heal = %v", err)
	}
	t.Cleanup(healed.Close)
	if engine, reason := healed.Engine(); engine == nil {
		t.Errorf("no engine after healBootModes: %v", reason)
	}
}

// TestBootLeavesAnotherOwnersRootToTheOperator pins what healBootModes does not repair: a managed
// directory another account owns stays unfit after the heal, so the engine slot stays degraded and
// the refusal names that directory for the operator to chown.
func TestBootLeavesAnotherOwnersRootToTheOperator(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("handing a directory to another uid needs root")
	}
	configDir, toolsDir := fitTree(t)
	bin := filepath.Join(toolsDir, "bin")
	mkdirMode(t, bin, 0o755)
	if err := os.Chown(bin, 65501, -1); err != nil {
		t.Fatal(err)
	}
	healBootModes(configDir, toolsDir, "", "")

	logs := captureDefaultLogger(t)
	cfg := &Config{ConfigDir: configDir, Tools: toolsRoot{dir: toolsDir}, ToolCatalogPath: filepath.Join(t.TempDir(), "absent.json")}
	tools, err := wireToolsEngine(cfg, testRuntime(t), nil)
	if err != nil {
		t.Fatalf("wireToolsEngine over another owner's bin = %v, want the degraded slot", err)
	}
	if engine, _ := tools.Engine(); engine != nil {
		t.Fatal("an engine came up over a bin another account owns")
	}
	if got := loggedUnfitPaths(t, logs); !slices.Contains(got, "MAROTTE_TOOLS_DIR/bin") {
		t.Errorf("the refusal named %v, want MAROTTE_TOOLS_DIR/bin among them", got)
	}
}

// TestBootTrustsAnOwnerTheOperatorListed is the other half: the same plant with that uid in
// TRUSTED_INSTALL_UIDS brings the engine up, so the list reaches the engine and not only kiro-cli.
func TestBootTrustsAnOwnerTheOperatorListed(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("handing a directory to another uid needs root")
	}
	configDir, toolsDir := fitTree(t)
	bin := filepath.Join(toolsDir, "bin")
	mkdirMode(t, bin, 0o755)
	if err := os.Chown(bin, 65501, -1); err != nil {
		t.Fatal(err)
	}
	healBootModes(configDir, toolsDir, "", "")

	captureDefaultLogger(t)
	cfg := &Config{
		ConfigDir: configDir, Tools: toolsRoot{dir: toolsDir}, ToolCatalogPath: filepath.Join(t.TempDir(), "absent.json"),
		TrustedInstallUIDs: []int{65501},
	}
	tools, err := wireToolsEngine(cfg, testRuntime(t), nil)
	if err != nil {
		t.Fatalf("wireToolsEngine with the owner listed = %v, want an engine", err)
	}
	t.Cleanup(tools.Close)
	if engine, _ := tools.Engine(); engine == nil {
		t.Fatal("TRUSTED_INSTALL_UIDS did not reach the engine: it refused a bin the operator trusted")
	}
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

// TestBootFollowsTheTrustListOverAnACLGrant pins the TRUSTED_INSTALL_UIDS wiring without root, so
// CI runs it: an ACL grant to uid 65501 on bin refuses the engine, and listing that uid lets it
// up. No healBootModes: its g-w would clear the ACL mask.
func TestBootFollowsTheTrustListOverAnACLGrant(t *testing.T) {
	for name, tc := range map[string]struct {
		trusted []int
		up      bool
	}{"unlisted": {nil, false}, "listed": {[]int{65501}, true}} {
		t.Run(name, func(t *testing.T) {
			configDir, toolsDir := fitTree(t)
			bin := filepath.Join(toolsDir, "bin")
			mkdirMode(t, bin, 0o755)
			if err := unix.Setxattr(bin, "system.posix_acl_access", posixACLGrant(65501), 0); errors.Is(err, unix.ENOTSUP) {
				t.Skipf("this filesystem takes no POSIX ACL: %v", err)
			} else if err != nil {
				t.Fatalf("writing the ACL fixture: %v", err)
			}
			captureDefaultLogger(t)
			cfg := &Config{
				ConfigDir: configDir, Tools: toolsRoot{dir: toolsDir}, ToolCatalogPath: filepath.Join(t.TempDir(), "absent.json"),
				TrustedInstallUIDs: tc.trusted,
			}
			tools, err := wireToolsEngine(cfg, testRuntime(t), nil)
			if err != nil {
				t.Fatalf("wireToolsEngine = %v, want an engine or the degraded slot", err)
			}
			t.Cleanup(tools.Close)
			if engine, _ := tools.Engine(); (engine != nil) != tc.up {
				t.Fatalf("engine up = %v with TrustedInstallUIDs %v over a grant to 65501, want %v", engine != nil, tc.trusted, tc.up)
			}
		})
	}
}

// TestAppShutdownToleratesTheDegradedEngine asserts that no toolbelt method is nil-receiver safe, so Shutdown
// must skip the nil engine.
func TestAppShutdownToleratesTheDegradedEngine(t *testing.T) {
	configDir, toolsDir := fitTree(t)
	if err := os.Symlink(t.TempDir(), filepath.Join(toolsDir, "bin")); err != nil {
		t.Fatal(err)
	}
	captureDefaultLogger(t)

	tools, err := wireToolsEngine(&Config{ConfigDir: configDir, Tools: toolsRoot{dir: toolsDir}}, testRuntime(t), nil)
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
	purgeScheduler, err := chat.NewPurgeScheduler(chatStore, chat.PurgeConfig{
		Retention: func() time.Duration { return 0 },
		OnPurge:   func(marotte.ChatID, marotte.RecordID, []string) {},
	})
	if err != nil {
		t.Fatal(err)
	}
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

	tools, err := wireToolsEngine(&Config{ConfigDir: configDir}, testRuntime(t), nil)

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
