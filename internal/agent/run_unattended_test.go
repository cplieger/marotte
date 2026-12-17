package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/launchrule"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/policyfile"
	"github.com/cplieger/marotte/internal/runlease"
	"github.com/cplieger/marotte/internal/settings"
	"github.com/cplieger/marotte/internal/translate"
)

// TestUnattendedBudget_MatchesTheDisclaimer pins a cross-language constant: the schedule form promises the
// budget in words from UNATTENDED_BUDGET_MINUTES in static-src/schedule-picker.ts. Change both.
func TestUnattendedBudget_MatchesTheDisclaimer(t *testing.T) {
	t.Parallel()
	const disclaimerMinutes = 3 // UNATTENDED_BUDGET_MINUTES, schedule-picker.ts
	if unattendedApprovalBudget != disclaimerMinutes*time.Minute {
		t.Errorf("unattendedApprovalBudget = %v, but the schedule form tells the user %d minutes; "+
			"update UNATTENDED_BUDGET_MINUTES in static-src/schedule-picker.ts to match",
			unattendedApprovalBudget, disclaimerMinutes)
	}
}

// TestUnattendedOrigin_ReadsTheLeasesOrigin pins the `unattended` field's source: only the launch path can tell a
// scheduled or triggered parentless run from a manual one, and the lease records it.
func TestUnattendedOrigin_ReadsTheLeasesOrigin(t *testing.T) {
	t.Parallel()
	h := &Runs{chats: newTestChatStore()}

	if got := h.UnattendedOrigin("wf_1"); got != "" {
		t.Errorf("an unknown run reported %q; a manual launch must never be marked", got)
	}
	h.grantLease(t.Context(), "wf_manual", "publish", manualLaunch(), hostSec())
	if got := h.UnattendedOrigin("wf_manual"); got != "" {
		t.Errorf("a manual run reported %q", got)
	}
	h.grantLease(t.Context(), "wf_1", "publish", scheduledLaunch(launchrule.Row{ID: "sched-1"}, time.Time{}), hostSec())
	if got := h.UnattendedOrigin("wf_1"); got != "scheduled" {
		t.Errorf("a scheduled run reported %q, want scheduled", got)
	}
	if got := h.UnattendedOrigin("wf_2"); got != "" {
		t.Errorf("the origin leaked to another run: %q", got)
	}
	// Released with the terminal frame, and the origin with it.
	h.releaseLease(t.Context(), "wf_1")
	if got := h.UnattendedOrigin("wf_1"); got != "" {
		t.Errorf("a released run still reported %q", got)
	}
	// An empty id is not a run.
	if got := h.UnattendedOrigin(""); got != "" {
		t.Errorf("the empty workflow id reported %q", got)
	}
}

func TestRunLabel_RebuildsTheLaunchLabelFromTheLease(t *testing.T) {
	t.Parallel()
	h := &Runs{chats: newTestChatStore()}
	h.grantLease(t.Context(), "wf_manual", "publish", manualLaunch(), hostSec())
	h.grantLease(t.Context(), "wf_sched", "publish", scheduledLaunch(launchrule.Row{ID: "sched-1"}, time.Time{}), hostSec())
	if got := h.RunLabel("wf_sched"); got != "publish · scheduled" {
		t.Errorf("RunLabel(scheduled) = %q, want %q", got, "publish · scheduled")
	}
	if got := h.RunLabel("wf_manual"); got != "" {
		t.Errorf("RunLabel(manual) = %q, want empty: a manual launch sends no label", got)
	}
	if got := h.RunLabel("wf_unknown"); got != "" {
		t.Errorf("RunLabel(unknown) = %q, want empty", got)
	}
}

// TestUnattendedFloor_ArmsFromTheLeaseAndSurvivesARestart pins that the durable lease keeps the deny-fast budget across a
// restart, or a parked scheduled run waits on a human and parks its recipe.
func TestUnattendedFloor_ArmsFromTheLeaseAndSurvivesARestart(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store, err := runlease.NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	h := &Runs{chats: newTestChatStore(), leases: store}
	h.grantLease(t.Context(), "wf_1", "nightly", scheduledLaunch(launchrule.Row{ID: "sched-1"}, time.Time{}), hostSec())

	// The restart: a new store over the same directory, a runtime that launched nothing.
	reopened, err := runlease.NewStore(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	after := &Runs{chats: newTestChatStore(), leases: reopened}

	l, held := after.lease("wf_1")
	if !held {
		t.Fatal("the lease did not survive, so the 03:00 ask would wait for a human forever")
	}
	if !l.Unattended {
		t.Error("the unattended mark did not survive, so the floor would not arm")
	}
	if l.ScheduleID != "sched-1" {
		t.Errorf("ScheduleID = %q; the denial could not be attributed to a row", l.ScheduleID)
	}
	if after.UnattendedOrigin("wf_1") != "scheduled" {
		t.Error("the origin did not survive")
	}
}

// TestUnattendedFloor_DelegatedLeaseRefusesAnUnclearedAsk pins that the floor reads the delegation from the presets the
// run's lease recorded, and that a lease which recorded none fails closed.
func TestUnattendedFloor_DelegatedLeaseRefusesAnUnclearedAsk(t *testing.T) {
	t.Parallel()
	delegated, ok := policyfile.ProfileFor(policyfile.ProfileDelegated)
	if !ok {
		t.Fatal("no Delegated profile")
	}
	trusted, ok := policyfile.ProfileFor(policyfile.ProfileTrusted)
	if !ok {
		t.Fatal("no Trusted profile")
	}
	for _, tc := range []struct {
		name       string
		host       *runlease.HostSecurity
		wantOption string
	}{
		{name: "delegated_presets", host: &runlease.HostSecurity{Presets: delegated.Presets}, wantOption: "reject"},
		{name: "no_recorded_presets", host: nil, wantOption: "reject"},
		{name: "trusted_presets", host: &runlease.HostSecurity{Presets: trusted.Presets}, wantOption: "accept"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			body, err := json.Marshal(map[string]any{settings.KeyScheduledAutoApprove: true})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "config.json"), body, 0o600); err != nil {
				t.Fatal(err)
			}
			h, br := hubForFSTest(t, t.TempDir(), WithConfigDir(dir), withUnattendedAskBudget(10*time.Millisecond))
			chatID := marotte.RunHostChatID("wf_floor")
			h.insertBridgeNow(chatID, testBridge(br, bridgeReady))
			h.runs.grantLease(t.Context(), "wf_floor", "nightly", scheduledLaunch(launchrule.Row{ID: "sched-1"}, time.Time{}), tc.host)

			id := int64(4244)
			h.bus.pendingPerms.add(id, "", marotte.NewEvent(marotte.EventPermissionNeeded, chatID,
				marotte.PermissionNeededPayload{RequestID: id}), br)
			wrapped := h.runs.permissionWithUnattendedFloor(func(context.Context, marotte.ChatID, translate.AskOrigin, *marotte.RPCResponse) {})
			wrapped(t.Context(), chatID, br, &marotte.RPCResponse{
				Method: marotte.MethodRequestPermission,
				ID:     &id,
				Params: json.RawMessage(`{"options":[{"optionId":"accept","kind":"allow_once"},{"optionId":"reject","kind":"reject_once"}],` +
					`"_meta":{"kiro":{"toolId":"fs_write","consent":{"askType":"implicit","capability":"fs_write"}}}}`),
			})

			select {
			case <-br.done:
			case <-time.After(2 * time.Second):
				t.Fatal("the floor answered nothing")
			}
			br.respMu.Lock()
			got := br.response
			br.respMu.Unlock()
			outcome, ok := got.result.(*marotte.PermissionOutcome)
			if !ok {
				t.Fatalf("answered with %T (%v), want a permission outcome", got.result, got.result)
			}
			if outcome.Outcome.OptionID != tc.wantOption {
				t.Errorf("optionId = %q, want %q", outcome.Outcome.OptionID, tc.wantOption)
			}
		})
	}
}

