package auth

import (
	"net/http"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/textsafe"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/signin"
	"github.com/cplieger/marotte/internal/wirenum"
)

// WhoamiState discriminates /api/whoami's three answers; "could not ask" is its own state so the UI offers a retry,
// not a sign-out.
type WhoamiState string

// Every response carries exactly one arm.
const (
	// whoamiSignedIn carries the account's labels, and Email when the backend learned it.
	whoamiSignedIn WhoamiState = "signed_in"
	// whoamiSignedOut carries nothing but the sign-in attempt.
	whoamiSignedOut WhoamiState = "signed_out"
	// whoamiUnavailable is marotte not knowing, and carries Reason.
	whoamiUnavailable WhoamiState = "unavailable"
)

// Values lists WhoamiState's wire members in declaration order.
func (WhoamiState) Values() []string {
	return []string{string(whoamiSignedIn), string(whoamiSignedOut), string(whoamiUnavailable)}
}

// WhoamiResponse is /api/whoami's typed wire shape. State is the discriminator and each other field belongs to one
// arm. The Login* fields report the latest sign-in attempt on every arm: a poll waits for its own attempt to leave
// pending, since a switch keeps the old account signed in until the new one commits.
type WhoamiResponse struct {
	// Health is the sign-in's state on every arm, absent when no health source is wired.
	Health *marotte.SignInHealth `json:"health,omitempty"`
	State  WhoamiState           `json:"state"`
	// Email and the five labels below belong to the signed_in arm; Profile is absent for an account with no profile
	// of its own.
	Email       string `json:"email,omitempty"`
	Auth        string `json:"auth,omitempty"`
	AccountType string `json:"accountType,omitempty"`
	StartURL    string `json:"startUrl,omitempty"`
	Region      string `json:"region,omitempty"`
	Profile     string `json:"profile,omitempty"`
	// Reason belongs to the unavailable arm: a server-authored phrase.
	Reason string `json:"reason,omitempty"`
	// LoginState is the attempt's signin.AttemptState, LoginError a failed attempt's user text.
	LoginState string `json:"loginState,omitempty"`
	LoginError string `json:"loginError,omitempty"`
	// LoginChoices is what a pending attempt waits for the user to pick, through POST /api/login/choice.
	LoginChoices []LoginChoice   `json:"loginChoices,omitempty"`
	LoginAttempt wirenum.Counter `json:"loginAttempt,omitempty"`
	// APIKey is true while KIRO_API_KEY signs the engine in: sign-in and sign-out answer 409, so the UI offers neither.
	APIKey bool `json:"apiKey,omitempty"`
}

// LoginChoice is one option of a pending sign-in attempt: ID is what the pick posts, Label and Detail what the user
// reads.
type LoginChoice struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Detail string `json:"detail,omitempty"`
}

// textAPIKeyAuth is the signed_in arm's method while KIRO_API_KEY signs the engine in.
const textAPIKeyAuth = "API key (KIRO_API_KEY)" //nolint:gosec // G101: a display label naming the variable, not a credential

// handleWhoami answers from the vault's memory; always 200, all three states are answers.
func (h *Handler) handleWhoami(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpreply.MethodNotAllowed(w, http.MethodGet)
		return
	}
	var out WhoamiResponse
	if h.apiKey {
		out = WhoamiResponse{State: whoamiSignedIn, Auth: textAPIKeyAuth, APIKey: true}
	} else {
		st := h.vault.Status(h.backend)
		out = whoamiFrom(&st)
	}
	if h.health != nil {
		health := h.health()
		out.Health = &health
	}
	httpserver.WriteJSON(w, out)
}

// whoamiFrom is a Status as the account menu reads it, every upstream string bounded to one line.
func whoamiFrom(st *signin.Status) WhoamiResponse {
	out := WhoamiResponse{LoginAttempt: wirenum.CounterOf(st.SignIn.ID), LoginState: string(st.SignIn.State)}
	if st.SignIn.State == signin.AttemptFailed {
		out.LoginError = identityText(st.SignIn.Error)
	}
	for _, c := range st.SignIn.Choices {
		out.LoginChoices = append(out.LoginChoices, LoginChoice{ID: c.ID, Label: identityText(c.Label), Detail: identityText(c.Detail)})
	}
	switch st.Kind {
	case signin.StatusSignedIn:
		out.State = whoamiSignedIn
		out.Email = identityText(st.Label.Email)
		out.Auth = identityText(st.Label.Method)
		out.AccountType = identityText(st.Label.AccountType)
		out.StartURL = identityText(st.Label.StartURL)
		out.Region = identityText(st.Label.Region)
		out.Profile = identityText(st.Label.Profile)
	case signin.StatusSignedOut:
		out.State = whoamiSignedOut
	default:
		out.State = whoamiUnavailable
		out.Reason = identityText(st.Reason)
	}
	return out
}

const maxIdentityFieldBytes = 256

// identityText prepares one upstream identity string for a single-line UI row, mapping C0/C1, DEL and Bidi controls
// to spaces since these are labels.
func identityText(s string) string {
	return textsafe.SanitizeSingleLineBounded(s, maxIdentityFieldBytes)
}
