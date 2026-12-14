package chat

import (
	"cmp"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/wirenum"
)

// toolBudget is how much of one tool call's three bulky fields a consumer keeps. Two exist,
// and the ORDER between them is the contract: the preview must never be bigger than what the
// store persisted, or the card promises a reveal the record cannot serve.
type toolBudget struct {
	// outputLines is kept from each END: a command's first lines say what it did and its last
	// say how it ended, so a prefix would lose the error.
	outputLines int
	outputBytes int
	// diffBytes bounds the diffs, which are kept WHOLE or not at all.
	diffBytes int
	// inputMember bounds ONE member of the input object: the claim line is built from the small
	// members, and the bulk is a file's whole `text` or an edit's `oldStr`/`newStr`.
	inputMember int
	// inputTotal bounds the object as a WHOLE: a hundred 3 KiB members clear the per-member cap.
	inputTotal int
}

// previewBudget is what the transcript carries at rest, set by what the card SHOWS: output
// windowed to 20 lines each end (`strings.ts` windowOutput) and a diff to 24 hunk rows
// (`diff.ts` windowHunks), so twice that depth satisfies every resting card. The byte caps
// bound the preview whatever the shape: a single 3.8 MB line walks through a line budget.
var previewBudget = toolBudget{
	outputLines: 40,
	outputBytes: 8 << 10,
	diffBytes:   16 << 10,
	inputMember: 4 << 10,
	// Four members' worth, which is more than any claim line reads.
	inputTotal: 4 * (4 << 10),
}

// persistBudget is what the RECORD keeps forever, and the only bound on what one turn ADDS:
// one call to about 112 KiB of bulk. It does not bound the CHAT. Every number floors at its
// previewBudget twin, or the reveal would show less than the resting card; diffs take 4x
// because a ToolDiff cannot be shortened, and the median measured diff is 26,480 bytes.
var persistBudget = toolBudget{
	outputLines: 2 * previewBudget.outputLines,
	outputBytes: 2 * previewBudget.outputBytes,
	diffBytes:   4 * previewBudget.diffBytes,
	inputMember: 2 * previewBudget.inputMember,
	inputTotal:  2 * previewBudget.inputTotal,
}

// persistBoundEntry bounds a tool_call or tool_result entry's payload to
// persistBudget IN PLACE, recording what it dropped in Truncated, and an app_call's
// arguments preview to previewBudget, and leaves every other kind untouched. It runs on the one write path so the record and the
// entry_appended frame agree, and must stay idempotent: a merge rewrite hands an
// already-bounded entry back. A payload that does not decode is written as it
// came; the per-entry line cap still bounds it.
func persistBoundEntry(e *marotte.Entry) {
	switch e.Kind {
	case marotte.EntryKindToolCall:
		var call marotte.EntryToolCall
		if json.Unmarshal(e.Payload, &call) != nil {
			return
		}
		out, cut := boundToolCall(&call, persistBudget)
		if cut == (marotte.ToolTruncation{}) {
			return
		}
		out.Truncated = mergeTruncation(call.Truncated, cut)
		e.Payload = marshalBounded(e.Payload, out)
	case marotte.EntryKindToolResult:
		var res marotte.EntryToolResult
		if json.Unmarshal(e.Payload, &res) != nil {
			return
		}
		out, cut := boundToolResult(&res, persistBudget)
		appCut := boundMcpAppResult(&out)
		if cut == (marotte.ToolTruncation{}) && !appCut {
			return
		}
		if cut != (marotte.ToolTruncation{}) {
			out.Truncated = mergeTruncation(res.Truncated, cut)
		}
		e.Payload = marshalBounded(e.Payload, out)
	case marotte.EntryKindAppCall:
		boundAppCall(e)
	default:
	}
}

// boundAppCall bounds an app_call's arguments preview to previewBudget, not persistBudget: nothing fetches an app
// call's whole arguments.
func boundAppCall(e *marotte.Entry) {
	var call marotte.EntryAppCall
	if json.Unmarshal(e.Payload, &call) != nil {
		return
	}
	if input, ok := boundInput(call.ArgumentsPreview, previewBudget); ok {
		call.ArgumentsPreview = input
		e.Payload = marshalBounded(e.Payload, call)
	}
}