// TestUnattendedFloor_ArmsNothingForAnUnanswerableAsk pins that the floor answers by request id, so an id-less ask must
// not arm (it would dereference nothing); the ordinary handler still runs.
func TestUnattendedFloor_ArmsNothingForAnUnanswerableAsk(t *testing.T) {
	t.Parallel()
	rs := &Runs{chats: newTestChatStore()}
	rs.grantLease(t.Context(), "wf_1", "nightly",
		scheduledLaunch(launchrule.Row{ID: "sched-1"}, time.Now().Add(30*time.Second)), hostSec())
	if l, held := rs.lease("wf_1"); !held || !l.Unattended {
		t.Fatal("the fixture did not produce the unattended lease the floor reaches through")
	}

	inner := 0
	noteAsk := func(context.Context, marotte.ChatID, translate.AskOrigin, *marotte.RPCResponse) { inner++ }
	wrapped := rs.permissionWithUnattendedFloor(noteAsk)

	// A permission frame with no id.
	wrapped(t.Context(), marotte.RunHostChatID("wf_1"), nil, &marotte.RPCResponse{
		Method: marotte.MethodRequestPermission,
		ID:     nil,
	})

	if inner != 1 {
		t.Errorf("the ordinary permission handler ran %d times, want 1: the wrapper swallowed the "+
			"frame instead of passing it on", inner)
	}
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
		"a subject equal to the tool is not repeated": {
			params: `{"_meta":{"kiro":{"toolId":"web_search","consent":{"capability":"web_search","resource":"web_search"}}}}`,
			want:   "web_search",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := decodeAsk([]byte(tc.params)).name().label(); got != tc.want {
				t.Errorf("name().label() = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestPermissionAskName_KeepsCredentialsOffTheRow pins that a URL subject (an MCP server or a fetch target)
// loses the userinfo, query and fragment that carry its token before it is persisted and logged.
func TestPermissionAskName_KeepsCredentialsOffTheRow(t *testing.T) {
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
			if strings.Contains(got.label(), "s3cret") {
				t.Errorf("label() = %q carries the credential onto the schedule row", got.label())
			}
		})
	}
}

// TestPermissionAskName_DefusesTheModelsTitle pins that the model composes the title, so a poisoned file can put a
// bidi override in the log and in the schedule row an operator reads.
func TestPermissionAskName_DefusesTheModelsTitle(t *testing.T) {
	t.Parallel()

	// Renders as a harmless find while asking to approve `rm -rf /workspace`.
	const title = "Run \u202ednuof-emaN- ecapskrow/ fr- mr\u202c"

	t.Run("a bidi override cannot reach the row", func(t *testing.T) {
		t.Parallel()
		got := decodeAsk([]byte(`{"toolCall":{"title":` + jsonString(title) + `}}`)).name().label()
		for _, r := range []rune{'\u202e', '\u202c'} {
			if strings.ContainsRune(got, r) {
				t.Errorf("name().label() = %q still carries U+%04X; the row can name a "+
					"different tool than the one that was refused", got, r)
			}
		}
	})

	t.Run("a bidi override in the subject cannot reach the row", func(t *testing.T) {
		t.Parallel()
		// A Power subject comes from the model's kiro_powers arguments.
		got := decodeAsk([]byte(`{"_meta":{"kiro":{"toolId":"kiro_powers",
			"consent":{"capability":"power","resource":` + jsonString(title) + `}}}}`)).name().label()
		for _, r := range []rune{'\u202e', '\u202c'} {
			if strings.ContainsRune(got, r) {
				t.Errorf("name().label() = %q still carries U+%04X from the subject", got, r)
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
				"concatenated into the schedule row and persisted on every fire",
				len(got), ceiling)
		}
		if !strings.HasSuffix(got, "...") {
			t.Errorf("a truncated name = %q, want the truncation marked so the row does not read "+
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

// TestAnswerUnattended_DenyUsesTheAdvertisedRejectOption pins that answer with an offered choice. TakePendingPerm runs
// before the response, since the floor races a human.
func TestAnswerUnattended_DenyUsesTheAdvertisedRejectOption(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		options     string
		meta        string
		wantOpt     string
		wantOutcome string
		wantReason  string
		// wantNotice says the floor steers its note to the asking session before it answers.
		wantNotice bool
	}{
		"a reject option is selected by id": {
			options: `[{"optionId":"accept","kind":"allow_once"},
				{"optionId":"reject","kind":"reject_once"},
				{"optionId":"always-reject","kind":"reject_always"}]`,
			wantOpt:     "reject",
			wantOutcome: "selected",
			wantReason:  unattendedRejectionReason,
		},
		"no reject option advertised falls back to cancelled": {
			options:     `[{"optionId":"accept","kind":"allow_once"}]`,
			wantOutcome: string(marotte.StopReasonCancelled),
		},
		// KAS hands a plan's deny note to the next approved plan's steps as the user's correction.
		"a plan approval is refused with no note": {
			options: `[{"optionId":"accept","kind":"allow_once"},
				{"optionId":"reject","kind":"reject_once"}]`,
			meta:        `,"sessionId":"sess_plan","_meta":{"kiro":{"toolId":"update_workflow","workflowPlan":{}}}`,
			wantOpt:     "reject",
			wantOutcome: "selected",
			wantNotice:  true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			h, br := hubForFSTest(t, t.TempDir())
			chatID := marotte.RunHostChatID("wf_deny")
			h.insertBridgeNow(chatID, testBridge(br, bridgeReady))
			steers := recordNoticeSteers(t, h, br)

			id := int64(90210)
			h.bus.pendingPerms.add(id, "", marotte.NewEvent(marotte.EventPermissionNeeded, chatID,
				marotte.PermissionNeededPayload{RequestID: id}), br)

			h.runs.answerUnattended(chatID, br, id, scheduledLease("sched-1", "wf_1"), false,
				[]byte(`{"options":`+tc.options+tc.meta+`}`))

			select {
			case <-br.done:
			case <-time.After(2 * time.Second):
				t.Fatal("the floor answered nothing, so the ask waits for a human who is not there")
			}
			br.respMu.Lock()
			got := br.response
			br.respMu.Unlock()

			outcome, ok := got.result.(*marotte.PermissionOutcome)
			if !ok {
				t.Fatalf("answered with %T (%v), want a permission outcome", got.result, got.result)
			}
			if outcome.Outcome.Outcome != tc.wantOutcome {
				t.Errorf("outcome = %q, want %q", outcome.Outcome.Outcome, tc.wantOutcome)
			}
			if outcome.Outcome.OptionID != tc.wantOpt {
				t.Errorf("optionId = %q, want %q", outcome.Outcome.OptionID, tc.wantOpt)
			}
			var reason string
			if outcome.Meta != nil {
				reason = outcome.Meta.Kiro.RejectionReason
			}
			if reason != tc.wantReason {
				t.Errorf("rejectionReason = %q, want %q", reason, tc.wantReason)
			}
			// Never the persistent twin.
			if outcome.Outcome.OptionID == "always-reject" {
				t.Error("the floor selected the PERSISTENT reject; one automated refusal became a " +
					"standing rule nobody wrote")
			}
			got2 := steers()
			if !tc.wantNotice {
				if len(got2) != 0 {
					t.Errorf("steered %+v, want no notice for a refusal whose answer carries its note", got2)
				}
				return
			}
			if len(got2) != 1 {
				t.Fatalf("steered %+v, want one notice", got2)
			}
			wantNoticeSteer(t, got2[0], "sess_plan", unattendedRejectionReason)
		})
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

// TestAnswerUnattended_AdministratorAskIsRefusedDespiteAutoApprove pins that KAS treats any allow_once as satisfying an administrator ask.
func TestAnswerUnattended_AdministratorAskIsRefusedDespiteAutoApprove(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	body, err := json.Marshal(map[string]any{settings.KeyScheduledAutoApprove: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), body, 0o600); err != nil {
		t.Fatal(err)
	}
	h, br := hubForFSTest(t, t.TempDir(), WithConfigDir(dir))
	chatID := marotte.RunHostChatID("wf_admin")
	h.insertBridgeNow(chatID, testBridge(br, bridgeReady))

	id := int64(4242)
	h.bus.pendingPerms.add(id, "", marotte.NewEvent(marotte.EventPermissionNeeded, chatID,
		marotte.PermissionNeededPayload{RequestID: id}), br)

	h.runs.answerUnattended(chatID, br, id, scheduledLease("sched-1", "wf_1"), false, []byte(`{
		"options":[{"optionId":"accept","kind":"allow_once"},{"optionId":"reject","kind":"reject_once"}],
		"_meta":{"kiro":{"consent":{"scope":"administration"}}}}`))

	select {
	case <-br.done:
	case <-time.After(2 * time.Second):
		t.Fatal("the floor answered nothing")
	}
	br.respMu.Lock()
	got := br.response
	br.respMu.Unlock()
	outcome, ok := got.result.(*marotte.PermissionOutcome)
	if !ok {
		t.Fatalf("answered with %T (%v), want a permission outcome", got.result, got.result)
	}
	if outcome.Outcome.OptionID != "reject" {
		t.Errorf("optionId = %q, want %q: an administrator ask was auto-approved with nobody watching",
			outcome.Outcome.OptionID, "reject")
	}
}

// With the switch on, an ask Kiro's safety check handed to a person is still refused, and the row says who
// asked. KAS stamps only a tripped breaker and an oversized action; under a delegated session every other implicit
// tool ask (a failed or timed-out check, a sensitive path) reaches the floor unstamped and is refused too.
func TestAnswerUnattended_RefusesClassifierHandedAsk(t *testing.T) {
	t.Parallel()
	const implicitWrite = `,"_meta":{"kiro":{"toolId":"fs_write","consent":{"askType":"implicit","capability":"fs_write"}}}`
	for _, tc := range []struct {
		name, meta, wantOption string
		delegated              bool
	}{
		{name: "handed_over", meta: `,"_meta":{"kiro":{"toolId":"fs_write","trustClassifier":{"decision":"prompt","reason":"Kiro's safety check flagged this"}}}`, wantOption: "reject"},
		{name: "not_delegated_unstamped", meta: implicitWrite, wantOption: "accept"},
		{name: "delegated_implicit_unstamped", meta: implicitWrite, delegated: true, wantOption: "reject"},
		{name: "delegated_undecodable_kiro_block", meta: `,"_meta":{"kiro":{"toolId":"fs_write","consent":"implicit"}}`, delegated: true, wantOption: "reject"},
		// An ask rule's ask is the policy's own, not one the safety check passed on.
		{name: "delegated_explicit_ask_rule", meta: `,"_meta":{"kiro":{"toolId":"fs_write","consent":` + userAskRuleConsent + `}}`, delegated: true, wantOption: "accept"},
		// KAS never sends a workflow ask to the safety check, so a plan approval stays approvable.
		{name: "delegated_workflow_capability", meta: `,"_meta":{"kiro":{"toolId":"update_workflow","consent":{"askType":"implicit","capability":"workflow"}}}`, delegated: true, wantOption: "accept"},
		{name: "delegated_turn_approval", meta: `,"_meta":{"kiro":{"askKind":"turn_approval"}}`, delegated: true, wantOption: "accept"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			body, err := json.Marshal(map[string]any{settings.KeyScheduledAutoApprove: true})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "config.json"), body, 0o600); err != nil {
				t.Fatal(err)
			}
			h, br := hubForFSTest(t, t.TempDir(), WithConfigDir(dir))
			chatID := marotte.RunHostChatID("wf_classifier")
			h.bridge.mgr.insert(chatID, testBridge(br, bridgeReady))
			st, _, err := launchrule.NewStore(t.TempDir())
			if err != nil {
				t.Fatalf("launchrule.NewStore: %v", err)
			}
			entry := putClockRule(t, st, "bundled://nightly", launchrule.Spec{Freq: launchrule.FreqDaily, Hour: 2}, true)
			h.runs.launchRules = st
			l := scheduledLease(entry.ID, "wf_classifier")
			if rErr := st.RecordStart(t.Context(), ruleRun(l)); rErr != nil {
				t.Fatalf("RecordStart: %v", rErr)
			}
			id := int64(4243)
			h.bus.pendingPerms.add(id, "", marotte.NewEvent(marotte.EventPermissionNeeded, chatID,
				marotte.PermissionNeededPayload{RequestID: id}), br)

			h.runs.answerUnattended(chatID, br, id, l, tc.delegated, []byte(
				`{"options":[{"optionId":"accept","kind":"allow_once"},{"optionId":"reject","kind":"reject_once"}]`+tc.meta+`}`,
			))

			select {
			case <-br.done:
			case <-time.After(2 * time.Second):
				t.Fatal("the floor answered nothing")
			}
			br.respMu.Lock()
			got := br.response
			br.respMu.Unlock()
			outcome, ok := got.result.(*marotte.PermissionOutcome)
			if !ok {
				t.Fatalf("answered with %T (%v), want a permission outcome", got.result, got.result)
			}
			if outcome.Outcome.OptionID != tc.wantOption {
				t.Errorf("optionId = %q, want %q", outcome.Outcome.OptionID, tc.wantOption)
			}
			if tc.wantOption != "reject" {
				return
			}
			rows := st.Clocks()
			const wantReason = "Kiro's safety check asked a person to approve fs_write with nobody watching. " +
				"Approve it in a chat, or add a permission rule to allow it"
			if len(rows) != 1 || rows[0].LastStatus != launchrule.StatusFailed || rows[0].LastReason != wantReason {
				t.Errorf("schedule rows = %+v, want one failed row reading %q", rows, wantReason)
			}
		})
	}
}

// With the switch on, the CloudFormation check's enforce ask is still refused: it holds a change that breaks one of
// the account's safety rules, and "Allow anyway" with nobody watching would undo the block. The params are KAS's
// requestSafetyOverridePermission shape (toolCall {toolCallId "safety-override-<uuid>", status, title}) with the
// _meta.kiro stamp its ask record adds; the floor knows the ask by its askKind, whatever its tool call id.
func TestAnswerUnattended_RefusesTheCloudFormationBlock(t *testing.T) {
	t.Parallel()
	const stamp = `"_meta":{"kiro":{"askId":"pr-1","askKind":"safety_override","requester":{"sessionId":"sess_1"}}}`
	for name, toolCallID := range map[string]string{
		"kas_override_ask":            "safety-override-7b0f2c1e-9a4d-4c55-8f1e-2d6b3a9c0e11",
		"a_tool_call_id_of_any_shape": "tc-7",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			body, err := json.Marshal(map[string]any{settings.KeyScheduledAutoApprove: true})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "config.json"), body, 0o600); err != nil {
				t.Fatal(err)
			}
			h, br := hubForFSTest(t, t.TempDir(), WithConfigDir(dir))
			chatID := marotte.RunHostChatID("wf_infra")
			h.bridge.mgr.insert(chatID, testBridge(br, bridgeReady))
			st, _, err := launchrule.NewStore(t.TempDir())
			if err != nil {
				t.Fatalf("launchrule.NewStore: %v", err)
			}
			entry := putClockRule(t, st, "bundled://nightly", launchrule.Spec{Freq: launchrule.FreqDaily, Hour: 2}, true)
			h.runs.launchRules = st
			l := scheduledLease(entry.ID, "wf_infra")
			if rErr := st.RecordStart(t.Context(), ruleRun(l)); rErr != nil {
				t.Fatalf("RecordStart: %v", rErr)
			}
			id := int64(4244)
			h.bus.pendingPerms.add(id, "pr-1", marotte.NewEvent(marotte.EventPermissionNeeded, chatID,
				marotte.PermissionNeededPayload{RequestID: id}), br)

			h.runs.answerUnattended(chatID, br, id, l, false, []byte(`{"sessionId":"sess_1",
				"toolCall":{"toolCallId":"`+toolCallID+`","status":"pending","title":"Deleting a stateful resource"},
				"options":[{"optionId":"reject","name":"Keep blocked","kind":"reject_once"},{"optionId":"accept","name":"Allow anyway","kind":"allow_once"}],
				`+stamp+`}`))

			select {
			case <-br.done:
			case <-time.After(2 * time.Second):
				t.Fatal("the floor answered nothing")
			}
			br.respMu.Lock()
			got := br.response
			br.respMu.Unlock()
			outcome, ok := got.result.(*marotte.PermissionOutcome)
			if !ok {
				t.Fatalf("answered with %T (%v), want a permission outcome", got.result, got.result)
			}
			if outcome.Outcome.OptionID != "reject" {
				t.Errorf("optionId = %q, want %q: a CloudFormation block was allowed with nobody watching",
					outcome.Outcome.OptionID, "reject")
			}
			const wantReason = "Kiro's CloudFormation check blocked a change that breaks one of your account's safety rules, " +
				"and nobody was watching. Make the change in a chat to decide"
			if rows := st.Clocks(); len(rows) != 1 || rows[0].LastStatus != launchrule.StatusFailed || rows[0].LastReason != wantReason {
				t.Errorf("schedule rows = %+v, want one failed row reading %q", rows, wantReason)
			}
		})
	}
}

