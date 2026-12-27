package filebrowse

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func (s Sensitive) with(extra ...sensitivePath) Sensitive {
	return Sensitive{list: append(slices.Clone(extra), s.entries()...)}
}

func TestSensitive_DefaultRootKeepsEveryExistingEntry(t *testing.T) {
	want := []sensitivePath{
		{Path: "/config/kiro/", IsDir: true},
		{Path: "/config/home/", IsDir: true},
		{Path: "/config/chats/", IsDir: true},
		{Path: "/config/push-subs.json"},
		{Path: "/config/vapid-keys.json"},
		{Path: "/config/mcp.json", Family: true},
		{Path: "/config/mcp-secrets.json", Family: true},
		{Path: "/config/forge-store/", IsDir: true},
		{Path: "/config/forge-key/", IsDir: true},
		{Path: "/config/signin.json", Family: true},
	}
	for name, s := range map[string]Sensitive{"zero value": {}, "NewSensitive(\"\")": NewSensitive("")} {
		t.Run(name, func(t *testing.T) {
			if got := s.entries(); !slices.Equal(got, want) {
				t.Errorf("entries() = %v, want %v", got, want)
			}
		})
	}
	for _, p := range []string{
		"/config/forge-store/credentials.json", "/config/forge-key/forge-store.key", "/config/forge-key/forge-store.key.lock",
		"/config/signin.json",
	} {
		if !(Sensitive{}).Blocks(p) {
			t.Errorf("Blocks(%q) = false, want true", p)
		}
	}
	for _, d := range []string{"/config/forge-store", "/config/forge-key"} {
		if !(Sensitive{}).protectedDir(d) {
			t.Errorf("protectedDir(%q) = false, want true", d)
		}
	}
}

// A symlinked config root is blocked under both spellings: the docs scanner
// compares resolved paths, the file browser compares both forms.
func TestSensitive_SymlinkedRootBlocksBothSpellings(t *testing.T) {
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "cfg")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	sens := NewSensitive(link)
	for _, p := range []string{filepath.Join(link, "signin.json"), filepath.Join(real, "signin.json")} {
		if !sens.Blocks(p) {
			t.Errorf("Blocks(%q) = false, want true", p)
		}
	}
}

// A store that cannot parse its file renames it aside beside itself, and the
// copy holds the same secrets as the original.
func TestSensitive_BlocksTheCopiesAStoreMovesAside(t *testing.T) {
	root := t.TempDir()
	sens := NewSensitive(root)
	for _, name := range []string{
		"mcp.json.corrupt.20260101-000000.12",
		"mcp-secrets.json.corrupt",
		"signin.json.corrupt",
	} {
		if p := filepath.Join(root, name); !sens.Blocks(p) {
			t.Errorf("Blocks(%q) = false, want true", p)
		}
	}
	if p := filepath.Join(root, "mcp.jsonl"); sens.Blocks(p) {
		t.Errorf("Blocks(%q) = true, want false: only a dotted extension of the name is its copy", p)
	}
}

