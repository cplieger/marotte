package translate

// Serial, never parallel: these tests swap slog's process-global default and reset the
// package-global ledger.

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

// A leftover ledger would let a test pass vacuously.
func resetCensus(t *testing.T) {
	t.Helper()
	census.mu.Lock()
	census.reported = make(map[string]struct{}, maxCensusKeys)
	census.off = false
	census.mu.Unlock()
	t.Cleanup(func() {
		census.mu.Lock()
		census.reported = make(map[string]struct{}, maxCensusKeys)
		census.off = false
		census.mu.Unlock()
	})
}

// TestCensusMeta_ReportsAnUnknownFieldOnce pins that an unread member reaches the log, by
// name and JSON type, once however many frames carry it.
func TestCensusMeta_ReportsAnUnknownFieldOnce(t *testing.T) {
	resetCensus(t)
	var logbuf bytes.Buffer
	captureSlog(t, &logbuf)

	raw := json.RawMessage(`{"kind":"agent-subtask","cacheReadTokens":41}`)
	for range 3 {
		censusMeta("_meta.kiro", raw, reflect.TypeFor[acpKiroBlockShadow]())
	}

	out := logbuf.String()
	if n := strings.Count(out, "UNKNOWN _meta.kiro field"); n != 1 {
		t.Errorf("reported %d times for 3 identical frames, want 1: %s", n, out)
	}
	for _, want := range []string{"cachereadtokens", "type=number"} {
		if !strings.Contains(strings.ToLower(out), want) {
			t.Errorf("report does not carry %q: %s", want, out)
		}
	}
	// A known field must not be reported, or the probe is noise on every frame.
	if strings.Contains(out, `field=kind`) {
		t.Errorf("reported a field the struct reads: %s", out)
	}
}

// promptResultReader stands for marotte's own read of a session/prompt result: stopReason alone.
type promptResultReader struct {
	StopReason marotte.StopReason `json:"stopReason"`
}

// A member KAS adds to the session/prompt result, such as the usage its schema declares, reaches the log once.
func TestCensusPromptResult_ReportsAnUnreadMemberOnce(t *testing.T) {
	resetCensus(t)
	var logbuf bytes.Buffer
	captureSlog(t, &logbuf)

	raw := json.RawMessage(`{"stopReason":"end_turn","usage":{"totalTokens":12,"cachedReadTokens":4}}`)
	for range 3 {
		CensusPromptResult(raw, reflect.TypeFor[promptResultReader]())
	}

	out := logbuf.String()
	if n := strings.Count(out, "UNKNOWN session/prompt result member"); n != 1 {
		t.Errorf("reported %d times for 3 identical results, want 1: %s", n, out)
	}
	for _, want := range []string{"field=usage", "type=object", "frame=session/prompt.result"} {
		if !strings.Contains(out, want) {
			t.Errorf("report does not carry %q: %s", want, out)
		}
	}
	if strings.Contains(out, "field=stopReason") {
		t.Errorf("reported the member marotte reads: %s", out)
	}
}

func TestCensusPromptResult_AStopReasonAloneIsQuiet(t *testing.T) {
	resetCensus(t)
	var logbuf bytes.Buffer
	captureSlog(t, &logbuf)

	CensusPromptResult(json.RawMessage(`{"stopReason":"cancelled"}`), reflect.TypeFor[promptResultReader]())

	if out := logbuf.String(); out != "" {
		t.Errorf("logged %q for a result marotte reads whole, want nothing", out)
	}
}

// TestCensusMeta_NeverLogsAValue pins the safety property: no field's contents reach the log.
func TestCensusMeta_NeverLogsAValue(t *testing.T) {
	resetCensus(t)
	var logbuf bytes.Buffer
	captureSlog(t, &logbuf)

	const secret = "ya29.A0ARrdaM-NOT-A-REAL-TOKEN"
	censusMeta("_meta.kiro", json.RawMessage(`{"someNewAuthField":"`+secret+`"}`),
		reflect.TypeFor[acpKiroBlockShadow]())

	out := logbuf.String()
	if !strings.Contains(out, "UNKNOWN") {
		t.Fatalf("the field was not reported at all: %s", out)
	}
	if strings.Contains(out, secret) {
		t.Errorf("the census logged a field VALUE: %s", out)
	}
	if !strings.Contains(out, "type=string") {
		t.Errorf("the census dropped the type, which is the whole payload: %s", out)
	}
}