// TestAnswerUnattended_ADenialFailsTheScheduleRow pins that the row reads as a failure naming the tool.
func TestAnswerUnattended_ADenialFailsTheScheduleRow(t *testing.T) {
	h, br := hubForFSTest(t, t.TempDir())
	chatID := marotte.RunHostChatID("wf_deny")
	h.insertBridgeNow(chatID, testBridge(br, bridgeReady))

	st, _, err := launchrule.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("launchrule.NewStore: %v", err)
	}
	entry := putClockRule(t, st, "bundled://nightly", launchrule.Spec{Freq: launchrule.FreqDaily, Hour: 2}, true)
	h.runs.launchRules = st
	// The row tracks the run its fire launched; only that run's outcome lands on it.
	l := scheduledLease(entry.ID, "wf_deny")
	if rErr := st.RecordStart(t.Context(), ruleRun(l)); rErr != nil {
		t.Fatalf("RecordStart: %v", rErr)
	}

	id := int64(90211)
	h.bus.pendingPerms.add(id, "", marotte.NewEvent(marotte.EventPermissionNeeded, chatID,
		marotte.PermissionNeededPayload{RequestID: id}), br)
	logs := captureLogs(t)
	before, approved := failureCounts(t), unattendedApprovals(t, runlease.OriginScheduled)

	h.runs.answerUnattended(chatID, br, id, l, false,
		[]byte(`{"options":[{"optionId":"reject","kind":"reject_once"}],"_meta":{"kiro":{"toolId":"execute_bash"}}}`))

	wantFailureDeltas(t, before, map[string]float64{"scheduled/needs_approval": 1})
	if d := unattendedApprovals(t, runlease.OriginScheduled) - approved; d != 0 {
		t.Errorf("a refusal moved the scheduled approvals by %v, want 0", d)
	}

	rows := st.Clocks()
	if len(rows) != 1 {
		t.Fatalf("the schedule store holds %d rows, want 1", len(rows))
	}
	const wantReason = "needed approval for execute_bash with nobody watching. Add a permission rule to allow it"
	if rows[0].LastStatus != launchrule.StatusFailed || rows[0].LastReason != wantReason {
		t.Errorf("answerUnattended(deny) row = (%q, %q), want (%q, %q)",
			rows[0].LastStatus, rows[0].LastReason, launchrule.StatusFailed, wantReason)
	}
	// The reader's record of the refusal: the one message, with the refused outcome.
	if got := logs.String(); !strings.Contains(got, `"msg":"`+logMsgUnattendedPermission+`"`) ||
		!strings.Contains(got, `"outcome":"refused"`) {
		t.Errorf("answerUnattended(deny) logged %s, want %q with outcome=refused", got, logMsgUnattendedPermission)
	}
}

