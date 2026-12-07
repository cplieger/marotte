package sshhosts

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// includeCrashCase is one Save that adds the Include line: the config it starts from, an optional editor save
// made just before the first exchange, and the bytes config may hold once a restart has recovered.
type includeCrashCase struct {
	editor func(root string)
	name   string
	b0     string
	keep   []string
	config []string
	absent bool
}

func includeCrashCases() []includeCrashCase {
	const b0, b1 = "B0\n", "B1 editor save\n"
	return []includeCrashCase{
		{name: "absent config", absent: true, config: []string{"", tLine[:len(tLine)-1]}},
		{name: "equal", b0: b0, keep: []string{b0}, config: []string{b0, tLine + b0}},
		{
			name: "restore", b0: b0, keep: []string{b1}, config: []string{b0, b1, tLine + b0},
			editor: func(root string) { renameSave(root, b1) },
		},
	}
}

// renameSave replaces root/config with body by a synced rename, as an editor saves; a failure leaves config as it
// was, which the outcome check then reports.
func renameSave(root, body string) {
	tmp := filepath.Join(root, ".config.swp")
	if os.WriteFile(tmp, []byte(body), 0o644) == nil {
		_ = os.Rename(tmp, filepath.Join(root, "config"))
	}
}

// crashHookFS runs before once, just ahead of the first RENAME_EXCHANGE, whether or not the process is dead.
type crashHookFS struct {
	*crashFS
	before func()
}

func (h *crashHookFS) Renameat2(olddirfd int, oldname string, newdirfd int, newname string, flags uint) error {
	if flags&unix.RENAME_EXCHANGE != 0 && h.before != nil {
		h.before()
		h.before = nil
	}
	return h.crashFS.Renameat2(olddirfd, oldname, newdirfd, newname, flags)
}

// includeCrashService plants tc's starting tree and returns a Service whose file calls go through a crashFS.
func includeCrashService(t *testing.T, tc includeCrashCase) (*Service, *crashFS, *bool) {
	t.Helper()
	s, dir := newTestService(t, Config{})
	plantKeyFiles(t, dir, "web1_ed25519")
	if !tc.absent {
		writeFile(t, filepath.Join(dir, "config"), tc.b0, 0o644)
	}
	c := newCrashFS(t, dir)
	h := &crashHookFS{crashFS: c}
	saved := new(bool)
	if tc.editor != nil {
		h.before = func() { c.External(tc.editor); *saved = true }
	}
	s.fs = h
	return s, c, saved
}

// assertIncludeRecovered restarts on tree and checks I6 and I9: config holds one of the case's outcomes, every
// version the case must keep is at config or in a slot, each slot has one row equal to its bytes, displaced/
// holds no temp, tx/ is empty, and marotte.conf is absent or a whole render.
func assertIncludeRecovered(t *testing.T, tree string, tc includeCrashCase, saved bool) {
	t.Helper()
	r, err := New(&Config{Dir: openTestDir(t, tree), Runner: newFakeRunner(t, tree)})
	if err != nil {
		t.Fatalf("New after the crash: %v", err)
	}
	defer func() { _ = r.Close() }()
	b, err := os.ReadFile(filepath.Join(tree, "config"))
	config := string(b)
	switch {
	case os.IsNotExist(err) && tc.absent:
		config = ""
	case err != nil:
		t.Fatalf("read config: %v", err)
	}
	if !slices.Contains(tc.config, config) {
		t.Errorf("config = %q, want one of %q", config, tc.config)
	}
	slots := mapValues(slotBodies(t, tree, r.priv))
	keep := tc.keep
	if tc.editor != nil && !saved {
		keep = []string{tc.b0}
	}
	for _, v := range keep {
		if config != v && !slices.Contains(slots, v) {
			t.Errorf("%q is neither at config nor in a slot (slots %q)", v, slots)
		}
	}
	if left := txEntries(t, tree); len(left) != 0 {
		t.Errorf("tx/ holds %q after the restart", left)
	}
	managed, err := os.ReadFile(filepath.Join(tree, "config.d", "marotte.conf"))
	if err == nil && (!strings.Contains(string(managed), "Host web1\n") || !strings.HasSuffix(string(managed), "\n")) {
		t.Errorf("marotte.conf = %q, want the whole render", managed)
	} else if err != nil && !os.IsNotExist(err) {
		t.Errorf("read marotte.conf: %v", err)
	}
}

// TestIncludeCrashPoints stops the process at every fsx call of a Save that adds the Include line, then restarts;
// at each stop a power loss also drops any subset of the changes not yet synced before the restart.
func TestIncludeCrashPoints(t *testing.T) {
	t.Parallel()
	for _, tc := range includeCrashCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, c, _ := includeCrashService(t, tc)
			_, _ = s.SaveHost(t.Context(), web1())
			calls := c.Calls()
			for n := 1; n <= calls; n++ {
				t.Run("call "+strconv.Itoa(n), func(t *testing.T) {
					t.Parallel()
					s, c, saved := includeCrashService(t, tc)
					c.CrashAt(n)
					_, _ = s.SaveHost(t.Context(), web1())
					forEachSubset(t, c.Pending(), func(keep func(int) bool) {
						assertIncludeRecovered(t, c.PowerLoss(keep), tc, *saved)
					})
					assertIncludeRecovered(t, c.root, tc, *saved)
				})
			}
			t.Run("power loss after the answer", func(t *testing.T) {
				t.Parallel()
				s, c, saved := includeCrashService(t, tc)
				_, _ = s.SaveHost(t.Context(), web1())
				forEachSubset(t, c.Pending(), func(keep func(int) bool) {
					assertIncludeRecovered(t, c.PowerLoss(keep), tc, *saved)
				})
			})
		})
	}
}
