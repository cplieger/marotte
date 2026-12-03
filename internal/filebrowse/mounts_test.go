package filebrowse

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

// testRoots labels dirs "browse root N" by their one-based position.
func testRoots(dirs ...string) []Root {
	roots := make([]Root, len(dirs))
	for i, d := range dirs {
		roots[i] = Root{Dir: d, Label: fmt.Sprintf("browse root %d", i+1)}
	}
	return roots
}

func TestParseBrowseRoots(t *testing.T) {
	cases := []struct {
		name        string
		raw         string
		wantRoots   []string
		wantInvalid int
	}{
		{name: "empty", raw: "", wantRoots: nil},
		{name: "single", raw: "/tmp", wantRoots: []string{"/tmp"}},
		{name: "multiple", raw: "/tmp:/data", wantRoots: []string{"/tmp", "/data"}},
		{name: "whitespace_and_empty_entries", raw: " /tmp : :/data ", wantRoots: []string{"/tmp", "/data"}},
		{name: "relative_rejected", raw: "tmp:/data", wantRoots: []string{"/data"}, wantInvalid: 1},
		{name: "root_grant_rejected", raw: "/:/data", wantRoots: []string{"/data"}, wantInvalid: 1},
		{name: "cleaned_and_deduped", raw: "/tmp/:/tmp//x/..:/tmp", wantRoots: []string{"/tmp"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			roots, invalid := ParseBrowseRoots(tc.raw)
			dirs := make([]string, 0, len(roots))
			for _, r := range roots {
				dirs = append(dirs, r.Dir)
			}
			if !slices.Equal(dirs, tc.wantRoots) {
				t.Errorf("roots = %v, want %v", dirs, tc.wantRoots)
			}
			if len(invalid) != tc.wantInvalid {
				t.Errorf("invalid = %v, want %d entries", invalid, tc.wantInvalid)
			}
		})
	}
}

func TestParseBrowseRoots_LabelsEachRootByItsPositionInTheList(t *testing.T) {
	roots, _ := ParseBrowseRoots(" :rel:/srv/a:/srv/a/:/srv/b")
	want := []Root{{Dir: "/srv/a", Label: "MAROTTE_BROWSE_ROOTS entry 3"}, {Dir: "/srv/b", Label: "MAROTTE_BROWSE_ROOTS entry 5"}}
	if !slices.Equal(roots, want) {
		t.Errorf("ParseBrowseRoots() = %v, want %v", roots, want)
	}
}

func TestNew_SkipsUnusableRoots_FailsOnZero(t *testing.T) {
	good := t.TempDir()
	h, err := New(Sensitive{}, testRoots("/does-not-exist-marotte-test", "/", good))
	if err != nil {
		t.Fatalf("New with one good root: %v", err)
	}
	if len(h.mounts) != 1 || h.mounts[0].dir != good {
		t.Fatalf("mounts = %+v, want exactly the good root", h.mounts)
	}
	if _, err := New(Sensitive{}, testRoots("/does-not-exist-marotte-test")); err == nil {
		t.Fatal("New with zero usable roots = nil error, want failure")
	}
}

func TestNew_DedupesGrants(t *testing.T) {
	dir := t.TempDir()
	h, err := New(Sensitive{}, testRoots(dir, dir, dir+"/"))
	if err != nil {
		t.Fatal(err)
	}
	if len(h.mounts) != 1 {
		t.Fatalf("mounts = %+v, want 1 after dedupe", h.mounts)
	}
}

// Nested grants: the deeper mount wins prefix matching (mounts are
// sorted longest-first), so operations inside it run through ITS root.
func TestMountFor_NestedGrantWins(t *testing.T) {
	outer := t.TempDir()
	inner := filepath.Join(outer, "media")
	if err := os.Mkdir(inner, 0o755); err != nil {
		t.Fatal(err)
	}
	h, err := New(Sensitive{}, testRoots(outer, inner))
	if err != nil {
		t.Fatal(err)
	}
	if m := h.mountFor(inner + "/x"); m == nil || m.dir != inner {
		t.Errorf("mountFor(inner/x) = %+v, want the nested mount %q", m, inner)
	}
	if m := h.mountFor(outer + "/other"); m == nil || m.dir != outer {
		t.Errorf("mountFor(outer/other) = %+v, want the outer mount %q", m, outer)
	}
	if m := h.mountFor(inner + "extra/x"); m != nil && m.dir == inner {
		t.Errorf("mountFor(%q) matched the %q mount; prefix match must be segment-aware", inner+"extra/x", inner)
	}
}

