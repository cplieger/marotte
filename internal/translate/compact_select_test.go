package translate

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

// selectItem is one _kiro/compaction/select item as KAS builds it (buildSelectItems).
type selectItem struct {
	ID           string `json:"id"`
	Kind         string `json:"kind"`
	Tool         string `json:"tool,omitempty"`
	Input        string `json:"input,omitempty"`
	Head         string `json:"head"`
	Tokens       int    `json:"tokens"`
	ResultTokens int    `json:"resultTokens,omitempty"`
}

type selectBudget struct {
	CurrentTokens    int `json:"currentTokens"`
	CeilingTokens    int `json:"ceilingTokens"`
	SummaryMaxTokens int `json:"summaryMaxTokens"`
}

func selectParams(t *testing.T, budget selectBudget, items []selectItem, pinned ...string) json.RawMessage {
	t.Helper()
	if pinned == nil {
		pinned = []string{}
	}
	return mustJSON(t, map[string]any{
		"sessionId": "sess_1", "compactionId": "cmp_1", "trigger": "auto",
		"budget": budget, "goal": []string{"fix the build"}, "items": items, "pinned": pinned,
	})
}

// bigTool is an answered tool item whose result costs tokens; its head is 300 ASCII characters, priced at 90 once
// truncated, so its saving is tokens − 90.
func bigTool(id string, tokens int) selectItem {
	return selectItem{
		ID: id, Kind: "tool", Tool: "read_file", Input: `{"path":"` + id + `.go"}`,
		Head: strings.Repeat("a", 1000), Tokens: tokens + 10, ResultTokens: tokens,
	}
}

func decisionIDs(t *testing.T, a CompactionSelectAnswer) []string {
	t.Helper()
	var ids []string
	for _, d := range a.Decisions {
		if d.Action != "truncate" {
			t.Errorf("decision %s is %q, want truncate", d.ID, d.Action)
		}
		ids = append(ids, d.ID)
	}
	return ids
}

func wantSelect(t *testing.T, p CompactionSelectPlan) {
	t.Helper()
	a := p.Answer
	if a.Mode != "select" || a.KasSummary == nil || *a.KasSummary || a.Note == "" {
		t.Fatalf("answer = %+v, want an in-place select (kasSummary false) with a note", a)
	}
}

func toolsNamed(ids ...string) []selectItem {
	out := make([]selectItem, len(ids))
	for i, id := range ids {
		out[i] = bigTool(id, 10_090)
	}
	return out
}

func TestPlanCompactionSelectTruncatesOldestUnpinnedUntilTarget(t *testing.T) {
	items := append([]selectItem{{ID: "m1", Kind: "message", Head: "hi", Tokens: 5}},
		toolsNamed("t1", "t2", "t3", "t4", "t5", "t6", "t7", "t8", "t9", "t10")...)
	plan := PlanCompactionSelect(selectParams(t, selectBudget{100_000, 70_000, 5_000}, items, "t2"))

	wantSelect(t, plan)
	// Each saves 10,000; 30,000 net of the note takes four, oldest first, skipping the pinned t2.
	if got, want := decisionIDs(t, plan.Answer), []string{"t1", "t3", "t4", "t5"}; !slices.Equal(got, want) {
		t.Errorf("truncated = %v, want %v", got, want)
	}
	if plan.Saving != 40_000 {
		t.Errorf("saving = %d, want 40000", plan.Saving)
	}
}

func TestPlanCompactionSelectNeverTouchesPinnedOrMessages(t *testing.T) {
	items := []selectItem{
		{ID: "m1", Kind: "message", Head: "hi", Tokens: 50_000},
		{ID: "s1", Kind: "summary", Head: "earlier", Tokens: 50_000},
		bigTool("p1", 60_000),
		bigTool("t1", 40_000),
	}
	items = append(items, toolsNamed("k1", "k2", "k3")...)
	plan := PlanCompactionSelect(selectParams(t, selectBudget{100_000, 70_000, 5_000}, items, "p1"))

	wantSelect(t, plan)
	if got := decisionIDs(t, plan.Answer); !slices.Equal(got, []string{"t1"}) {
		t.Errorf("truncated = %v, want only the unpinned tool t1", got)
	}
}

