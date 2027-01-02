package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/durable"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/policyfile"
	"github.com/cplieger/marotte/internal/securityprofile"
)

// Seed is valid only when switching TO custom, and refused otherwise rather than ignored.
type profileBody struct {
	Profile string `json:"profile"`
	Seed    bool   `json:"seed"`
}

// handlePolicyProfile serves /api/permissions/profile: GET is the chat pill's read, POST selects the Settings
// profile, the one new chats start on.
func (s *Server) handlePolicyProfile(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handleProfileView(w, r)
	case http.MethodPost:
		s.handleProfileSelect(w, r)
	default:
		httpreply.MethodNotAllowed(w, http.MethodGet, http.MethodPost)
	}
}

// handleProfileView reads the settings, KAS's sessionless preset-stores read and the permission files it names,
// never an observer pass, because the pill reads it on every chat it opens.
func (s *Server) handleProfileView(w http.ResponseWriter, r *http.Request) {
	profile, _ := s.agent.SecurityProfileChoice()
	httpserver.WriteJSON(w, marotte.SecurityProfileView{
		Profiles:    securityProfileCatalog(),
		Default:     profile,
		SavedGrants: s.savedGrants(r.Context()),
	})
}

// savedGrants reports whether any permissions file a chat session reads grants on its own (PresetStore.Grants over
// the stores KAS names). A file it cannot read counts as granting nothing, as KAS skips one it cannot load, and so
// does an engine that cannot answer: the hint is advisory and the pill reads it again at the next chat open.
func (s *Server) savedGrants(ctx context.Context) bool {
	if s.policy == nil {
		return false
	}
	stores, err := s.policy.PresetStores(ctx)
	if err != nil {
		slog.Warn("security profile view: the engine did not say which permission files a session reads",
			"error", logsafe.Field(err.Error()))
		return false
	}
	for i := range stores {
		held, err := stores[i].Grants(ctx)
		if err != nil {
			slog.Debug("security profile view: permissions file unreadable", "scope", stores[i].Scope,
				"error", logsafe.Field(err.Error()))
			continue
		}
		if held {
			return true
		}
	}
	return false
}

func (s *Server) handleProfileSelect(w http.ResponseWriter, r *http.Request) {
	if refuseProgram(w, r, "the security profile is chosen from marotte's page; a program cannot change it") {
		return
	}
	var body profileBody
	if !decodeBody(w, r, &body) {
		return
	}
	profile, ok := policyfile.ProfileFor(body.Profile)
	if !ok {
		httpreply.BadRequest(w, "unknown security profile")
		return
	}
	if body.Seed && profile.ID != policyfile.ProfileCustom {
		httpreply.BadRequest(w, "seed applies only when switching to the custom profile")
		return
	}
	store := s.profiles()
	if body.Seed {
		if err := store.Customize(r.Context()); err != nil {
			s.writeCustomizeError(r.Context(), w, err)
			return
		}
	} else if err := store.Select(r.Context(), profile.ID); err != nil {
		httpreply.InternalError(w, err)
		return
	}
	slog.Info("security profile selected", "profile", profile.ID,
		"presets", profile.Presets, "seeded", body.Seed)
	httpserver.OK(w)
	if s.policyReload != nil {
		s.policyReload.SecurityProfileChanged(durable.Context(r.Context()))
	}
}

// codeLivePolicyUnread is Customize's refusal before it copies anything, which the client reads as a write that ran
// nothing.
const codeLivePolicyUnread = "live_policy_unread"

func (s *Server) writeCustomizeError(ctx context.Context, w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, securityprofile.ErrNoLivePolicy):
		httpserver.WriteJSONStatus(w, http.StatusServiceUnavailable, httpreply.ErrorJSONWithCode(
			"the current profile's rules could not be read to copy them, so nothing was changed", codeLivePolicyUnread,
		))
	case errors.Is(err, securityprofile.ErrUnconfirmed):
		httpserver.WriteJSONStatus(w, http.StatusConflict, httpreply.ErrorJSON(
			"confirm the settings first, with Look at them in the line at the top. Until then marotte goes by more careful rules than this profile's, so nothing was changed",
		))
	case errors.Is(err, securityprofile.ErrUserFileUnreadable):
		httpserver.WriteJSONStatus(w, http.StatusConflict, httpreply.ErrorJSON(
			"the user permissions file could not be read, so nothing was changed. Fix the file by hand and try again",
		))
	case errors.Is(err, securityprofile.ErrUserFileFull):
		httpreply.BadRequest(w,
			"the user permissions file is at its rule limit. Remove a rule from the table and try again")
	case errors.Is(err, securityprofile.ErrRestoreFailed):
		s.agent.Broadcast(durable.Context(ctx), marotte.NewEvent(marotte.EventPermissionsChanged, "",
			marotte.PermissionsChangedPayload{}))
		httpserver.WriteJSONStatus(w, http.StatusInternalServerError, httpreply.ErrorJSON(
			"the profile could not be applied and the copied rules could not be taken back out. "+
				"Check permissions.yaml under ~/.kiro/settings",
		))
	case errors.Is(err, policyfile.ErrBusy):
		httpserver.WriteJSONStatus(w, http.StatusConflict, httpreply.ErrorJSON(errPolicyBusy))
	default:
		httpreply.InternalError(w, err)
	}
}

func (s *Server) profiles() *securityprofile.Store {
	store := &securityprofile.Store{Settings: s.settings, WorkDir: s.workDir}
	if s.policy != nil {
		store.List = s.policy.PolicyList
	}
	return store
}

// securityProfileCatalog projects policyfile's ladder onto the wire, order intact.
func securityProfileCatalog() []marotte.SecurityProfile {
	src := policyfile.Profiles()
	out := make([]marotte.SecurityProfile, 0, len(src))
	for i := range src {
		out = append(out, marotte.SecurityProfile{ID: src[i].ID, Presets: src[i].Presets})
	}
	return out
}
