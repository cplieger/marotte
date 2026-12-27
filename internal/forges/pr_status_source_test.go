package forges

// The production PRSource's three rules: one ListMyPRs per connection per sweep
// whatever the repository count, the rows kept to the repositories a workspace
// clone tracks, and the clone join that decides which repository a clone is.

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitea/giteatest"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/marotte/internal/marotte"
)

// repoIDOf is the canonical repository id of selector, spelled out here rather
// than through RepoRef.Encode so the join is checked against the rule itself.
func repoIDOf(selector string) string {
	return forgeapi.RepoIDPrefix + hex.EncodeToString([]byte(strings.ToLower(selector)))
}

// openPR adds bob's open pull request number to repo on f, its head's one
// status state, which the fake folds into the row's checks.
func openPR(f *githubtest.Fake, repo string, number int, state string) {
	sha := fmt.Sprintf("%040x", number)
	f.Pulls.Add(repo, &githubtest.PullRequest{
		Number: number, Title: "PR " + strconv.Itoa(number), State: "OPEN", Author: "bob",
		HeadRef: "feat" + strconv.Itoa(number), BaseRef: "main", HeadSHA: sha, Mergeable: "MERGEABLE", MergeState: "CLEAN",
	})
	f.Commits.AddStatus(repo, sha, &githubtest.Status{State: state, Context: "ci"})
}

// githubRepos adds each "owner/name" to f, bob pushing to it.
func githubRepos(f *githubtest.Fake, repos ...string) {
	for i, r := range repos {
		owner, name, _ := strings.Cut(r, "/")
		f.AddRepo(&githubtest.Repo{ID: int64(100 + i), Owner: forgeapi.Owner{Login: owner}, Name: name, Push: true, DefaultBranch: "main"})
	}
}

// errNoClient is what a source manager's opener answers for a web base no
// fake serves.
var errNoClient = errors.New("no client for this connection")

// sourceManager is a loaded manager holding specs, each signed in as bob, whose
// clients read the fake fakes names by web base; one with no fake cannot be
// opened.
func sourceManager(t *testing.T, fakes map[string][]forgeapi.Option, specs ...connectionSpec) *Manager {
	t.Helper()
	m, _ := sourceManagerLogged(t, fakes, specs...)
	return m
}

// sourceManagerLogged is sourceManager with the changes it notifies.
func sourceManagerLogged(t *testing.T, fakes map[string][]forgeapi.Option, specs ...connectionSpec) (*Manager, *changeLog) {
	t.Helper()
	// Load registers a helper for every usable connection in the global git
	// config, which a package-wide config would accumulate test after test.
	isolateGit(t)
	stubPath(t)
	cfg := t.TempDir()
	seedConnections(t, cfg, "bob", specs...)
	m, log := newManager(t, cfg)
	m.open = func(ctx context.Context, conn forgeapi.Connection, opts ...forgeapi.Option) (*forgeapi.Client, error) {
		reach, ok := fakes[conn.WebBaseURL]
		if !ok {
			return nil, errNoClient
		}
		return forgeapi.Open(ctx, conn, slices.Concat(opts, reach)...)
	}
	m.Load(t.Context())
	return m, log
}

// accountOf is the account connection id's stored record names.
func accountOf(t *testing.T, m *Manager, id string) string {
	t.Helper()
	e, err := liveStore(t, m).Load(id)
	if err != nil || !e.Present {
		t.Fatalf("Setup: load %s = %t, %v", id, e.Present, err)
	}
	return strconv.FormatUint(e.Record.Binding, 10)
}

func gitlabRecord() connectionSpec { return specFor(KindGitLab, "gitlab.com") }

func localGiteaRecord() connectionSpec {
	s := specFor(KindGitea, "127.0.0.1:3000")
	s.WebBaseURL, s.PlaintextHTTP, s.PrivateAddresses = "http://127.0.0.1:3000", true, true
	return s
}

func fixedOrigins(origins ...RepoOrigin) func(context.Context) []RepoOrigin {
	return func(context.Context) []RepoOrigin { return origins }
}

