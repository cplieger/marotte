package forges

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/marotte/internal/launchrule"
)

// ruleCheckTimeout bounds an event rule's save-time reads, inside the save request.
const ruleCheckTimeout = 20 * time.Second

// CheckEventRule reads, as ev's connection's account, what an event rule's polls will read: the repository's
// affordances, then one page of the list ev's kind walks. Nil when the rule can be watched; a refusal is a
// *launchrule.ForgeCheckError, Unavailable when the forge could not answer now. Its text names the connection and
// the repository by their role, never the host or selector the rule names, and never relays the forge's sentence.
func (m *Manager) CheckEventRule(ctx context.Context, ev *launchrule.EventSpec) error {
	h, err := m.reader(ev.Connection)
	if err != nil {
		return &launchrule.ForgeCheckError{Text: "Connect this rule's forge in Settings → Integrations first"}
	}
	ctx, cancel := context.WithTimeout(ctx, ruleCheckTimeout)
	defer cancel()
	ref := forgeapi.RepoRef{Family: h.family, Selector: ev.Repo}
	ref.ID = ref.Encode()
	aff, err := h.core.RepoAffordances(ctx, ref)
	if err != nil {
		return checkRefusal(err, true)
	}
	switch ev.Kind {
	case launchrule.KindIssueLabeled, launchrule.KindIssueOpened:
		if has, _ := aff.Support(forgeapi.CapHasIssues); has == forgeapi.SupportNo {
			return &launchrule.ForgeCheckError{Text: "This repository has issues turned off"}
		}
		_, err = h.core.ListIssues(ctx, ref, forgeapi.WithPageBound(1))
	case launchrule.KindPRLabeled, launchrule.KindPROpened:
		_, err = h.core.ListPRs(ctx, ref, prListOptions(forgeapi.WithPageBound(1))...)
	default:
		_, err = h.core.ListRuns(ctx, ref, forgeapi.WithSince(time.Now().Add(-time.Hour)), forgeapi.WithPageBound(1))
	}
	if err != nil {
		return checkRefusal(err, false)
	}
	return nil
}

// checkRefusal words a failed save-time read. affordances marks the repository read, where a not-found or
// forbidden answer means the connection cannot see the repository; on a list read it is the forge's own refusal,
// a token that reads the repository but not its runs or issues.
func checkRefusal(err error, affordances bool) error {
	fe, ok := errors.AsType[*forgeapi.Error](err)
	switch {
	case !ok:
		return &launchrule.ForgeCheckError{Text: "The forge did not answer; try again", Unavailable: true}
	case fe.Code == forgeapi.CodeReconnectRequired || fe.Kind == forgeapi.KindUnauthorized:
		return &launchrule.ForgeCheckError{Text: "This rule's forge asks you to reconnect in Settings → Integrations"}
	case fe.Code == forgeapi.CodeRunUndated:
		return &launchrule.ForgeCheckError{
			Text: "This Gitea lists runs with no creation time, so marotte cannot watch them for a finished run",
		}
	case fe.Kind == forgeapi.KindRateLimited:
		return &launchrule.ForgeCheckError{Text: "The forge is limiting requests; try again later", Unavailable: true}
	case fe.Retryable || fe.Kind == forgeapi.KindTransient:
		return &launchrule.ForgeCheckError{Text: "The forge did not answer; try again", Unavailable: true}
	case fe.Code == forgeapi.CodeScopeInsufficient:
		missing := "a permission this rule needs"
		if len(fe.Needs) > 0 {
			missing += ": " + strings.Join(fe.Needs, ", ")
		}
		return &launchrule.ForgeCheckError{Text: "The token is missing " + missing + ". Add it to the token on the forge"}
	case affordances && (fe.Kind == forgeapi.KindNotFound || fe.Kind == forgeapi.KindForbidden ||
		fe.Code == forgeapi.CodeRepoOrPRNotVisible):
		return &launchrule.ForgeCheckError{Text: "The connection can't read this repository"}
	case fe.Status != 0:
		return &launchrule.ForgeCheckError{Text: fmt.Sprintf("The forge refused this rule's read (status %d)", fe.Status)}
	}
	return &launchrule.ForgeCheckError{Text: "The forge refused this rule's read"}
}
