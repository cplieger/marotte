package forges

// The production PRSource's three rules: one ListMyPRs per connection per sweep
// whatever the repository count, the rows kept to the repositories a workspace
// clone tracks, and the clone join that decides which repository a clone is.

import (
	"context"
	"encoding/hex"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/marotte/internal/marotte"
)

// repoIDOf is the canonical repository id of selector, spelled out here rather
// than through RepoRef.Encode so the join is checked against the rule itself.
func repoIDOf(selector string) string {
	return forgeapi.RepoIDPrefix + hex.EncodeToString([]byte(strings.ToLower(selector)))
}

func prIn(family forgeapi.Family, selector string, number int, check forgeapi.CheckState) forgeapi.PullRequest {
	return forgeapi.PullRequest{
		Ref:    forgeapi.PRRef{Number: number},
		Repo:   forgeapi.RepoRef{Family: family, Selector: selector, DisplayPath: selector},
		Title:  "PR " + selector,
		State:  forgeapi.PRStateOpen,
		Action: forgeapi.ActionState{Checks: check},
	}
}

// myPRsCore serves ListMyPRs from pages keyed by the cursor asked for and counts
// every other read, which the poller must not make.
type myPRsCore struct {
	forgeapi.Core
	pages  map[forgeapi.Cursor]forgeapi.Page[forgeapi.PullRequest]
	afters []forgeapi.Cursor
	sets   []forgeapi.ListSettings
	others int
}

func (*myPRsCore) Close() {}

func (c *myPRsCore) ListMyPRs(_ context.Context, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.PullRequest], error) {
	set, err := forgeapi.ResolveList(opts...)
	if err != nil {
		return forgeapi.Page[forgeapi.PullRequest]{}, err
	}
	c.afters = append(c.afters, set.After)
	c.sets = append(c.sets, set)
	return c.pages[set.After], nil
}

func (*myPRsCore) BudgetState() forgeapi.BudgetState {
	return forgeapi.BudgetState{Remaining: forgeapi.BudgetRemainingUnknown}
}

func (c *myPRsCore) Whoami(context.Context) (forgeapi.Account, error) {
	c.others++
	return forgeapi.Account{Login: "bob"}, nil
}

func (c *myPRsCore) ListPRs(context.Context, forgeapi.RepoRef, ...forgeapi.ListOption) (forgeapi.Page[forgeapi.PullRequest], error) {
	c.others++
	return forgeapi.Page[forgeapi.PullRequest]{}, nil
}

// sourceManager is a loaded manager holding specs, each signed in as bob, whose
// clients are cores by id; an id with no core cannot be opened, so its row is
// reconnect with no client.
func sourceManager(t *testing.T, cores map[string]forgeapi.Core, specs ...connectionSpec) *Manager {
	t.Helper()
	m, _ := sourceManagerLogged(t, cores, specs...)
	return m
}

// sourceManagerLogged is sourceManager with the changes it notifies.
func sourceManagerLogged(t *testing.T, cores map[string]forgeapi.Core, specs ...connectionSpec) (*Manager, *changeLog) {
	t.Helper()
	// Load registers a helper for every usable connection in the global git
	// config, which a package-wide config would accumulate test after test.
	isolateGit(t)
	stubPath(t)
	cfg := t.TempDir()
	seedConnections(t, cfg, "bob", specs...)
	m, log := newManager(t, cfg, nil)
	m.newCore = func(spec *connectionSpec, _ []forgeapi.Option) (forgeapi.Core, error) {
		if c, ok := cores[spec.ID]; ok {
			return c, nil
		}
		return nil, errNoClient
	}
	m.Load(t.Context())
	return m, log
}

func gitlabRecord() connectionSpec { return specFor(kindGitLab, "gitlab.com") }

func localGiteaRecord() connectionSpec {
	s := specFor(kindGitea, "127.0.0.1:3000")
	s.WebBaseURL, s.PlaintextHTTP, s.PrivateAddresses = "http://127.0.0.1:3000", true, true
	return s
}

func fixedOrigins(origins ...RepoOrigin) func(context.Context) []RepoOrigin {
	return func(context.Context) []RepoOrigin { return origins }
}