// A member name without a field's shape, such as a header line, is logged by its length only.
func TestCensusPromptResult_AHeaderShapedNameIsLoggedByLength(t *testing.T) {
	resetCensus(t)
	var logbuf bytes.Buffer
	captureSlog(t, &logbuf)

	CensusPromptResult(json.RawMessage(`{"stopReason":"end_turn","X-Api-Key: M4RK3R":1}`), reflect.TypeFor[promptResultReader]())

	out := logbuf.String()
	if strings.Contains(out, "M4RK3R") || !strings.Contains(out, "field_name_bytes=17") {
		t.Errorf("log = %s, want the name's length and not the name", out)
	}
}

// TestCensusMeta_FoldsCase pins the case fold: encoding/json consumes `MessageId` with the
// `messageId` field, so a case-sensitive compare reports a false finding.
func TestCensusMeta_FoldsCase(t *testing.T) {
	resetCensus(t)
	var logbuf bytes.Buffer
	captureSlog(t, &logbuf)

	censusMeta("_meta.kiro", json.RawMessage(`{"MessageId":"m-1","AGENTSUBTASKID":"s-1"}`),
		reflect.TypeFor[acpKiroBlockShadow]())

	if out := logbuf.String(); strings.Contains(out, "UNKNOWN") {
		t.Errorf("reported a field encoding/json consumed by case-insensitive match: %s", out)
	}
}

// TestCensusMeta_DeclinedFieldsAreQuiet pins that `preview` is not reported, or the probe
// fires on every file write and mutes itself.
func TestCensusMeta_DeclinedFieldsAreQuiet(t *testing.T) {
	resetCensus(t)
	var logbuf bytes.Buffer
	captureSlog(t, &logbuf)

	censusMeta("_meta.kiro", json.RawMessage(`{"preview":{"originalContent":"..."}}`),
		reflect.TypeFor[acpKiroBlockShadow](), "preview")

	if out := logbuf.String(); strings.Contains(out, "UNKNOWN") {
		t.Errorf("reported a deliberately-declined field: %s", out)
	}
}

// TestCensusMeta_IsBounded covers the per-frame bound and the per-process latch.
func TestCensusMeta_IsBounded(t *testing.T) {
	t.Run("an oversized object is skipped", func(t *testing.T) {
		resetCensus(t)
		var logbuf bytes.Buffer
		captureSlog(t, &logbuf)

		big := `{"novelField":"` + strings.Repeat("x", maxCensusObjectBytes) + `"}`
		censusMeta("_meta.kiro", json.RawMessage(big), reflect.TypeFor[acpKiroBlockShadow]())

		if out := logbuf.String(); strings.Contains(out, "UNKNOWN") {
			t.Errorf("scanned an object past the per-frame bound: %s", out)
		}
	})

	t.Run("the key budget latches the probe off", func(t *testing.T) {
		resetCensus(t)
		var logbuf bytes.Buffer
		captureSlog(t, &logbuf)

		// One novel field per frame, well past the cap.
		for i := range maxCensusKeys * 2 {
			censusMeta("_meta.kiro",
				json.RawMessage(`{"f`+string(rune('a'+i%26))+string(rune('a'+i/26))+`":1}`),
				reflect.TypeFor[acpKiroBlockShadow]())
		}

		out := logbuf.String()
		if !strings.Contains(out, "field budget spent") {
			t.Errorf("the budget was never reported as spent: %s", out)
		}
		if !census.disabled() {
			t.Error("the ledger did not latch off at its cap; the map grows unbounded on backend-controlled keys")
		}
		if got := strings.Count(out, "UNKNOWN _meta.kiro field"); got > maxCensusKeys {
			t.Errorf("reported %d fields, want at most the %d-key cap", got, maxCensusKeys)
		}
	})
}

