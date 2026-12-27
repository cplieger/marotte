package git

import (
	"strings"
	"testing"
)

// FuzzRepoRemote holds an accepted remote to marotte's own rule, a path of at
// least two segments, and to the shape a web base is compared in.
func FuzzRepoRemote(f *testing.F) {
	for _, seed := range []string{
		"git@github.com:cplieger/marotte.git",
		"https://gitlab.com/group/sub/project.git",
		"http://127.0.0.1:3000/alice/app.git",
		"ssh://git@host/a/b",
		"ext::sh -c whoami",
		"https://github.com/onlyowner",
		"/srv/git/thing.git",
		"",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		r, ok := repoRemote("dir", raw)
		if !ok {
			if r != (RepoRemote{}) {
				t.Fatalf("repoRemote(%q) refused with a half answer %+v", raw, r)
			}
			return
		}
		if strings.Count(r.Slug, "/") < 1 || strings.HasPrefix(r.Slug, "/") || strings.HasSuffix(r.Slug, "/") {
			t.Fatalf("slug %q from %q is not a repository address", r.Slug, raw)
		}
		if r.WebBase != "" && !strings.HasPrefix(r.WebBase, "https://") && !strings.HasPrefix(r.WebBase, "http://") {
			t.Fatalf("web base %q from %q is not an http origin", r.WebBase, raw)
		}
		if _, authority, _ := strings.Cut(r.WebBase, "://"); strings.Contains(authority, "/") {
			t.Fatalf("web base %q from %q carries a path", r.WebBase, raw)
		}
	})
}
