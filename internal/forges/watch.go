package forges

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/marotte/internal/gitwatch"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/rule"
)

var (
	errLookSignedOut = errors.New("this account cannot be used now. Integrations in Settings says why")
	errLookTimeout   = errors.New("the site did not answer in time")
)

// Look looks at a git site for the trigger t of a Bot's rule spec with the account it names. last is what the look
// before left. Its error is a sentence for the rule's card.
func (m *Manager) Look(ctx context.Context, spec *rule.Spec, t *rule.Trigger, last json.RawMessage, now time.Time) (rule.Found, error) {
	h, err := m.reader(t.Look().Connection)
	if err != nil {
		return rule.Found{}, lookError(err)
	}
	found, err := gitwatch.Look(ctx, &gitwatch.Account{
		Site: h.core, Forge: string(h.kind), Person: cmp.Or(h.login, h.account), Family: h.family,
	}, spec, t, last, now)
	if err != nil {
		return rule.Found{}, lookError(err)
	}
	return found, nil
}

func lookError(err error) error {
	if fe, ok := errors.AsType[*forgeapi.Error](err); ok {
		return errors.New(logsafe.Field(sentenceOf(fe)))
	}
	switch {
	case errors.Is(err, errNotLoggedIn):
		return errLookSignedOut
	case errors.Is(err, context.DeadlineExceeded):
		return errLookTimeout
	}
	return errors.New(logsafe.Field(err.Error()))
}