// TestAnswerUnattended_APowerDenialNamesItsSubjectOnTheScheduleRow pins that every Power tool asks through
// kiro_powers, so a row naming only the tool cannot say which rule to add.
func TestAnswerUnattended_APowerDenialNamesItsSubjectOnTheScheduleRow(t *testing.T) {
	h, br := hubForFSTest(t, t.TempDir())
	chatID := marotte.RunHostChatID("wf_deny")
	h.insertBridgeNow(chatID, testBridge(br, bridgeReady))

	st, _, err := launchrule.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("launchrule.NewStore: %v", err)
	}
	entry := putClockRule(t, st, "bundled://nightly", launchrule.Spec{Freq: launchrule.FreqDaily, Hour: 2}, true)
	h.runs.launchRules = st
	// The row tracks the run its fire launched; only that run's outcome lands on it.
	l := scheduledLease(entry.ID, "wf_deny")
	if rErr := st.RecordStart(t.Context(), ruleRun(l)); rErr != nil {
		t.Fatalf("RecordStart: %v", rErr)
	}

	id := int64(90213)
	h.bus.pendingPerms.add(id, "", marotte.NewEvent(marotte.EventPermissionNeeded, chatID,
		marotte.PermissionNeededPayload{RequestID: id}), br)
	logs := captureLogs(t)

	params := []byte(`{"options":[{"optionId":"reject","kind":"reject_once"}],"_meta":{"kiro":{"toolId":"kiro_powers",
		"consent":{"askType":"implicit","capability":"power","resource":"github/github/create_pr"}}}}`)
	h.runs.answerUnattended(chatID, br, id, l, false, params)

	rows := st.Clocks()
	if len(rows) != 1 {
		t.Fatalf("the schedule store holds %d rows, want 1", len(rows))
	}
	const wantReason = "needed approval for kiro_powers (github/github/create_pr) with nobody watching. " +
		"Add a permission rule to allow it"
	if rows[0].LastReason != wantReason {
		t.Errorf("answerUnattended(Power deny) row reason = %q, want %q", rows[0].LastReason, wantReason)
	}
	if got := logs.String(); !strings.Contains(got, `"tool":"kiro_powers"`) ||
		!strings.Contains(got, `"subject":"github/github/create_pr"`) {
		t.Errorf("answerUnattended(Power deny) logged %s, want tool=kiro_powers and subject=github/github/create_pr", got)
	}
}