// mcpAppResultBytes is KAS's own persisted bound for `_meta.kiro.mcpApp.result` (256 KiB). It
// sits outside persistBudget's output cut, which would send ordinary views to the fallback.
const mcpAppResultBytes = 256 << 10

// boundMcpAppResult drops a view's result over mcpAppResultBytes WHOLE and marks it cut: a
// shortened result would draw a view of data the tool never returned. It reports a change.
func boundMcpAppResult(res *marotte.EntryToolResult) bool {
	if res.McpApp == nil || len(res.McpApp.Result) <= mcpAppResultBytes {
		return false
	}
	app := *res.McpApp
	app.Result, app.ResultCut = nil, true
	res.McpApp = &app
	return true
}

// previewEntry stamps a tool_call or tool_result payload with its card title and bounds
// it to previewBudget in place, marking HasFull when anything was cut, and leaves every
// other entry alone: the shape the transcript GET serves, where the whole is one bulk
// fetch away. calls holds the call a result joins. The stamp reads the unbounded input,
// since the cut can drop the command a title is made of.
func previewEntry(e *marotte.Entry, calls marotte.ToolCalls) {
	switch e.Kind {
	case marotte.EntryKindToolCall:
		var call marotte.EntryToolCall
		if json.Unmarshal(e.Payload, &call) != nil {
			return
		}
		marotte.StampToolCall(&call)
		out, cut := boundToolCall(&call, previewBudget)
		if cut == (marotte.ToolTruncation{}) && call.CardTitle == "" && call.Loaded == nil {
			return
		}
		if cut != (marotte.ToolTruncation{}) {
			out.OutputBytes, out.HasFull = cut.OutputBytes, true
		}
		e.Payload = marshalBounded(e.Payload, out)
	case marotte.EntryKindToolResult:
		var res marotte.EntryToolResult
		if json.Unmarshal(e.Payload, &res) != nil {
			return
		}
		marotte.StampToolResult(&res, calls.Of(e))
		out, cut := boundToolResult(&res, previewBudget)
		appStripped := stripMcpAppResult(&out)
		if cut == (marotte.ToolTruncation{}) && res.CardTitle == "" && res.Loaded == nil && !appStripped {
			return
		}
		if cut != (marotte.ToolTruncation{}) {
			out.OutputBytes, out.HasFull = cut.OutputBytes, true
		}
		e.Payload = marshalBounded(e.Payload, out)
	default:
	}
}

// stripMcpAppResult drops a view's result from a served result and reports a change: the card never draws it, and
// the mount reads it from the record.
func stripMcpAppResult(res *marotte.EntryToolResult) bool {
	if res.McpApp == nil || res.McpApp.Result == nil {
		return false
	}
	app := *res.McpApp
	app.Result = nil
	res.McpApp = &app
	return true
}

// previewEntries serves entries through previewEntry; context holds tool_calls outside
// entries that a result in entries may settle.
func previewEntries(entries, context []marotte.Entry) []marotte.Entry {
	calls := marotte.IndexToolCalls(context, entries)
	for i := range entries {
		previewEntry(&entries[i], calls)
	}
	return entries
}

// marshalBounded encodes a bounded payload, answering the original bytes when the
// encode fails: unreachable for a value just decoded, and the unbounded payload is
// the honest fallback where the bounded one cannot be written.
func marshalBounded(orig json.RawMessage, v any) json.RawMessage {
	out, err := json.Marshal(v)
	if err != nil {
		return orig
	}
	return out
}

// mergeTruncation keeps whichever measurement is larger per field, so the
// ORIGINAL size survives every later rewrite of an already-bounded call.
func mergeTruncation(prior *marotte.ToolTruncation, cut marotte.ToolTruncation) *marotte.ToolTruncation {
	if prior == nil {
		return &cut
	}
	merged := *prior
	merged.OutputBytes = max(merged.OutputBytes, cut.OutputBytes)
	merged.InputBytes = max(merged.InputBytes, cut.InputBytes)
	merged.DiffBytes = max(merged.DiffBytes, cut.DiffBytes)
	merged.DiffCount = max(merged.DiffCount, cut.DiffCount)
	return &merged
}