// The synthetic root listing renders a nested grant by its full
// slash-joined name, so the client can navigate straight into it.
func TestListFiles_Root_NestedGrantName(t *testing.T) {
	outer := t.TempDir()
	inner := filepath.Join(outer, "media")
	if err := os.Mkdir(inner, 0o755); err != nil {
		t.Fatal(err)
	}
	h, err := New(Sensitive{}, testRoots(inner))
	if err != nil {
		t.Fatal(err)
	}
	rec := getReq(t, h, "/api/files?path=/")
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var resp struct{ Files []fileEntry }
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	want := strings.TrimPrefix(inner, "/")
	if len(resp.Files) != 1 || resp.Files[0].Name != want {
		t.Errorf("root listing = %+v, want single mount named %q", resp.Files, want)
	}
}

// An in-tree symlink crossing from one granted mount into another is
// legal: the loc lands on the TARGET's mount, and the operation runs
// through that mount's root.
func TestResolvePath_SymlinkAcrossGrantedMounts(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()
	h, err := New(Sensitive{}, testRoots(dirA, dirB))
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dirB, "real.txt")
	if err := os.WriteFile(target, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dirA, "link.txt")); err != nil {
		t.Fatal(err)
	}
	l, err := h.resolvePath(strings.TrimPrefix(dirA, "/") + "/link.txt")
	if err != nil {
		t.Fatalf("resolvePath across granted mounts: %v", err)
	}
	if l.abs != target {
		t.Errorf("abs = %q, want the symlink target %q", l.abs, target)
	}
	if l.m == nil || l.m.dir != dirB {
		t.Errorf("mount = %+v, want the target's mount %q", l.m, dirB)
	}
}

// The upload default dir (marotte.DefaultUploadDir) only works when the uploads
// directory is granted as a mount; on a handler without it the upload is
// refused, never silently redirected to whatever mount does exist. This is why
// composition grants it as a third standard mount rather than relying on the
// per-upload MkdirAll, which runs INSIDE an already-matched mount.
func TestHandleUpload_DefaultDirRequiresUploadsGrant(t *testing.T) {
	h, _, _ := testDir(t)
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	req := multipartUpload(t, "", map[string][]byte{"x.txt": []byte("x")})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Errorf("status = %d, want 403 (no %s grant)", rec.Code, marotte.DefaultUploadDir)
	}
}

// A component replaced by a link after the grant's path was resolved is refused, never mounted
// as the tree the link points at.
func TestOpenMounts_RefusesAComponentReplacedDuringAcquisition(t *testing.T) {
	base := t.TempDir()
	grant := filepath.Join(base, "a", "grant")
	if err := os.MkdirAll(grant, 0o755); err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, "secret"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(other, "grant"), 0o755); err != nil {
		t.Fatal(err)
	}
	prev := mountResolved
	mountResolved = func(string) {
		if err := os.Rename(filepath.Join(base, "a"), filepath.Join(base, "a.old")); err != nil {
			t.Error(err)
		}
		if err := os.Symlink(other, filepath.Join(base, "a")); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { mountResolved = prev })
	mounts, errs := openMounts([]string{grant})
	for _, m := range mounts {
		_ = m.root.Close()
	}
	if len(mounts) != 0 || len(errs) != 1 {
		t.Errorf("openMounts after a swap = %d mounts, errors %v; want the grant refused", len(mounts), errs)
	}
}

// An ordinary grant still mounts the directory its path names.
func TestOpenMounts_MountsTheNamedDirectory(t *testing.T) {
	grant := t.TempDir()
	if err := os.WriteFile(filepath.Join(grant, "f"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	mounts, errs := openMounts([]string{grant})
	if len(errs) != 0 || len(mounts) != 1 {
		t.Fatalf("openMounts = %d mounts, %v", len(mounts), errs)
	}
	defer func() { _ = mounts[0].root.Close() }()
	if _, err := mounts[0].root.Stat("f"); err != nil {
		t.Errorf("the mount does not hold the grant's file: %v", err)
	}
}
