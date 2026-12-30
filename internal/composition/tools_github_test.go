package composition

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/marotte/internal/testsupport/testhome"
	"github.com/cplieger/toolbelt/v3"
)

// isolateForgeGit points git's global config and HOME at a temp directory, so a
// manager's helper registration and cleartext scrub touch nothing real.
func isolateForgeGit(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	testhome.SetVar(t, "HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, ".gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
}

// gitHubAPI is GitHub's API as far as these reads go: it answers the latest release of a repository and keeps the
// Authorization header of each such read.
func gitHubAPI(t *testing.T) (url string, reads func() []string) {
	t.Helper()
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-GitHub-Request-Id", "1")
		if r.URL.Path != "/api/v3/repos/made/up/releases/latest" {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		seen = append(seen, r.Header.Get("Authorization"))
		mu.Unlock()
		_, _ = io.WriteString(w, `{"id":1,"tag_name":"v1.2.3","name":"v1.2.3","assets":[],"author":{"login":"alice","id":1,"type":"User"},
			"created_at":"2026-01-01T00:00:00Z","published_at":"2026-01-01T00:00:00Z"}`)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(seen)
	}
}

// openAt is a client of the site at url, with token or, for an empty one, without an account.
func openAt(ctx context.Context, url, token string) (*forgeapi.Client, error) {
	conn := forgeapi.Connection{WebBaseURL: url, Family: forgeapi.FamilyGitHub, Anonymous: token == ""}
	opts := []forgeapi.Option{forgeapi.WithPrivateAddresses(true), forgeapi.WithPlaintextHTTP(true)}
	if token != "" {
		src, err := forgeapi.NewStaticSource(conn, masked.NewSecret(token), opts...)
		if err != nil {
			return nil, err
		}
		conn.Credential = src
	}
	return forgeapi.Open(ctx, conn, opts...)
}

// With an account the reads go out as it, without one as nobody through one client, and each read asks anew which it is.
func TestToolsGitHub_ReadsAsTheAccountOfTheMoment(t *testing.T) {
	url, reads := gitHubAPI(t)
	account, err := openAt(t.Context(), url, "made-up-token")
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	t.Cleanup(account.Close)
	var connected *forgeapi.Client
	opened := 0
	g := newToolsGitHub(func() *forgeapi.Client { return connected })
	g.open = func(ctx context.Context) (*forgeapi.Client, error) {
		opened++
		return openAt(ctx, url, "")
	}
	t.Cleanup(func() {
		if g.anon != nil {
			g.anon.Close()
		}
	})

	for i, now := range []*forgeapi.Client{account, nil, nil, account, nil} {
		connected = now
		rel, err := g.LatestRelease(t.Context(), forgeapi.RepoRef{Selector: "made/up"})
		if err != nil || rel.TagName != "v1.2.3" {
			t.Fatalf("read %d = %+v, %v; want v1.2.3", i, rel, err)
		}
		if g.ForgeClient() != now {
			t.Errorf("ForgeClient() at read %d = %p, want the account's %p", i, g.ForgeClient(), now)
		}
	}

	as := reads()
	if len(as) != 5 {
		t.Fatalf("the site saw %d reads, want 5", len(as))
	}
	for i, withAccount := range []bool{true, false, false, true, false} {
		if got := strings.HasSuffix(as[i], " made-up-token"); got != withAccount || !withAccount && as[i] != "" {
			t.Errorf("read %d carried the Authorization %q, want the account's %v", i, as[i], withAccount)
		}
	}
	if opened != 1 {
		t.Errorf("the client without an account was opened %d times, want once", opened)
	}
}

func TestToolsGitHub_AFailedOpenFailsOnlyThatRead(t *testing.T) {
	url, _ := gitHubAPI(t)
	refused := errors.New("no route")
	fail := true
	g := newToolsGitHub(func() *forgeapi.Client { return nil })
	g.open = func(ctx context.Context) (*forgeapi.Client, error) {
		if fail {
			return nil, refused
		}
		return openAt(ctx, url, "")
	}
	t.Cleanup(func() {
		if g.anon != nil {
			g.anon.Close()
		}
	})
	repo := forgeapi.RepoRef{Selector: "made/up"}

	_, latest := g.LatestRelease(t.Context(), repo)
	_, byTag := g.ReleaseByTag(t.Context(), repo, "v1")
	_, releases := g.ListReleases(t.Context(), repo)
	_, tags := g.ListTags(t.Context(), repo)
	for name, err := range map[string]error{"LatestRelease": latest, "ReleaseByTag": byTag, "ListReleases": releases, "ListTags": tags} {
		if !errors.Is(err, refused) {
			t.Errorf("%s while the client does not open = %v, want %v", name, err, refused)
		}
	}
	fail = false
	if rel, err := g.LatestRelease(t.Context(), repo); err != nil || rel.TagName != "v1.2.3" {
		t.Errorf("the read after it = %+v, %v; want v1.2.3", rel, err)
	}
}

// An account at another GitHub is none for github.com.
func TestToolsGitHub_NoAccountAtGitHubDotcomIsNobody(t *testing.T) {
	srv, _ := stubGitHub(t)
	w := wireForges(t)
	g := newToolsGitHub(w.m.GitHub)
	if c := g.ForgeClient(); c != nil {
		t.Errorf("ForgeClient() with no account = %p, want nil", c)
	}
	w.signIn(t, srv)
	if c := g.ForgeClient(); c != nil {
		t.Errorf("ForgeClient() with an account at another GitHub = %p, want nil", c)
	}
}

func rateLimitedJob(rl *toolbelt.ForgeRateLimit) *toolbelt.Job {
	return &toolbelt.Job{
		ID: "j1", Kind: toolbelt.JobKindReconcile, State: toolbelt.JobFailed,
		Error: "the API rate limit is reached", ErrorCode: toolbelt.ErrorCodeForgeRateLimited, RateLimit: rl,
	}
}

func TestWarnIfRateLimited_NamesTheSiteTheResetAndTheFix(t *testing.T) {
	reset := time.Date(2026, 10, 5, 21, 30, 0, 0, time.UTC)
	at := toolbelt.UnixMillis(reset.UnixMilli())
	local := reset.Local().Format(time.RFC3339)
	const connect = "connect a GitHub account in Settings -> Integrations"
	for name, tc := range map[string]struct {
		rl     toolbelt.ForgeRateLimit
		hint   string
		resets string
	}{
		"GitHub without an account": {toolbelt.ForgeRateLimit{Family: "github", ResetAt: at}, connect, local},
		"GitHub with an account":    {toolbelt.ForgeRateLimit{Family: "github", ResetAt: at, Authenticated: true}, "retry after the reset", local},
		"GitHub's secondary limit": {
			toolbelt.ForgeRateLimit{Family: "github", ResetAt: at, Secondary: true},
			"GitHub's secondary rate limit was reached; retry after the reset", local,
		},
		"GitLab": {toolbelt.ForgeRateLimit{Family: "gitlab", ResetAt: at}, "retry after the reset", local},
	} {
		t.Run(name, func(t *testing.T) {
			logs := captureDefaultLogger(t)
			warnIfRateLimited(rateLimitedJob(&tc.rl))
			lines := strings.Split(strings.TrimSpace(logs.String()), "\n")
			if len(lines) != 1 {
				t.Fatalf("warnIfRateLimited logged %d lines, want one:\n%s", len(lines), logs)
			}
			var rec map[string]any
			if err := json.Unmarshal([]byte(lines[0]), &rec); err != nil {
				t.Fatalf("decode the line %q: %v", lines[0], err)
			}
			for key, want := range map[string]any{
				"level": "WARN", "site": tc.rl.Family, "resets_at": tc.resets,
				"authenticated": tc.rl.Authenticated, "secondary": tc.rl.Secondary,
			} {
				if rec[key] != want {
					t.Errorf("%s = %v, want %v", key, rec[key], want)
				}
			}
			hint, _ := rec["hint"].(string)
			if !strings.Contains(hint, tc.hint) || tc.hint != connect && strings.Contains(hint, "connect a") {
				t.Errorf("hint = %q, want it to say %q", hint, tc.hint)
			}
		})
	}
}

func TestWarnIfRateLimited_SilentForAnyOtherJob(t *testing.T) {
	other := rateLimitedJob(nil)
	other.ErrorCode = ""
	done := rateLimitedJob(nil)
	done.State, done.ErrorCode = toolbelt.JobDone, ""
	for name, j := range map[string]*toolbelt.Job{"another failure": other, "a finished job": done} {
		t.Run(name, func(t *testing.T) {
			logs := captureDefaultLogger(t)
			warnIfRateLimited(j)
			if logs.Len() != 0 {
				t.Errorf("warnIfRateLimited(%s) logged:\n%s", name, logs)
			}
		})
	}
}
