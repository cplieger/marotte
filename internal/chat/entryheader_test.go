package chat

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport"
)

func newHeaderFixture(t *testing.T) (h EntryHeader, dir string) {
	t.Helper()
	dir = t.TempDir()
	return NewEntryHeader(testsupport.ChatDB(t, dir), "c-abcdef01"), dir
}

// The header holds every marotte.Chat field; no `messages` key is saved.
func TestEntryHeader_RoundTripsEveryField(t *testing.T) {
	h, dir := newHeaderFixture(t)
	want := &marotte.Chat{
		ID: "c-abcdef01", Name: "a chat", Model: "model-a", ACPSessionID: "sess-1",
		PriorACPSessionIDs: []string{"sess-0"}, Draft: "half a sentence",
		Attachments: []string{"/workspace/a.go"}, Effort: "high",
		CompactionWatermark: "compaction-abc", TurnCount: 7,
		LastTurnOutcome: marotte.TurnOutcomeFailed, PendingModel: "model-b",
		SupervisedMode: true,
	}
	if err := h.write(t.Context(), want); err != nil {
		t.Fatalf("write header: %v", err)
	}

	if raw := testsupport.ChatHead(t, dir, "c-abcdef01"); strings.Contains(raw, `"messages"`) {
		t.Fatalf("the record carries a transcript key:\n%s", raw)
	}

	got, err := h.Read(t.Context())
	if err != nil {
		t.Fatalf("read header: %v", err)
	}
	if got.Name != want.Name || got.Model != want.Model || got.ACPSessionID != want.ACPSessionID ||
		got.Draft != want.Draft || got.Effort != want.Effort || got.TurnCount != want.TurnCount ||
		got.LastTurnOutcome != want.LastTurnOutcome ||
		got.PendingModel != want.PendingModel || !got.SupervisedMode || got.CompactionWatermark != want.CompactionWatermark {
		t.Errorf("the header round-tripped as %+v, want %+v", got, want)
	}
	if len(got.Attachments) != 1 || got.Attachments[0] != "/workspace/a.go" {
		t.Errorf("attachments round-tripped as %v, want the one staged path", got.Attachments)
	}
	if len(got.PriorACPSessionIDs) != 1 || got.PriorACPSessionIDs[0] != "sess-0" {
		t.Errorf("the session chain round-tripped as %v, want the retired session", got.PriorACPSessionIDs)
	}
}

// A root with no header reads as absent, so a run root and an uncreated chat are treated alike.
func TestEntryHeader_AnAbsentHeaderReadsAsNotExist(t *testing.T) {
	h, _ := newHeaderFixture(t)
	if _, err := h.Read(t.Context()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("reading an absent header answered %v, want os.ErrNotExist", err)
	}
}

// Update is one write, so two fields cannot be left half moved by a crash.
func TestEntryHeader_UpdateAppliesEveryChangeInOneWrite(t *testing.T) {
	h, dir := newHeaderFixture(t)
	if err := h.write(t.Context(), &marotte.Chat{ID: "c-abcdef01"}); err != nil {
		t.Fatalf("write header: %v", err)
	}
	applied, err := h.Update(t.Context(), func(c *marotte.Chat) bool {
		c.ACPSessionID = "sess-1"
		c.PendingModel = "model-b"
		return true
	})
	if err != nil || !applied {
		t.Fatalf("update reported (%v, %v), want applied", applied, err)
	}
	got := mustReadHeader(t, h)
	if got.ACPSessionID != "sess-1" || got.PendingModel != "model-b" {
		t.Errorf("the header holds %+v, want both fields from one write", got)
	}
	refuseHeads(t, dir)
	if again, err := h.Update(t.Context(), func(*marotte.Chat) bool { return false }); err != nil || again {
		t.Fatalf("a declining update reported (%v, %v), want no write", again, err)
	}
}

