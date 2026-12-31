package forges

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/marotte/internal/rule"
)

func runTrigger(connection string) *rule.Trigger {
	return &rule.Trigger{ID: "t1", Kind: rule.KindRunConcluded, Git: &rule.GitTrigger{
		Connection: connection, Repo: "alice/hello", Results: []rule.RunResult{rule.ResultFailure}, Minutes: 5,
	}}
}

func TestLook_WithASignedInAccount(t *testing.T) {
	h := newHarness(t)
	f := h.net.github(t)
	f.AddRepo(&githubtest.Repo{Name: "hello", Owner: forgeapi.Owner{Login: "alice"}, ID: 1})
	id := h.signedIn(t, kindGitHub, "", "made-up-token-one", "")
	now := time.Now().UTC().Truncate(time.Second)
	spec := &rule.Spec{Name: "Watch"}
	first, err := h.m.Look(t.Context(), spec, runTrigger(id), nil, now)
	if err != nil || len(first.Events) != 0 {
		t.Fatalf("first look = %d events, %v, want none", len(first.Events), err)
	}
	f.Actions.AddRun(&githubtest.WorkflowRun{
		Repo: "alice/hello", RepoID: 1, ID: 9, RunNumber: 9, Event: "push", Status: "completed", Conclusion: "failure",
		CreatedAt: now.Add(time.Minute), UpdatedAt: now.Add(time.Minute),
	})
	next, err := h.m.Look(t.Context(), spec, runTrigger(id), first.Note, now.Add(5*time.Minute))
	if err != nil || len(next.Events) != 1 {
		t.Fatalf("next look = %d events, %v, want 1", len(next.Events), err)
	}

	t.Run("a repository the account cannot see", func(t *testing.T) {
		tr := runTrigger(id)
		tr.Git.Repo = "alice/other"
		if _, err := h.m.Look(t.Context(), spec, tr, nil, now); err == nil || !strings.Contains(err.Error(), "nothing the credential can see") {
			t.Errorf("look = %v, want the library's sentence", err)
		}
	})
	t.Run("the same person signed in again", func(t *testing.T) {
		h.signedIn(t, kindGitHub, "", "made-up-token-two", "")
		again, err := h.m.Look(t.Context(), spec, runTrigger(id), first.Note, now.Add(5*time.Minute))
		if err != nil || len(again.Events) != 1 {
			t.Errorf("look = %d events, %v, want 1: what happened before the new sign-in is told", len(again.Events), err)
		}
	})
	t.Run("another person signed in", func(t *testing.T) {
		f.SetUser(&githubtest.User{Login: "bob", ID: 8, Scopes: aliceScopes})
		h.signedIn(t, kindGitHub, "", "made-up-token-three", "")
		other, err := h.m.Look(t.Context(), spec, runTrigger(id), first.Note, now.Add(5*time.Minute))
		if err != nil || len(other.Events) != 0 {
			t.Errorf("look = %d events, %v, want a first look", len(other.Events), err)
		}
	})
	t.Run("an account that has to sign in again", func(t *testing.T) {
		f.Answer("GET /user", http.StatusUnauthorized, nil, `{"message":"Bad credentials"}`)
		checkNow(t, h.m, id)
		if _, err := h.m.Look(t.Context(), spec, runTrigger(id), first.Note, now); !errors.Is(err, errLookSignedOut) {
			t.Errorf("look = %v, want %v", err, errLookSignedOut)
		}
	})
	t.Run("an account that is gone", func(t *testing.T) {
		if _, err := h.m.Look(t.Context(), spec, runTrigger("gitea:git.example.com"), nil, now); !errors.Is(err, errLookSignedOut) {
			t.Errorf("look = %v, want %v", err, errLookSignedOut)
		}
	})
}

func TestLookError_IsASentenceForTheCard(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{&forgeapi.Error{Op: "ListRuns", Kind: forgeapi.KindTransient, Message: "the site is away"}, "the site is away"},
		{fmt.Errorf("a page: %w", &forgeapi.Error{Kind: forgeapi.KindTransient, Message: "the site is away"}), "the site is away"},
		{fmt.Errorf("asking: %w", context.DeadlineExceeded), errLookTimeout.Error()},
		{fmt.Errorf("%w: github:github.com", errNotLoggedIn), errLookSignedOut.Error()},
		{errConnecting, errConnecting.Error()},
	} {
		if got := lookError(tc.err).Error(); got != tc.want {
			t.Errorf("lookError(%v) = %q, want %q", tc.err, got, tc.want)
		}
	}
}
