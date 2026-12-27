package translate

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"unicode/utf16"
)

// KAS's own strings and limits for an in-place selection, as its checkSelectAnswer and tallyDecisions apply them
// (CompactionSelectContract).
const (
	truncateHeadUnits    = 300
	truncateSuffix       = "\n[Rest of the tool result removed during compaction.]"
	droppedPlaceholder   = "[Tool result removed during compaction.]"
	compactionNotePrefix = "[SYSTEM NOTE: Parts of this conversation were removed to fit into the context window. " +
		"Below is a summary of what was removed.]"
)

const (
	// trimTarget sits above KAS's 0.25 because KAS recounts the saving from the messages, not from this tally.
	trimTarget = 0.30
	// keepNewestToolResults leaves the results the model is working from whole, as Anthropic's tool result clearing
	// keeps 3 by default.
	keepNewestToolResults = 3
	// minItemSaving skips a result that frees too little to be worth a note line.
	minItemSaving = 200
	// maxNoteLines caps the note, which KAS keeps in the session's first message for the rest of the session.
	maxNoteLines       = 40
	maxNoteInputRunes  = 80
	selectModeDecline  = "decline"
	selectModeSelect   = "select"
	selectActionTrimTo = "truncate"
)

// CompactionSelectKAS is the part of KAS's select contract PlanCompactionSelect relies on.
type CompactionSelectKAS struct {
	TruncateSuffix     string
	DroppedPlaceholder string
	NotePrefix         string
	Modes              []string
	Action             string
	HeadUnits          int
	TrimTarget         float64
}

// CompactionSelectContract returns the KAS strings, limits and vocabulary PlanCompactionSelect prices and answers with.
//
//deadset:ignore DS1102 -- internal/kascap's census checks each against kiro-cli's bundle through it
func CompactionSelectContract() CompactionSelectKAS {
	return CompactionSelectKAS{
		TruncateSuffix: truncateSuffix, DroppedPlaceholder: droppedPlaceholder, NotePrefix: compactionNotePrefix,
		Modes: []string{selectModeDecline, selectModeSelect}, Action: selectActionTrimTo,
		HeadUnits: truncateHeadUnits, TrimTarget: trimTarget,
	}
}

// CompactionSelectAnswer is the result of a _kiro/compaction/select request.
type CompactionSelectAnswer struct {
	KasSummary *bool                      `json:"kasSummary,omitempty"`
	Mode       string                     `json:"mode"`
	Note       string                     `json:"note,omitempty"`
	Decisions  []CompactionSelectDecision `json:"decisions,omitempty"`
}

// CompactionSelectDecision is one item's action in a select answer.
type CompactionSelectDecision struct {
	ID     string `json:"id"`
	Action string `json:"action"`
}

// CompactionSelectPlan is PlanCompactionSelect's answer with what its caller logs.
type CompactionSelectPlan struct {
	CompactionID string
	Answer       CompactionSelectAnswer
	Saving       int
}

type compactionSelectRequest struct {
	CompactionID string   `json:"compactionId"`
	Pinned       []string `json:"pinned"`
	Items        []struct {
		ID           string `json:"id"`
		Kind         string `json:"kind"`
		Tool         string `json:"tool"`
		Input        string `json:"input"`
		Head         string `json:"head"`
		ResultTokens int    `json:"resultTokens"`
	} `json:"items"`
	Budget struct {
		CurrentTokens    int `json:"currentTokens"`
		CeilingTokens    int `json:"ceilingTokens"`
		SummaryMaxTokens int `json:"summaryMaxTokens"`
	} `json:"budget"`
}

type trimCandidate struct {
	id, line string
	saving   int
}