// An ask whose run host session ended while the floor's refusal was being written was refused by nobody, so the
// schedule row is not failed with a "nobody watching" reason that never reached the run.
func TestAnswerUnattended_ADenialTheAskWasWithdrawnUnderLeavesTheScheduleRow(t *testing.T) {
	h, _ := hubForFSTest(t, t.TempDir())
	chatID := marotte.RunHostChatID("wf_deny")
	br := &duringWriteBridge{fakeBridge: newFakeBridge()}
	br.during = func() { h.bus.endAsksOf(br) }
	h.insertBridgeNow(chatID, testBridge(br, bridgeReady))

	st, _, err := launchrule.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("launchrule.NewStore: %v", err)
	}
	entry := putClockRule(t, st, "bundled://nightly", launchrule.Spec{Freq: launchrule.FreqDaily, Hour: 2}, true)
	h.runs.launchRules = st
	// The row tracks the run its fire launched; only that run's outcome lands on it.
	l := scheduledLease(entry.ID, "wf_deny")
	if rErr := st.RecordStart(t.Context(), ruleRun(l)); rErr != nil {
		t.Fatalf("RecordStart: %v", rErr)
	}

	id := int64(90212)
	h.bus.pendingPerms.add(id, "", marotte.NewEvent(marotte.EventPermissionNeeded, chatID,
		marotte.PermissionNeededPayload{RequestID: id}), br)
	logs := captureLogs(t)
	before := failureCounts(t)

	h.runs.answerUnattended(chatID, br, id, l, false,
		[]byte(`{"options":[{"optionId":"reject","kind":"reject_once"}],"_meta":{"kiro":{"toolId":"execute_bash"}}}`))

	// A refusal that reached nobody failed nothing.
	wantFailureDeltas(t, before, nil)

	rows := st.Clocks()
	if len(rows) != 1 {
		t.Fatalf("the schedule store holds %d rows, want 1", len(rows))
	}
	if rows[0].LastStatus != "started" || rows[0].LastReason != "" {
		t.Errorf("answerUnattended(deny, withdrawn) row = (%q, %q), want it untouched (started)", rows[0].LastStatus, rows[0].LastReason)
	}
	// A refusal that reached nobody answered nothing, so no line may say it did.
	if got := logs.String(); strings.Contains(got, logMsgUnattendedPermission) {
		t.Errorf("answerUnattended(deny, withdrawn) logged %s, want no %q line", got, logMsgUnattendedPermission)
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

// answerTriggered runs the floor's answer for an ask of a triggered run, rule-1's wf_trig, with
// scheduled_auto_approve set to autoApprove, and returns the answer and the confirmer that saw the row writes.
func answerTriggered(t *testing.T, autoApprove bool, params string) (*marotte.PermissionOutcome, *fakeConfirmer) {
	t.Helper()
	dir := t.TempDir()
	body, err := json.Marshal(map[string]any{settings.KeyScheduledAutoApprove: autoApprove})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), body, 0o600); err != nil {
		t.Fatal(err)
	}
	h, br := hubForFSTest(t, t.TempDir(), WithConfigDir(dir))
	fc := &fakeConfirmer{}
	h.runs.confirmer = fc
	chatID := marotte.RunHostChatID("wf_trig")
	h.insertBridgeNow(chatID, testBridge(br, bridgeReady))
	h.runs.grantLease(t.Context(), "wf_trig", "triage", eventLaunch(), hostSec())
	l, held := h.runs.lease("wf_trig")
	if !held || !l.Unattended {
		t.Fatalf("triggered lease = %+v, %v; want it held and unattended, or the floor never arms", l, held)
	}

	id := int64(5150)
	h.bus.pendingPerms.add(id, "", marotte.NewEvent(marotte.EventPermissionNeeded, chatID,
		marotte.PermissionNeededPayload{RequestID: id}), br)
	h.runs.answerUnattended(chatID, br, id, &l, false, []byte(params))

	select {
	case <-br.done:
	case <-time.After(2 * time.Second):
		t.Fatal("the floor answered nothing for a triggered run")
	}
	br.respMu.Lock()
	got := br.response
	br.respMu.Unlock()
	outcome, ok := got.result.(*marotte.PermissionOutcome)
	if !ok {
		t.Fatalf("answered with %T (%v), want a permission outcome", got.result, got.result)
	}
	return outcome, fc
}

