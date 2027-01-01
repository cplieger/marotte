package signin

import (
	"strings"
	"testing"
)

func TestSaveAPIKey_TheNextEngineRunsOnItAndARestartKeepsIt(t *testing.T) {
	fb := newFake(nil, "cb", "_test/auth/token")
	h := newHarness(t, fb)
	h.signIn(fb, approval{cred: credOf(t, h.account("alice"))})
	told := h.watch()
	if err := h.v.SaveAPIKey(t.Context(), "cb", "hush-key"); err != nil {
		t.Fatal(err)
	}
	if got := told.wait(t, 1)[0]; !got.APIKey || got.Backend != "cb" {
		t.Errorf("told %+v, want a change of the key", got)
	}
	if engineKey(h.v) != "" || !h.v.APIKeyPending("cb") {
		t.Error("the running engine has the key before its restart")
	}
	h.v.EngineSpawned("cb")
	if engineKey(h.v) != "hush-key" || h.v.APIKeyPending("cb") {
		t.Error("the next engine does not run on the key")
	}
	h.reopen()
	h.v.EngineSpawned("cb")
	if saved, why := h.v.APIKey("cb"); !saved || why != "" || engineKey(h.v) != "hush-key" {
		t.Errorf("after a restart: saved %v, unusable %q", saved, why)
	}
	if err := h.v.SaveAPIKey(t.Context(), "cb", ""); err != nil {
		t.Fatal(err)
	}
	if !h.v.APIKeyPending("cb") {
		t.Error("an engine that runs on a removed key goes on with it")
	}
	h.v.EngineSpawned("cb")
	if saved, _ := h.v.APIKey("cb"); saved || engineKey(h.v) != "" || emailOf(h.v.Status("cb")) != "alice@example.com" {
		t.Errorf("after the removal: saved %v, account %q; want the account from before", saved, emailOf(h.v.Status("cb")))
	}
}

// With a key the engine asks nobody, so a run never waits for a sign-in.
func TestAPIKey_AnEngineOnAKeyIsAnswerable(t *testing.T) {
	h := newHarness(t, newFake(nil, "cb", "_test/auth/token"))
	if err := h.v.SaveAPIKey(t.Context(), "cb", "k"); err != nil {
		t.Fatal(err)
	}
	if got := h.v.Answerability("cb"); got != NeedsSignIn {
		t.Errorf("before the restart = %v, want needs sign-in", got)
	}
	h.v.EngineSpawned("cb")
	if got := h.v.Answerability("cb"); got != Answerable {
		t.Errorf("on the key = %v, want answerable", got)
	}
}

func TestAPIKey_OneThatDoesNotOpenIsSaidAndKept(t *testing.T) {
	h := newHarness(t, newFake(nil, "cb", "_test/auth/token"))
	if err := h.v.SaveAPIKey(t.Context(), "cb", "k"); err != nil {
		t.Fatal(err)
	}
	h.close()
	keys := h.keys
	h.keys = brokenKeys{}
	h.open()
	h.v.EngineSpawned("cb")
	if saved, why := h.v.APIKey("cb"); !saved || !strings.HasPrefix(why, textKeyNoKey) || engineKey(h.v) != "" {
		t.Errorf("without the key file: saved %v, %q", saved, why)
	}
	if err := h.v.SaveAPIKey(t.Context(), "cb", "k2"); err == nil || !strings.Contains(err.Error(), textKeyNoKeySave) {
		t.Errorf("SaveAPIKey without the key file = %v, want its sentence", err)
	}
	h.keys, h.v.keys = keys, keys
	if err := h.v.Reload(t.Context()); err != nil {
		t.Fatal(err)
	}
	if saved, why := h.v.APIKey("cb"); !saved || why != "" || !h.v.APIKeyPending("cb") {
		t.Errorf("after the key file is back: saved %v, %q", saved, why)
	}

	h.sql(`update kiro_api_keys set api_key = 'x'`)
	h.reopen()
	if saved, why := h.v.APIKey("cb"); !saved || why != textKeyUnreadable {
		t.Errorf("one that never opens: saved %v, %q", saved, why)
	}
	h.sql(`update kiro_api_keys set api_key = null`) // as a restore leaves it
	h.reopen()
	if saved, why := h.v.APIKey("cb"); saved || why != "" {
		t.Errorf("after a restore: saved %v, %q; want none", saved, why)
	}
}

func TestAPIKey_WaitsForTheYes(t *testing.T) {
	h := newHarness(t, newFake(nil, "cb", "_test/auth/token"))
	if err := h.v.SaveAPIKey(t.Context(), "cb", "k"); err != nil {
		t.Fatal(err)
	}
	waits := true
	h.v.KeepAPIKeyBack(func() bool { return waits })
	h.v.EngineSpawned("cb")
	if engineKey(h.v) != "" || h.v.APIKeyPending("cb") {
		t.Error("the key signs in before the yes")
	}
	if saved, why := h.v.APIKey("cb"); !saved || why != textKeyWaits {
		t.Errorf("before the yes: saved %v, %q; want that it waits", saved, why)
	}
	waits = false
	if !h.v.APIKeyPending("cb") {
		t.Error("after the yes the engine goes on without the key")
	}
}

// A message that is owed again after a limit stays with the key it was sent with, so two keys never look the same.
func TestEngineKey_EachKeyHasANumberOfItsOwn(t *testing.T) {
	h := newHarness(t, newFake(nil, "cb", "_test/auth/token"))
	seen := map[uint64]bool{}
	for _, key := range []string{"a", "b", "a"} {
		if err := h.v.SaveAPIKey(t.Context(), "cb", key); err != nil {
			t.Fatal(err)
		}
		_, before := h.v.EngineKey("cb")
		h.v.EngineSpawned("cb")
		got, number := h.v.EngineKey("cb")
		if got != key || number == before || seen[number] {
			t.Errorf("the engine runs on %q, number %d after %d; want %q and a new number", got, number, before, key)
		}
		seen[number] = true
		h.v.EngineSpawned("cb")
		if _, again := h.v.EngineKey("cb"); again != number {
			t.Errorf("a restart on the same key moves its number from %d to %d", number, again)
		}
	}
}

func engineKey(v *Vault) string {
	key, _ := v.EngineKey("cb")
	return key
}
