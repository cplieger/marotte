package tabs

import (
	"strings"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/wirenum"
)

const tabsMarker = "review-marker"

func TestNewStore_AnInvalidRecentEntryIsLoggedByPosition(t *testing.T) {
	now := time.Now().UnixMilli()
	logs := captureLogs(t)
	dir := t.TempDir()
	writeDoc(t, dir, file{Recent: []marotte.RecentClose{
		{Ref: "c-ok", ClosedAt: wirenum.Int64(now)},
		{Ref: "../" + tabsMarker, ClosedAt: wirenum.Int64(now)},
		{Ref: "c-late", ClosedAt: -7654321},
	}})
	if _, err := NewStore(dir, testWindow); err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	out := logs.String()
	if strings.Contains(out, tabsMarker) || strings.Contains(out, "7654321") || strings.Contains(out, "c-late") ||
		!strings.Contains(out, "entry=2") || !strings.Contains(out, "entry=3") {
		t.Errorf("drop lines must name entries 2 and 3 and no ref or time; logs:\n%s", out)
	}
}

func TestNewStore_AnInvalidOwedEntryIsLoggedByPosition(t *testing.T) {
	logs := captureLogs(t)
	dir := t.TempDir()
	writeDoc(t, dir, file{Owed: []OwedRelease{{ID: "o1", Kind: marotte.TabKindChat, Ref: tabsMarker + "/x"}}})
	if _, err := NewStore(dir, testWindow); err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	out := logs.String()
	if strings.Contains(out, tabsMarker) || !strings.Contains(out, "entry=1") {
		t.Errorf("drop line must name entry 1 and no ref; logs:\n%s", out)
	}
}

func TestNewStore_AMalformedFileIsReportedByOffset(t *testing.T) {
	dir := t.TempDir()
	writeRaw(t, dir, []byte(`{"tabs":[{"id":`+tabsMarker+`}]}`), fileMode)
	_, err := NewStore(dir, testWindow)
	if err == nil || strings.Contains(err.Error(), tabsMarker) || !strings.Contains(err.Error(), "at byte 16") {
		t.Errorf("NewStore() error = %v, want the byte offset and no quoted text", err)
	}
}