// boundToolCall returns a copy of the create payload bounded to b, and what it cut: a
// zero ToolTruncation means nothing was over budget. It sets no marker of its own,
// because the two callers publish different ones — the bytes are fetchable for one
// of them and gone for the other.
func boundToolCall(tc *marotte.EntryToolCall, b toolBudget) (marotte.EntryToolCall, marotte.ToolTruncation) {
	out := *tc
	var cut marotte.ToolTruncation
	if text, ok := boundOutput(tc.Output, b); ok {
		out.Output = text
		// Dropped with the cut — boundOutput says why.
		out.OutputSpans = nil
		out.Printed = tc.Printed || strings.TrimSpace(tc.Output) != ""
		cut.OutputBytes = wirenum.Int(len(tc.Output))
	}
	if diffs, ok := boundDiffs(tc.Diffs, b); ok {
		out.Diffs = diffs
		cut.DiffCount = wirenum.Int(len(tc.Diffs))
		cut.DiffBytes = wirenum.Int(diffsBytes(tc.Diffs))
	}
	if input, ok := boundInput(tc.Input, b); ok {
		out.Input = input
		cut.InputBytes = wirenum.Int(len(tc.Input))
	}
	return out, cut
}

func boundToolResult(res *marotte.EntryToolResult, b toolBudget) (marotte.EntryToolResult, marotte.ToolTruncation) {
	out := *res
	var cut marotte.ToolTruncation
	if text, ok := boundOutput(res.Output, b); ok {
		out.Output = text
		out.OutputSpans = nil
		out.Printed = res.Printed || strings.TrimSpace(res.Output) != ""
		cut.OutputBytes = wirenum.Int(len(res.Output))
	}
	if diffs, ok := boundDiffs(res.Diffs, b); ok {
		out.Diffs = diffs
		cut.DiffCount = wirenum.Int(len(res.Diffs))
		cut.DiffBytes = wirenum.Int(diffsBytes(res.Diffs))
	}
	if input, ok := boundInput(res.Input, b); ok {
		out.Input = input
		cut.InputBytes = wirenum.Int(len(res.Input))
	}
	return out, cut
}

// boundOutput windows an output to its first and last b.outputLines lines, hard-capped at
// b.outputBytes. The caller drops OutputSpans with the cut deliberately: TextSpan offsets are
// UTF-16 code units into the WHOLE output, so remapping them onto a two-slice window would be a
// second implementation of the client's windowSpans in another offset unit.
func boundOutput(s string, b toolBudget) (text string, cut bool) {
	if len(s) <= b.outputBytes {
		return "", false
	}
	lines := strings.Count(s, "\n") + 1
	if lines > b.outputLines*2 {
		head := nthIndex(s, '\n', b.outputLines)
		tail := lastNthIndex(s, '\n', b.outputLines)
		s = s[:head] + "\n" + s[tail+1:]
		if len(s) <= b.outputBytes {
			return s, true
		}
	}
	// Still over budget, so the content is not line-shaped. Cut on a rune boundary from each end
	// rather than mid-character, which would put a replacement glyph on screen.
	half := b.outputBytes / 2
	return cutRunes(s[:half]) + "\n" + cutRunesFront(s[len(s)-half:]), true
}

func nthIndex(s string, b byte, n int) int {
	for i := range len(s) {
		if s[i] != b {
			continue
		}
		n--
		if n == 0 {
			return i
		}
	}
	return len(s)
}

func lastNthIndex(s string, b byte, n int) int {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] != b {
			continue
		}
		n--
		if n == 0 {
			return i
		}
	}
	return -1
}

// cutRunes trims a trailing partial UTF-8 sequence off s, so a byte cut cannot
// put a replacement glyph on screen. A genuine U+FFFD in the text survives:
// DecodeLastRuneInString reports size 1 only for a byte that decodes to nothing.
func cutRunes(s string) string {
	for s != "" {
		r, size := utf8.DecodeLastRuneInString(s)
		if r != utf8.RuneError || size > 1 {
			return s
		}
		s = s[:len(s)-1]
	}
	return s
}

// cutRunesFront trims leading continuation bytes off s, the same cut from the other end.
func cutRunesFront(s string) string {
	for s != "" && !utf8.RuneStart(s[0]) {
		s = s[1:]
	}
	return s
}

func diffsBytes(diffs []marotte.ToolDiff) int {
	total := 0
	for i := range diffs {
		total += len(diffs[i].Path) + len(diffs[i].OldText) + len(diffs[i].NewText)
	}
	return total
}

