package command

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/cplieger/go/keylock"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/settings"
	"github.com/cplieger/marotte/internal/testsupport"
)

func effortReq(t *testing.T, chatID marotte.ChatID, level string) *marotte.ClientCommand {
	t.Helper()
	payload, err := json.Marshal(map[string]string{"level": level})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return &marotte.ClientCommand{
		Type:    marotte.CmdSetEffort,
		ChatID:  chatID,
		Payload: payload,
	}
}

func setEffort(t *testing.T, host hostDouble, chatID marotte.ChatID, level string) error {
	t.Helper()
	_, err := cmdSetEffort(t.Context(), host, host, host, keylock.New(cmp.Compare[marotte.ChatID]), effortReq(t, chatID, level))
	return err
}

// effortHost is newBridgeHost's double kept at its concrete type, so a test can
// read back what the transcript recorder saw.
func effortHost(t *testing.T, store chatStore, bridge Bridge) *bridgeDeps {
	t.Helper()
	h, ok := newBridgeHost(store, bridge).(*bridgeDeps)
	if !ok {
		t.Fatalf("newBridgeHost returned %T, want *bridgeDeps", h)
	}
	return h
}

// recordingBus counts the events a command published.
type recordingBus struct {
	events []marotte.ServerEvent
}

func (b *recordingBus) Broadcast(_ context.Context, evt marotte.ServerEvent) {
	b.events = append(b.events, evt)
}

func (b *recordingBus) countOf(kind marotte.EventType) int {
	n := 0
	for _, e := range b.events {
		if e.Type == kind {
			n++
		}
	}
	return n
}

func seedChatOnModel(t *testing.T, store chatStore, id marotte.ChatID, model string) {
	t.Helper()
	if _, err := store.Mutate(t.Context(), id, func(c *marotte.Chat, _ bool) bool {
		c.Name = "a chat"
		c.Model = model
		return true
	}); err != nil {
		t.Fatalf("seed %s: %v", id, err)
	}
}

func writeConfig(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, settings.Filename), []byte(body), 0o600); err != nil {
		t.Fatalf("seed config.json: %v", err)
	}
}

// A level the session refused is never saved as the model's default: the reader was told it did not apply.
func TestCmdSetEffort_ARefusedSwitchRemembersNothing(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	seedChatOnModel(t, store, "c1", "model-a-5")
	host := effortHost(t, store, &recordingBridge{callErr: errors.New("no such config option"), sessionID: "s"})

	err := setEffort(t, host, "c1", "max")

	if statusOf(err) != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", statusOf(err))
	}
	if len(host.remembered) != 0 {
		t.Errorf("RememberEffort calls = %v, want none after a refusal", host.remembered)
	}
}

// An accepted pick is saved once, under the chat's own model.
func TestCmdSetEffort_RemembersThePickedModel(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	seedChatOnModel(t, store, "c1", "model-a-5")
	host := effortHost(t, store, &recordingBridge{result: map[string]any{}, sessionID: "s"})

	if err := setEffort(t, host, "c1", "max"); statusOf(err) != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", statusOf(err), errText(err))
	}
	if want := []effortRecord{{model: "model-a-5", level: "max"}}; !slices.Equal(host.remembered, want) {
		t.Errorf("RememberEffort calls = %v, want %v", host.remembered, want)
	}
}

// An auto-created record has no model, and a default under an empty key is one no reader resolves.
func TestCmdSetEffort_AChatWithNoModelIsNotRemembered(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	deps := newBenchDeps()
	host := &noBridgeDeps{storeDeps: &storeDeps{benchDeps: deps, store: store}}

	if err := setEffort(t, host, "c-brand-new", "high"); statusOf(err) != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", statusOf(err), errText(err))
	}
	if len(deps.remembered) != 0 {
		t.Errorf("RememberEffort calls = %v, want none for a modelless chat", deps.remembered)
	}
}