func TestPlanCompactionSelectKeepsNewestThreeToolResults(t *testing.T) {
	t.Run("the oldest suffices", func(t *testing.T) {
		items := []selectItem{bigTool("t1", 40_000), bigTool("t2", 40_000), bigTool("t3", 40_000), bigTool("t4", 40_000)}
		plan := PlanCompactionSelect(selectParams(t, selectBudget{120_000, 100_000, 10_000}, items))
		wantSelect(t, plan)
		if got := decisionIDs(t, plan.Answer); !slices.Equal(got, []string{"t1"}) {
			t.Errorf("truncated = %v, want [t1]", got)
		}
	})
	t.Run("three tools only", func(t *testing.T) {
		items := []selectItem{bigTool("t1", 90_000), bigTool("t2", 90_000), bigTool("t3", 90_000)}
		plan := PlanCompactionSelect(selectParams(t, selectBudget{300_000, 250_000, 10_000}, items))
		if plan.Answer.Mode != "decline" {
			t.Errorf("answer = %+v, want decline: the three newest tool results stay whole", plan.Answer)
		}
	})
	t.Run("pinned tools do not count toward the three", func(t *testing.T) {
		items := []selectItem{bigTool("t1", 40_000), bigTool("t2", 1_000), bigTool("t3", 1_000), bigTool("t4", 1_000), bigTool("p1", 1_000)}
		plan := PlanCompactionSelect(selectParams(t, selectBudget{100_000, 80_000, 5_000}, items, "p1"))
		wantSelect(t, plan)
		if got := decisionIDs(t, plan.Answer); !slices.Equal(got, []string{"t1"}) {
			t.Errorf("truncated = %v, want [t1]", got)
		}
	})
}

func TestPlanCompactionSelectSkipsTrimmedAndSmallResults(t *testing.T) {
	trimmed := bigTool("trimmed", 40_000)
	trimmed.Head = strings.Repeat("a", 300) + "\n[Rest of the tool result removed during compaction.]"
	dropped := bigTool("dropped", 40_000)
	dropped.Head = "[Tool result removed during compaction.]"
	small := bigTool("small", 289) // saves 199, under the 200-token floor
	items := []selectItem{trimmed, dropped, small, bigTool("t1", 40_000)}
	items = append(items, toolsNamed("k1", "k2", "k3")...)
	plan := PlanCompactionSelect(selectParams(t, selectBudget{100_000, 80_000, 5_000}, items))

	wantSelect(t, plan)
	if got := decisionIDs(t, plan.Answer); !slices.Equal(got, []string{"t1"}) {
		t.Errorf("truncated = %v, want [t1]", got)
	}
}

func TestPlanCompactionSelectTargetIsNetOfNote(t *testing.T) {
	// t1 alone saves exactly 30% gross, which the note's tokens bring under the target.
	t.Run("the walk takes one more", func(t *testing.T) {
		items := append([]selectItem{bigTool("t1", 30_090), bigTool("t2", 1_090)}, toolsNamed("k1", "k2", "k3")...)
		plan := PlanCompactionSelect(selectParams(t, selectBudget{100_000, 80_000, 5_000}, items))
		wantSelect(t, plan)
		if got := decisionIDs(t, plan.Answer); !slices.Equal(got, []string{"t1", "t2"}) {
			t.Errorf("truncated = %v, want [t1 t2]", got)
		}
	})
	t.Run("none remains", func(t *testing.T) {
		items := append([]selectItem{bigTool("t1", 30_090)}, toolsNamed("k1", "k2", "k3")...)
		plan := PlanCompactionSelect(selectParams(t, selectBudget{100_000, 80_000, 5_000}, items))
		if plan.Answer.Mode != "decline" {
			t.Errorf("answer = %+v, want decline", plan.Answer)
		}
	})
	t.Run("the ceiling holds", func(t *testing.T) {
		items := append([]selectItem{bigTool("t1", 40_090)}, toolsNamed("k1", "k2", "k3")...)
		plan := PlanCompactionSelect(selectParams(t, selectBudget{100_000, 50_000, 5_000}, items))
		if plan.Answer.Mode != "decline" {
			t.Errorf("answer = %+v, want decline: 60,000 after the trim is over the 50,000 ceiling", plan.Answer)
		}
	})
}

func TestPlanCompactionSelectPricesTruncateAsKAS(t *testing.T) {
	// Hand-computed from KAS's estimateGeneric over cut(head, 300) plus the 53-unit suffix:
	// ceil(units/4) + ceil(lines × 0.5) + 2 × fences.
	for _, tc := range []struct {
		name string
		head string
		want int
	}{
		{"ascii", strings.Repeat("a", 1000), 90},
		{"many lines", strings.Repeat("line\n", 60), 120},
		{"two-byte runes", strings.Repeat("é", 400), 90},
		{"astral runes count two units", strings.Repeat("😀", 200), 90},
		{"a cut inside a surrogate pair", "a" + strings.Repeat("😀", 200), 90},
		{"a fence", "```go\n" + strings.Repeat("a", 294), 93},
		{"short head", "ok", 15},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := truncatedResultTokens(tc.head); got != tc.want {
				t.Errorf("truncatedResultTokens = %d, want %d", got, tc.want)
			}
		})
	}
	t.Run("the plan's saving uses the price", func(t *testing.T) {
		item := bigTool("t1", 40_000)
		item.Head = strings.Repeat("line\n", 60)
		items := append([]selectItem{item}, toolsNamed("k1", "k2", "k3")...)
		plan := PlanCompactionSelect(selectParams(t, selectBudget{100_000, 80_000, 5_000}, items))
		if plan.Saving != 40_000-120 {
			t.Errorf("saving = %d, want %d", plan.Saving, 40_000-120)
		}
	})
}