// Update on an absent header writes the bare record, as a turn open for an unknown id needs.
func TestEntryHeader_UpdateCreatesAnAbsentHeader(t *testing.T) {
	h, _ := newHeaderFixture(t)
	applied, err := h.Update(t.Context(), func(c *marotte.Chat) bool {
		c.ID = "c-abcdef01"
		c.Name = "from the prompt"
		c.Model = "model-a"
		c.SupervisedMode = true
		return true
	})
	if err != nil || !applied {
		t.Fatalf("update reported (%v, %v), want applied", applied, err)
	}
	got := mustReadHeader(t, h)
	if got.ID != "c-abcdef01" || got.Name != "from the prompt" || got.Model != "model-a" || !got.SupervisedMode {
		t.Errorf("the created header is %+v, want the record the caller supplied", got)
	}
}

// A header write carries no `revision`, `needs_reconcile` or `degraded` key: turn_revert and the log's own records own
// those facts. What is saved is checked, not the struct, because a re-added field is saved under its json tag.
func TestEntryHeader_AHeaderWriteCarriesNoRetiredField(t *testing.T) {
	h, dir := newHeaderFixture(t)
	// Both writers, Write and Update.
	if err := h.write(t.Context(), &marotte.Chat{
		ID: "c-abcdef01", Name: "a chat", TurnCount: 7,
		LastTurnOutcome: marotte.TurnOutcomeFailed, SupervisedMode: true,
	}); err != nil {
		t.Fatalf("write header: %v", err)
	}
	if _, err := h.Update(t.Context(), func(c *marotte.Chat) bool {
		c.Name = "renamed"
		return true
	}); err != nil {
		t.Fatalf("update header: %v", err)
	}

	raw := testsupport.ChatHead(t, dir, "c-abcdef01")
	var keyed map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &keyed); err != nil {
		t.Fatalf("decode the record: %v", err)
	}
	for _, retired := range []string{"revision", "needs_reconcile", "degraded"} {
		if _, ok := keyed[retired]; ok {
			t.Errorf("the record carries the retired key %q:\n%s", retired, raw)
		}
	}
}

// The counter cache is saved only on disagreement.
func TestEntryHeader_CachesAndFlagsWriteOnlyOnAChange(t *testing.T) {
	h, dir := newHeaderFixture(t)
	stored := &marotte.Chat{
		ID: "c-abcdef01", TurnCount: 2,
		LastTurnOutcome: marotte.TurnOutcomeCompleted, LastTurnEndedAt: 500,
	}
	if err := h.write(t.Context(), stored); err != nil {
		t.Fatalf("write header: %v", err)
	}
	undo := refuseHeads(t, dir)

	if err := h.Counters(t.Context(), TurnCounters{N: 2, Last: marotte.TurnOutcomeCompleted, EndedAt: 500}); err != nil {
		t.Fatalf("counters: %v", err)
	}
	undo()
	got := mustReadHeader(t, h)
	if got.TurnCount != 2 || got.LastTurnOutcome != marotte.TurnOutcomeCompleted || got.LastTurnEndedAt != 500 {
		t.Fatalf("an agreeing write changed the header to %+v", got)
	}

	if err := h.Counters(t.Context(), TurnCounters{N: 2, Last: marotte.TurnOutcomeCompleted, EndedAt: 900}); err != nil {
		t.Fatalf("counters: %v", err)
	}
	if got = mustReadHeader(t, h); got.LastTurnEndedAt != 900 {
		t.Errorf("a moved turn end left last_turn_ended_at at %d, want 900", got.LastTurnEndedAt)
	}

	if err := h.Counters(t.Context(), TurnCounters{N: 3, Last: marotte.TurnOutcomeFailed, EndedAt: 1200}); err != nil {
		t.Fatalf("counters: %v", err)
	}
	got = mustReadHeader(t, h)
	if got.TurnCount != 3 || got.LastTurnOutcome != marotte.TurnOutcomeFailed || got.LastTurnEndedAt != 1200 {
		t.Errorf("the corrected header is (%d, %q, %d), want (3, failed, 1200): the three are one write",
			got.TurnCount, got.LastTurnOutcome, got.LastTurnEndedAt)
	}
}

func mustReadHeader(t *testing.T, h EntryHeader) *marotte.Chat {
	t.Helper()
	c, err := h.Read(t.Context())
	if err != nil {
		t.Fatalf("read header: %v", err)
	}
	return c
}
