package agent

import (
	"encoding/json"
	"maps"
	"slices"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/store"
)

// plantRunLog saves lines as workflow id's log in db, as an earlier process left them.
func plantRunLog(t testing.TB, db *store.DB, id string, lines ...[]byte) {
	t.Helper()
	saved := make([]store.Line, len(lines))
	for i, line := range lines {
		var e marotte.Entry
		if err := json.Unmarshal(line, &e); err != nil {
			t.Fatalf("Setup: line %d of %s's log: %v", i, id, err)
		}
		saved[i] = store.Line{Turn: e.Turn, Seq: e.Seq, Kind: string(e.Kind), Entry: e.ID, JSON: line}
	}
	if err := db.Log(store.LogKey{Kind: store.RunLog, Owner: id}).Replace(t.Context(), nil, saved); err != nil {
		t.Fatalf("Setup: save the log of %s: %v", id, err)
	}
}

// plantOldRunLog plants a log of one line, last written at ts.
func plantOldRunLog(t testing.TB, db *store.DB, id string, ts int64) {
	t.Helper()
	plantRunLog(t, db, id, mustJSON(t, marotte.Entry{ID: "e1", Turn: "t1", Seq: 1, Kind: marotte.EntryKindTurnOpen, Ts: ts}))
}

// runLogIDs are the workflows db holds a log of, sorted.
func runLogIDs(t testing.TB, db *store.DB) []string {
	t.Helper()
	logs, err := db.RunIDs(t.Context())
	if err != nil {
		t.Fatalf("list the run logs: %v", err)
	}
	return slices.Sorted(maps.Keys(logs))
}