// firstPage is the cursor of a walk that has not started.
func firstPage(PRConnection, Scope) forgeapi.Cursor { return "" }

// trackedVerdicts sweeps a push-only poller over src once and answers the
// verdict it holds per subject key.
func trackedVerdicts(t *testing.T, src PRSource) map[string]string {
	t.Helper()
	p := NewPRStatusPoller(src, &fakeNotifier{}, (&fakeGate{push: true}).Open)
	p.sweep(t.Context())
	got := make(map[string]string, len(p.seen))
	for key, tr := range p.seen {
		got[key] = tr.check
	}
	return got
}

func subjectKey(forgeID, selector string, number int) string {
	return marotte.PRSubject(forgeID, repoIDOf(selector), number).Key
}

// mineDocuments is the variables of every PRMine document f answered, in
// order.
func mineDocuments(t *testing.T, f *githubtest.Fake) []map[string]any {
	t.Helper()
	return documents(t, f, "PRMine")
}

// documents is the variables of every GraphQL document of operation op f
// answered, in order.
func documents(t *testing.T, f *githubtest.Fake, op string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, r := range f.Requests() {
		if r.Route != "POST /graphql" {
			continue
		}
		var doc struct {
			OperationName string         `json:"operationName"`
			Variables     map[string]any `json:"variables"`
		}
		if err := json.Unmarshal([]byte(r.Body), &doc); err != nil {
			t.Fatalf("decode a GraphQL request %q: %v", r.Body, err)
		}
		if doc.OperationName == op {
			out = append(out, doc.Variables)
		}
	}
	return out
}

func TestCloneRepos_AnswersDirForgeAndCanonicalRepoID(t *testing.T) {
	rows := []readHandle{
		{id: "github:github.com", family: forgeapi.FamilyGitHub, webBase: "https://github.com"},
		{id: "gitlab:gitlab.com", family: forgeapi.FamilyGitLab, webBase: "https://gitlab.com"},
		{id: MakeID(KindGitea, "127.0.0.1:3000"), family: forgeapi.FamilyGitea, webBase: "http://127.0.0.1:3000"},
	}
	origins := []RepoOrigin{
		{Dir: "sandbox", WebBase: "https://gitlab.com", Slug: "forgeapi-live/nested/sandbox"},
		{Dir: "marotte-ssh", WebBase: "", Slug: "cplieger/marotte"},
		{Dir: "upper", WebBase: "https://GitHub.com:443", Slug: "Bob/App"},
		{Dir: "local", WebBase: "http://127.0.0.1:3000", Slug: "alice/app"},
		{Dir: "other-instance", WebBase: "http://127.0.0.1:4000", Slug: "alice/app"},
		{Dir: "elsewhere", WebBase: "https://codeberg.org", Slug: "a/b"},
		{Dir: "plaintext-github", WebBase: "http://github.com", Slug: "bob/app"},
		{Dir: "too-deep", WebBase: "https://github.com", Slug: "a/b/c"},
	}
	want := []CloneRepo{
		{Dir: "sandbox", ForgeID: "gitlab:gitlab.com", RepoID: repoIDOf("forgeapi-live/nested/sandbox")},
		{Dir: "upper", ForgeID: "github:github.com", RepoID: repoIDOf("bob/app")},
		{Dir: "local", ForgeID: MakeID(KindGitea, "127.0.0.1:3000"), RepoID: repoIDOf("alice/app")},
	}
	if got := cloneRepos(rows, origins); !slices.Equal(got, want) {
		t.Errorf("CloneRepos() =\n%+v\nwant\n%+v\n(an ssh remote, another port, another forge's origin, another scheme and a path the family refuses join nothing)",
			got, want)
	}
}

