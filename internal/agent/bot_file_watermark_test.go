package agent

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/cplieger/marotte/internal/botfile"
	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/chat/chattest"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rule"
	"github.com/cplieger/marotte/internal/testsupport"
)

// The compaction watermark is written through the log's own header writer, which has no copy step: it moves a
// member the Bot file leaves out, so the Bot's bot.json stays its record's file.
func TestRecordWatermark_LeavesABotsFileEqualToItsRecord(t *testing.T) {
	dir := t.TempDir()
	st, err := chattest.Open(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	const id marotte.ChatID = "b1"
	if _, err := st.Mutate(t.Context(), id, func(c *marotte.Chat, _ bool) bool {
		c.Name = "CI watcher"
		c.Bot = &marotte.Bot{Goal: "Keep CI green.", StartedAt: 1, Rules: []rule.Rule{{
			ID: "r7k2mq4xwz3a5b6c7d8e9f0g1h", Spec: rule.Spec{
				Name: "Check in", Enabled: true, Prompt: "Take the next step.",
				Triggers: []rule.Trigger{{
					ID: "t3n5p7r9s2u4w", Kind: rule.KindEvery,
					Every: &rule.EveryTrigger{Minutes: 120, Anchor: rule.AnchorIdle},
				}},
			},
		}}}
		return true
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	entries := []marotte.Entry{{Kind: marotte.EntryKindCompaction, ID: "cmp1"}}
	if err := recordWatermark(t.Context(), chat.NewEntryHeader(testsupport.ChatDB(t, dir), id), "", entries); err != nil {
		t.Fatalf("recordWatermark: %v", err)
	}

	rec, found, err := st.Lookup(t.Context(), id)
	if err != nil || !found {
		t.Fatalf("Lookup = %v, %v", found, err)
	}
	if rec.CompactionWatermark != "cmp1" {
		t.Fatalf("CompactionWatermark = %q, want the merged log's compaction", rec.CompactionWatermark)
	}
	got, err := os.ReadFile(filepath.Join(st.Dir(), string(id), "bot.json"))
	if err != nil {
		t.Fatalf("bot.json: %v", err)
	}
	f := botfile.FromRecord(rec)
	if want := botfile.Encode(&f); !bytes.Equal(got, want) {
		t.Fatalf("bot.json =\n%s\nwant the record's Bot file\n%s", got, want)
	}
}