// TestCensusMeta_SanitizesTheFieldName pins the bound and the absence of an escaped
// newline: slog's TextHandler escapes a raw newline itself, so asserting only its absence
// passes with the sanitizer removed.
func TestCensusMeta_SanitizesTheFieldName(t *testing.T) {
	resetCensus(t)
	var logbuf bytes.Buffer
	captureSlog(t, &logbuf)

	// A name carrying a newline, a forged record after it, and far more bytes
	// than the cap allows.
	name := "evil\nlevel=ERROR msg=\"forged\" " + strings.Repeat("x", 4096)
	raw, err := json.Marshal(map[string]int{name: 1})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	censusMeta("_meta.kiro", raw, reflect.TypeFor[acpKiroBlockShadow]())

	out := logbuf.String()
	if !strings.Contains(out, "UNKNOWN") {
		t.Fatalf("the field was not reported at all: %s", out)
	}
	// The escaped form slog renders an unsanitized newline as; textsafe makes it a space.
	if strings.Contains(out, `\n`) {
		t.Errorf("an unsanitized newline reached the log line: %q", out)
	}
	// The cap is this package's own, so this fails when the sanitize call is removed.
	if len(out) > len(name) {
		t.Errorf("the log line is %d bytes for a %d-byte name; the field name was not bounded",
			len(out), maxCensusNameBytes)
	}
}

