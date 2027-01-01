package translate

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/cplieger/marotte/internal/marotte"
)

const (
	// echoLong is the placeholder KAS 3.10.2 inserts; echoShort is the shorter form a model repeats.
	echoLong = "(No assistant response was recorded for the preceding turn. This placeholder was inserted " +
		"automatically to preserve message alternation \u2014 it is not a reply the assistant produced.)"
	echoShort = "(No assistant response was recorded for the preceding turn. This placeholder was inserted " +
		"automatically to preserve message alternation.)"
)

// echoStep is one say's text in a lane, or a tool call that ends the lane's say.
type echoStep struct {
	say, lane, text string
	tool            bool
}

type echoRow struct {
	name  string
	steps []echoStep
	want  []string
	empty bool // the turn concludes empty
	acks  int
}

var echoRows = []echoRow{
	{name: "the long form alone", steps: []echoStep{{say: "say-1", text: echoLong}}, empty: true},
	{name: "the short form alone", steps: []echoStep{{say: "say-1", text: echoShort}}, empty: true},
	{
		name:  "the long form then words",
		steps: []echoStep{{say: "say-1", text: echoLong + "\n\nTwo findings."}},
		want:  []string{"Two findings."},
	},
	{name: "two in a row alone", steps: []echoStep{{say: "say-1", text: echoLong + "\n\n" + echoShort + "\n"}}, empty: true},
	{
		name:  "two in a row then words",
		steps: []echoStep{{say: "say-1", text: echoLong + "\n\n" + echoShort + "\n\nTwo findings."}},
		want:  []string{"Two findings."},
	},
	{
		name:  "one then a parenthesis that is no placeholder",
		steps: []echoStep{{say: "say-1", text: echoShort + "\n\n(Note: the build is green.)"}},
		want:  []string{"(Note: the build is green.)"},
	},
	{
		name:  "a parenthesis that is no placeholder",
		steps: []echoStep{{say: "say-1", text: "(Note: the build is green.)"}},
		want:  []string{"(Note: the build is green.)"},
	},
	{
		name:  "the placeholder's words without its parenthesis",
		steps: []echoStep{{say: "say-1", text: "No assistant response was recorded in the log, so I wrote it down."}},
		want:  []string{"No assistant response was recorded in the log, so I wrote it down."},
	},
	{
		name:  "the placeholder after the say's own words",
		steps: []echoStep{{say: "say-1", text: "Done. " + echoLong}},
		want:  []string{"Done. " + echoLong},
	},
	{
		name:  "the placeholder in a say's second chunk",
		steps: []echoStep{{say: "say-1", text: "Done. "}, {say: "say-1", text: echoLong}},
		want:  []string{"Done. " + echoLong},
	},
	{
		name: "the placeholder opening a say after a tool call",
		steps: []echoStep{
			{say: "say-1", text: "Reading."},
			{tool: true},
			{say: "say-2", text: echoLong},
		},
		want: []string{"Reading."},
	},
	{name: "a delegate lane's head", steps: []echoStep{{say: "say-1", lane: "d1", text: echoLong}}, empty: true},
	{
		name:  "an unclosed opener past the bound",
		steps: []echoStep{{say: "say-1", text: "(No assistant response was recorded" + strings.Repeat("x", 401)}},
		want:  []string{"(No assistant response was recorded" + strings.Repeat("x", 401)},
	},
	{
		name:  "a closing parenthesis past the bound",
		steps: []echoStep{{say: "say-1", text: "(No assistant response was recorded" + strings.Repeat("x", 401) + ") then words"}},
		want:  []string{"(No assistant response was recorded" + strings.Repeat("x", 401) + ") then words"},
	},
	{
		name:  "an unfinished opener at the turn's end",
		steps: []echoStep{{say: "say-1", text: "(No assistant resp"}},
		want:  []string{"(No assistant resp"},
	},
	{
		name:  "a steer marker then the placeholder",
		steps: []echoStep{{say: "say-1", text: "[STEERING steer-A: noted]" + echoLong}},
		acks:  1,
	},
}

func echoChunk(t *testing.T, say, lane, text string) json.RawMessage {
	t.Helper()
	kiro := map[string]any{"messageId": say}
	if lane != "" {
		kiro["agentSubtaskId"] = lane
	}
	return mustJSON(t, map[string]any{
		"content": map[string]any{"type": "text", "text": text},
		"_meta":   map[string]any{"kiro": kiro},
	})
}

