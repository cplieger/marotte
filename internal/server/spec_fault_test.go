package server

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

// An unread document or .kiro tree is a retryable 503: never a 404 that says the spec is
// gone, never a 200 serving the readable part as the whole spec.
func TestHandleSpec_AnUnreadableSpecIsUnavailable(t *testing.T) {
	cases := map[string]struct {
		seed  map[string]string
		loops []string
	}{
		"sole tasks.md unreadable":          {loops: []string{".kiro/specs/feat/tasks.md"}},
		"tasks.md unreadable beside design": {seed: map[string]string{".kiro/specs/feat/design.md": "# D\n"}, loops: []string{".kiro/specs/feat/tasks.md"}},
		"workspace .kiro unreadable":        {loops: []string{".kiro"}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.MkdirAll(filepath.Join(dir, ".kiro", "specs", "feat"), 0o750); err != nil {
				t.Fatalf("Setup: %v", err)
			}
			for rel, body := range tc.seed {
				writeFile(t, dir, rel, body)
			}
			for _, rel := range tc.loops {
				p := filepath.Join(dir, rel)
				if err := os.RemoveAll(p); err != nil {
					t.Fatalf("Setup: %v", err)
				}
				if err := os.Symlink(filepath.Base(p), p); err != nil {
					t.Fatalf("Setup: symlink: %v", err)
				}
			}
			rec := getSpec(t, specMux(dir), "/api/specs?dir=.kiro%2Fspecs%2Ffeat", nil)
			if rec.Code != http.StatusServiceUnavailable {
				t.Errorf("GET = %d %s, want 503", rec.Code, rec.Body.String())
			}
			if rec.Header().Get(headerETag) != "" {
				t.Errorf("GET tagged an unread spec with ETag %q", rec.Header().Get(headerETag))
			}
		})
	}
}

// An unread repository tree is reported as a cut list, and the cut scan is not cached.
func TestCollectKiroDocs_AnUnreadableRepoTreeMarksTheListTruncated(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, ".kiro/prompts/remember.md", "Remember this\n")
	if err := os.MkdirAll(filepath.Join(dir, "beta"), 0o750); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if err := os.Symlink(".kiro", filepath.Join(dir, "beta", ".kiro")); err != nil {
		t.Fatalf("Setup: symlink: %v", err)
	}
	srv := &Server{workDir: dir, kiroDocs: &docsCache{}}
	res := srv.collectKiroDocs(t.Context())
	if !res.Truncated {
		t.Errorf("collectKiroDocs = truncated false with beta's .kiro unread, want true")
	}
	if _, ok := findDoc(res.Docs, "remember"); !ok {
		t.Errorf("collectKiroDocs dropped the readable workspace tree: %+v", res.Docs)
	}
	if srv.kiroDocs.res.Docs != nil {
		t.Errorf("collectKiroDocs cached a cut scan")
	}
}

// One unread repository tree leaves only its own specs unknown: a spec in a tree that was read,
// or under a repository proven to hold no .kiro, is still a 404.
func TestHandleSpec_AnUnreadRepoTreeLeavesOtherTreesAnswerable(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, ".kiro/specs/feat/tasks.md", "- [ ] 1. Do\n")
	if err := os.MkdirAll(filepath.Join(dir, "beta"), 0o750); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if err := os.Symlink(".kiro", filepath.Join(dir, "beta", ".kiro")); err != nil {
		t.Fatalf("Setup: symlink: %v", err)
	}
	for target, want := range map[string]int{
		"/api/specs?dir=.kiro%2Fspecs%2Fmissing":      http.StatusNotFound,
		"/api/specs?dir=beta%2F.kiro%2Fspecs%2Ffeat":  http.StatusServiceUnavailable,
		"/api/specs?dir=.kiro%2Fspecs%2Ffeat":         http.StatusOK,
		"/api/specs?dir=gamma%2F.kiro%2Fspecs%2Ffeat": http.StatusNotFound,
	} {
		if rec := getSpec(t, specMux(dir), target, nil); rec.Code != want {
			t.Errorf("GET %s = %d %s, want %d", target, rec.Code, rec.Body.String(), want)
		}
	}
}