const triggeredAskOptions = `"options":[{"optionId":"accept","kind":"allow_once"},{"optionId":"reject","kind":"reject_once"}]`

// scheduled_auto_approve covers triggered runs: on, the ask is approved once; off, it is refused and the refusal
// reaches the rule's row through the confirmer.
func TestTriggeredRunAutoApprovedWhenOn(t *testing.T) {
	t.Run("on", func(t *testing.T) {
		before, approved := failureCounts(t), unattendedApprovals(t, runlease.OriginTriggered)
		outcome, fc := answerTriggered(t, true, `{`+triggeredAskOptions+`}`)
		if outcome.Outcome.OptionID != "accept" {
			t.Errorf("optionId = %q, want accept with auto-approve on", outcome.Outcome.OptionID)
		}
		if got := fc.count("RecordOutcome"); got != 0 {
			t.Errorf("an approval wrote the row: %q", fc.recorded())
		}
		if d := unattendedApprovals(t, runlease.OriginTriggered) - approved; d != 1 {
			t.Errorf("the triggered approvals moved by %v, want 1", d)
		}
		wantFailureDeltas(t, before, nil)
	})
	t.Run("off", func(t *testing.T) {
		before, approved := failureCounts(t), unattendedApprovals(t, runlease.OriginTriggered)
		outcome, fc := answerTriggered(t, false, `{`+triggeredAskOptions+`,"_meta":{"kiro":{"toolId":"execute_bash"}}}`)
		if outcome.Outcome.OptionID != "reject" {
			t.Errorf("optionId = %q, want reject with auto-approve off", outcome.Outcome.OptionID)
		}
		if d := unattendedApprovals(t, runlease.OriginTriggered) - approved; d != 0 {
			t.Errorf("a refusal moved the triggered approvals by %v, want 0", d)
		}
		wantFailureDeltas(t, before, map[string]float64{"triggered/needs_approval": 1})
		want := "RecordOutcome rule-1 wf_trig failed needed approval for execute_bash with nobody watching"
		if got := fc.count(want); got != 1 {
			t.Errorf("confirmer calls %q, want one starting %q", fc.recorded(), want)
		}
	})
}

// The line recording an answer given with nobody watching names the rule a triggered run was launched for, as it names
// a scheduled run's schedule.
func TestUnattendedLineCarriesRuleID(t *testing.T) {
	for name, approve := range map[string]bool{"approved": true, "refused": false} {
		t.Run(name, func(t *testing.T) {
			logs := captureLogs(t)
			answerTriggered(t, approve, `{`+triggeredAskOptions+`}`)
			var lines []map[string]any
			for line := range strings.SplitSeq(logs.String(), "\n") {
				var rec map[string]any
				if json.Unmarshal([]byte(line), &rec) == nil && rec["msg"] == logMsgUnattendedPermission {
					lines = append(lines, rec)
				}
			}
			if len(lines) != 1 {
				t.Fatalf("%d %q lines, want 1: %s", len(lines), logMsgUnattendedPermission, logs.String())
			}
			if lines[0]["rule_id"] != "rule-1" || lines[0]["outcome"] != name {
				t.Errorf("the line carries rule_id=%v outcome=%v, want rule-1 and %s", lines[0]["rule_id"],
					lines[0]["outcome"], name)
			}
		})
	}
}

// An organization's ask needs a person, for a triggered run as for a scheduled one: its Kiro policy asks at scope
// organization, the machine's managed settings at administration.
func TestTriggeredAdminAskStillRefused(t *testing.T) {
	t.Parallel()
	for _, scope := range []string{"administration", "organization"} {
		t.Run(scope, func(t *testing.T) {
			t.Parallel()
			outcome, _ := answerTriggered(t, true, `{`+triggeredAskOptions+`,"_meta":{"kiro":{"consent":{"scope":"`+scope+`"}}}}`)
			if outcome.Outcome.OptionID != "reject" {
				t.Errorf("optionId = %q, want reject: an %s ask was auto-approved in a triggered run",
					outcome.Outcome.OptionID, scope)
			}
		})
	}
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
		{name: "kiro", consent: ruleAt("kiro"), wantTrusted: askKiro, wantUntrusted: askUntrustedEngine},
		{name: "user", consent: ruleAt("user"), wantTrusted: askPolicy, wantUntrusted: askUntrustedEngine},
		{name: "workspace", consent: ruleAt("workspace"), wantTrusted: askPolicy, wantUntrusted: askUntrustedEngine},
		{name: "agent", consent: ruleAt("agent"), wantTrusted: askPolicy, wantUntrusted: askUntrustedEngine},
		{name: "session", consent: ruleAt("session"), wantTrusted: askPolicy, wantUntrusted: askUntrustedEngine},
		{name: "no_rule_explicit", consent: `{"askType":"explicit","capability":"shell"}`, wantTrusted: askKiro, wantUntrusted: askUntrustedEngine},
		{name: "null_rule_explicit", consent: `{"askType":"explicit","capability":"shell","matchedRule":null}`, wantTrusted: askKiro, wantUntrusted: askUntrustedEngine},
		// KAS copies a rule with its effect, which is "ask" on the rule an explicit ask came from; any other value names
		// no rule that raised it.
		{name: "empty_rule_explicit", consent: `{"askType":"explicit","capability":"shell","matchedRule":{}}`, wantTrusted: askKiro, wantUntrusted: askUntrustedEngine},
		{name: "string_rule_explicit", consent: `{"askType":"explicit","capability":"shell","matchedRule":"user"}`, wantTrusted: askKiro, wantUntrusted: askUntrustedEngine},
		{name: "allow_rule_explicit", consent: `{"askType":"explicit","capability":"shell","matchedRule":{"capability":"shell","effect":"allow"}}`, wantTrusted: askKiro, wantUntrusted: askUntrustedEngine},
		{name: "implicit", consent: `{"askType":"implicit","capability":"fs_write"}`, wantTrusted: askPolicy, wantUntrusted: askUntrustedDefault},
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

// An ask marotte could not read in full gets no rule remedy: the part it could not read may be what a rule matches.
func TestUnattendedRefusalReason_UnreadableAsk(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, label, want string }{
		{
			name: "named", label: "fs_write",
			want: "needed approval for fs_write that marotte could not read in full, with nobody watching. Approve it in a chat",
		},
		{name: "unnamed", want: "needed approval for a request that marotte could not read in full, with nobody watching. Approve it in a chat"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := unattendedRefusalReason(tc.label, askUnreadable); got != tc.want {
				t.Errorf("unattendedRefusalReason = %q, want %q", got, tc.want)
			}
		})
	}
}