// PlanCompactionSelect answers a _kiro/compaction/select request from its params alone: it truncates the oldest
// unpinned tool results in place (kasSummary false) until the trim frees trimTarget of the context net of its note
// and lands under the ceiling, and declines, so KAS summarizes as it would unasked, whenever it cannot.
func PlanCompactionSelect(params json.RawMessage) CompactionSelectPlan {
	decline := CompactionSelectPlan{Answer: CompactionSelectAnswer{Mode: selectModeDecline}}
	var req compactionSelectRequest
	if len(params) == 0 || json.Unmarshal(params, &req) != nil {
		return decline
	}
	decline.CompactionID = req.CompactionID
	b := req.Budget
	candidates := trimCandidates(&req)
	var chosen []trimCandidate
	saving := 0
	for _, c := range candidates {
		chosen = append(chosen, c)
		saving += c.saving
		note := compactionNote(chosen)
		noteTokens := estimateGeneric(compactionNotePrefix + "\n" + note)
		if float64(saving-noteTokens) < trimTarget*float64(b.CurrentTokens) ||
			b.CurrentTokens-saving+noteTokens > b.CeilingTokens {
			continue
		}
		if noteTokens > b.SummaryMaxTokens {
			return decline
		}
		decisions := make([]CompactionSelectDecision, len(chosen))
		for i, c := range chosen {
			decisions[i] = CompactionSelectDecision{ID: c.id, Action: selectActionTrimTo}
		}
		inPlace := false
		return CompactionSelectPlan{CompactionID: req.CompactionID, Saving: saving, Answer: CompactionSelectAnswer{
			Mode: selectModeSelect, Decisions: decisions, KasSummary: &inPlace, Note: note,
		}}
	}
	return decline
}

// trimCandidates is the unpinned tool items, oldest first, less the newest keepNewestToolResults, the ones an
// earlier compaction already cut and the ones under minItemSaving.
func trimCandidates(req *compactionSelectRequest) []trimCandidate {
	pinned := make(map[string]bool, len(req.Pinned))
	for _, id := range req.Pinned {
		pinned[id] = true
	}
	var tools []int
	for i := range req.Items {
		if req.Items[i].Kind == "tool" && !pinned[req.Items[i].ID] {
			tools = append(tools, i)
		}
	}
	tools = tools[:max(0, len(tools)-keepNewestToolResults)]
	var out []trimCandidate
	for _, i := range tools {
		it := &req.Items[i]
		if strings.HasSuffix(it.Head, truncateSuffix) || it.Head == droppedPlaceholder {
			continue
		}
		s := it.ResultTokens - truncatedResultTokens(it.Head)
		if s < minItemSaving {
			continue
		}
		input := []rune(strings.Join(strings.Fields(it.Input), " "))
		if len(input) > maxNoteInputRunes {
			input = append(input[:maxNoteInputRunes], '…')
		}
		out = append(out, trimCandidate{id: it.ID, saving: s, line: "- " + it.Tool + ": " + string(input)})
	}
	return out
}

func compactionNote(chosen []trimCandidate) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Shortened the results of %d earlier tool calls to their first %d characters:", len(chosen), truncateHeadUnits)
	for i, c := range chosen {
		if i == maxNoteLines {
			fmt.Fprintf(&b, "\n…and %d more", len(chosen)-maxNoteLines)
			break
		}
		b.WriteString("\n" + c.line)
	}
	return b.String()
}

// truncatedResultTokens is KAS's price of a truncated result: its head cut to truncateHeadUnits UTF-16 units (a JS
// slice, which may split a surrogate pair) plus the suffix.
func truncatedResultTokens(head string) int {
	units := utf16.Encode([]rune(head))
	if len(units) <= truncateHeadUnits {
		return estimateUnits(append(units, utf16.Encode([]rune(truncateSuffix))...))
	}
	return estimateUnits(append(units[:truncateHeadUnits:truncateHeadUnits], utf16.Encode([]rune(truncateSuffix))...))
}

// estimateGeneric is KAS's estimateGeneric, the estimator every model gets (its tokenizer map is empty).
func estimateGeneric(s string) int { return estimateUnits(utf16.Encode([]rune(s))) }

func estimateUnits(units []uint16) int {
	if len(units) == 0 {
		return 0
	}
	lines, fences, run := 1, 0, 0
	for _, u := range units {
		if u == '\n' {
			lines++
		}
		if u == '`' {
			run++
			if run == 3 {
				fences++
				run = 0
			}
			continue
		}
		run = 0
	}
	return int(math.Ceil(float64(len(units))/4)) + int(math.Ceil(float64(lines)*0.5)) + 2*fences
}
