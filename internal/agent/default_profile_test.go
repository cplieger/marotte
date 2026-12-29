package agent

import (
	"context"
	"slices"
	"testing"

	"github.com/cplieger/marotte/internal/policyfile"
)

// A chat on an instance that never saved a profile starts on Approve for me; a saved profile, Trusted included,
// is what it starts on instead.
func TestChatDoor_StartsOnApproveForMeUnlessAProfileIsSaved(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, saved, want string }{
		{"a_fresh_config", "", policyfile.ProfileDelegated},
		{"a_saved_trusted", policyfile.ProfileTrusted, policyfile.ProfileTrusted},
		{"an_unknown_saved_value", "no-such-profile", policyfile.ProfileDelegated},
	} {
		t.Run(tc.name, func(t *testing.T) {
			configDir := t.TempDir()
			writeProfileSetting(t, configDir, tc.saved)
			h := reopenFixtureIn(t, configDir, nil)

			sb, err := h.coord.openReleased(t.Context(), "c1", "")
			if err != nil {
				t.Fatalf("OpenBridge: %v", err)
			}
			if got, want := fakeOf(sb).lastSessionOpts().Presets, profilePresets(t, tc.want); !slices.Equal(got, want) {
				t.Errorf("the chat door sent %v, want %s's %v", got, tc.want, want)
			}
			if rec, _, _ := h.chatStore.Lookup(t.Context(), "c1"); rec.SecurityProfile != tc.want {
				t.Errorf("the chat was pinned to %q, want %q", rec.SecurityProfile, tc.want)
			}
		})
	}
}

func profileHub(t *testing.T, saved string) *Runtime {
	t.Helper()
	configDir := t.TempDir()
	writeProfileSetting(t, configDir, saved)
	br := newFakeBridge()
	cs := newTestChatStore(t)
	h := newRuntimeOn(context.Background(), t.TempDir(), fakeEngineOf(func() engineSession { return br }, br), cs, WithConfigDir(configDir))
	cs.wire(h)
	t.Cleanup(func() { shutdownHub(t, h) })
	awaitBoot(h)
	return h
}

// The choice is saved only while config.json names a profile, so a picker can tell the default it shows from a saved
// pick of the same profile.
func TestSecurityProfileChoice_IsSavedOnlyWhileConfigNamesAProfile(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, stored, want string
		saved              bool
	}{
		{"a_fresh_config", "", policyfile.ProfileDelegated, false},
		{"an_unknown_value", "no-such-profile", policyfile.ProfileDelegated, false},
		{"a_saved_approve_for_me", policyfile.ProfileDelegated, policyfile.ProfileDelegated, true},
		{"a_saved_trusted", policyfile.ProfileTrusted, policyfile.ProfileTrusted, true},
		{"a_saved_guarded", policyfile.ProfileGuarded, policyfile.ProfileGuarded, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := profileHub(t, tc.stored)
			if got, saved := h.SecurityProfileChoice(t.Context()); got != tc.want || saved != tc.saved {
				t.Errorf("SecurityProfileChoice = (%q, %v), want (%q, %v)", got, saved, tc.want, tc.saved)
			}
		})
	}
}

// While config.json cannot be read, the choice Settings shows is the profile a new chat is pinned to: the last
// readable one, still saved.
func TestSecurityProfileChoice_IsTheChatDoorsProfileWhileConfigIsUnreadable(t *testing.T) {
	t.Parallel()
	configDir := t.TempDir()
	writeProfileSetting(t, configDir, policyfile.ProfileTrusted)
	h := reopenFixtureIn(t, configDir, nil)
	if id, saved := h.SecurityProfileChoice(t.Context()); id != policyfile.ProfileTrusted || !saved {
		t.Fatalf("Setup: SecurityProfileChoice = (%q, %v), want saved trusted", id, saved)
	}
	rewriteConfigByHand(t, configDir, `{"security_profile":`)

	if id, saved := h.SecurityProfileChoice(t.Context()); id != policyfile.ProfileTrusted || !saved {
		t.Errorf("SecurityProfileChoice on an unreadable config = (%q, %v), want the last readable (trusted, true)", id, saved)
	}
	if _, err := h.coord.openReleased(t.Context(), "c1", ""); err != nil {
		t.Fatalf("OpenBridge: %v", err)
	}
	if rec, _, _ := h.chatStore.Lookup(t.Context(), "c1"); rec.SecurityProfile != policyfile.ProfileTrusted {
		t.Errorf("the new chat was pinned to %q, want trusted", rec.SecurityProfile)
	}
}