// An explicit ask at Kiro's own scope outranks every allow rule, so its row offers no rule remedy.
func TestUnattendedRefusalReason_KiroAsk(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, label, want string }{
		{
			name: "named", label: "fs_write (/workspace/.kiro/hooks/gate.json)",
			want: "Kiro requires a person to approve fs_write (/workspace/.kiro/hooks/gate.json), and nobody was watching. Approve it in a chat",
		},
		{name: "unnamed", want: "Kiro requires a person to approve this, and nobody was watching. Approve it in a chat"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := unattendedRefusalReason(tc.label, askKiro); got != tc.want {
				t.Errorf("unattendedRefusalReason = %q, want %q", got, tc.want)
			}
		})
	}
}

// With scheduled_auto_approve on, the run floor refuses Kiro's own asks on a trusted engine, and the schedule row says
// so with no rule remedy.
func TestAnswerUnattended_AKiroAskIsRefusedAndSaysWhy(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, params, wantReason string }{
		{
			name: "protected_write", params: trustedKiroProtectedWrite,
			wantReason: "Kiro requires a person to approve fs_write (/workspace/.kiro/hooks/gate.json), and nobody was watching. Approve it in a chat",
		},
		{
			name: "dangerous_delete", params: trustedDangerousDeleteAsk,
			wantReason: "Kiro requires a person to approve execute_bash, and nobody was watching. Approve it in a chat",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			body, err := json.Marshal(map[string]any{settings.KeyScheduledAutoApprove: true})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "config.json"), body, 0o600); err != nil {
				t.Fatal(err)
			}
			h, br := hubForFSTest(t, t.TempDir(), WithConfigDir(dir))
			chatID := marotte.RunHostChatID("wf_kiro")
			h.insertBridgeNow(chatID, testBridge(br, bridgeReady))
			st, _, err := launchrule.NewStore(t.TempDir())
			if err != nil {
				t.Fatalf("launchrule.NewStore: %v", err)
			}
			entry := putClockRule(t, st, "bundled://nightly", launchrule.Spec{Freq: launchrule.FreqDaily, Hour: 2}, true)
			h.runs.launchRules = st
			l := scheduledLease(entry.ID, "wf_kiro")
			if rErr := st.RecordStart(t.Context(), ruleRun(l)); rErr != nil {
				t.Fatalf("RecordStart: %v", rErr)
			}
			id := int64(4260)
			h.bus.pendingPerms.add(id, "", marotte.NewEvent(marotte.EventPermissionNeeded, chatID,
				marotte.PermissionNeededPayload{RequestID: id}), br)

			params := json.RawMessage(tc.params)
			h.runs.answerUnattended(chatID, br, id, l, false, params)

			select {
			case <-br.done:
			case <-time.After(2 * time.Second):
				t.Fatal("the floor answered nothing")
			}
			br.respMu.Lock()
			got := br.response
			br.respMu.Unlock()
			outcome, ok := got.result.(*marotte.PermissionOutcome)
			if !ok {
				t.Fatalf("answered with %T (%v), want a permission outcome", got.result, got.result)
			}
			if outcome.Outcome.OptionID != "reject" {
				t.Errorf("optionId = %q, want reject: Kiro's own ask was auto-approved with nobody watching", outcome.Outcome.OptionID)
			}
			rows := st.Clocks()
			if len(rows) != 1 || rows[0].LastStatus != launchrule.StatusFailed || rows[0].LastReason != tc.wantReason {
				t.Errorf("schedule rows = %+v, want one failed row reading %q", rows, tc.wantReason)
			}
		})
	}
}

// The deny note is read by the step's agent, which a triggered run has as well: it must not call the run scheduled.
func TestTriggeredDenyNoteNamesNoSchedule(t *testing.T) {
	t.Parallel()
	outcome, _ := answerTriggered(t, false, `{`+triggeredAskOptions+`}`)
	var note string
	if outcome.Meta != nil {
		note = outcome.Meta.Kiro.RejectionReason
	}
	if note == "" || strings.Contains(strings.ToLower(note), "schedule") {
		t.Errorf("deny note = %q, want one that names no schedule", note)
	}
}

// A triggered run paused with nobody to resume it is ended like a scheduled one, and its line says which origin and
// rule it was.
func TestTriggeredPauseEndsUnattended(t *testing.T) {
	logs := captureLogs(t)
	h, _, br := newTestHub(fastUnattendedPause())
	br.callResults = map[string]json.RawMessage{
		methodKiroWorkflowCancel:  json.RawMessage(`{}`),
		methodKiroWorkflowInspect: inspectPaused(t, "wf_1", stepQuestionReason),
	}
	fc := &fakeConfirmer{}
	h.runs.confirmer = fc
	h.insertBridgeNow(marotte.RunHostChatID("wf_1"), testBridge(br, bridgeReady))
	h.runs.grantLease(t.Context(), "wf_1", "triage", eventLaunch(), hostSec())
	h.runs.armDeadline(t.Context(), "wf_1")

	pauseRun(t, h, "wf_1", stepQuestionReason)

	if got := waitForEndReason(h, "wf_1", 5*time.Second); got != runEndUnattended {
		t.Fatalf("a triggered run paused with nobody to resume it recorded %q, want %q; calls were %v",
			got, runEndUnattended, br.callLog())
	}
	lines := unattendedEndLines(logs)
	if len(lines) != 1 {
		t.Fatalf("%d %q lines, want 1: %s", len(lines), logMsgRunPausedUnattended, logs.String())
	}
	if lines[0]["origin"] != "triggered" || lines[0]["rule_id"] != "rule-1" {
		t.Errorf("the line carries origin=%v rule_id=%v, want triggered and rule-1", lines[0]["origin"], lines[0]["rule_id"])
	}
	deadline := time.Now().Add(5 * time.Second)
	for fc.count("RecordOutcome rule-1 wf_1 failed paused with nobody watching") == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if fc.count("RecordOutcome rule-1 wf_1 failed paused with nobody watching") != 1 {
		t.Errorf("confirmer calls %q, want the pause's reason sent to the rule's row", fc.recorded())
	}
}

