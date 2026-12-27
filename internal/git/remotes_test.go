package git

import "testing"

// WebBase is what a connection's web base is compared with, so an ssh remote
// answers "" and an http one keeps its port: a plaintext loopback instance is
// addressed by both.
func TestRepoRemote(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		webBase string
		slug    string
		ok      bool
	}{
		{name: "SCPStyle", raw: "git@github.com:cplieger/marotte.git", slug: "cplieger/marotte", ok: true},
		{name: "SCPStyleNoUser", raw: "github.com:cplieger/marotte", slug: "cplieger/marotte", ok: true},
		{
			name: "HTTPS", raw: "https://github.com/cplieger/marotte.git",
			webBase: "https://github.com", slug: "cplieger/marotte", ok: true,
		},
		{name: "SSHURL", raw: "ssh://git@gitlab.com/group/project.git", slug: "group/project", ok: true},
		{name: "GitProtocol", raw: "git://git.example.test/team/thing.git", slug: "team/thing", ok: true},
		{
			name: "GitLabSubgroupKeptWhole", raw: "https://gitlab.com/group/sub/deeper/project.git",
			webBase: "https://gitlab.com", slug: "group/sub/deeper/project", ok: true,
		},
		{
			name: "TrailingSlash", raw: "https://github.com/cplieger/marotte/",
			webBase: "https://github.com", slug: "cplieger/marotte", ok: true,
		},
		{name: "SpaceTrimmed", raw: "  git@github.com:a/b.git\n", slug: "a/b", ok: true},
		{
			name: "SchemeAndHostLowerCasedPathCaseKept", raw: "HTTPS://GitHub.COM/Owner/Repo",
			webBase: "https://github.com", slug: "Owner/Repo", ok: true,
		},
		{
			name: "PortKept", raw: "http://127.0.0.1:3000/alice/app.git",
			webBase: "http://127.0.0.1:3000", slug: "alice/app", ok: true,
		},
		{
			name: "UserinfoDropped", raw: "https://bob:secret@gitlab.com/group/sub/project.git",
			webBase: "https://gitlab.com", slug: "group/sub/project", ok: true,
		},

		{name: "Empty", raw: ""},
		{name: "LocalPath", raw: "/srv/git/thing.git"},
		{name: "RelativePath", raw: "../sibling"},
		{name: "SingleSegment", raw: "https://github.com/onlyowner"},
		{name: "SingleSegmentSCP", raw: "git@github.com:onlyowner.git"},
		{name: "DotDotSegment", raw: "https://github.com/a/../b"},
		{name: "RemoteHelper", raw: "ext::sh -c whoami"},
		{name: "ControlCharInHost", raw: "https://git\x01hub.com/a/b"},
		{name: "Query", raw: "https://github.com/a/b?x=1"},
		{name: "EncodedNULInPath", raw: "https://github.com/a/b%00c"},
		{name: "EncodedEscapeSequence", raw: "https://github.com/a/%1b]0;pwned%07b"},
		{name: "EncodedSlashInPath", raw: "https://github.com/a%2fb/c"},
		{name: "LiteralBackslashSCP", raw: "git@github.com:a/b\\c.git"},
		{name: "LiteralNULSCP", raw: "git@github.com:a/b\x00c.git"},
		// strings.ToLower folds U+0130 to "i": a fold-equal host would pick github.com's connection.
		{name: "HomographSCP", raw: "git@g\u0130thub.com:a/b.git"},
		{name: "HomographURL", raw: "https://g\u0130thub.com/a/b"},
		{name: "PercentEncodedHomographHost", raw: "https://g%C4%B0thub.com/a/b"},
		{name: "KelvinSignHost", raw: "https://\u212Airo.dev/a/b"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := repoRemote("dir", tc.raw)
			want := RepoRemote{}
			if tc.ok {
				want = RepoRemote{Name: "dir", WebBase: tc.webBase, Slug: tc.slug}
			}
			if ok != tc.ok || got != want {
				t.Errorf("repoRemote(%q) = (%+v, %v), want (%+v, %v)", tc.raw, got, ok, want, tc.ok)
			}
		})
	}
}
