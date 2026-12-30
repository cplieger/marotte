package chat

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode"

	"github.com/cplieger/marotte/internal/marotte"
	"pgregory.net/rapid"
)

// The index and a plain read of every line find the same, in either hook view. Logs cover every span kind, from an
// alphabet whose runes change case, accent and byte length under folding, with whitespace and quotes so queries hold
// several words and phrases. A message is split mid-word over two entries, with another lane's text or a hook the hidden
// view drops between them; queries are mostly case-flipped slices of the item texts the scan matches, one or two of them.
func TestSearchAll_TheIndexFindsWhatAPlainReadFinds(t *testing.T) {
	alphabet := []rune("abcdeKkİiΣσßẞéÉ✓𐐀𐐨 x\n\"\x00")
	text := func(rt *rapid.T, label string, max int) string {
		return string(rapid.SliceOfN(rapid.SampledFrom(alphabet), 3, max).Draw(rt, label))
	}
	rapid.Check(t, func(rt *rapid.T) {
		shown := true
		s, err := openStore(t, t.TempDir(), func(s *Store) { s.hookStatusShown = func() bool { return shown } })
		if err != nil {
			rt.Fatal(err)
		}
		var spans []string
		chats := []marotte.ChatID{"c-one", "c-two"}
		for _, id := range chats {
			n := rapid.IntRange(1, 4).Draw(rt, "turns")
			turns := make([]*turnFixture, 0, n)
			for i := range n {
				tf := drawTurn(rt, i, text)
				if i < n-1 || rapid.Bool().Draw(rt, "closed") {
					tf.close(marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeFailed, FailureReason: text(rt, "failure", 20)})
				}
				turns = append(turns, tf)
			}
			entries, drawn := chatOf(turns...)
			c := &marotte.Chat{ID: string(id), Name: text(rt, "name", 20), UpdatedAt: int64(n)}
			seedChatDir(t, s, c, entries)
			spans = append(spans, c.Name)
			for _, view := range [][]marotte.Entry{entries, withoutQuietHooks(entries)} {
				for _, it := range searchItems(view, indexSearchTurns(view, drawn)) {
					for _, seg := range it.segs {
						spans = append(spans, seg.text)
					}
				}
			}
		}
		indexAll(t, s)
		// Late lines, each before another round of the index: a turn is taken in again and gets another range of numbers.
		for range rapid.IntRange(0, 3).Draw(rt, "late") {
			reason := text(rt, "late_text", 20)
			if _, err := s.AppendBetweenTurns(t.Context(), rapid.SampledFrom(chats).Draw(rt, "late_chat"), entryOf("", "", "",
				marotte.EntryKindCompactionFailed, marotte.EntryCompactionFailed{Reason: reason})); err != nil {
				rt.Fatal(err)
			}
			spans = append(spans, reason)
			indexAll(t, s)
		}
		if rapid.Bool().Draw(rt, "rewind") {
			id := rapid.SampledFrom(chats).Draw(rt, "rewound_chat")
			rows, err := s.railRows(t.Context(), id)
			if err != nil {
				rt.Fatal(err)
			}
			if len(rows) > 0 {
				if _, _, err := s.Revert(t.Context(), id, rapid.SampledFrom(rows).Draw(rt, "rewound").ID, ""); err != nil {
					rt.Fatal(err)
				}
			}
			if rapid.Bool().Draw(rt, "indexed_after") {
				indexAll(t, s)
			}
		}

		for range 4 {
			var query string
			for range rapid.IntRange(1, 2).Draw(rt, "parts") {
				query += " " + flipCase(rt, sliceRunes(rt, rapid.SampledFrom(spans).Draw(rt, "span"), 6))
			}
			shown = rapid.Bool().Draw(rt, "hooks_shown")
			assertAsPlain(rt, s, query)
		}
	})
}