// KAS's asks under an untrusted engine, a user rule's ask and a default ask, as the floors receive them.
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
		{name: "shell", params: untrustedShellAsk, untrusted: true, wantVerb: outcomeRefused, wantAsker: askUntrustedEngine},
		{name: "mcp", params: untrustedMCPAsk, untrusted: true, wantVerb: outcomeRefused, wantAsker: askUntrustedEngine},
		{name: "power", params: untrustedPowerAsk, untrusted: true, wantVerb: outcomeRefused, wantAsker: askUntrustedEngine},
		{name: "kiro_file_write", params: untrustedKiroWrite, untrusted: true, wantVerb: outcomeRefused, wantAsker: askUntrustedEngine},
		{name: "user_rule_write", params: userRuleWriteAsk, untrusted: true, wantVerb: outcomeRefused, wantAsker: askUntrustedEngine},
		{name: "default_write", params: defaultWriteAsk, untrusted: true, wantVerb: outcomeRefused, wantAsker: askUntrustedDefault},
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
			a := decideUnattended("c1", json.RawMessage(tc.params), true, false, tc.untrusted, unattendedRejectionReason)
			if a.verb != tc.wantVerb || a.asker != tc.wantAsker {
				t.Errorf("decideUnattended = (%s, asker %d), want (%s, asker %d)", a.verb, a.asker, tc.wantVerb, tc.wantAsker)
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
			a := decideUnattended("c1", json.RawMessage(params), true, false, false, unattendedRejectionReason)
			if a.verb != outcomeRefused || a.asker != tc.wantAsker {
				t.Errorf("decideUnattended = (%s, asker %d), want (%s, asker %d)", a.verb, a.asker, outcomeRefused, tc.wantAsker)
			}
			if got := a.outcome.Outcome.OptionID; got != "reject" {
				t.Errorf("optionId = %q, want the advertised reject", got)
			}
		})
	}
}

// The run floor under an untrusted engine refuses despite auto-approve, and the schedule row names the trust mode. It
// offers a rule remedy only for a default ask: an allow rule settles that ask, while no allow rule outranks an ask
// rule's ask (KAS's injected ones included). A CloudFormation block keeps its own reason, which no rule answers.
func TestAnswerUnattended_AnUntrustedEngineRefusesAndSaysWhy(t *testing.T) {
	t.Parallel()
	const lead = "the agent engine is untrusted (Settings → Workspace trust), so "
	for _, tc := range []struct {
		name, params, wantReason string
	}{
		{
			name: "ask_rule_named", params: userRuleWriteAsk,
			wantReason: lead + "fs_write (/workspace/a.txt) needs a person to approve it, and nobody was watching. Approve it in a chat",
		},
		{
			name: "ask_rule_unnamed", params: `{` + untrustedOptions + `,"_meta":{"kiro":{"consent":{"askType":"explicit","capability":"shell","resource":"ls"}}}}`,
			wantReason: lead + "this request needs a person to approve it, and nobody was watching. Approve it in a chat",
		},
		{
			name: "default_named", params: defaultWriteAsk,
			wantReason: lead + "fs_write (/tmp/out.txt) needs a person to approve it, and nobody was watching. " +
				"Approve it in a chat, or add a permission rule to allow it",
		},
		{
			name: "default_unnamed", params: `{` + untrustedOptions + `}`,
			wantReason: lead + "this request needs a person to approve it, and nobody was watching. " +
				"Approve it in a chat, or add a permission rule to allow it",
		},
		{
			name: "cloudformation_block", params: `{` + untrustedOptions + `,"_meta":{"kiro":{"askKind":"safety_override"}}}`,
			wantReason: "Kiro's CloudFormation check blocked a change that breaks one of your account's safety rules, " +
				"and nobody was watching. Make the change in a chat to decide",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			body, err := json.Marshal(map[string]any{settings.KeyScheduledAutoApprove: true})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "config.json"), body, 0o600); err != nil {
				t.Fatal(err)
			}
			h, br := hubForFSTest(t, t.TempDir(), WithConfigDir(dir))
			markEngineUntrusted(h)
			chatID := marotte.RunHostChatID("wf_untrusted")
			h.bridge.mgr.insert(chatID, testBridge(br, bridgeReady))
			st, _, err := launchrule.NewStore(t.TempDir())
			if err != nil {
				t.Fatalf("launchrule.NewStore: %v", err)
			}
			entry := putClockRule(t, st, "bundled://nightly", launchrule.Spec{Freq: launchrule.FreqDaily, Hour: 2}, true)
			h.runs.launchRules = st
			l := scheduledLease(entry.ID, "wf_untrusted")
			if rErr := st.RecordStart(t.Context(), ruleRun(l)); rErr != nil {
				t.Fatalf("RecordStart: %v", rErr)
			}
			id := int64(4250)
			h.bus.pendingPerms.add(id, "", marotte.NewEvent(marotte.EventPermissionNeeded, chatID,
				marotte.PermissionNeededPayload{RequestID: id}), br)

			h.runs.answerUnattended(chatID, br, id, l, false, []byte(tc.params))

			select {
			case <-br.done:
			case <-time.After(2 * time.Second):
				t.Fatal("the floor answered nothing")
			}
			br.respMu.Lock()
			got := br.response
			br.respMu.Unlock()
			outcome, ok := got.result.(*marotte.PermissionOutcome)
			if !ok {
				t.Fatalf("answered with %T (%v), want a permission outcome", got.result, got.result)
			}
			if outcome.Outcome.OptionID != "reject" {
				t.Errorf("optionId = %q, want reject under an untrusted engine", outcome.Outcome.OptionID)
			}
			rows := st.Clocks()
			if len(rows) != 1 || rows[0].LastStatus != launchrule.StatusFailed || rows[0].LastReason != tc.wantReason {
				t.Errorf("schedule rows = %+v, want one failed row reading %q", rows, tc.wantReason)
			}
		})
	}
}