var errNoClient = errors.New("no client for this connection")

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

func TestCloneRepos_AnswersDirForgeAndCanonicalRepoID(t *testing.T) {
	rows := []readHandle{
		{id: "github:github.com", family: forgeapi.FamilyGitHub, webBase: "https://github.com"},
		{id: "gitlab:gitlab.com", family: forgeapi.FamilyGitLab, webBase: "https://gitlab.com"},
		{id: MakeID(kindGitea, "127.0.0.1:3000"), family: forgeapi.FamilyGitea, webBase: "http://127.0.0.1:3000"},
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
		{Dir: "local", ForgeID: MakeID(kindGitea, "127.0.0.1:3000"), RepoID: repoIDOf("alice/app")},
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
	core := &myPRsCore{pages: map[forgeapi.Cursor]forgeapi.Page[forgeapi.PullRequest]{"": {Items: []forgeapi.PullRequest{
		prIn(forgeapi.FamilyGitHub, "bob/app", 1, forgeapi.CheckPassing),
		prIn(forgeapi.FamilyGitHub, "bob/elsewhere", 2, forgeapi.CheckFailing),
		prIn(forgeapi.FamilyGitHub, "carol/app", 3, forgeapi.CheckFailing),
	}}}}
	m := sourceManager(t, map[string]forgeapi.Core{"github:github.com": core}, githubRecord())
	src := NewManagerPRSource(m, fixedOrigins(
		RepoOrigin{Dir: "app", WebBase: "https://github.com", Slug: "bob/app"},
		RepoOrigin{Dir: "ssh-clone", WebBase: "", Slug: "carol/app"},
	))

	reads := src.Read(t.Context(), false, firstPage)
	wantConn := PRConnection{ID: "github:github.com", Account: testSignIn, WebBase: "https://github.com"}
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
	core := &myPRsCore{pages: map[forgeapi.Cursor]forgeapi.Page[forgeapi.PullRequest]{"": {Items: []forgeapi.PullRequest{
		prIn(forgeapi.FamilyGitHub, "Bob/App", 1, forgeapi.CheckPending),
		prIn(forgeapi.FamilyGitHub, "carol/tool", 2, forgeapi.CheckPending),
	}}}}
	m := sourceManager(t, map[string]forgeapi.Core{"github:github.com": core}, githubRecord())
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
	github := &myPRsCore{pages: map[forgeapi.Cursor]forgeapi.Page[forgeapi.PullRequest]{
		"":   {Items: []forgeapi.PullRequest{prIn(forgeapi.FamilyGitHub, "bob/one", 1, forgeapi.CheckPending)}, Next: "n2"},
		"n2": {Items: []forgeapi.PullRequest{prIn(forgeapi.FamilyGitHub, "bob/two", 2, forgeapi.CheckPending)}},
	}}
	gitlab := &myPRsCore{pages: map[forgeapi.Cursor]forgeapi.Page[forgeapi.PullRequest]{"": {}}}
	gitea := &myPRsCore{pages: map[forgeapi.Cursor]forgeapi.Page[forgeapi.PullRequest]{"": {}}}
	codeberg := &myPRsCore{pages: map[forgeapi.Cursor]forgeapi.Page[forgeapi.PullRequest]{"": {}}}
	codebergRec := connectionSpec{SignIn: testSignIn, ID: "codeberg:codeberg.org", Kind: kindCodeberg, Host: "codeberg.org"}
	m := sourceManager(t, map[string]forgeapi.Core{
		"github:github.com": github, "gitlab:gitlab.com": gitlab, MakeID(kindGitea, "127.0.0.1:3000"): gitea,
		"codeberg:codeberg.org": codeberg,
	}, githubRecord(), gitlabRecord(), localGiteaRecord(), codebergRec)
	// Codeberg keeps its record and loses its credential, so its row is reconnect.
	if err := openTestStore(t, m.configDir).Delete(slotKey(codebergRec.ID, 0)); err != nil {
		t.Fatalf("Setup: delete the codeberg credential: %v", err)
	}
	m.Load(t.Context())
	src := NewManagerPRSource(m, fixedOrigins(
		RepoOrigin{Dir: "one", WebBase: "https://github.com", Slug: "bob/one"},
		RepoOrigin{Dir: "two", WebBase: "https://github.com", Slug: "bob/two"},
		RepoOrigin{Dir: "three", WebBase: "https://github.com", Slug: "bob/three"},
		RepoOrigin{Dir: "group-a", WebBase: "https://gitlab.com", Slug: "group/a"},
		RepoOrigin{Dir: "group-b", WebBase: "https://gitlab.com", Slug: "group/sub/b"},
		RepoOrigin{Dir: "berg", WebBase: "https://codeberg.org", Slug: "bob/berg"},
	))
	p := NewPRStatusPoller(src, &fakeNotifier{}, (&fakeGate{push: true}).Open)

	p.sweep(t.Context())
	p.sweep(t.Context())

	if !slices.Equal(github.afters, []forgeapi.Cursor{"", "n2"}) {
		t.Errorf("GitHub ListMyPRs cursors over two sweeps = %q, want one call a sweep, the second from the first's Next",
			github.afters)
	}
	if len(gitlab.afters) != 2 {
		t.Errorf("GitLab ListMyPRs calls over two sweeps = %d, want 2, one a sweep whatever its two tracked repositories",
			len(gitlab.afters))
	}
	if len(gitea.afters) != 0 {
		t.Errorf("Gitea ListMyPRs calls = %d, want 0: no clone tracks a repository there", len(gitea.afters))
	}
	if len(codeberg.afters) != 0 {
		t.Errorf("Codeberg ListMyPRs calls = %d, want 0: a connection with no credential is not read", len(codeberg.afters))
	}
	if n := github.others + gitlab.others + gitea.others; n != 0 {
		t.Errorf("the sweeps made %d identity or per-repository reads, want none", n)
	}
}

// GitHub's list computes mergeability per row, close to its 10 s GraphQL limit;
// the fill reads merge state per row instead.
func TestSource_ListsWithoutMergeStateOrReviews(t *testing.T) {
	github := &myPRsCore{pages: map[forgeapi.Cursor]forgeapi.Page[forgeapi.PullRequest]{"": {}}}
	m := sourceManager(t, map[string]forgeapi.Core{"github:github.com": github}, githubRecord())
	src := NewManagerPRSource(m, fixedOrigins(RepoOrigin{Dir: "one", WebBase: "https://github.com", Slug: "bob/one"}))

	src.Read(t.Context(), false, firstPage)
	src.Read(t.Context(), true, firstPage)

	if len(github.sets) < 2 {
		t.Fatalf("ListMyPRs calls over a push-only and a present read = %d, want at least 2", len(github.sets))
	}
	for i, set := range github.sets {
		if !set.MergeStateSet || set.MergeState {
			t.Errorf("ListMyPRs call %d: merge state set %v, read %v; want WithMergeState(false)",
				i, set.MergeStateSet, set.MergeState)
		}
		if !set.ReviewsSet || set.Reviews {
			t.Errorf("ListMyPRs call %d: reviews set %v, read %v; want WithReviews(false)", i, set.ReviewsSet, set.Reviews)
		}
	}
}

func TestSource_NothingConnectedReadsNoOrigins(t *testing.T) {
	stubPath(t)
	cfg := t.TempDir()
	writeRecords(t, cfg, connectionRecord{connectionSpec: githubRecord()})
	m, _ := loadedManager(t, cfg, nil)
	read := 0
	src := NewManagerPRSource(m, func(context.Context) []RepoOrigin {
		read++
		return []RepoOrigin{{Dir: "app", WebBase: "https://github.com", Slug: "bob/app"}}
	})

	for _, present := range []bool{false, true} {
		if reads := src.Read(t.Context(), present, firstPage); len(reads) != 0 {
			t.Errorf("Read(present %v) with no stored credential = %+v, want no read", present, reads)
		}
	}
	if read != 0 {
		t.Errorf("the clones' origins were read %d times with nothing connected, want 0", read)
	}
}
