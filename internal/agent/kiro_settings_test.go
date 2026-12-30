package agent

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cplieger/go/core/filesafe"
	"github.com/cplieger/marotte/internal/testsupport/testhome"
)

// A size mismatch is a miss even when the mtime matches.
func TestCachedField_SizeTermInvalidates(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "cli.json")
	if err := os.WriteFile(path, []byte(`{"k":false}`), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	c := newCachedField(path, "k", false)
	// A matching identity with a different size isolates the size term, which catches a same-tick in-place rewrite.
	c.value = true
	c.id = filesafe.Identify(info)
	c.size = info.Size() + 1

	if got := c.get(); got != false {
		t.Errorf("cachedField.get() = %v, want false (size mismatch must invalidate the cache)", got)
	}
}

// TestCachedField_EqualLengthRenamePublishInvalidates pins the os.SameFile leg: kiro-cli
// publishes cli.json by rename (2.19.0), so an equal-length generation on the same mtime differs only by inode.
func TestCachedField_EqualLengthRenamePublishInvalidates(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := t.TempDir()
	path := filepath.Join(dir, "cli.json")
	fixed := time.Unix(1700000000, 0)

	const v1 = `{"k":true,"x":11}`
	const v2 = `{"k":false,"x":1}` // same length, so only the inode differs

	publish := func(content string) {
		t.Helper()
		if _, err := filesafe.WriteFile(ctx, path, []byte(content), filesafe.WithMode(0o600)); err != nil {
			t.Fatalf("publish %s: %v", content, err)
		}
		if err := os.Chtimes(path, fixed, fixed); err != nil {
			t.Fatalf("chtimes %s: %v", content, err)
		}
	}

	publish(v1)
	c := newCachedField(path, "k", false)
	if got := c.get(); !got {
		t.Fatalf("cachedField.get() with %s = false, want true", v1)
	}
	info1, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat v1: %v", err)
	}

	publish(v2)
	info2, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat v2: %v", err)
	}
	// Guards against a vacuous pass.
	if os.SameFile(info1, info2) {
		t.Fatalf("setup: the second publish reused the inode; this case needs a rename publish")
	}
	if info1.Size() != info2.Size() || !info1.ModTime().Equal(info2.ModTime()) {
		t.Fatalf("setup: generations differ in size (%d vs %d) or mtime (%v vs %v); only the inode may differ",
			info1.Size(), info2.Size(), info1.ModTime(), info2.ModTime())
	}

	if got := c.get(); got {
		t.Errorf("cachedField.get() after an equal-length rename publish of %s = true, want false", v2)
	}
}

func TestCachedField_BOMPrefixedFileIsRead(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "cli.json")
	if err := os.WriteFile(path, append([]byte{0xEF, 0xBB, 0xBF}, `{"k":false}`...), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := newCachedField(path, "k", true).get(); got {
		t.Errorf("cachedField.get() over a BOM-prefixed {\"k\":false} = true, want false (the default leaked through)")
	}
}

// chat.defaultModel resolves as kiro-cli resolves it: the workspace file over the global one unless the engine is
// untrusted, a non-id skipped and auto meaning KAS's own default.
func TestKiroDefaultModel(t *testing.T) {
	cases := map[string]struct {
		global, workspace string
		noHome            bool
		untrusted         bool
		wantModel         string
		wantPinned        bool
	}{
		"no file":                         {},
		"global only":                     {global: `{"chat.defaultModel":"claude-g"}`, wantModel: "claude-g"},
		"workspace over global":           {global: `{"chat.defaultModel":"claude-g"}`, workspace: `{"chat.defaultModel":"claude-w"}`, wantModel: "claude-w", wantPinned: true},
		"auto is none":                    {global: `{"chat.defaultModel":"auto"}`},
		"AUTO is none":                    {global: `{"chat.defaultModel":"AUTO"}`},
		"a workspace auto pins none":      {global: `{"chat.defaultModel":"claude-g"}`, workspace: `{"chat.defaultModel":"auto"}`, wantPinned: true},
		"a non-id is skipped":             {global: `{"chat.defaultModel":"claude-g"}`, workspace: `{"chat.defaultModel":"../evil"}`, wantModel: "claude-g"},
		"a non-string is skipped":         {global: `{"chat.defaultModel":"claude-g"}`, workspace: `{"chat.defaultModel":7}`, wantModel: "claude-g"},
		"a non-JSON workspace is skipped": {global: `{"chat.defaultModel":"claude-g"}`, workspace: `{not json`, wantModel: "claude-g"},
		"no HOME":                         {noHome: true, workspace: ``},
		// An untrusted engine reads no workspace settings file, so the global value decides and nothing is pinned.
		"untrusted skips the workspace": {
			global: `{"chat.defaultModel":"claude-g"}`, workspace: `{"chat.defaultModel":"claude-w"}`, untrusted: true, wantModel: "claude-g",
		},
		"untrusted with only a workspace value": {workspace: `{"chat.defaultModel":"claude-w"}`, untrusted: true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			home, work := t.TempDir(), t.TempDir()
			if tc.noHome {
				testhome.SetVar(t, "HOME", "")
			} else {
				testhome.SetVar(t, "HOME", home)
			}
			write := func(path, body string) {
				t.Helper()
				if body == "" {
					return
				}
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			write(filepath.Join(home, ".kiro", "settings", "cli.json"), tc.global)
			write(filepath.Join(work, ".kiro", "settings", "cli.json"), tc.workspace)

			fields := newDefaultModelFields(work)
			fields.untrusted = func() bool { return tc.untrusted }
			st := &Settings{lifecycle: &lifetime{kiroDefaultModel: fields}}
			if got := st.defaultModel(); got != tc.wantModel {
				t.Errorf("defaultModel() = %q, want %q", got, tc.wantModel)
			}
			rt := &Runtime{lifecycle: st.lifecycle}
			_, file := rt.DefaultModel()
			if pinned := file != ""; pinned != tc.wantPinned {
				t.Errorf("DefaultModelPin() file = %q, want pinned %v", file, tc.wantPinned)
			}
		})
	}
}

// The model and effort defaults follow the running engine's trust, which decides whether KAS reads the workspace file.
func TestKiroDefaults_FollowTheEnginesTrust(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub(t)
	for name, untrusted := range map[string]func() bool{
		"chat.defaultModel": h.lifecycle.kiroDefaultModel.untrusted, "chat.modelDefaults": h.lifecycle.kiroModelDefaults.untrusted,
	} {
		if untrusted == nil || untrusted() {
			t.Fatalf("%s on a trusted engine reads untrusted (or is not wired)", name)
		}
	}
	markEngineUntrusted(h)
	if !h.lifecycle.kiroDefaultModel.untrusted() || !h.lifecycle.kiroModelDefaults.untrusted() {
		t.Error("the defaults on an untrusted engine still read the workspace file")
	}
}