// A config root other than /config (KIRO_CONFIG_DIR) moves every entry with it,
// and the forge files are refused through every route that reaches them.
func TestSensitive_NonDefaultConfigRootBlocksTheStoreAndTheKey(t *testing.T) {
	root := t.TempDir()
	store := filepath.Join(root, "forge-store")
	keys := filepath.Join(root, "forge-key")
	for _, d := range []string{store, keys} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{
		filepath.Join(store, "credentials.json"), filepath.Join(keys, "forge-store.key"),
	} {
		if err := os.WriteFile(p, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	sens := NewSensitive(root)
	h, err := New(sens, testRoots(root))
	if err != nil {
		t.Fatal(err)
	}
	prefix := strings.TrimPrefix(root, "/")

	for _, rel := range []string{"forge-store/credentials.json", "forge-key/forge-store.key"} {
		if rec := getReq(t, h, "/api/file?path="+prefix+"/"+rel); rec.Code != http.StatusForbidden {
			t.Errorf("GET %s: status = %d, want 403; body=%s", rel, rec.Code, rec.Body.String())
		}
	}
	for _, dir := range []string{"forge-store", "forge-key"} {
		if rec := postReq(t, h, "/api/files/action",
			`{"action":"delete","path":"`+prefix+`/`+dir+`"}`); rec.Code != http.StatusForbidden {
			t.Errorf("delete %s: status = %d, want 403; body=%s", dir, rec.Code, rec.Body.String())
		}
		if rec := postReq(t, h, "/api/files/action",
			`{"action":"rename","path":"`+prefix+`/`+dir+`","name":"elsewhere"}`); rec.Code != http.StatusForbidden {
			t.Errorf("rename %s: status = %d, want 403; body=%s", dir, rec.Code, rec.Body.String())
		}
	}
	for _, p := range []string{filepath.Join(store, "credentials.json"), filepath.Join(keys, "forge-store.key")} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s gone after refused operations: %v", p, err)
		}
	}
	if !sens.Blocks(filepath.Join(root, "home", ".gitconfig")) {
		t.Error("home/ is not rooted at the configured directory")
	}
	if sens.Blocks("/config/signin.json") {
		t.Error("a non-default root still blocks the /config spelling; the list did not move")
	}
}

func TestSensitive_ExposedByFollowsANonDefaultRoot(t *testing.T) {
	sens := NewSensitive("/cfg")
	cases := []struct {
		dir  string
		want bool
	}{
		{"/cfg/home", true},
		{"/cfg/home/.kiro", true},
		{"/cfg", true},
		{"/", true},
		{"/cfg/signin.json", true},
		{"/cfg/workspace/.kiro", false},
		{"/cfg/homework", false},
		{"/workspace/.kiro", false},
	}
	for _, tc := range cases {
		if got := sens.ExposedBy(tc.dir); got != tc.want {
			t.Errorf("ExposedBy(%q) = %v, want %v", tc.dir, got, tc.want)
		}
	}
}

func TestSensitive_ExposedByRefusesEveryTreeReachingABlockedPath(t *testing.T) {
	cases := []struct {
		dir  string
		want bool
	}{
		{"/config/home/proj", true},
		{"/config/home", true},
		{"/config", true},
		{"/", true},
		{"/config/mcp.json.d", true},
		{"/config/mcp.json", true},
		{"/config/tools", false},
		{"/configx/home", false},
		{"/workspace/demo", false},
	}
	for _, tc := range cases {
		if got := (Sensitive{}).ExposedBy(tc.dir); got != tc.want {
			t.Errorf("ExposedBy(%q) = %v, want %v", tc.dir, got, tc.want)
		}
	}
}

func TestBrowseRootRefusesKernelTrees(t *testing.T) {
	link := filepath.Join(t.TempDir(), "proc-link")
	if err := os.Symlink("/proc", link); err != nil {
		t.Fatal(err)
	}
	for _, root := range []string{"/proc", "/proc/self", "/sys/x", "/dev", link} {
		t.Run(root, func(t *testing.T) {
			roots, invalid := ParseBrowseRoots(root)
			if len(roots) != 0 || len(invalid) != 1 || !strings.Contains(invalid[0], "kernel trees cannot be browsed") {
				t.Errorf("ParseBrowseRoots(%q) = %v, %v; want one kernel-tree refusal", root, roots, invalid)
			}
			mounts, errs := openMounts(testRoots(root))
			for _, m := range mounts {
				_ = m.root.Close()
			}
			if len(mounts) != 0 || len(errs) != 1 || !strings.Contains(errs[0].Error(), "kernel trees cannot be browsed") {
				t.Errorf("openMounts(%q) = %d mounts, %v; want one kernel-tree refusal", root, len(mounts), errs)
			}
		})
	}
	if roots, invalid := ParseBrowseRoots("/procfs:/devices"); len(roots) != 2 || len(invalid) != 0 {
		t.Errorf("a sibling name sharing a prefix = %v, %v; want both kept", roots, invalid)
	}
}