// strings.ToLower folds U+0130 to "i": a fold-equal key on either side would
// read the other host's slug with the github.com connection's token.
func TestCloneRepos_AHomographHostJoinsNoConnection(t *testing.T) {
	cases := []struct {
		name            string
		row, originBase string
	}{
		{"a homograph clone origin", "https://github.com", "https://g\u0130thub.com"},
		{"a homograph connection", "https://g\u0130thub.com", "https://github.com"},
		{"a Kelvin sign", "https://kiro.dev", "https://\u212Airo.dev"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rows := []readHandle{{id: "github:github.com", family: forgeapi.FamilyGitHub, webBase: tc.row}}
			origins := []RepoOrigin{{Dir: "lookalike", WebBase: tc.originBase, Slug: "bob/app"}}
			if got := cloneRepos(rows, origins); len(got) != 0 {
				t.Errorf("cloneRepos(%q, origin %q) = %+v, want no clone joined", tc.row, tc.originBase, got)
			}
		})
	}
}

func TestSource_KeepsOnlyRowsInATrackedClone(t *testing.T) {
	f := testGitHub(t)
	githubRepos(f, "bob/app", "bob/elsewhere", "carol/app")
	openPR(f, "bob/app", 1, "success")
	openPR(f, "bob/elsewhere", 2, "failure")
	openPR(f, "carol/app", 3, "failure")
	m := sourceManager(t, map[string][]forgeapi.Option{"https://github.com": reach(f)}, githubRecord())
	src := NewManagerPRSource(m, fixedOrigins(
		RepoOrigin{Dir: "app", WebBase: "https://github.com", Slug: "bob/app"},
		RepoOrigin{Dir: "ssh-clone", WebBase: "", Slug: "carol/app"},
	))

	reads := src.Read(t.Context(), false, firstPage)
	wantConn := PRConnection{ID: "github:github.com", Account: accountOf(t, m, "github:github.com"), WebBase: "https://github.com"}
	if len(reads) != 1 || reads[0].Conn != wantConn {
		t.Fatalf("Read() = %+v, want one read of %+v", reads, wantConn)
	}
	got := trackedVerdicts(t, src)
	want := map[string]string{subjectKey("github:github.com", "bob/app", 1): checkPassing}
	if !maps.Equal(got, want) {
		t.Errorf("tracked verdicts = %v, want %v: only the tracked repository's, and an ssh clone tracks none", got, want)
	}
}

func TestSource_MatchesAMixedCaseRemoteToTheCanonicalRepoID(t *testing.T) {
	f := testGitHub(t)
	githubRepos(f, "Bob/App", "carol/tool")
	openPR(f, "Bob/App", 1, "pending")
	openPR(f, "carol/tool", 2, "pending")
	m := sourceManager(t, map[string][]forgeapi.Option{"https://github.com": reach(f)}, githubRecord())
	src := NewManagerPRSource(m, fixedOrigins(
		RepoOrigin{Dir: "app", WebBase: "https://github.com", Slug: "bob/app"},
		RepoOrigin{Dir: "tool", WebBase: "https://github.com", Slug: "Carol/Tool"},
	))

	got := trackedVerdicts(t, src)
	want := map[string]string{
		subjectKey("github:github.com", "bob/app", 1):    checkPending,
		subjectKey("github:github.com", "carol/tool", 2): checkPending,
	}
	if !maps.Equal(got, want) {
		t.Errorf("tracked verdicts = %v, want %v: a remote and the forge spelling one repository differently are one repository",
			got, want)
	}
}