// liveEcho streams steps into a fresh chat, each text cut by chunk, and closes the turn: the text
// entries, the steer acks filed and the turn's outcome.
func liveEcho(t *testing.T, steps []echoStep, chunk func(string) []string) (texts []string, acks int, outcome marotte.TurnOutcome) {
	t.Helper()
	deps, _ := newEventCaptureDeps()
	tr := New(rolesOf(deps))
	const chatID marotte.ChatID = "c1"
	for i, s := range steps {
		if s.tool {
			call := &marotte.EntryToolCall{ID: fmt.Sprintf("call-%d", i)}
			if _, err := deps.turns.chats[chatID].ToolCall(t.Context(), s.lane, call); err != nil {
				t.Fatalf("ToolCall: %v", err)
			}
			continue
		}
		for _, c := range chunk(s.text) {
			tr.HandleAssistantChunk(t.Context(), chatID, echoChunk(t, s.say, s.lane, c), false, FrameAttribution{})
		}
	}
	c := marotte.TurnConclusion{Outcome: marotte.TurnOutcomeCompleted, EmptyIfSilent: true}
	if _, err := deps.turns.chats[chatID].Close(t.Context(), c); err != nil {
		t.Fatalf("Close: %v", err)
	}
	entries := deps.chatEntries(chatID)
	return textsOf(t, entries), len(steerAcksOf(t, entries)), turnCloseOf(t, entries).Outcome
}

// replayEcho projects steps as KAS replays them, one chunk per say: the text entries.
func replayEcho(t *testing.T, steps []echoStep) []string {
	t.Helper()
	frames := [][2]any{turnStartFrame(t)}
	for i, s := range steps {
		if s.tool {
			frames = append(frames, toolCallFrame(t, fmt.Sprintf("call-%d", i), nil))
			continue
		}
		extra := map[string]any{"messageId": s.say}
		if s.lane != "" {
			extra["agentSubtaskId"] = s.lane
		}
		frames = append(frames, pair(replayFrame(t, marotte.ACPUpdateAgentChunk, s.text, "", extra)))
	}
	frames = append(frames, turnEndFrame(t, "end_turn"))
	var out []string
	for _, turn := range entryProject(frames) {
		out = append(out, textsOf(t, turn.Entries)...)
	}
	return out
}

func whole(s string) []string { return []string{s} }

// runes cuts s into one chunk per rune: a wire chunk is a JSON string, so it never splits one.
func runes(s string) []string {
	var out []string
	for s != "" {
		_, n := utf8.DecodeRuneInString(s)
		out = append(out, s[:n])
		s = s[n:]
	}
	return out
}

func TestAlternationEcho_DropsThePlaceholderAtASaysHead(t *testing.T) {
	for _, r := range echoRows {
		t.Run(r.name, func(t *testing.T) {
			texts, acks, outcome := liveEcho(t, r.steps, whole)
			if !slices.Equal(texts, r.want) {
				t.Errorf("text entries are %q, want %q", texts, r.want)
			}
			if acks != r.acks {
				t.Errorf("%d steer acks filed, want %d", acks, r.acks)
			}
			if got := outcome == marotte.TurnOutcomeEmpty; got != r.empty {
				t.Errorf("the turn concluded %q, want empty %t", outcome, r.empty)
			}
		})
	}
}

func TestAlternationEcho_SurvivesEverySplitPoint(t *testing.T) {
	text := echoShort + "\n" + echoLong + "\n\nTwo findings."
	want := []string{"Two findings."}
	steps := []echoStep{{say: "say-1", text: text}}
	for i := 1; i < len(text); i++ {
		if !utf8.RuneStart(text[i]) {
			continue
		}
		cut := func(s string) []string { return []string{s[:i], s[i:]} }
		if got, _, _ := liveEcho(t, steps, cut); !slices.Equal(got, want) {
			t.Fatalf("cut at byte %d: text entries are %q, want %q", i, got, want)
		}
	}
	if got, _, _ := liveEcho(t, steps, runes); !slices.Equal(got, want) {
		t.Errorf("a rune at a time: text entries are %q, want %q", got, want)
	}
}

func TestAlternationEcho_LiveAndReplayFileOneText(t *testing.T) {
	for _, r := range echoRows {
		t.Run(r.name, func(t *testing.T) {
			live, _, _ := liveEcho(t, r.steps, runes)
			replayed := replayEcho(t, r.steps)
			if !slices.Equal(live, replayed) {
				t.Errorf("live files %q, the replay %q", live, replayed)
			}
			if !slices.Equal(live, r.want) {
				t.Errorf("text entries are %q, want %q", live, r.want)
			}
		})
	}
}
