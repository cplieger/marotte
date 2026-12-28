package agent

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
)

// TestUnattendedBudget_MatchesTheDisclaimer pins a cross-language constant: Settings promises the budget in words, in
// the Unattended Bot turns hint of static/index.html. Change both.
func TestUnattendedBudget_MatchesTheDisclaimer(t *testing.T) {
	t.Parallel()
	const disclaimerMinutes = 3
	if unattendedApprovalBudget != disclaimerMinutes*time.Minute {
		t.Errorf("unattendedApprovalBudget = %v, but Settings tells the user %d minutes; "+
			"update the Unattended Bot turns hint in static/index.html to match",
			unattendedApprovalBudget, disclaimerMinutes)
	}
}

// shownName is an ask's name as the floor's log line shows it, its two fields side by side.
func shownName(params string) string {
	n := decodeAsk([]byte(params)).name()
	if n.subject == "" {
		return n.tool
	}
	return n.tool + " (" + n.subject + ")"
}

// TestPermissionAskName_PrefersTheMachineAuthoredName walks the six backend ask shapes; a gate on toolId
// would blank five of them.
func TestPermissionAskName_PrefersTheMachineAuthoredName(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		params string
		want   string
	}{
		"tool approval names the tool id, not the model's title": {
			params: `{"toolCall":{"title":"Run a helpful command","kind":"execute"},
				"_meta":{"kiro":{"toolId":"execute_bash","command":"ls"}}}`,
			want: "execute_bash",
		},
		"hook approval names the hook": {
			params: `{"toolCall":{"title":"pre-commit"},"_meta":{"kiro":{"hookName":"lint","command":"make lint"}}}`,
			want:   "lint",
		},
		"turn approval gets marotte's own name": {
			// KAS's literal "Review changes" tells an operator nothing.
			params: `{"toolCall":{"title":"Review changes"},"_meta":{"kiro":{"askKind":"turn_approval","executionId":"e1"}}}`,
			want:   turnApprovalName,
		},
		"no _meta at all falls back to the title": {
			// Three of the six carry no _meta, so the title is all there is.
			params: `{"toolCall":{"title":"Allow this hook to run?","kind":"other"}}`,
			want:   "Allow this hook to run?",
		},
		"an untitled request falls back to the kind": {
			params: `{"toolCall":{"kind":"edit"}}`,
			want:   "edit",
		},
		"an undecodable request is nameless": {
			params: `{"toolCall":[]}`,
			want:   "",
		},
		"a wrong-typed title keeps the tool id": {
			params: `{"toolCall":{"title":7},"_meta":{"kiro":{"toolId":"execute_bash"}}}`,
			want:   "execute_bash",
		},
		"a wrong-typed hook name falls back to the title": {
			params: `{"toolCall":{"title":"pre-commit"},"_meta":{"kiro":{"hookName":7,"command":"make lint"}}}`,
			want:   "pre-commit",
		},
		// The capability that did not decode may be the shell's, whose resource is the command line.
		"an ask with a field that did not decode names no subject": {
			params: `{"_meta":{"kiro":{"toolId":"execute_bash",
				"consent":{"capability":7,"resource":"curl -H 'Authorization: Bearer s3cret' x"}}}}`,
			want: "execute_bash",
		},
		"a Power ask names the Power tool it asks about": {
			params: `{"toolCall":{"title":"@github/github/create_pr"},"_meta":{"kiro":{"toolId":"kiro_powers",
				"consent":{"capability":"power","resource":"github/github/create_pr"}}}}`,
			want: "kiro_powers (github/github/create_pr)",
		},
		"a compound ask names the part it is about": {
			params: `{"_meta":{"kiro":{"toolId":"fs_write",
				"consent":{"capability":"fs_write","resource":"/workspace","triggeringResource":"/workspace/a.go"}}}}`,
			want: "fs_write (/workspace/a.go)",
		},
		"a shell ask keeps the tool name alone": {
			params: `{"_meta":{"kiro":{"toolId":"execute_bash",
				"consent":{"capability":"shell","resource":"curl -H 'Authorization: Bearer s3cret' x"}}}}`,
			want: "execute_bash",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := shownName(tc.params); got != tc.want {
				t.Errorf("name() = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestPermissionAskName_KeepsCredentialsOutOfTheLog pins that a URL subject (an MCP server or a fetch target)
// loses the userinfo, query and fragment that carry its token before it is logged.
func TestPermissionAskName_KeepsCredentialsOutOfTheLog(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		resource string
		want     string
	}{
		"a token in the query is dropped": {
			resource: "https://mcp.example.com/sse?token=s3cret&x=1",
			want:     "https://mcp.example.com/sse",
		},
		"userinfo and fragment are dropped": {
			resource: "https://user:s3cret@mcp.example.com/sse#s3cret",
			want:     "https://mcp.example.com/sse",
		},
		"a URL that does not parse is dropped whole": {
			resource: "https://user:s3cret@mcp.example.com/%zz",
			want:     "",
		},
		"a clean URL is byte-identical": {
			resource: "HTTPS://mcp.example.com/sse",
			want:     "HTTPS://mcp.example.com/sse",
		},
		"a path is not a URL": {
			resource: "/workspace/a.go?keep",
			want:     "/workspace/a.go?keep",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			params := `{"_meta":{"kiro":{"toolId":"web_fetch","consent":{"capability":"web_fetch","resource":` +
				jsonString(tc.resource) + `}}}}`
			got := decodeAsk([]byte(params)).name()
			if got.subject != tc.want {
				t.Errorf("name().subject = %q, want %q", got.subject, tc.want)
			}
			if strings.Contains(got.tool, "s3cret") {
				t.Errorf("name().tool = %q carries the credential into the log", got.tool)
			}
		})
	}
}

// TestPermissionAskName_DefusesTheModelsTitle pins that the model composes the title, so a poisoned file can put a
// bidi override in the log an operator reads.
func TestPermissionAskName_DefusesTheModelsTitle(t *testing.T) {
	t.Parallel()

	// Renders as a harmless find while asking to approve `rm -rf /workspace`.
	const title = "Run \u202ednuof-emaN- ecapskrow/ fr- mr\u202c"

	t.Run("a bidi override cannot reach the log", func(t *testing.T) {
		t.Parallel()
		got := shownName(`{"toolCall":{"title":` + jsonString(title) + `}}`)
		for _, r := range []rune{'\u202e', '\u202c'} {
			if strings.ContainsRune(got, r) {
				t.Errorf("name() = %q still carries U+%04X; the log can name a "+
					"different tool than the one that was refused", got, r)
			}
		}
	})

	t.Run("a bidi override in the subject cannot reach the log", func(t *testing.T) {
		t.Parallel()
		// A Power subject comes from the model's kiro_powers arguments.
		got := shownName(`{"_meta":{"kiro":{"toolId":"kiro_powers",
			"consent":{"capability":"power","resource":` + jsonString(title) + `}}}}`)
		for _, r := range []rune{'\u202e', '\u202c'} {
			if strings.ContainsRune(got, r) {
				t.Errorf("name() = %q still carries U+%04X from the subject", got, r)
			}
		}
	})

	t.Run("an unbounded title is capped", func(t *testing.T) {
		t.Parallel()
		// The truncation marker rides outside the cap.
		const ceiling = maxToolNameBytes + len("...")
		got := decodeAsk([]byte(`{"toolCall":{"title":"` + strings.Repeat("a", 4096) + `"}}`)).name().tool
		if len(got) > ceiling {
			t.Errorf("name().tool is %d bytes, want at most %d: this value is "+
				"written to the log on every refusal",
				len(got), ceiling)
		}
		if !strings.HasSuffix(got, "...") {
			t.Errorf("a truncated name = %q, want the truncation marked so the line does not read "+
				"as a complete name", got)
		}
	})

	t.Run("a legitimate name is byte-identical", func(t *testing.T) {
		t.Parallel()
		// The sanitizer replaces rather than deletes, so ordinary names pass unchanged.
		for _, want := range []string{"execute_bash", "fs_write", "Modifier le fichier", "ファイルを書く"} {
			got := decodeAsk([]byte(`{"toolCall":{"title":` + jsonString(want) + `}}`)).name().tool
			if got != want {
				t.Errorf("name(%q).tool = %q, want it unchanged", want, got)
			}
		}
	})
}

// TestOptionID_MatchesTheKindExactly pins that a prefix match would pick a persisting `_always` kind and turn one
// unattended refusal into a standing rule.
func TestOptionID_MatchesTheKindExactly(t *testing.T) {
	t.Parallel()
	// All four kinds, as a persistable ask advertises.
	const persistable = `{"options":[
		{"optionId":"accept","kind":"allow_once"},
		{"optionId":"always-accept","kind":"allow_always"},
		{"optionId":"reject","kind":"reject_once"},
		{"optionId":"always-reject","kind":"reject_always"}]}`

	if got := decodeAsk([]byte(persistable)).optionID(optionKindRejectOnce); got != "reject" {
		t.Errorf("optionID(reject_once) = %q, want %q", got, "reject")
	}
	if got := decodeAsk([]byte(persistable)).optionID(optionKindAllowOnce); got != "accept" {
		t.Errorf("optionID(allow_once) = %q, want %q", got, "accept")
	}
	// The kind is matched and the id echoed; confusing them answers with an unoffered choice.
	if got := decodeAsk([]byte(persistable)).optionID("reject"); got != "" {
		t.Errorf("optionID(%q) = %q, want no match: the kind is matched, never the id",
			"reject", got)
	}
	// Only the persistent twin advertised: exact match declines and the caller falls back to cancelled.
	const persistentOnly = `{"options":[{"optionId":"always-reject","kind":"reject_always"},
		{"optionId":"always-accept","kind":"allow_always"}]}`
	for _, kind := range []string{optionKindRejectOnce, optionKindAllowOnce} {
		if got := decodeAsk([]byte(persistentOnly)).optionID(kind); got != "" {
			t.Errorf("optionID(%q) = %q against a request advertising only the persistent "+
				"twins; selecting that makes the backend write a standing rule nobody asked for",
				kind, got)
		}
	}
	// Only the one-shot pair: the twins yield nothing.
	const oneShot = `{"options":[{"optionId":"accept","kind":"allow_once"},{"optionId":"reject","kind":"reject_once"}]}`
	for _, kind := range []string{"allow_always", "reject_always"} {
		if got := decodeAsk([]byte(oneShot)).optionID(kind); got != "" {
			t.Errorf("optionID(%q) = %q on a non-persistable ask, want none", kind, got)
		}
	}
	if got := decodeAsk([]byte(`{"options":[]}`)).optionID(optionKindRejectOnce); got != "" {
		t.Errorf("optionID on an empty option list = %q, want none", got)
	}
	if got := decodeAsk([]byte(`{"options":42}`)).optionID(optionKindRejectOnce); got != "" {
		t.Errorf("optionID on undecodable params = %q, want none", got)
	}
	// One option that did not decode leaves the others offered; its own empty id is never picked.
	const oneMalformed = `{"options":[{"optionId":7,"kind":"allow_always"},{"optionId":"reject","kind":"reject_once"},` +
		`{"optionId":["x"],"kind":"allow_once"}]}`
	if got := decodeAsk([]byte(oneMalformed)).optionID(optionKindRejectOnce); got != "reject" {
		t.Errorf("optionID(reject_once) beside a malformed option = %q, want %q", got, "reject")
	}
	if got := decodeAsk([]byte(oneMalformed)).optionID(optionKindAllowOnce); got != "" {
		t.Errorf("optionID(allow_once) = %q, want none: that option's id did not decode", got)
	}
}

// noticeSteer is one _session/steer the engine lane received, and whether the ask was already answered then.
type noticeSteer struct {
	session, message string
	afterAnswer      bool
}

// recordNoticeSteers records every _session/steer on h's engine lane, answering it queued, and whether br had
// answered the ask by then.
func recordNoticeSteers(t *testing.T, h *Runtime, br *respondingBridge) func() []noticeSteer {
	t.Helper()
	var mu sync.Mutex
	var got []noticeSteer
	fakeSourceOf(t, h).lane.setOnCall(func(method string, p map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool) {
		if method != marotte.MethodSessionSteer {
			return nil, nil, false
		}
		br.respMu.Lock()
		answered := br.response.result != nil
		br.respMu.Unlock()
		session, _ := p[marotte.KeySessionID].(marotte.SessionID)
		message, _ := p["message"].(string)
		mu.Lock()
		got = append(got, noticeSteer{session: string(session), message: message, afterAnswer: answered})
		mu.Unlock()
		return json.RawMessage(`{"queued":true}`), nil, true
	})
	return func() []noticeSteer {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(got)
	}
}

// wantNoticeSteer checks s is a system notification to session, carrying note, sent before the ask's answer.
func wantNoticeSteer(t *testing.T, s noticeSteer, session, note string) {
	t.Helper()
	const lead = "[notification/warning] No person answered your update_workflow plan approval"
	if s.session != session || !strings.HasPrefix(s.message, lead) || !strings.Contains(s.message, note) {
		t.Errorf("notice = (%q, %q), want one to %q starting %q and carrying %q", s.session, s.message, session, lead, note)
	}
	if s.afterAnswer {
		t.Error("the notice was steered after the refusal, so the model resumed before KAS held it")
	}
}

// A plan approval's refusal goes out with no note, since KAS would hand it to the next plan as the user's
// correction; the note becomes the answer's notice. Every other answer keeps its note in the answer, or has none.
func TestDecideUnattended_APlanRefusalCarriesItsNoteAsANotice(t *testing.T) {
	t.Parallel()
	const (
		both     = `"options":[{"optionId":"accept","kind":"allow_once"},{"optionId":"reject","kind":"reject_once"}]`
		planMeta = `"_meta":{"kiro":{"toolId":"update_workflow","workflowPlan":{"kind":"launch"}}}`
		note     = "nobody watched"
	)
	for _, tc := range []struct {
		name, params, wantOpt, wantReason, wantNotice string
		approve                                       bool
	}{
		{name: "plan_refused", params: `{` + both + `,` + planMeta + `}`, wantOpt: "reject", wantNotice: note},
		{name: "plan_approved", params: `{` + both + `,` + planMeta + `}`, approve: true, wantOpt: "accept"},
		{name: "shell_refused", params: `{` + both + `,"_meta":{"kiro":{"toolId":"execute_bash"}}}`, wantOpt: "reject", wantReason: note},
		{name: "shell_without_reject", params: `{"options":[{"optionId":"accept","kind":"allow_once"},{"optionId":"never","kind":"reject_always"}],"_meta":{"kiro":{"toolId":"execute_bash"}}}`},
		{name: "plan_without_reject", params: `{"options":[{"optionId":"accept","kind":"allow_once"}],` + planMeta + `}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := decideUnattended("c1", json.RawMessage(tc.params), tc.approve, false, false, note)
			if a.outcome.Outcome.OptionID != tc.wantOpt {
				t.Errorf("optionId = %q, want %q", a.outcome.Outcome.OptionID, tc.wantOpt)
			}
			if got := rejectionReasonOf(a.outcome); got != tc.wantReason {
				t.Errorf("rejectionReason = %q, want %q", got, tc.wantReason)
			}
			if a.notice != tc.wantNotice {
				t.Errorf("notice = %q, want %q", a.notice, tc.wantNotice)
			}
		})
	}
}

// With the switch on, an ask Kiro's safety check handed to a person is still refused. KAS stamps only a tripped
// breaker and an oversized action; under a delegated session every other implicit tool ask (a failed or timed-out
// check, a sensitive path) reaches the floor unstamped and is refused too.
func TestDecideUnattended_RefusesAClassifierHandedAsk(t *testing.T) {
	t.Parallel()
	const implicitWrite = `{"toolId":"fs_write","consent":{"askType":"implicit","capability":"fs_write"}}`
	for _, tc := range []struct {
		name, kiro string
		delegated  bool
		wantOption string
		wantAsker  refusedAsk
	}{
		{name: "handed_over", kiro: `{"toolId":"fs_write","trustClassifier":{"decision":"prompt","reason":"Kiro's safety check flagged this"}}`, wantOption: "reject", wantAsker: askSafetyCheck},
		{name: "not_delegated_unstamped", kiro: implicitWrite, wantOption: "accept", wantAsker: askPolicy},
		{name: "delegated_implicit_unstamped", kiro: implicitWrite, delegated: true, wantOption: "reject", wantAsker: askSafetyCheck},
		{name: "delegated_undecodable_kiro_block", kiro: `{"toolId":"fs_write","consent":"implicit"}`, delegated: true, wantOption: "reject", wantAsker: askSafetyCheck},
		// An ask rule's ask is the policy's own, not one the safety check passed on.
		{name: "delegated_explicit_ask_rule", kiro: `{"toolId":"fs_write","consent":` + userAskRuleConsent + `}`, delegated: true, wantOption: "accept", wantAsker: askPolicy},
		// KAS never sends a workflow ask to the safety check, so a plan approval stays approvable.
		{name: "delegated_workflow_capability", kiro: `{"toolId":"update_workflow","consent":{"askType":"implicit","capability":"workflow"}}`, delegated: true, wantOption: "accept", wantAsker: askPolicy},
		{name: "delegated_turn_approval", kiro: `{"askKind":"turn_approval"}`, delegated: true, wantOption: "accept", wantAsker: askPolicy},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			params := json.RawMessage(`{` + untrustedOptions + `,"_meta":{"kiro":` + tc.kiro + `}}`)
			a := decideUnattended("c1", params, true, tc.delegated, false, "nobody watched")
			if got := a.outcome.Outcome.OptionID; got != tc.wantOption {
				t.Errorf("optionId = %q, want %q", got, tc.wantOption)
			}
			if got := askerOf(decodeAsk(params), tc.delegated, false); got != tc.wantAsker {
				t.Errorf("askerOf = %d, want %d", got, tc.wantAsker)
			}
		})
	}
}

// With the switch on, the CloudFormation check's enforce ask is still refused: it holds a change that breaks one of
// the account's safety rules, and "Allow anyway" with nobody watching would undo the block. The params are KAS's
// requestSafetyOverridePermission shape (toolCall {toolCallId "safety-override-<uuid>", status, title}) with the
// _meta.kiro stamp its ask record adds; the floor knows the ask by its askKind, whatever its tool call id and the
// engine's trust.
func TestDecideUnattended_RefusesTheCloudFormationBlock(t *testing.T) {
	t.Parallel()
	for name, toolCallID := range map[string]string{
		"kas_override_ask":            "safety-override-7b0f2c1e-9a4d-4c55-8f1e-2d6b3a9c0e11",
		"a_tool_call_id_of_any_shape": "tc-7",
	} {
		for _, untrusted := range []bool{false, true} {
			t.Run(name+"_untrusted_"+strconv.FormatBool(untrusted), func(t *testing.T) {
				t.Parallel()
				params := json.RawMessage(`{"sessionId":"sess_1",
					"toolCall":{"toolCallId":"` + toolCallID + `","status":"pending","title":"Deleting a stateful resource"},
					"options":[{"optionId":"reject","name":"Keep blocked","kind":"reject_once"},{"optionId":"accept","name":"Allow anyway","kind":"allow_once"}],
					"_meta":{"kiro":{"askId":"pr-1","askKind":"safety_override","requester":{"sessionId":"sess_1"}}}}`)
				a := decideUnattended("c1", params, true, false, untrusted, "nobody watched")
				if got := a.outcome.Outcome.OptionID; got != "reject" {
					t.Errorf("optionId = %q, want %q: a CloudFormation block was allowed with nobody watching", got, "reject")
				}
				if got := askerOf(decodeAsk(params), false, untrusted); got != askCloudFormation {
					t.Errorf("askerOf = %d, want the CloudFormation check (%d)", got, askCloudFormation)
				}
			})
		}
	}
}

// jsonString quotes s as a JSON literal, so a case can carry a bidi control readably.
func jsonString(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// An organization's rules (scope organization or administration) and Kiro's own asks (an ask rule at scope kiro, or
// an explicit ask no rule raised) need a person whatever the trust mode, and every other rule's ask is one a switch
// may answer. Under an untrusted engine a Kiro ask keeps the trust mode's reason, whose remedy is Settings → Workspace
// trust.
func TestAskerOf_ConsentScopes(t *testing.T) {
	t.Parallel()
	ruleAt := func(scope string) string {
		return `{"askType":"explicit","capability":"fs_write","matchedRule":{"capability":"fs_write","effect":"ask"},"scope":` +
			jsonString(scope) + `}`
	}
	for _, tc := range []struct {
		name, consent              string
		wantTrusted, wantUntrusted refusedAsk
	}{
		{name: "administration", consent: ruleAt("administration"), wantTrusted: askAdministrator, wantUntrusted: askAdministrator},
		{name: "organization", consent: ruleAt("organization"), wantTrusted: askAdministrator, wantUntrusted: askAdministrator},
		{name: "kiro", consent: ruleAt("kiro"), wantTrusted: askKiro, wantUntrusted: askUntrusted},
		{name: "user", consent: ruleAt("user"), wantTrusted: askPolicy, wantUntrusted: askUntrusted},
		{name: "workspace", consent: ruleAt("workspace"), wantTrusted: askPolicy, wantUntrusted: askUntrusted},
		{name: "agent", consent: ruleAt("agent"), wantTrusted: askPolicy, wantUntrusted: askUntrusted},
		{name: "session", consent: ruleAt("session"), wantTrusted: askPolicy, wantUntrusted: askUntrusted},
		{name: "no_rule_explicit", consent: `{"askType":"explicit","capability":"shell"}`, wantTrusted: askKiro, wantUntrusted: askUntrusted},
		{name: "null_rule_explicit", consent: `{"askType":"explicit","capability":"shell","matchedRule":null}`, wantTrusted: askKiro, wantUntrusted: askUntrusted},
		// KAS copies a rule with its effect, which is "ask" on the rule an explicit ask came from; any other value names
		// no rule that raised it.
		{name: "empty_rule_explicit", consent: `{"askType":"explicit","capability":"shell","matchedRule":{}}`, wantTrusted: askKiro, wantUntrusted: askUntrusted},
		{name: "string_rule_explicit", consent: `{"askType":"explicit","capability":"shell","matchedRule":"user"}`, wantTrusted: askKiro, wantUntrusted: askUntrusted},
		{name: "allow_rule_explicit", consent: `{"askType":"explicit","capability":"shell","matchedRule":{"capability":"shell","effect":"allow"}}`, wantTrusted: askKiro, wantUntrusted: askUntrusted},
		{name: "implicit", consent: `{"askType":"implicit","capability":"fs_write"}`, wantTrusted: askPolicy, wantUntrusted: askUntrusted},
		{name: "non_string_ask_type_managed", consent: `{"askType":5,"capability":"shell","scope":"organization"}`, wantTrusted: askAdministrator, wantUntrusted: askAdministrator},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			params := json.RawMessage(`{` + untrustedOptions + `,"_meta":{"kiro":{"toolId":"fs_write","consent":` + tc.consent + `}}}`)
			if got := askerOf(decodeAsk(params), false, false); got != tc.wantTrusted {
				t.Errorf("askerOf(trusted) = %d, want %d", got, tc.wantTrusted)
			}
			if got := askerOf(decodeAsk(params), false, true); got != tc.wantUntrusted {
				t.Errorf("askerOf(untrusted) = %d, want %d", got, tc.wantUntrusted)
			}
		})
	}
}

// KAS's asks under an untrusted engine, a user rule's ask and a default ask, as the floor receives them.
const (
	untrustedOptions   = `"options":[{"optionId":"accept","kind":"allow_once"},{"optionId":"reject","kind":"reject_once"}]`
	untrustedShellAsk  = `{` + untrustedOptions + `,"_meta":{"kiro":{"toolId":"execute_bash","consent":{"askType":"explicit","capability":"shell","resource":"ls","alwaysAllowUnavailableReason":"untrusted_workspace"}}}}`
	untrustedMCPAsk    = `{` + untrustedOptions + `,"_meta":{"kiro":{"toolId":"mcp_github_create_issue","consent":{"askType":"explicit","capability":"mcp","resource":"github/create_issue","alwaysAllowUnavailableReason":"untrusted_workspace"}}}}`
	untrustedPowerAsk  = `{` + untrustedOptions + `,"_meta":{"kiro":{"toolId":"kiro_powers","consent":{"askType":"explicit","capability":"power","resource":"github/github/create_pr","alwaysAllowUnavailableReason":"untrusted_workspace"}}}}`
	untrustedKiroWrite = `{` + untrustedOptions + `,"_meta":{"kiro":{"toolId":"fs_write","consent":{"askType":"explicit","capability":"fs_write","resource":"/config/home/.kiro/steering/notes.txt","alwaysAllowUnavailableReason":"untrusted_kiro_file",` +
		`"matchedRule":{"capability":"fs_write","effect":"ask"},"scope":"kiro","source":"kiro-scope:untrusted-kiro"}}}}`
	userRuleWriteAsk  = `{` + untrustedOptions + `,"_meta":{"kiro":{"toolId":"fs_write","consent":` + userAskRuleConsent + `}}}`
	defaultWriteAsk   = `{` + untrustedOptions + `,"_meta":{"kiro":{"toolId":"fs_write","consent":{"askType":"implicit","capability":"fs_write","resource":"/tmp/out.txt"}}}}`
	untrustedAdminAsk = `{` + untrustedOptions + `,"_meta":{"kiro":{"toolId":"execute_bash","consent":{"scope":"administration","capability":"shell"}}}}`
	orgRuleAsk        = `{` + untrustedOptions + `,"_meta":{"kiro":{"toolId":"execute_bash","consent":{"askType":"explicit","capability":"shell","scope":"organization","alwaysAllowUnavailableReason":"managed_rule"}}}}`
	// trustedKiroProtectedWrite is KAS's ask for a write to a file it loads or runs in later sessions, on a trusted
	// engine.
	trustedKiroProtectedWrite = `{` + untrustedOptions + `,"_meta":{"kiro":{"toolId":"fs_write","consent":{"askType":"explicit","capability":"fs_write","resource":"/workspace/.kiro/hooks/gate.json",` +
		`"matchedRule":{"capability":"fs_write","effect":"ask"},"scope":"kiro","source":"kiro-scope:protected-path","alwaysAllowUnavailableReason":"protected_path"}}}}`
	// userAskRuleConsent is the consent of a user's workspace ask rule: KAS copies the rule with its scope and source.
	userAskRuleConsent = `{"askType":"explicit","capability":"fs_write","resource":"/workspace/a.txt",` +
		`"matchedRule":{"capability":"fs_write","match":["a.txt"],"effect":"ask"},"scope":"workspace",` +
		`"source":"/w/permissions.yaml","alwaysAllowUnavailableReason":"ask_rule"}`
	// trustedDangerousDeleteAsk is KAS's fixed ask for a recursive delete of a folder that holds the home folder. No
	// rule raised it, so its consent names no matchedRule and no scope.
	trustedDangerousDeleteAsk = `{` + untrustedOptions + `,"_meta":{"kiro":{"toolId":"execute_bash","command":"rm -rf /config",` +
		`"consent":{"capability":"shell","resource":"rm -rf /config","askType":"explicit","persistableConsent":false,` +
		`"persistableConsentReason":"This command deletes ` + "`/config`" + ` and everything in it. That is a folder that holds your home folder. ` +
		`Kiro asks before every command like this. No allow rule and no saved answer approves it.",` +
		`"alwaysAllowUnavailableReason":"kiro_rule","workspaceRoot":"/workspace","scopes":[]},"askKind":"tool_call_approval"}}}`
	// trustedFailedCheckAsk is KAS's ask for a policy check that could not run with no rule on that capability.
	trustedFailedCheckAsk = `{` + untrustedOptions + `,"_meta":{"kiro":{"toolId":"fs_write","consent":{"capability":"fs_write",` +
		`"resource":"/workspace/a.txt","askType":"explicit","alwaysAllowUnavailableReason":"ask_rule","workspaceRoot":"/workspace",` +
		`"scopes":["session","workspace","user"]},"askKind":"tool_call_approval"}}}`
)

// markEngineUntrusted makes h's running engine one spawned with --workspace-trust=untrusted.
func markEngineUntrusted(h *Runtime) {
	h.engine.mu.Lock()
	h.engine.untrusted = true
	h.engine.mu.Unlock()
}

// Under an untrusted engine auto-approve answers no ask, since the mode's promise is that a person approves. An
// administrator ask keeps its own reason.
func TestDecideUnattended_AnUntrustedEngineApprovesNothing(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, params string
		untrusted    bool
		wantVerb     string
		wantAsker    refusedAsk
	}{
		{name: "shell", params: untrustedShellAsk, untrusted: true, wantVerb: outcomeRefused, wantAsker: askUntrusted},
		{name: "mcp", params: untrustedMCPAsk, untrusted: true, wantVerb: outcomeRefused, wantAsker: askUntrusted},
		{name: "power", params: untrustedPowerAsk, untrusted: true, wantVerb: outcomeRefused, wantAsker: askUntrusted},
		{name: "kiro_file_write", params: untrustedKiroWrite, untrusted: true, wantVerb: outcomeRefused, wantAsker: askUntrusted},
		{name: "user_rule_write", params: userRuleWriteAsk, untrusted: true, wantVerb: outcomeRefused, wantAsker: askUntrusted},
		{name: "default_write", params: defaultWriteAsk, untrusted: true, wantVerb: outcomeRefused, wantAsker: askUntrusted},
		{name: "administrator", params: untrustedAdminAsk, untrusted: true, wantVerb: outcomeRefused, wantAsker: askAdministrator},
		{name: "organization", params: orgRuleAsk, untrusted: true, wantVerb: outcomeRefused, wantAsker: askAdministrator},
		{name: "trusted_organization", params: orgRuleAsk, wantVerb: outcomeRefused, wantAsker: askAdministrator},
		{name: "trusted_kiro_protected_write", params: trustedKiroProtectedWrite, wantVerb: outcomeRefused, wantAsker: askKiro},
		{name: "trusted_dangerous_delete", params: trustedDangerousDeleteAsk, wantVerb: outcomeRefused, wantAsker: askKiro},
		{name: "trusted_failed_check", params: trustedFailedCheckAsk, wantVerb: outcomeRefused, wantAsker: askKiro},
		{name: "trusted_user_rule_write", params: userRuleWriteAsk, wantVerb: outcomeApproved, wantAsker: askPolicy},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := decideUnattended("c1", json.RawMessage(tc.params), true, false, tc.untrusted, "nobody watched")
			asker := askerOf(decodeAsk(json.RawMessage(tc.params)), false, tc.untrusted)
			if a.verb != tc.wantVerb || asker != tc.wantAsker {
				t.Errorf("decideUnattended = (%s, asker %d), want (%s, asker %d)", a.verb, asker, tc.wantVerb, tc.wantAsker)
			}
		})
	}
}

// A field of the wrong type takes no other field's refusal with it, and auto-approve answers only an ask marotte read
// in full: the part it could not read is the one that could have named a person.
func TestDecideUnattended_AFieldThatDidNotDecodeApprovesNothing(t *testing.T) {
	t.Parallel()
	const stamp = `"trustClassifier":{"decision":"prompt","reason":"Kiro's safety check flagged this"}`
	const policyAsk = `{"toolId":"fs_write","consent":{"askType":"implicit","capability":"fs_write"}}`
	for _, tc := range []struct {
		name, toolCall, kiro string
		wantAsker            refusedAsk
	}{
		{name: "stamped_wrong_capability", kiro: `{"toolId":"fs_write",` + stamp + `,"consent":{"askType":"implicit","capability":7}}`, wantAsker: askSafetyCheck},
		{name: "stamped_wrong_ask_type", kiro: `{"toolId":"fs_write",` + stamp + `,"consent":{"askType":5,"capability":"fs_write"}}`, wantAsker: askSafetyCheck},
		{name: "stamped_wrong_tool_id", kiro: `{"toolId":7,` + stamp + `,"consent":{"askType":"implicit","capability":"fs_write"}}`, wantAsker: askSafetyCheck},
		{name: "stamped_wrong_consent", kiro: `{"toolId":"fs_write",` + stamp + `,"consent":"implicit"}`, wantAsker: askSafetyCheck},
		{name: "kiro_block_not_an_object", kiro: `"implicit"`, wantAsker: askUnreadable},
		{name: "wrong_title_on_a_policy_ask", toolCall: `{"title":7}`, kiro: policyAsk, wantAsker: askUnreadable},
		{name: "wrong_rule_on_a_policy_ask", kiro: `{"toolId":"fs_write","consent":{"askType":"implicit","capability":"fs_write","matchedRule":"ask"}}`, wantAsker: askUnreadable},
		// Every consent KAS sends names its ask type, explicit or implicit.
		{name: "unknown_ask_type", kiro: `{"toolId":"fs_write","consent":{"askType":"sideways","capability":"fs_write"}}`, wantAsker: askUnreadable},
		{name: "null_ask_type", kiro: `{"toolId":"fs_write","consent":{"askType":null,"capability":"fs_write"}}`, wantAsker: askUnreadable},
		{name: "no_ask_type", kiro: `{"toolId":"fs_write","consent":{"capability":"fs_write"}}`, wantAsker: askUnreadable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			params := `{` + untrustedOptions + `,"_meta":{"kiro":` + tc.kiro + `}}`
			if tc.toolCall != "" {
				params = `{"toolCall":` + tc.toolCall + `,` + untrustedOptions + `,"_meta":{"kiro":` + tc.kiro + `}}`
			}
			a := decideUnattended("c1", json.RawMessage(params), true, false, false, "nobody watched")
			asker := askerOf(decodeAsk(json.RawMessage(params)), false, false)
			if a.verb != outcomeRefused || asker != tc.wantAsker {
				t.Errorf("decideUnattended = (%s, asker %d), want (%s, asker %d)", a.verb, asker, outcomeRefused, tc.wantAsker)
			}
			if got := a.outcome.Outcome.OptionID; got != "reject" {
				t.Errorf("optionId = %q, want the advertised reject", got)
			}
		})
	}
}