func drawTurn(rt *rapid.T, i int, text func(*rapid.T, string, int) string) *turnFixture {
	id := fmt.Sprintf("t-%d", i)
	switch rapid.IntRange(0, 4).Draw(rt, id+"_shape") {
	case 4: // draws nothing of its own, so the rail has no row for it
		return (&turnFixture{id: id}).
			add("", id, marotte.EntryKindTurnOpen, marotte.EntryTurnOpen{Source: marotte.TurnOpenNameWireTurnStart, N: uint64(i + 1)}).
			add("", id+"-wake", marotte.EntryKindTurnWake, marotte.EntryTurnWake{Reason: marotte.WakeReasonRunFinished, Run: "wf_1", RunStatus: marotte.RunStatusCompleted})
	case 0:
		return openTurn(id, uint64(i+1), &marotte.EntryPrompt{
			ID: "m-" + id, Text: text(rt, id+"_prompt", 40),
			Attachments: []marotte.Attachment{{Path: "x", Name: text(rt, id+"_attachment", 12)}},
		}).
			add("", id+"-steer", marotte.EntryKindSteer, marotte.EntrySteer{
				Text:   text(rt, id+"_steer", 20),
				Origin: marotte.SteerOriginUser, State: marotte.SteerStateRead,
			})
	case 1:
		return splitMessage(rt, openTurn(id, uint64(i+1), nil), id, text).
			add("", id+"-plan", marotte.EntryKindPlan, marotte.EntryPlan{Entries: []marotte.PlanEntry{{Content: text(rt, id+"_plan", 20)}}})
	case 2:
		return openTurn(id, uint64(i+1), nil).
			thinking(id+"-th1", text(rt, id+"_thinking", 40)).
			laneText("sub-1", id+"-a1", text(rt, id+"_text", 40))
	default:
		input, err := json.Marshal(map[string]string{"command": text(rt, id+"_input", 20)})
		if err != nil {
			rt.Fatalf("marshal input: %v", err)
		}
		return openTurn(id, uint64(i+1), nil).
			tool(marotte.EntryToolCall{ID: id + "-tc1", Title: text(rt, id+"_title", 20), Input: input},
				&marotte.EntryToolResult{
					Status: marotte.ToolCompleted, Output: text(rt, id+"_output", 40),
					Diffs: []marotte.ToolDiff{{Path: "p", NewText: text(rt, id+"_diff", 40)}},
				})
	}
}

// splitMessage writes one message as two entries of one say, cut at a drawn rune, with nothing, another lane's
// text or a quiet hook (one the hidden view drops) between the halves.
func splitMessage(rt *rapid.T, tf *turnFixture, id string, text func(*rapid.T, string, int) string) *turnFixture {
	content := []rune(text(rt, id+"_content", 40))
	cut := rapid.IntRange(0, len(content)).Draw(rt, id+"_cut")
	tf.text(id+"-a1#0", string(content[:cut]))
	switch rapid.IntRange(0, 2).Draw(rt, id+"_between") {
	case 1:
		tf.laneText("sub-1", id+"-d1", text(rt, id+"_lane", 20))
	case 2:
		tf.add("", id+"-h1", marotte.EntryKindToolCall, marotte.EntryToolCall{
			ID: id + "-h1", Title: "Hook fired: guard", Kind: marotte.ToolKindHook, Status: marotte.ToolCompleted,
			HookTrigger: "SessionStart",
		})
	}
	return tf.text(id+"-a1#1", string(content[cut:]))
}

func sliceRunes(rt *rapid.T, s string, max int) string {
	runes := []rune(s)
	if len(runes) == 0 {
		return ""
	}
	start := rapid.IntRange(0, len(runes)-1).Draw(rt, "start")
	longest := min(max, len(runes)-start)
	end := start + rapid.IntRange(min(3, longest), longest).Draw(rt, "length")
	return string(runes[start:end])
}

func flipCase(rt *rapid.T, s string) string {
	var b strings.Builder
	for i, r := range s {
		if rapid.Bool().Draw(rt, fmt.Sprintf("flip_%d", i)) {
			r = unicode.ToUpper(r)
		}
		b.WriteRune(r)
	}
	return b.String()
}
