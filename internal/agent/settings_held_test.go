package agent

import (
	"testing"

	"github.com/cplieger/go/sqlitestore/storetest"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/policyfile"
	"github.com/cplieger/marotte/internal/settings"
	"github.com/cplieger/marotte/internal/testsupport"
)

const looseSettings = `{"security_profile": "unrestricted", "supervised_default": false, "bot_auto_approve": true, "bots_by_agents_enabled": true, "content_collection_enabled": true, "workflows_enabled": true, "chat_local_sessions_enabled": true, "rate_limit_retry_enabled": true}`

// Settings beside data that somebody has yet to see them with act only after a person's yes.
func TestSettings_ActOnlyAfterTheYes(t *testing.T) {
	t.Parallel()
	f := openFile{storetest.DB(t, settings.Parts...)}
	testsupport.Set(t, settings.Open(t.Context(), f, settings.AgentDirs{}, settings.Past{}), looseSettings)
	set := settings.Open(t.Context(), f, settings.AgentDirs{}, settings.Past{HasData: true, Unasked: true})
	h := reopenFixtureIn(t, set, nil)

	s := h.readSessionSettings()
	if got := h.settingsProfile(); got != policyfile.ProfileGuarded || s.Features.Workflows || s.Features.LocalSessions {
		t.Errorf("before the yes a new chat gets the profile %q, workflows %v, chats of its own %v; want guarded and neither", got, s.Features.Workflows, s.Features.LocalSessions)
	}
	if v := set.Now(); v.RateLimitRetry || v.BotAutoApprove || (botAgentRole{rt: h}).Allowed() || !v.SupervisedDefault || h.contentCollection(t.Context()) != (marotte.ContentCollection{}) {
		t.Errorf("before the yes: retries %v, approves for Bots %v, supervised %v, shares %+v", v.RateLimitRetry, v.BotAutoApprove, v.SupervisedDefault, h.contentCollection(t.Context()))
	}

	if got, saved := h.SecurityProfileChoice(); got != policyfile.ProfileUnrestricted || !saved {
		t.Errorf("the page shows the profile %q, saved %v, want the one that waits for the yes", got, saved)
	}

	testsupport.Confirm(t, set)
	s = h.readSessionSettings()
	if got := h.settingsProfile(); got != "unrestricted" || !s.Features.Workflows || !s.Features.LocalSessions || !set.Now().RateLimitRetry || !h.contentCollection(t.Context()).Enabled {
		t.Errorf("after it: profile %q, workflows %v, chats of its own %v, retries %v", got, s.Features.Workflows, s.Features.LocalSessions, set.Now().RateLimitRetry)
	}
}