// TestCensusMeta_NeverBreaksADecode pins, through the real decode, that the probe never
// contributes an error: every call site drops the frame on one.
func TestCensusMeta_NeverBreaksADecode(t *testing.T) {
	resetCensus(t)
	for name, frame := range map[string]string{
		"unknown field":     `{"content":{"type":"text","text":"hi"},"_meta":{"kiro":{"brandNew":1}}}`,
		"null meta":         `{"content":{"type":"text","text":"hi"},"_meta":null}`,
		"null kiro":         `{"content":{"type":"text","text":"hi"},"_meta":{"kiro":null}}`,
		"kiro is a string":  `{"content":{"type":"text","text":"hi"},"_meta":{"kiro":"nope"}}`,
		"kiro is an array":  `{"content":{"type":"text","text":"hi"},"_meta":{"kiro":[1,2]}}`,
		"empty kiro object": `{"content":{"type":"text","text":"hi"},"_meta":{"kiro":{}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			var chunk acpChunkWire
			err := json.Unmarshal([]byte(frame), &chunk)
			// A wrongly-typed block is the caller's decode error; the probe must never ADD one.
			if err != nil && !strings.Contains(name, "string") && !strings.Contains(name, "array") {
				t.Fatalf("decode failed: %v", err)
			}
			if err == nil && chunk.Content.Text != "hi" {
				t.Errorf("text = %q, want the frame decoded normally", chunk.Content.Text)
			}
		})
	}
}

// TestCensusMeteringUnit_ReportsAnUnsummedUnit pins the one VALUE report: an unrecognised
// unit is otherwise silently dropped from the spend total.
func TestCensusMeteringUnit_ReportsAnUnsummedUnit(t *testing.T) {
	resetCensus(t)
	var logbuf bytes.Buffer
	captureSlog(t, &logbuf)

	censusMeteringUnit("cacheRead")
	censusMeteringUnit("cacheRead")
	censusMeteringUnit(meteringUnitCredit)
	censusMeteringUnit("")

	out := logbuf.String()
	if n := strings.Count(out, "UNKNOWN metering unit"); n != 1 {
		t.Errorf("reported %d times, want 1 (once per process per label): %s", n, out)
	}
	if !strings.Contains(out, "cacheRead") {
		t.Errorf("the report does not name the unit, which is the whole finding: %s", out)
	}
	if strings.Contains(out, "unit=credit") {
		t.Errorf("reported the unit that IS summed: %s", out)
	}
}

// TestKnownKeysOf_CoversTheWholeWireBlock pins the derived set against its two carriers,
// catching a missed field or a failed lowercase in the walk.
func TestKnownKeysOf_CoversTheWholeWireBlock(t *testing.T) {
	cases := map[string]struct {
		typ  reflect.Type
		want []string
	}{
		"_meta.kiro": {
			typ: reflect.TypeFor[acpKiroBlockShadow](),
			want: []string{
				"refusal", "checkpoint", "disclosedcontext", "policydenial", "kind",
				"agentsubtaskid", "replayid", "usermessagetag", "messageid", "timestamp",
				"notification", "workflow", "hookask",
			},
		},
		"session_info_update._meta.kiro": {
			typ: reflect.TypeFor[sessionInfoKiroShadow](),
			want: []string{
				"summarization", "usagepercentage", "workflow", "contextusage", "focus", "hook",
				"messageids", "messageid", "content", "notificationseverity", "kind",
				"promptturnsummaries", "elapsedtime",
			},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := knownKeysOf(tc.typ)
			for _, key := range tc.want {
				if _, ok := got[key]; !ok {
					// Report the whole set once rather than per missing key.
					t.Errorf("derived key set is missing %q; keys=%v", key, sortedKeys(got))
				}
			}
			for key := range got {
				if key != strings.ToLower(key) {
					t.Errorf("derived key %q is not lowercased; encoding/json matches members case-insensitively", key)
				}
			}
		})
	}
}

func sortedKeys(m map[string]struct{}) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// TestJSONKindOf names every shape a member can take: the type is a report's whole payload.
func TestJSONKindOf(t *testing.T) {
	cases := map[string]string{
		`{"a":1}`:  "object",
		`[1,2]`:    "array",
		`"text"`:   "string",
		`true`:     "bool",
		`false`:    "bool",
		`null`:     "null",
		`42`:       "number",
		`-1.5e3`:   "number",
		"  \n\t{}": "object",
		``:         "empty",
	}
	for raw, want := range cases {
		if got := jsonKindOf(json.RawMessage(raw)); got != want {
			t.Errorf("jsonKindOf(%q) = %q, want %q", raw, got, want)
		}
	}
}

// TestSessionInfoUpdate_CensusRunsOnTheRealFrame pins that the probe fires through the
// ordinary handler, not only when called directly.
func TestSessionInfoUpdate_CensusRunsOnTheRealFrame(t *testing.T) {
	resetCensus(t)
	var logbuf bytes.Buffer
	captureSlog(t, &logbuf)

	deps, _ := newEventCaptureDeps()
	tr := New(rolesOf(deps))
	tr.HandleSessionInfoUpdate(t.Context(), marotte.ChatID("c1"), mustJSON(t, map[string]any{
		"_meta": map[string]any{"kiro": map[string]any{
			"kind": "turn_end", "brandNewBlock": map[string]any{"x": 1},
		}},
	}), FrameAttribution{})

	out := logbuf.String()
	if !strings.Contains(out, "UNKNOWN _meta.kiro field") {
		t.Errorf("the census did not run on a real session_info_update: %s", out)
	}
	if !strings.Contains(out, "type=object") {
		t.Errorf("the report does not name the new member's type: %s", out)
	}
}

// TestPlanApproval_CensusIsQuiet pins the declines for a plan approval's members (kiro-cli 2.32.0's
// shape): the ask's `workflowPlan` and its pending_interaction's flat `_meta` copy of it.
func TestPlanApproval_CensusIsQuiet(t *testing.T) {
	plan := map[string]any{
		"workflowId": "wf_1", "kind": "launch", "workflowRef": "generated://plan",
		"steps": []map[string]any{{"id": "build", "type": "step"}},
	}
	for name, deliver := range map[string]func(t *testing.T, tr *Translator){
		"the permission ask": func(t *testing.T, tr *Translator) {
			id := int64(4)
			tr.HandlePermissionRequest(t.Context(), "c1", nopOrigin{}, &marotte.RPCResponse{ID: &id, Params: mustJSON(t, map[string]any{
				"sessionId": "s",
				"toolCall": map[string]any{
					"toolCallId": "tc", "status": "pending", "title": "Add 1 workflow steps to wf_1",
					"content": []map[string]any{{"type": "content", "content": map[string]any{"type": "text", "text": "1. build"}}},
				},
				"options": []map[string]any{{"optionId": "allow", "name": "Allow", "kind": "allow_once"}},
				"_meta": map[string]any{"kiro": map[string]any{
					"toolId": "update_workflow", "workflowPlan": plan, "consentRound": 1,
					"consent": map[string]any{"capability": "workflow", "resource": "replace_remaining"},
				}},
			})})
		},
		"its pending_interaction update": func(t *testing.T, tr *Translator) {
			planMeta := map[string]any{"kiro": map[string]any{"workflowPlan": plan}}
			tr.HandleSessionInfoUpdate(t.Context(), "c1", mustJSON(t, map[string]any{
				"_meta": map[string]any{"kiro": map[string]any{
					"kind": "pending_interaction", "toolCallId": "tc", "interactionType": "tool_approval",
					"question": "Add 1 workflow steps to wf_1", "options": []any{}, "_meta": planMeta,
					"pendingInteraction": map[string]any{
						"toolCallId": "tc", "interactionType": "tool_approval",
						"question": "Add 1 workflow steps to wf_1", "options": []any{}, "_meta": planMeta,
					},
				}},
			}), FrameAttribution{})
		},
	} {
		t.Run(name, func(t *testing.T) {
			resetCensus(t)
			var logbuf bytes.Buffer
			captureSlog(t, &logbuf)
			deps, _ := newEventCaptureDeps()
			deliver(t, New(rolesOf(deps)))
			if out := logbuf.String(); strings.Contains(out, "UNKNOWN") {
				t.Errorf("a plan approval reported a member marotte declines: %s", out)
			}
		})
	}
}

// TestKnownKeys_IsCachedPerType pins by identity that the cache returns the SAME map:
// agent_message_chunk arrives per token.
func TestKnownKeys_IsCachedPerType(t *testing.T) {
	first := knownKeys(reflect.TypeFor[acpKiroBlockShadow]())
	second := knownKeys(reflect.TypeFor[acpKiroBlockShadow]())
	if len(first) == 0 {
		t.Fatal("derived no keys at all")
	}
	// Go forbids comparing maps, so compare reflect.ValueOf pointers.
	if reflect.ValueOf(first).Pointer() != reflect.ValueOf(second).Pointer() {
		t.Error("knownKeys rebuilt the set; the walk and its allocation run per frame")
	}
}

// TestCensusMeta_DoesNotMutateTheCachedSet pins that one caller's declined list does not
// leak into the shared cached set.
func TestCensusMeta_DoesNotMutateTheCachedSet(t *testing.T) {
	resetCensus(t)
	var logbuf bytes.Buffer
	captureSlog(t, &logbuf)

	typ := reflect.TypeFor[acpKiroBlockShadow]()
	before := len(knownKeys(typ))

	censusMeta("_meta.kiro", json.RawMessage(`{"preview":1}`), typ, "preview")

	if after := len(knownKeys(typ)); after != before {
		t.Errorf("the shared key set grew from %d to %d; a declined name leaked into it",
			before, after)
	}
	// The decline still has to work, or the test above passes for the wrong reason.
	if strings.Contains(logbuf.String(), "UNKNOWN") {
		t.Errorf("the declined name was reported: %s", logbuf.String())
	}
}

// BenchmarkCensusMeta prices the probe on the streaming hot path; run with -benchmem.
func BenchmarkCensusMeta(b *testing.B) {
	raw := json.RawMessage(`{"kind":"agent-subtask","agentSubtaskId":"s-1",` +
		`"messageId":"m-1-say","timestamp":"2026-08-21T10:00:00.000Z"}`)
	typ := reflect.TypeFor[acpKiroBlockShadow]()
	b.ReportAllocs()
	for b.Loop() {
		censusMeta("_meta.kiro", raw, typ, "preview")
	}
}

// TestToolCall_CensusIsQuietOnKASIdentityKeys pins that serverName is read and toolOrigin
// declined on a tool_call's _meta.kiro.
func TestToolCall_CensusIsQuietOnKASIdentityKeys(t *testing.T) {
	resetCensus(t)
	var logbuf bytes.Buffer
	captureSlog(t, &logbuf)
	var tc acpToolCallWire
	if err := json.Unmarshal(mustJSON(t, map[string]any{
		"toolCallId": "tc", "title": "@probe/echo_text", "kind": "other",
		"_meta": map[string]any{"kiro": map[string]any{"serverName": "probe", "toolOrigin": "default"}},
	}), &tc); err != nil {
		t.Fatalf("decode tool_call: %v", err)
	}
	if out := logbuf.String(); strings.Contains(out, "UNKNOWN _meta.kiro field") {
		t.Errorf("a tool_call carrying KAS's identity keys reported a member: %s", out)
	}
}

// A sub-agent result's stopReason is read, so the census stays quiet on it.
func TestToolCallUpdate_CensusIsQuietOnASubAgentStop(t *testing.T) {
	resetCensus(t)
	var logbuf bytes.Buffer
	captureSlog(t, &logbuf)
	var tu acpToolCallUpdateWire
	if err := json.Unmarshal(mustJSON(t, map[string]any{
		"toolCallId": "tc", "status": "completed",
		"_meta": map[string]any{"kiro": map[string]any{"stopReason": "max_turn_requests"}},
	}), &tu); err != nil {
		t.Fatalf("decode tool_call_update: %v", err)
	}
	if out := logbuf.String(); strings.Contains(out, "UNKNOWN _meta.kiro field") {
		t.Errorf("a sub-agent stop reported a member: %s", out)
	}
}

// KAS echoes a caller prompt's callerLabel on its user_message_chunk; marotte sent the key, so the
// census stays quiet on it.
func TestUserMessageChunk_CensusIsQuietOnTheCallerLabel(t *testing.T) {
	resetCensus(t)
	var logbuf bytes.Buffer
	captureSlog(t, &logbuf)
	var u struct {
		Meta acpKiroMeta `json:"_meta"`
	}
	if err := json.Unmarshal(mustJSON(t, map[string]any{
		"sessionUpdate": "user_message_chunk",
		"content":       map[string]any{"type": "text", "text": "1 new"},
		"_meta":         map[string]any{"kiro": map[string]any{"callerLabel": "grelot", "userMessageTag": "t-1"}},
	}), &u); err != nil {
		t.Fatalf("decode user_message_chunk: %v", err)
	}
	if out := logbuf.String(); strings.Contains(out, "UNKNOWN _meta.kiro field") {
		t.Errorf("a user_message_chunk carrying callerLabel reported a member: %s", out)
	}
}

func updateParams(t *testing.T, kind string) json.RawMessage {
	t.Helper()
	return mustJSON(t, map[string]any{"sessionId": "s", "update": map[string]any{"sessionUpdate": kind}})
}

func TestCensusUpdateKind_ReportsAnUnnamedKindOnce(t *testing.T) {
	resetCensus(t)
	var logbuf bytes.Buffer
	captureSlog(t, &logbuf)

	for range 2 {
		if _, base, ok := DecodeSessionUpdate(updateParams(t, "plan_update")); !ok || base.Kind != "plan_update" {
			t.Fatalf("DecodeSessionUpdate(plan_update) = %q, %v; want the kind decoded", base.Kind, ok)
		}
	}

	out := logbuf.String()
	if n := strings.Count(out, "UNKNOWN session/update kind"); n != 1 {
		t.Errorf("reported %d times for 2 identical frames, want 1: %s", n, out)
	}
	if !strings.Contains(out, "kind=plan_update") || !strings.Contains(out, "level=WARN") {
		t.Errorf("the report is not a Warn naming the kind: %s", out)
	}
}

// declaredUpdateKinds reads every ACPUpdateKind constant from its declaration, so a kind
// added there without joining knownUpdateKinds fails here.
func declaredUpdateKinds(t *testing.T) []string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "../marotte/domain_chat.go", nil, 0)
	if err != nil {
		t.Fatalf("parse the ACPUpdateKind declaration: %v", err)
	}
	var kinds []string
	ast.Inspect(file, func(node ast.Node) bool {
		spec, ok := node.(*ast.ValueSpec)
		if !ok || len(spec.Values) != 1 {
			return true
		}
		if ident, isIdent := spec.Type.(*ast.Ident); !isIdent || ident.Name != "ACPUpdateKind" {
			return true
		}
		lit, isLit := spec.Values[0].(*ast.BasicLit)
		if !isLit || lit.Kind != token.STRING {
			return true
		}
		kind, unquoteErr := strconv.Unquote(lit.Value)
		if unquoteErr != nil {
			t.Fatalf("decode ACPUpdateKind %s: %v", lit.Value, unquoteErr)
		}
		kinds = append(kinds, kind)
		return true
	})
	if len(kinds) < 10 {
		t.Fatalf("found %d ACPUpdateKind constants, want at least 10; the declaration moved", len(kinds))
	}
	return kinds
}

func TestCensusUpdateKind_NamedKindsAreQuiet(t *testing.T) {
	resetCensus(t)
	var logbuf bytes.Buffer
	captureSlog(t, &logbuf)

	// user_message_chunk is the live door's deliberate drop, so it arrives on every chat.
	for _, kind := range append(declaredUpdateKinds(t), "user_message_chunk") {
		if _, _, ok := DecodeSessionUpdate(updateParams(t, kind)); !ok {
			t.Errorf("DecodeSessionUpdate(%q) refused a named kind", kind)
		}
	}
	if out := logbuf.String(); strings.Contains(out, "wire census") {
		t.Errorf("a named kind reached the census: %s", out)
	}
}

func TestDecodeSessionUpdate_ReportsAnUndecodableFrameOnce(t *testing.T) {
	resetCensus(t)
	var logbuf bytes.Buffer
	captureSlog(t, &logbuf)

	frames := map[string]string{
		undecodableEnvelope: `not json`,
		undecodableUpdate:   `{"update":"x"}`,
		undecodableKind:     `{"update":{}}`,
	}
	for range 2 {
		for class, params := range frames {
			if _, _, ok := DecodeSessionUpdate(json.RawMessage(params)); ok {
				t.Errorf("DecodeSessionUpdate(%s) = ok, want the %s class refused", params, class)
			}
		}
	}

	out := logbuf.String()
	for class := range frames {
		if n := strings.Count(out, "part="+class+"\n"); n != 1 {
			t.Errorf("class %s reported %d times for 2 frames, want 1: %s", class, n, out)
		}
	}
	if n := strings.Count(out, "UNDECODABLE session/update frame"); n != len(frames) {
		t.Errorf("logged %d undecodable reports, want %d: %s", n, len(frames), out)
	}
}

func TestDecodeSessionUpdate_AnAbsentUpdateIsAnEnvelopeFault(t *testing.T) {
	resetCensus(t)
	var logbuf bytes.Buffer
	captureSlog(t, &logbuf)

	if _, _, ok := DecodeSessionUpdate(json.RawMessage(`{"sessionId":"s"}`)); ok {
		t.Error("an envelope with no update decoded")
	}
	if out := logbuf.String(); !strings.Contains(out, "part="+undecodableEnvelope) {
		t.Errorf("an absent update was not reported as an envelope fault: %s", out)
	}
}

// A sanitized kind cannot forge a second record, and the cap bounds the line.
func TestCensusUpdateKind_SanitizesTheKind(t *testing.T) {
	resetCensus(t)
	var logbuf bytes.Buffer
	captureSlog(t, &logbuf)

	kind := "evil\nlevel=ERROR msg=forged " + strings.Repeat("x", 200)
	DecodeSessionUpdate(updateParams(t, kind))

	out := logbuf.String()
	if !strings.Contains(out, "UNKNOWN session/update kind") {
		t.Fatalf("the kind was not reported at all: %s", out)
	}
	// slog's TextHandler escapes a raw newline itself; textsafe makes it a space.
	if strings.Contains(out, `\n`) || strings.Count(out, "\n") != 1 {
		t.Errorf("an unsanitized newline reached the log: %q", out)
	}
	_, logged, found := strings.Cut(strings.TrimSpace(out), "kind=")
	if !found {
		t.Fatalf("no kind attribute: %s", out)
	}
	if got, err := strconv.Unquote(logged); err == nil {
		logged = got
	}
	// textsafe appends its "..." cut marker outside the cap.
	if limit := maxCensusNameBytes + len("..."); len(logged) > limit {
		t.Errorf("kind attribute is %d bytes, want at most %d: %q", len(logged), limit, logged)
	}
}

func TestCensusUpdateKind_HonoursTheBudgetLatch(t *testing.T) {
	resetCensus(t)
	for i := range maxCensusKeys {
		census.claim("filler-" + strconv.Itoa(i))
	}
	var logbuf bytes.Buffer
	captureSlog(t, &logbuf)

	DecodeSessionUpdate(updateParams(t, "latched_kind"))
	DecodeSessionUpdate(updateParams(t, "latched_kind_2"))
	DecodeSessionUpdate(json.RawMessage(`not json`))

	out := logbuf.String()
	if strings.Contains(out, "UNKNOWN") || strings.Contains(out, "UNDECODABLE") {
		t.Errorf("a full ledger still reported: %s", out)
	}
	if !census.disabled() {
		t.Error("the claim past the cap did not latch the ledger off")
	}
}

// A sub-kind KAS emits per turn must not write one Warn per frame, while a known kind keeps its Debug trace.
func TestLogUnconsumedInfoKind_WarnsOncePerUnknownKind(t *testing.T) {
	resetCensus(t)
	var logbuf bytes.Buffer
	captureSlog(t, &logbuf)

	for range 3 {
		logUnconsumedInfoKind("c1", "quantum_entanglement_update")
		logUnconsumedInfoKind("c1", "recap")
	}

	out := logbuf.String()
	if n := strings.Count(out, "kind=quantum_entanglement_update"); n != 1 {
		t.Errorf("an unknown kind was logged %d times for 3 frames, want 1: %s", n, out)
	}
	if !strings.Contains(out, "level=WARN") {
		t.Errorf("the unknown kind was not reported at Warn: %s", out)
	}
	if n := strings.Count(out, "level=DEBUG msg=\"session_info_update: known kind"); n != 3 {
		t.Errorf("a known kind logged %d Debug lines for 3 frames, want 3: %s", n, out)
	}
}
