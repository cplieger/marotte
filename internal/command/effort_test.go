package command

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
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

// An empty configDir means the seed is not this case's subject: the per-model memory is skipped,
// and nothing touches a settings file.
func setEffort(t *testing.T, host hostDouble, configDir string, chatID marotte.ChatID, level string) error {
	t.Helper()
	_, err := cmdSetEffort(t.Context(), host, host, host, Workspace{ConfigDir: configDir}, host, keylock.New(cmp.Compare[marotte.ChatID]),
		effortReq(t, chatID, level))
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

// recordingBus counts the events a command published, so a test can tell a seed
// write that landed from one that was refused.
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

func effortSeeds(t *testing.T, dir string) map[string]string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, settings.Filename))
	if err != nil {
		t.Fatalf("read config.json: %v", err)
	}
	var doc struct {
		ByModel map[string]string `json:"last_effort_by_model"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("parse config.json (%s): %v", data, err)
	}
	return doc.ByModel
}

// TestCmdSetEffort_ARefusedSwitchWritesNoSeed is the hazard the seed's move
// server-side closes: the client wrote it before dispatching, so a level the
// session REFUSED was still recorded as the user's preference for that model —
// they were told it did not apply and the app had already remembered it.
func TestCmdSetEffort_ARefusedSwitchWritesNoSeed(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, `{"last_effort_by_model":{"model-a-5":"low"}}`)
	store := testsupport.NewInMemoryChatStore()
	seedChatOnModel(t, store, "c1", "model-a-5")
	b := &recordingBridge{callErr: errors.New("no such config option"), sessionID: "s"}
	host := newBridgeHost(store, b)
	bus := &recordingBus{}

	_, err := cmdSetEffort(t.Context(), host, host, bus, Workspace{ConfigDir: dir}, host, keylock.New(cmp.Compare[marotte.ChatID]),
		effortReq(t, "c1", "max"))

	if statusOf(err) != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", statusOf(err))
	}
	if got := effortSeeds(t, dir)["model-a-5"]; got != "low" {
		t.Errorf("seed for model-a-5 = %q, want %q; a refused level was remembered as a preference", got, "low")
	}
	if n := bus.countOf(marotte.EventSettingsUpdated); n != 0 {
		t.Errorf("settings_updated broadcasts = %d, want 0 after a refusal", n)
	}
}

// TestCmdSetEffort_SeedsOnlyThePickedModel pins the per-model scope of the write:
// one slot for the whole app would make a pick on any chat retract every other
// model's remembered level.
func TestCmdSetEffort_SeedsOnlyThePickedModel(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, `{"theme":"dark","last_effort_by_model":{"model-a-5":"low","model-e-mini":"high"}}`)
	store := testsupport.NewInMemoryChatStore()
	seedChatOnModel(t, store, "c1", "model-a-5")
	host := newBridgeHost(store, &recordingBridge{result: map[string]any{}, sessionID: "s"})
	bus := &recordingBus{}

	_, err := cmdSetEffort(t.Context(), host, host, bus, Workspace{ConfigDir: dir}, host, keylock.New(cmp.Compare[marotte.ChatID]),
		effortReq(t, "c1", "max"))

	if statusOf(err) != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", statusOf(err), errText(err))
	}
	got := effortSeeds(t, dir)
	want := map[string]string{"model-a-5": "max", "model-e-mini": "high"}
	if !maps.Equal(got, want) {
		t.Errorf("last_effort_by_model = %v, want %v", got, want)
	}
	if theme := storedKey(t, dir, settings.KeyTheme); theme != `"dark"` {
		t.Errorf("theme = %s, want \"dark\"; the seed write replaced the document", theme)
	}
	if n := bus.countOf(marotte.EventSettingsUpdated); n != 1 {
		t.Errorf("settings_updated broadcasts = %d, want 1 so the other devices converge", n)
	}
}

// A seed is read back only while the model offers it, so a tier the listed model lacks
// would be a remembered value no surface can show.
func TestCmdSetEffort_ATierTheListedModelLacksRecordsNoSeed(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, `{"last_effort_by_model":{"model-b":"high"}}`)
	store := testsupport.NewInMemoryChatStore()
	seedChatOnModel(t, store, "c1", "model-b")
	deps := newBenchDeps()
	deps.tiers = map[string][]string{"model-b": {"low", "medium", "high"}}
	host := &noBridgeDeps{storeDeps: &storeDeps{benchDeps: deps, store: store}}
	bus := &recordingBus{}

	_, err := cmdSetEffort(t.Context(), host, host, bus, Workspace{ConfigDir: dir}, host, keylock.New(cmp.Compare[marotte.ChatID]),
		effortReq(t, "c1", "max"))

	if statusOf(err) != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", statusOf(err), errText(err))
	}
	if got, want := effortSeeds(t, dir), map[string]string{"model-b": "high"}; !maps.Equal(got, want) {
		t.Errorf("last_effort_by_model = %v, want %v kept", got, want)
	}
	if n := bus.countOf(marotte.EventSettingsUpdated); n != 0 {
		t.Errorf("settings_updated broadcasts = %d, want 0", n)
	}
}

func storedKey(t *testing.T, dir, key string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, settings.Filename))
	if err != nil {
		t.Fatalf("read config.json: %v", err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("parse config.json: %v", err)
	}
	return string(doc[key])
}

// TestCmdSetEffort_AChatWithNoModelIsNotSeeded holds the one skip: an auto-created
// record has no model, and a seed under an empty key is one no reader resolves.
func TestCmdSetEffort_AChatWithNoModelIsNotSeeded(t *testing.T) {
	dir := t.TempDir()
	store := testsupport.NewInMemoryChatStore()
	host := &noBridgeDeps{storeDeps: &storeDeps{benchDeps: newBenchDeps(), store: store}}

	_, err := cmdSetEffort(t.Context(), host, host, host, Workspace{ConfigDir: dir}, host, keylock.New(cmp.Compare[marotte.ChatID]),
		effortReq(t, "c-brand-new", "high"))

	if statusOf(err) != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", statusOf(err), errText(err))
	}
	if _, err := os.Stat(filepath.Join(dir, settings.Filename)); !os.IsNotExist(err) {
		t.Errorf("config.json exists after a modelless pick (stat err %v), want no seed file at all", err)
	}
}

func TestCmdSetEffort_PersistsOnTheChatRecord(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	seedEmptyChat(t, store, "c1")
	b := &recordingBridge{result: map[string]any{}, sessionID: "sess-1"}
	host := newBridgeHost(store, b)

	err := setEffort(t, host, "", "c1", "high")

	if statusOf(err) != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", statusOf(err), errText(err))
	}
	c, ok, _ := store.Lookup(t.Context(), "c1")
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

	_ = setEffort(t, host, "", "c1", "low")
	_ = setEffort(t, host, "", "c2", "max")

	c1, _, _ := store.Lookup(t.Context(), "c1")
	c2, _, _ := store.Lookup(t.Context(), "c2")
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

	err := setEffort(t, host, "", "c1", "medium")

	if statusOf(err) != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", statusOf(err), errText(err))
	}
	c, _, _ := store.Lookup(t.Context(), "c1")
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

	err := setEffort(t, host, "", "c-brand-new", "xhigh")

	if statusOf(err) != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", statusOf(err), errText(err))
	}
	c, ok, _ := store.Lookup(t.Context(), "c-brand-new")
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

	err := setEffort(t, host, "", "c1", "max")

	if statusOf(err) != http.StatusBadGateway {
		t.Errorf("status = %d, want 502", statusOf(err))
	}
	c, _, _ := store.Lookup(t.Context(), "c1")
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

			err := setEffort(t, host, "", "c1", level)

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

	err := setEffort(t, host, "", "c1", "none")

	if statusOf(err) != http.StatusOK {
		t.Fatalf("status = %d, want 200 (err %v)", statusOf(err), err)
	}
	if b.callCount == 0 {
		t.Error("the level never reached the live session")
	}
	c, _, _ := store.Lookup(t.Context(), "c1")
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

	_, err := cmdSetEffort(t.Context(), host, host, host, Workspace{}, host, keylock.New(cmp.Compare[marotte.ChatID]), effortReq(t, "c1", "max"))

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

	_, err := cmdSetEffort(t.Context(), host, host, host, Workspace{}, host, keylock.New(cmp.Compare[marotte.ChatID]), effortReq(t, "c1", "max"))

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
		if _, err := cmdSetEffort(t.Context(), host, host, host, Workspace{}, host, keylock.New(cmp.Compare[marotte.ChatID]),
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