func TestSource_OneListMyPRsPerConnectionPerSweep(t *testing.T) {
	github := testGitHub(t)
	githubRepos(github, "bob/one", "bob/two")
	// More rows than one PRMine page holds, so the second sweep continues
	// from the first's Next.
	for n := 1; n <= 20; n++ {
		openPR(github, "bob/one", n, "pending")
	}
	gitlab, toGitLab := testGitLab(t, "bob")
	gitea := giteatest.New(t, forgeapi.ProductGitea)
	gitea.SetUser(&giteatest.User{ID: 1, Login: "bob"})
	codeberg := specFor(KindCodeberg, "codeberg.org")
	m := sourceManager(t, map[string][]forgeapi.Option{
		"https://github.com": reach(github), "https://gitlab.com": {toGitLab},
		"http://127.0.0.1:3000": {toFake(t, gitea)},
	}, githubRecord(), gitlabRecord(), localGiteaRecord(), codeberg)
	// Codeberg's credential is dead, so its row is reconnect and serves no read.
	markReconnect(t, m, codeberg.ID)
	src := NewManagerPRSource(m, fixedOrigins(
		RepoOrigin{Dir: "one", WebBase: "https://github.com", Slug: "bob/one"},
		RepoOrigin{Dir: "two", WebBase: "https://github.com", Slug: "bob/two"},
		RepoOrigin{Dir: "three", WebBase: "https://github.com", Slug: "bob/three"},
		RepoOrigin{Dir: "group-a", WebBase: "https://gitlab.com", Slug: "group/a"},
		RepoOrigin{Dir: "group-b", WebBase: "https://gitlab.com", Slug: "group/sub/b"},
		RepoOrigin{Dir: "berg", WebBase: "https://codeberg.org", Slug: "bob/berg"},
	))
	p := NewPRStatusPoller(src, &fakeNotifier{}, (&fakeGate{push: true}).Open)
	githubBefore, gitlabBefore, giteaBefore := len(github.Requests()), len(gitlab.Requests()), len(gitea.Requests())

	p.sweep(t.Context())
	p.sweep(t.Context())

	mine := mineDocuments(t, github)
	if len(mine) != 2 || mine[0]["after"] != nil || mine[1]["after"] == nil {
		t.Errorf("GitHub PRMine documents over two sweeps = %v, want one a sweep, the second from the first's Next", mine)
	}
	if n := len(github.Requests()) - githubBefore; n != len(mine) {
		t.Errorf("GitHub answered %d requests over the sweeps, want only the %d PRMine documents: no identity or per-repository read",
			n, len(mine))
	}
	if n := gitlab.Sent("GET /merge_requests"); n != 2 {
		t.Errorf("GitLab ListMyPRs calls over two sweeps = %d, want 2, one a sweep whatever its two tracked repositories", n)
	}
	if n := len(gitlab.Requests()) - gitlabBefore; n != 2 {
		t.Errorf("GitLab answered %d requests over the sweeps, want only its 2 lists (%+v)", n, gitlab.Requests())
	}
	if n := len(gitea.Requests()) - giteaBefore; n != 0 {
		t.Errorf("Gitea answered %d requests, want 0: no clone tracks a repository there", n)
	}
}

// GitHub's list computes mergeability per row, close to its 10 s GraphQL limit;
// the fill reads merge state per row instead.
func TestSource_ListsWithoutMergeStateOrReviews(t *testing.T) {
	f := testGitHub(t)
	m := sourceManager(t, map[string][]forgeapi.Option{"https://github.com": reach(f)}, githubRecord())
	src := NewManagerPRSource(m, fixedOrigins(RepoOrigin{Dir: "one", WebBase: "https://github.com", Slug: "bob/one"}))

	src.Read(t.Context(), false, firstPage)
	src.Read(t.Context(), true, firstPage)

	mine := mineDocuments(t, f)
	if len(mine) < 2 {
		t.Fatalf("PRMine documents over a push-only and a present read = %d, want at least 2", len(mine))
	}
	for i, vars := range mine {
		if vars["mergeState"] != false || vars["reviews"] != false {
			t.Errorf("PRMine document %d: mergeState %v, reviews %v; want both false", i, vars["mergeState"], vars["reviews"])
		}
	}
}

func TestSource_NothingConnectedReadsNoOrigins(t *testing.T) {
	f := testGitHub(t)
	m := sourceManager(t, map[string][]forgeapi.Option{"https://github.com": reach(f)}, githubRecord())
	markReconnect(t, m, "github:github.com")
	read := 0
	src := NewManagerPRSource(m, func(context.Context) []RepoOrigin {
		read++
		return []RepoOrigin{{Dir: "app", WebBase: "https://github.com", Slug: "bob/app"}}
	})

	for _, present := range []bool{false, true} {
		if reads := src.Read(t.Context(), present, firstPage); len(reads) != 0 {
			t.Errorf("Read(present %v) with only a dead credential = %+v, want no read", present, reads)
		}
	}
	if read != 0 {
		t.Errorf("the clones' origins were read %d times with nothing connected, want 0", read)
	}
}
