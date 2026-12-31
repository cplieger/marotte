package agent

import (
	"net/http"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/cplieger/go/sqlitestore/storetest"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/policyfile"
	"github.com/cplieger/marotte/internal/settings"
	"github.com/cplieger/marotte/internal/testsupport"
)

// settingsFile is a file of settings with body, the body of a PATCH.
func settingsFile(t *testing.T, body string) string {
	t.Helper()
	s := settings.Open(t.Context(), openFile{storetest.DB(t, settings.Parts...)}, settings.AgentDirs{}, settings.Past{})
	testsupport.Set(t, s, body)
	_, file := testsupport.CallSettings(t, s, true, http.MethodGet, "export", "", "")
	return string(mustJSON(t, file))
}

func bringIn(t *testing.T, s *settings.Store, file string) {
	t.Helper()
	if status, answer := testsupport.CallSettings(t, s, true, http.MethodPost, "import", "", file); status != http.StatusOK {
		t.Fatalf("import = %d %v", status, answer)
	}
}

const (
	looseSettings = `{"security_profile": "unrestricted", "supervised_default": false, "bot_auto_approve": true, "content_collection_enabled": true, "workflows_enabled": true, "chat_local_sessions_enabled": true, "rate_limit_retry_enabled": true}`
	tightSettings = `{"security_profile": "read-only", "supervised_default": true, "bot_auto_approve": false, "content_collection_enabled": false, "workflows_enabled": false, "chat_local_sessions_enabled": false, "rate_limit_retry_enabled": false}`
)

// A file of settings acts only after a person's yes, also on an agent engine that runs already.
func TestSettings_AFileActsOnlyAfterTheYes(t *testing.T) {
	t.Parallel()
	set := settings.Open(t.Context(), openFile{storetest.DB(t, settings.Parts...)}, settings.AgentDirs{}, settings.Past{})
	testsupport.Set(t, set, tightSettings)
	h := reopenFixtureIn(t, set, nil)
	bringIn(t, set, settingsFile(t, looseSettings))
	changed, _ := set.TakeLanded()
	h.SettingsWritten(t.Context(), changed)

	s := h.readSessionSettings()
	if got := h.settingsProfile(); got != policyfile.ProfileGuarded || s.Features.Workflows || s.Features.LocalSessions {
		t.Errorf("before the yes a new chat gets the profile %q, workflows %v, chats of its own %v; want guarded and neither", got, s.Features.Workflows, s.Features.LocalSessions)
	}
	if v := set.Now(); v.RateLimitRetry || v.BotAutoApprove || !v.SupervisedDefault || h.contentCollection(t.Context()) != (marotte.ContentCollection{}) {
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

// Whoever asks at the moment a file comes in never gets the new value with the yes to the old one.
func TestSettings_NoReaderSeesAValueBeforeItsYes(t *testing.T) {
	t.Parallel()
	set := settings.Open(t.Context(), openFile{storetest.DB(t, settings.Parts...)}, settings.AgentDirs{}, settings.Past{})
	testsupport.Set(t, set, tightSettings)
	h := reopenFixtureIn(t, set, nil)
	loose, tight := settingsFile(t, looseSettings), settingsFile(t, tightSettings)
	var seen atomic.Value
	var stop atomic.Bool
	var wg sync.WaitGroup
	for name, sees := range map[string]func() bool{
		"content sharing": func() bool { return h.contentCollection(t.Context()).Enabled },
		"the profile":     func() bool { return h.settingsProfile() == "unrestricted" },
		"workflows":       func() bool { return h.readSessionSettings().Features.Workflows },
		"Bots' approval":  func() bool { return set.Now().BotAutoApprove },
	} {
		wg.Go(func() {
			for !stop.Load() {
				if sees() {
					seen.Store(name)
				}
			}
		})
	}
	for range 40 {
		bringIn(t, set, loose)
		bringIn(t, set, tight)
		testsupport.Confirm(t, set)
	}
	stop.Store(true)
	wg.Wait()
	if name := seen.Load(); name != nil {
		t.Errorf("%v of the file was in force before the yes", name)
	}
}