func TestPlanCompactionSelectDeclinesWhenTrimFreesTooLittle(t *testing.T) {
	small := make([]selectItem, 0, 8)
	for i := range 8 {
		small = append(small, bigTool(fmt.Sprintf("t%d", i), 2_000))
	}
	for _, tc := range []struct {
		name   string
		params json.RawMessage
	}{
		{"small results", selectParams(t, selectBudget{100_000, 80_000, 5_000}, small)},
		{"no items", selectParams(t, selectBudget{100_000, 80_000, 5_000}, []selectItem{})},
		{"undecodable params", json.RawMessage(`{"items": "x"}`)},
		{"not json", json.RawMessage(`not json`)},
		{"no params", nil},
		{"a note over summaryMaxTokens", selectParams(t, selectBudget{100_000, 80_000, 10},
			append([]selectItem{bigTool("t1", 40_000)}, toolsNamed("k1", "k2", "k3")...))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := PlanCompactionSelect(tc.params)
			raw, err := json.Marshal(plan.Answer)
			if err != nil {
				t.Fatal(err)
			}
			if string(raw) != `{"mode":"decline"}` {
				t.Errorf("answer = %s, want {\"mode\":\"decline\"}", raw)
			}
		})
	}
}

func TestPlanCompactionSelectNoteIsNonEmptyAndCapped(t *testing.T) {
	var items []selectItem
	for i := range 41 {
		items = append(items, bigTool(fmt.Sprintf("t%02d", i), 10_000))
	}
	items[0].Input = "line one\nline two " + strings.Repeat("x", 200)
	items = append(items, toolsNamed("k1", "k2", "k3")...)
	// 40 results save 396,400 and the target is 402,000, so all 41 are cut and one line is elided.
	plan := PlanCompactionSelect(selectParams(t, selectBudget{1_340_000, 1_000_000, 67_000}, items))

	wantSelect(t, plan)
	if n := len(plan.Answer.Decisions); n != 41 {
		t.Fatalf("decisions = %d, want 41", n)
	}
	lines := strings.Split(plan.Answer.Note, "\n")
	if len(lines) != 42 {
		t.Fatalf("note has %d lines, want a header, 40 items and the elision:\n%s", len(lines), plan.Answer.Note)
	}
	if want := "Shortened the results of 41 earlier tool calls to their first 300 characters:"; lines[0] != want {
		t.Errorf("header = %q, want %q", lines[0], want)
	}
	if lines[41] != "…and 1 more" {
		t.Errorf("last line = %q, want the elision", lines[41])
	}
	if !strings.HasPrefix(lines[1], "- read_file: line one line two x") || len([]rune(lines[1])) > len("- read_file: ")+81 {
		t.Errorf("first item line = %q, want the tool and its input on one line, cut to 80 characters", lines[1])
	}
	if got := estimateGeneric(compactionNotePrefix + "\n" + plan.Answer.Note); got > 67_000 {
		t.Errorf("note costs %d tokens, over summaryMaxTokens", got)
	}
}

// TestTrimmedCompactionLiveAndReplayAreOneEntry: KAS sends an in-place answer's note live as the summarization's
// conversationSummary and replays the selection as a separator plus a summary_message only for a non-empty note, so
// both must project to the one compaction entry.
func TestTrimmedCompactionLiveAndReplayAreOneEntry(t *testing.T) {
	items := append([]selectItem{bigTool("t1", 40_000)}, toolsNamed("k1", "k2", "k3")...)
	plan := PlanCompactionSelect(selectParams(t, selectBudget{100_000, 80_000, 5_000}, items))
	wantSelect(t, plan)
	note := plan.Answer.Note

	deps, _, _ := depsWithStore(t, "c1")
	New(rolesOf(deps)).HandleSessionInfoUpdate(t.Context(), "c1", summarizationInfo(t, "success", note), FrameAttribution{})
	live := entriesOfKind(deps.between["c1"], marotte.EntryKindCompaction)
	if len(live) != 1 {
		t.Fatalf("live compaction entries = %d, want 1", len(live))
	}

	frames := [][2]any{turnStartFrame(t), agentChunkFrame(t, "one"),
		pair(replayFrame(t, marotte.ACPUpdateSessionInfo, "", "summarization_separator", nil)),
		pair(replayFrame(t, marotte.ACPUpdateSessionInfo, "", "summary_message", map[string]any{
			"summaryMessage": map[string]any{"content": note},
		})),
		turnEndFrame(t, "end_turn")}
	var replayed []string
	for _, turn := range entryProject(frames) {
		for _, e := range turn.Entries {
			if e.Kind == marotte.EntryKindCompaction {
				replayed = append(replayed, e.ID)
			}
		}
	}
	if !slices.Equal(replayed, []string{live[0].ID}) {
		t.Errorf("replayed compaction ids = %v, want the live entry's [%s]", replayed, live[0].ID)
	}
}