func TestCmdSetEffort_PersistsOnTheChatRecord(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	seedEmptyChat(t, store, "c1")
	b := &recordingBridge{result: map[string]any{}, sessionID: "sess-1"}
	host := newBridgeHost(store, b)

	err := setEffort(t, host, "c1", "high")

	if statusOf(err) != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", statusOf(err), errText(err))
	}
	c, ok := store.Get(t.Context(), "c1")
	if !ok {
		t.Fatal("chat vanished")
	}
	if c.Effort != "high" {
		t.Errorf("Effort = %q, want %q; the level has to survive a restart to reach SessionOpts.Effort", c.Effort, "high")
	}
	if b.gotMethod != marotte.MethodSetConfigOption {
		t.Errorf("method = %q, want %q", b.gotMethod, marotte.MethodSetConfigOption)
	}
	if b.gotParams["configId"] != marotte.ConfigOptionEffort {
		t.Errorf("configId = %v, want %q", b.gotParams["configId"], marotte.ConfigOptionEffort)
	}
	if b.gotParams["value"] != "high" {
		t.Errorf("value = %v, want high", b.gotParams["value"])
	}
}

// Two chats may hold different levels, which one global setting could not express.
func TestCmdSetEffort_TwoChatsHoldDifferentLevels(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	seedEmptyChat(t, store, "c1")
	seedEmptyChat(t, store, "c2")
	host := newBridgeHost(store, &recordingBridge{result: map[string]any{}, sessionID: "s"})

	_ = setEffort(t, host, "c1", "low")
	_ = setEffort(t, host, "c2", "max")

	c1, _ := store.Get(t.Context(), "c1")
	c2, _ := store.Get(t.Context(), "c2")
	if c1.Effort != "low" || c2.Effort != "max" {
		t.Errorf("efforts = %q / %q, want low / max", c1.Effort, c2.Effort)
	}
}

// noBridgeDeps reports no live bridge, the state of every chat before its first
// prompt.
type noBridgeDeps struct{ *storeDeps }

func (*noBridgeDeps) Bridge(marotte.ChatID) Bridge { return nil }

// A bridgeless chat is not a conflict: the persisted level is enough, because
// the session door applies it at session/new.
func TestCmdSetEffort_NoBridgeIsNotAConflict(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	seedEmptyChat(t, store, "c1")
	host := &noBridgeDeps{storeDeps: &storeDeps{benchDeps: newBenchDeps(), store: store}}

	err := setEffort(t, host, "c1", "medium")

	if statusOf(err) != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", statusOf(err), errText(err))
	}
	c, _ := store.Get(t.Context(), "c1")
	if c.Effort != "medium" {
		t.Errorf("Effort = %q, want medium", c.Effort)
	}
}

// Mirrors cmdSetMode: a fresh chat is client-side only until its first prompt, so
// without auto-create every pick before the first message 404'd and the control
// rolled back.
func TestCmdSetEffort_AutoCreatesTheRecordLikeSetMode(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	host := &noBridgeDeps{storeDeps: &storeDeps{benchDeps: newBenchDeps(), store: store}}

	err := setEffort(t, host, "c-brand-new", "xhigh")

	if statusOf(err) != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", statusOf(err), errText(err))
	}
	c, ok := store.Get(t.Context(), "c-brand-new")
	if !ok {
		t.Fatal("no chat record created; the pick would 404 and the control would roll back")
	}
	if c.Effort != "xhigh" {
		t.Errorf("Effort = %q, want xhigh", c.Effort)
	}
	if c.Name != marotte.DefaultChatName {
		t.Errorf("Name = %q, want the default so the row is not blank", c.Name)
	}
}

// Switch live FIRST, persist second: a level the running session refused must not
// be stored, or the chat would advertise an effort that never applied and would
// re-apply it at the next session/new.
func TestCmdSetEffort_ARefusedLiveSwitchIsNotPersisted(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	seedEmptyChat(t, store, "c1")
	b := &recordingBridge{callErr: errors.New("no such config option"), sessionID: "sess-1"}
	host := newBridgeHost(store, b)

	err := setEffort(t, host, "c1", "max")

	if statusOf(err) != http.StatusBadGateway {
		t.Errorf("status = %d, want 502", statusOf(err))
	}
	c, _ := store.Get(t.Context(), "c1")
	if c.Effort != "" {
		t.Errorf("Effort = %q, want it unset after a refused switch", c.Effort)
	}
}

