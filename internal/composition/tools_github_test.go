package composition

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/keyenc"
	"github.com/cplieger/marotte/internal/forges"
	"github.com/cplieger/marotte/internal/testsupport/testhome"
	"github.com/cplieger/toolbelt/v3"
)

// connectGitHubDotcom writes what a github.com sign-in leaves under configDir:
// its connection record and its stored token in slot 0, in the on-disk format
// spelled out here rather than built through the forges package.
func connectGitHubDotcom(t *testing.T, configDir, token string) {
	t.Helper()
	id := forges.MakeID(forges.KindGitHub, "github.com")
	doc, err := json.Marshal(map[string]any{"connections": []map[string]any{
		{"id": id, "kind": "github", "host": "github.com", "slot": 0, "sign_in": "sign-in-a"},
	}})
	if err != nil {
		t.Fatalf("Setup: marshal the record: %v", err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "forge-connections.json"), doc, 0o600); err != nil {
		t.Fatalf("Setup: write the record: %v", err)
	}
	store, err := creds.OpenFileStore(filepath.Join(configDir, "forge-store"))
	if err != nil {
		t.Fatalf("Setup: open the credential store: %v", err)
	}
	if err := store.Save(keyenc.Join(id, "0"), creds.Record{
		Family: forgeapi.FamilyGitHub, WebBaseURL: "https://github.com", Kind: forgeapi.CredKindStaticPAT,
		Token: masked.NewSecret(token), Issued: time.Now().Truncate(time.Second), Account: "alice",
	}); err != nil {
		t.Fatalf("Setup: save the credential: %v", err)
	}
}

// loadedForges is a manager over configDir after its boot Load, its git
// registrations isolated from this machine's config.
func loadedForges(t *testing.T, configDir string) *forges.Manager {
	t.Helper()
	isolateForgeGit(t)
	m := testForges(t, configDir, func(context.Context, forges.Change) {})
	m.Load(t.Context())
	return m
}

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

func TestGitHubTokenFor_NoConnectionIsAnonymousWithoutFailing(t *testing.T) {
	token, err := githubTokenFor(loadedForges(t, t.TempDir()))(t.Context())
	if token != "" || err != nil {
		t.Errorf("githubTokenFor() with no connection = (%q, %v), want (\"\", nil)", token, err)
	}
}

func TestGitHubTokenFor_TheConnectionGivesItsToken(t *testing.T) {
	dir := t.TempDir()
	connectGitHubDotcom(t, dir, "ghp-from-sources")
	token, err := githubTokenFor(loadedForges(t, dir))(t.Context())
	if token != "ghp-from-sources" || err != nil {
		t.Errorf("githubTokenFor() with a github.com connection = (%q, %v), want (\"ghp-from-sources\", nil)", token, err)
	}
}

func rateLimitedJob(rl *toolbelt.GitHubRateLimit) *toolbelt.Job {
	return &toolbelt.Job{
		ID: "j1", Kind: toolbelt.JobKindReconcile, State: toolbelt.JobFailed,
		Error: "GitHub API rate limit reached", ErrorCode: toolbelt.ErrorCodeGitHubRateLimited, RateLimit: rl,
	}
}

func TestWarnIfGitHubRateLimited_NamesTheResetAndTheFix(t *testing.T) {
	reset := time.Date(2026, 10, 5, 21, 30, 0, 0, time.UTC)
	cases := []struct {
		name string
		rl   toolbelt.GitHubRateLimit
		hint string
	}{
		{"without an account", toolbelt.GitHubRateLimit{ResetAt: toolbelt.UnixMillis(reset.UnixMilli()), Limit: 60}, "connect a GitHub account in Settings -> Integrations"},
		{"with an account", toolbelt.GitHubRateLimit{ResetAt: toolbelt.UnixMillis(reset.UnixMilli()), Limit: 5000, Authenticated: true}, "retry after the reset"},
		{"secondary without an account", toolbelt.GitHubRateLimit{ResetAt: toolbelt.UnixMillis(reset.UnixMilli()), Secondary: true}, "GitHub's secondary rate limit was reached; retry after the reset"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureDefaultLogger(t)
			warnIfGitHubRateLimited(rateLimitedJob(&tc.rl))
			lines := strings.Split(strings.TrimSpace(logs.String()), "\n")
			if len(lines) != 1 {
				t.Fatalf("warnIfGitHubRateLimited logged %d lines, want one:\n%s", len(lines), logs)
			}
			var rec map[string]any
			if err := json.Unmarshal([]byte(lines[0]), &rec); err != nil {
				t.Fatalf("decode the line %q: %v", lines[0], err)
			}
			if rec["level"] != "WARN" {
				t.Errorf("level = %v, want WARN", rec["level"])
			}
			if got, want := rec["resets_at"], time.UnixMilli(reset.UnixMilli()).Format(time.RFC3339); got != want {
				t.Errorf("resets_at = %v, want %v", got, want)
			}
			if hint, _ := rec["hint"].(string); !strings.Contains(hint, tc.hint) {
				t.Errorf("hint = %q, want it to name %q", hint, tc.hint)
			}
			if got, _ := rec["secondary"].(bool); got != tc.rl.Secondary {
				t.Errorf("secondary = %v, want %v", rec["secondary"], tc.rl.Secondary)
			}
		})
	}
}

func TestWarnIfGitHubRateLimited_SilentForAnyOtherJob(t *testing.T) {
	other := rateLimitedJob(&toolbelt.GitHubRateLimit{})
	other.ErrorCode, other.RateLimit = "", nil
	done := rateLimitedJob(nil)
	done.State, done.ErrorCode = toolbelt.JobDone, ""
	cases := map[string]*toolbelt.Job{"another failure": other, "a finished job": done}
	for name, j := range cases {
		t.Run(name, func(t *testing.T) {
			logs := captureDefaultLogger(t)
			warnIfGitHubRateLimited(j)
			if logs.Len() != 0 {
				t.Errorf("warnIfGitHubRateLimited(%s) logged:\n%s", name, logs)
			}
		})
	}
}
