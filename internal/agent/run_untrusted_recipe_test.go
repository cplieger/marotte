package agent

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/launchrule"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/trigger"
)

const (
	repoRecipeSource = "/tmp/work/project/.kiro/workflows/ship.workflow.json"
	userRecipeSource = "/config/home/.kiro/workflows/ship.workflow.json"
)

// untrustedRecipeHub is a test hub (work root /tmp/work) listing one repository recipe and one user recipe.
func untrustedRecipeHub(t *testing.T, untrusted bool) (*Runtime, *fakeBridge) {
	t.Helper()
	h, _, br := newTestHub()
	launchableRecipe(br, "wf_untrusted")
	br.setCallResult(methodKiroWorkflowListRecipes, json.RawMessage(`{"recipes":[`+
		`{"name":"repo-ship","source":"`+repoRecipeSource+`"},`+
		`{"name":"user-ship","source":"`+userRecipeSource+`"}]}`))
	if untrusted {
		markEngineUntrusted(h)
	}
	return h, br
}

// KAS loads no recipe under a workspace root on an untrusted engine, so a schedule's fire of one launches nothing
// and fails with the reason naming the trust mode; a user recipe still launches.
func TestLaunchScheduled_AnUntrustedEngineRefusesARepositoryRecipe(t *testing.T) {
	t.Parallel()
	h, br := untrustedRecipeHub(t, true)
	_, _, err := h.runs.LaunchScheduled(t.Context(), repoRecipeSource, launchrule.Row{ID: "sched-1"}, nil,
		marotte.RunDefaults{}, time.Now().Add(time.Hour))
	if !errors.Is(err, errUntrustedRepositoryRecipe) {
		t.Fatalf("LaunchScheduled(repository recipe) = %v, want errUntrustedRepositoryRecipe", err)
	}
	if want := "the agent engine is untrusted (Settings → Workspace trust), so repository workflow recipes do not " +
		"load; switch to Trusted or keep the recipe in ~/.kiro/workflows"; launchrule.ReasonText(err.Error()) != want {
		t.Errorf("row reason = %q, want %q", launchrule.ReasonText(err.Error()), want)
	}
	if n := wireCount(br, methodKiroWorkflowNew); n != 0 {
		t.Errorf("workflow/new sent %d times, want none", n)
	}
	if _, _, err := h.runs.LaunchScheduled(t.Context(), userRecipeSource, launchrule.Row{ID: "sched-2"}, nil,
		marotte.RunDefaults{}, time.Now().Add(time.Hour)); err != nil {
		t.Errorf("LaunchScheduled(user recipe) = %v, want a launch", err)
	}
	if n := wireCount(br, methodKiroWorkflowNew); n != 1 {
		t.Errorf("workflow/new sent %d times, want one for the user recipe", n)
	}
}

// A recipe under a granted additional directory is a repository recipe too: KAS gets that directory as a workspace
// root.
func TestLaunchScheduled_AnUntrustedEngineRefusesARecipeUnderAGrantedDirectory(t *testing.T) {
	t.Parallel()
	f := newAgentRootsFixture(t)
	source := filepath.Join(f.extra, "project", ".kiro", "workflows", "ship.workflow.json")
	h, _, br := newTestHubIn(f.work, WithConfigDir(f.config))
	launchableRecipe(br, "wf_untrusted")
	br.setCallResult(methodKiroWorkflowListRecipes, json.RawMessage(`{"recipes":[{"name":"granted-ship","source":`+
		strconv.Quote(source)+`}]}`))
	markEngineUntrusted(h)
	_, _, err := h.runs.LaunchScheduled(t.Context(), source, launchrule.Row{ID: "sched-1"}, nil,
		marotte.RunDefaults{}, time.Now().Add(time.Hour))
	if !errors.Is(err, errUntrustedRepositoryRecipe) {
		t.Fatalf("LaunchScheduled(recipe under a granted directory) = %v, want errUntrustedRepositoryRecipe", err)
	}
	if n := wireCount(br, methodKiroWorkflowNew); n != 0 {
		t.Errorf("workflow/new sent %d times, want none", n)
	}
}

// An event rule on a repository recipe is blocked, not retried: only switching trust back can let it launch.
func TestLaunchTriggered_AnUntrustedEngineBlocksARepositoryRecipe(t *testing.T) {
	t.Parallel()
	h, br := untrustedRecipeHub(t, true)
	id, err := h.runs.LaunchTriggered(t.Context(), repoRecipeSource, "rule-1", testTriggerKey, testTriggerCoalesce,
		nil, marotte.RunDefaults{})
	if id != "" || !errors.Is(err, errUntrustedRepositoryRecipe) || !errors.Is(err, trigger.ErrLaunchBlocked) {
		t.Errorf("LaunchTriggered = %q, %v; want no id, errUntrustedRepositoryRecipe classed blocked", id, err)
	}
	if n := wireCount(br, methodKiroWorkflowNew); n != 0 {
		t.Errorf("workflow/new sent %d times, want none", n)
	}
}

// A trusted engine launches a repository recipe as before.
func TestLaunchScheduled_ATrustedEngineLaunchesARepositoryRecipe(t *testing.T) {
	t.Parallel()
	h, br := untrustedRecipeHub(t, false)
	if _, _, err := h.runs.LaunchScheduled(t.Context(), repoRecipeSource, launchrule.Row{ID: "sched-1"}, nil,
		marotte.RunDefaults{}, time.Now().Add(time.Hour)); err != nil {
		t.Errorf("LaunchScheduled = %v, want a launch", err)
	}
	if n := wireCount(br, methodKiroWorkflowNew); n != 1 {
		t.Errorf("workflow/new sent %d times, want one", n)
	}
}

// While no engine is ready after an untrusted start, or while the newest resolve is untrusted, a repository recipe's
// event is retried rather than blocked: the next engine may be trusted.
func TestLaunchTriggered_ARepositoryRecipeRetriesWhileTheTrustIsUnsettled(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                     string
		lastUntrusted, latestOne bool
	}{
		{name: "the last start was untrusted", lastUntrusted: true},
		{name: "the newest resolve is untrusted", latestOne: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, br := untrustedRecipeHub(t, tc.lastUntrusted)
			h.engine.mu.Lock()
			h.engine.state = marotte.EngineDown
			if tc.latestOne {
				h.engine.latest = map[marotte.EngineReason]string{reasonWorkspaceTrust: "true"}
			}
			h.engine.mu.Unlock()
			id, err := h.runs.LaunchTriggered(t.Context(), repoRecipeSource, "rule-1", testTriggerKey,
				testTriggerCoalesce, nil, marotte.RunDefaults{})
			if id != "" || !errors.Is(err, trigger.ErrLaunchRetryable) || errors.Is(err, errUntrustedRepositoryRecipe) {
				t.Errorf("LaunchTriggered = %q, %v; want no id, classed retryable, not the untrusted block", id, err)
			}
			if n := wireCount(br, methodKiroWorkflowNew); n != 0 {
				t.Errorf("workflow/new sent %d times, want none", n)
			}
		})
	}
}