func TestProtectedDirsBothSpellings(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	if err := os.MkdirAll(filepath.Join(real, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	for _, s := range []Sensitive{{}, NewSensitive(filepath.Join(base, "config"))} {
		p := s.WithProtectedDirs(filepath.Join(link, ".ssh") + "/")
		for _, blocked := range []string{
			filepath.Join(link, ".ssh", "id_ed25519"),
			filepath.Join(real, ".ssh", "id_ed25519"),
			filepath.Join(real, ".ssh", "marotte-keys", "k", "id"),
		} {
			if !p.Blocks(blocked) {
				t.Errorf("Blocks(%q) = false; want a protected directory's contents blocked", blocked)
			}
		}
		for _, dir := range []string{link, real, filepath.Join(real, ".ssh")} {
			if !p.ExposedBy(dir) {
				t.Errorf("ExposedBy(%q) = false; want a tree reaching the protected directory refused", dir)
			}
		}
		if p.Blocks(filepath.Join(real, "notes.txt")) || p.ExposedBy(filepath.Join(real, "work")) {
			t.Error("a sibling of the protected directory is blocked")
		}
		if !p.Blocks("/config/home/x") && s.list == nil {
			t.Error("the zero value lost its default deny list")
		}
		if s.Blocks(filepath.Join(real, ".ssh", "id_ed25519")) {
			t.Error("WithProtectedDirs changed its receiver")
		}
	}
}

func TestMovedProtectedDirUnderBrowseRoot(t *testing.T) {
	base := t.TempDir()
	ssh := filepath.Join(base, "home", ".ssh")
	work := filepath.Join(base, "work")
	for _, d := range []string{ssh, work} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(ssh, "sentinel_key"), []byte("SENTINEL-NOT-A-KEY\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := Sensitive{}.WithProtectedDirs(ssh)
	moved := filepath.Join(work, "x")
	if err := os.Rename(ssh, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(ssh, 0o700); err != nil {
		t.Fatal(err)
	}
	h, err := New(s, testRoots(work))
	if err != nil {
		t.Fatal(err)
	}
	prefix := strings.TrimPrefix(work, "/")
	key := prefix + "/x/sentinel_key"
	t.Run("list", func(t *testing.T) {
		if rec := getReq(t, h, "/api/files?path="+prefix+"/x"); rec.Code != http.StatusForbidden {
			t.Errorf("list of the moved directory = %d %s; want 403", rec.Code, rec.Body.String())
		}
	})
	t.Run("read", func(t *testing.T) {
		if rec := getReq(t, h, "/api/file?path="+key); rec.Code != http.StatusForbidden {
			t.Errorf("read = %d %s; want 403", rec.Code, rec.Body.String())
		}
	})
	t.Run("download", func(t *testing.T) {
		if rec := getReq(t, h, DownloadPath+"?path="+key); rec.Code != http.StatusForbidden {
			t.Errorf("download = %d; want 403", rec.Code)
		}
	})
	t.Run("zip", func(t *testing.T) {
		rec := postReq(t, h, "/api/files/download", `{"paths":["`+prefix+`"]}`)
		if strings.Contains(rec.Body.String(), "sentinel_key") {
			t.Error("the archive of the browse root holds the moved directory's file")
		}
	})
	t.Run("search", func(t *testing.T) {
		for _, mode := range []string{"names", "contents"} {
			q := "sentinel"
			if mode == "contents" {
				q = "SENTINEL-NOT-A-KEY"
			}
			rec := searchReq(t, h, map[string]string{"path": prefix, "q": q, "mode": mode})
			if strings.Contains(rec.Body.String(), "sentinel_key") {
				t.Errorf("%s search found the moved directory's file: %s", mode, rec.Body.String())
			}
		}
	})
	if rec := getReq(t, h, "/api/files?path="+prefix); rec.Code != http.StatusOK {
		t.Errorf("the browse root itself = %d; want 200", rec.Code)
	}
}
