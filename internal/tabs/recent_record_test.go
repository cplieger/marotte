package tabs

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/wirenum"
)

// A Recently closed row written before RecentClose.Record existed takes its chat's record; a row whose chat is
// absent or unreadable is dropped; the filled list is written back once, and a second fill writes nothing.
func TestFillRecentRecords_GivesLegacyRowsTheirChatsRecord(t *testing.T) {
	dir := t.TempDir()
	closedAt := time.Now().UnixMilli()
	writeDoc(t, dir, file{
		Recent: []marotte.RecentClose{
			{Ref: "c-legacy", Name: "Legacy", ClosedAt: wirenum.Int64(closedAt)},
			{Ref: "c-gone", Name: "Gone", ClosedAt: wirenum.Int64(closedAt - 1)},
			{Ref: "c-faulty", Name: "Faulty", ClosedAt: wirenum.Int64(closedAt - 2)},
			{Ref: "c-filled", Name: "Filled", ClosedAt: wirenum.Int64(closedAt - 3), Record: "r-filled"},
		},
		Version: 7,
	})
	s, err := NewStore(dir, testWindow)
	if err != nil {
		t.Fatalf("Setup: NewStore: %v", err)
	}
	var looked []string
	lookup := func(_ context.Context, ref string) (marotte.RecordID, bool, error) {
		looked = append(looked, ref)
		switch ref {
		case "c-legacy":
			return "r-legacy", true, nil
		case "c-faulty":
			return "", false, errors.New("injected read fault")
		}
		return "", false, nil
	}

	if err := s.FillRecentRecords(t.Context(), lookup); err != nil {
		t.Fatalf("FillRecentRecords: %v", err)
	}

	want := []marotte.RecentClose{
		{Ref: "c-legacy", Name: "Legacy", ClosedAt: wirenum.Int64(closedAt), Record: "r-legacy"},
		{Ref: "c-filled", Name: "Filled", ClosedAt: wirenum.Int64(closedAt - 3), Record: "r-filled"},
	}
	if got := s.Recent(); !equalRecent(got, want) {
		t.Errorf("Recent() = %+v, want %+v", got, want)
	}
	doc := onDisk(t, dir)
	if !equalRecent(doc.Recent, want) {
		t.Errorf("tabs.json recent = %+v, want %+v written back", doc.Recent, want)
	}
	if len(looked) != 3 {
		t.Errorf("looked up %v, want only the three rows with no record", looked)
	}

	before := onDisk(t, dir).Version
	if err := s.FillRecentRecords(t.Context(), lookup); err != nil {
		t.Fatalf("a second FillRecentRecords: %v", err)
	}
	if after := onDisk(t, dir).Version; after != before {
		t.Errorf("a fill with no legacy row wrote version %d over %d", after, before)
	}
}

func equalRecent(a, b []marotte.RecentClose) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