// boundDiffs keeps the leading diffs that fit b.diffBytes, WHOLE or not at all: a ToolDiff is a
// before/after pair the client runs its own line-diff over, so a truncated pair yields hunks
// describing an edit that never happened.
func boundDiffs(diffs []marotte.ToolDiff, b toolBudget) ([]marotte.ToolDiff, bool) {
	spent := 0
	for i := range diffs {
		size := len(diffs[i].Path) + len(diffs[i].OldText) + len(diffs[i].NewText)
		if spent+size > b.diffBytes {
			// Capacity clipped so the returned slice cannot append into the persisted chat's array.
			return diffs[:i:i], true
		}
		spent += size
	}
	return nil, false
}

// boundInput drops the members of an input object that are over budget, keeping every small one,
// then drops the largest of what is left until the object fits. Per MEMBER rather than per
// object because the claim line is built from the small members while the bulk is one, so
// dropping the object wholesale would blank the claim line to save the same bytes.
func boundInput(raw json.RawMessage, b toolBudget) (json.RawMessage, bool) {
	// Measured as the encoder will write it; inputWireBytes says why a raw length bounds nothing.
	// The conversion is idempotent, so one Marshal serves the gate and the walk.
	raw = inputWireBytes(raw)
	if len(raw) <= b.inputMember {
		return nil, false
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		// Not an object and over budget: nothing here can name a part of it to keep.
		return json.RawMessage("null"), true
	}
	kept := make(map[string]json.RawMessage, len(obj))
	cut := false
	// The enclosing braces, less the comma inputMemberBytes charges to the last member: for a
	// non-empty object the members' costs then sum to EXACTLY the marshalled length.
	spent := len("{}") - len(",")
	for k, v := range obj {
		v = inputWireBytes(v)
		if len(v) > b.inputMember {
			cut = true
			continue
		}
		kept[k] = v
		spent += inputMemberBytes(k, v)
	}
	if trimInputToTotal(kept, spent, b) {
		cut = true
	}
	if !cut {
		// Nothing was over either budget, so the object goes through as it is.
		return nil, false
	}
	out, err := json.Marshal(kept)
	if err != nil {
		// Cannot fail on values just unmarshalled; answer with no input, not the oversized original.
		return json.RawMessage("null"), true
	}
	return out, true
}

// inputWireBytes is v as it will appear in the marshalled object. encoding/json compacts a
// RawMessage on the way out AND HTML-escapes it — `<`, `>` and `&` go from one byte to six,
// U+2028 and U+2029 from three to six — so a raw length is no upper bound on what a value costs.
// The conversion is idempotent, so what the caller marshals is byte-identical to what was
// measured here.
func inputWireBytes(v json.RawMessage) json.RawMessage {
	out, err := json.Marshal(v)
	if err != nil {
		// Unreachable: v came out of a successful Unmarshal, so leave it raw for the caller's Marshal.
		return v
	}
	return out
}

// inputMemberBytes is what one member costs in the MARSHALLED object: its key as JSON, the
// colon, the value, and the comma before the next member. Without the punctuation the aggregate
// budget bounds the sum of the CONTENTS and the object Marshal produces exceeds it by four bytes
// a member. The key is marshalled here for the same reason: escaped is longer than raw.
func inputMemberBytes(k string, v json.RawMessage) int {
	key, err := json.Marshal(k)
	if err != nil {
		// A Go string cannot fail to marshal; charge the unescaped spelling.
		return len(k) + len(`"":,`) + len(v)
	}
	return len(key) + len(":,") + len(v)
}

// trimInputToTotal drops members of kept, largest first, until the object they marshal to fits
// b.inputTotal, and reports whether it dropped any. Largest first so the small members the claim
// line reads survive; the name breaks a size tie so two requests over one input cut the same
// members, instead of map iteration order making a card gain and lose fields between reloads.
func trimInputToTotal(kept map[string]json.RawMessage, spent int, b toolBudget) bool {
	if spent <= b.inputTotal {
		return false
	}
	keys := slices.Collect(maps.Keys(kept))
	slices.SortFunc(keys, func(x, y string) int {
		return cmp.Or(
			cmp.Compare(inputMemberBytes(y, kept[y]), inputMemberBytes(x, kept[x])),
			cmp.Compare(x, y),
		)
	})
	for _, k := range keys {
		if spent <= b.inputTotal {
			break
		}
		spent -= inputMemberBytes(k, kept[k])
		delete(kept, k)
	}
	return true
}