func TestCmdSetEffort_RejectsAMalformedLevel(t *testing.T) {
	for _, level := range []string{"", "LOW", "x high", "9high"} {
		t.Run(level, func(t *testing.T) {
			store := testsupport.NewInMemoryChatStore()
			seedEmptyChat(t, store, "c1")
			b := &recordingBridge{result: map[string]any{}, sessionID: "s"}
			host := newBridgeHost(store, b)

			err := setEffort(t, host, "c1", level)

			if statusOf(err) != http.StatusBadRequest {
				t.Errorf("status = %d, want 400", statusOf(err))
			}
			if b.callCount != 0 {
				t.Error("a malformed level reached the bridge")
			}
		})
	}
}

func TestCmdSetEffort_AcceptsATierOutsideTheConstants(t *testing.T) {
	// The tier catalog is upstream-owned: an unknown but well-formed tier (one model's "none")
	// flows, and KAS stays the authority.
	store := testsupport.NewInMemoryChatStore()
	seedEmptyChat(t, store, "c1")
	b := &recordingBridge{result: map[string]any{}, sessionID: "s"}
	host := newBridgeHost(store, b)

	err := setEffort(t, host, "c1", "none")

	if statusOf(err) != http.StatusOK {
		t.Fatalf("status = %d, want 200 (err %v)", statusOf(err), err)
	}
	if b.callCount == 0 {
		t.Error("the level never reached the live session")
	}
	c, _ := store.Get(t.Context(), "c1")
	if c.Effort != "none" {
		t.Errorf("Effort = %q, want %q persisted on the chat", c.Effort, "none")
	}
}

// An accepted tier leaves ONE transcript row, carrying the chat's own model: the
// renderer reads From == To off it to tell an effort-only change from a switch, so
// the model is what makes the row addressable at all.
func TestCmdSetEffort_AnAcceptedTierRecordsOneRow(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	seedChatOnModel(t, store, "c1", "model-a-5")
	host := effortHost(t, store, &recordingBridge{result: map[string]any{}, sessionID: "s"})

	_, err := cmdSetEffort(t.Context(), host, host, host, keylock.New(cmp.Compare[marotte.ChatID]), effortReq(t, "c1", "max"))

	if statusOf(err) != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", statusOf(err), errText(err))
	}
	want := []effortRecord{{chatID: "c1", model: "model-a-5", level: marotte.EffortMax}}
	if !slices.Equal(host.effortRecords, want) {
		t.Errorf("recorder calls = %v, want %v", host.effortRecords, want)
	}
}

// A refused live switch is not a change, so it leaves no row — the same rule that
// keeps it off the chat record and out of the per-model seed.
func TestCmdSetEffort_ARefusedSwitchRecordsNoRow(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	seedChatOnModel(t, store, "c1", "model-a-5")
	host := effortHost(t, store, &recordingBridge{callErr: errors.New("no such config option"), sessionID: "s"})

	_, err := cmdSetEffort(t.Context(), host, host, host, keylock.New(cmp.Compare[marotte.ChatID]), effortReq(t, "c1", "max"))

	if statusOf(err) != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", statusOf(err))
	}
	if n := len(host.effortRecords); n != 0 {
		t.Errorf("recorder calls = %d, want 0; a tier the session never took is not a change", n)
	}
}

// One user action, one row. The Mutate closure reports no change for a repeat of
// the tier the chat already holds, and the row follows that answer rather than the
// click — a control that dispatches on every render would otherwise fill the
// transcript with rows nothing happened for.
func TestCmdSetEffort_ARepeatOfTheHeldTierRecordsNoSecondRow(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	seedChatOnModel(t, store, "c1", "model-a-5")
	host := effortHost(t, store, &recordingBridge{result: map[string]any{}, sessionID: "s"})

	for range 2 {
		if _, err := cmdSetEffort(t.Context(), host, host, host, keylock.New(cmp.Compare[marotte.ChatID]),
			effortReq(t, "c1", "high")); statusOf(err) != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body %s)", statusOf(err), errText(err))
		}
	}

	if n := len(host.effortRecords); n != 1 {
		t.Errorf("recorder calls = %d over two identical picks, want 1", n)
	}
}

// marotte.Chat.Effort is what the session door reads for SessionOpts.Effort, so the header
// has to carry it too: the effort control renders the ACTIVE chat's level, and an
// empty chat never fetches its full record.
func TestChatHeader_CarriesEffort(t *testing.T) {
	c := &marotte.Chat{ID: "c1", Effort: "high"}
	if got := c.Header().Effort; got != "high" {
		t.Errorf("Header().Effort = %q, want high", got)
	}
}
