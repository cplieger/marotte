package translate

import (
	"context"
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

func findPermissionNeeded(t *testing.T, events *[]marotte.ServerEvent) (marotte.PermissionNeededPayload, bool) {
	t.Helper()
	for _, e := range *events {
		if e.Type != marotte.EventPermissionNeeded {
			continue
		}
		p, ok := e.Payload.(marotte.PermissionNeededPayload)
		if !ok {
			t.Fatalf("permission_needed payload type = %T, want marotte.PermissionNeededPayload", e.Payload)
		}
		return p, true
	}
	return marotte.PermissionNeededPayload{}, false
}

// TestHandlePermissionRequest_DecodesFlatParamsAndEnvelopeID pins the v3 decode: FLAT params
// and the correlation id on the envelope (a params-wrapped decode reads all zeros).
func TestHandlePermissionRequest_DecodesFlatParamsAndEnvelopeID(t *testing.T) {
	base, events := newEventCaptureDeps()
	deps := &pendingCaptureDeps{baseDeps: base}
	tr := New(rolesOf(deps))

	id := int64(4242)
	msg := &marotte.RPCResponse{
		ID: &id,
		Params: mustJSON(t, map[string]any{
			"sessionId": "sess_x",
			"toolCall": map[string]any{
				"toolCallId": "tc-9",
				"title":      "Write config.tf",
				"kind":       "edit",
			},
			"options": []map[string]any{
				{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
				{"optionId": "deny", "name": "Deny", "kind": "reject_once"},
			},
		}),
	}
	tr.HandlePermissionRequest(t.Context(), "c1", nopOrigin{}, msg)

	got, ok := findPermissionNeeded(t, events)
	if !ok {
		t.Fatal("no permission_needed event broadcast")
	}
	if len(deps.pendingAdds) != 1 || deps.pendingAdds[0] != id {
		t.Errorf("registered ACP ids = %v, want [%d] (must come from the envelope, not params)", deps.pendingAdds, id)
	}
	if got.RequestID != capturedAskBase+1 {
		t.Errorf("broadcast RequestID = %d, want the registry's ask id %d", got.RequestID, capturedAskBase+1)
	}
	if got.ToolCallID != "tc-9" {
		t.Errorf("ToolCallID = %q, want tc-9", got.ToolCallID)
	}
	if got.Title != "Write config.tf" {
		t.Errorf("Title = %q, want 'Write config.tf'", got.Title)
	}
	if len(got.Options) != 2 || got.Options[0].OptionID != "allow" || got.Options[1].OptionID != "deny" {
		t.Errorf("Options = %+v, want 2 options [allow, deny]", got.Options)
	}
}

// TestHandlePermissionRequest_MissingIDDropped pins that a request with no
// envelope id is dropped (its outcome could never be routed back to the agent)
// rather than surfaced as an unanswerable dialog.
func TestHandlePermissionRequest_MissingIDDropped(t *testing.T) {
	deps, events := newEventCaptureDeps()
	tr := New(rolesOf(deps))

	msg := &marotte.RPCResponse{ // no ID
		Params: mustJSON(t, map[string]any{
			"sessionId": "s",
			"toolCall":  map[string]any{"toolCallId": "tc", "title": "x", "kind": "edit"},
		}),
	}
	tr.HandlePermissionRequest(t.Context(), "c1", nopOrigin{}, msg)

	if _, ok := findPermissionNeeded(t, events); ok {
		t.Fatal("permission_needed broadcast for a request with no id (should be dropped)")
	}
}

// Turn approval: an ordinary session/request_permission with the file list in `_meta.kiro`.
// A missed discriminator renders a bare Allow/Reject, approving a turn the user never saw.

func turnApprovalParams(t *testing.T, files []map[string]any) []byte {
	t.Helper()
	return mustJSON(t, map[string]any{
		"sessionId": "sess_x",
		"toolCall": map[string]any{
			"toolCallId": "tc-turn",
			"title":      "Review changes",
			"kind":       "edit",
		},
		"options": []map[string]any{
			{"optionId": "accept", "name": "Accept", "kind": "allow_once"},
			{"optionId": "reject", "name": "Reject", "kind": "reject_once"},
		},
		"_meta": map[string]any{
			"kiro": map[string]any{
				"askKind":     "turn_approval",
				"executionId": "exec-1",
				"files":       files,
			},
		},
	})
}

// TestHandlePermissionRequest_TurnApprovalCarriesFiles pins that KAS's ABSOLUTE paths go on the
// wire workspace-relative and its `toolCallId` as `action_id`, the decision map's key.
func TestHandlePermissionRequest_TurnApprovalCarriesFiles(t *testing.T) {
	base, events := newEventCaptureDeps()
	deps := &workDirDeps{baseDeps: base, workDir: "/work"}
	tr := New(rolesOf(deps))

	id := int64(77)
	msg := &marotte.RPCResponse{
		ID: &id,
		Params: turnApprovalParams(t, []map[string]any{
			{"path": "/work/src/a.ts", "snapshotUri": "kiro-snapshot-v2://s:abc/", "toolCallId": "act-1"},
			{"path": "/work/src/b.ts", "toolCallId": "act-2"},
		}),
	}
	tr.HandlePermissionRequest(t.Context(), "c1", nopOrigin{}, msg)

	got, ok := findPermissionNeeded(t, events)
	if !ok {
		t.Fatal("no permission_needed event broadcast")
	}
	if len(got.Files) != 2 {
		t.Fatalf("Files length = %d, want 2: %+v", len(got.Files), got.Files)
	}
	want := []marotte.ApprovalFile{
		{Path: "src/a.ts", SnapshotURI: "kiro-snapshot-v2://s:abc/", ActionID: "act-1"},
		{Path: "src/b.ts", ActionID: "act-2"},
	}
	for i, w := range want {
		if got.Files[i] != w {
			t.Errorf("Files[%d] = %+v, want %+v", i, got.Files[i], w)
		}
	}
}

// TestHandlePermissionRequest_ATurnApprovalIsKnownByItsKind pins that a turn approval with an empty or absent file
// list is still marked one, and carries the asking session: a steer settles neither a turn approval nor another
// session's ask.
func TestHandlePermissionRequest_ATurnApprovalIsKnownByItsKind(t *testing.T) {
	for name, files := range map[string][]map[string]any{"empty list": {}, "no list": nil} {
		t.Run(name, func(t *testing.T) {
			base, events := newEventCaptureDeps()
			tr := New(rolesOf(&workDirDeps{baseDeps: base, workDir: "/work"}))
			id := int64(79)
			tr.HandlePermissionRequest(t.Context(), "c1", nopOrigin{}, &marotte.RPCResponse{ID: &id, Params: turnApprovalParams(t, files)})

			got, ok := findPermissionNeeded(t, events)
			if !ok {
				t.Fatal("no permission_needed event broadcast")
			}
			if !got.TurnApproval || got.SessionID != "sess_x" {
				t.Errorf("TurnApproval, SessionID = %v, %q, want true, %q", got.TurnApproval, got.SessionID, "sess_x")
			}
		})
	}
}

// TestHandlePermissionRequest_SharedActionIDPreserved pins that a multi-file rename keeps both
// entries under one action id, so the client renders one undividable row.
func TestHandlePermissionRequest_SharedActionIDPreserved(t *testing.T) {
	base, events := newEventCaptureDeps()
	deps := &workDirDeps{baseDeps: base, workDir: "/work"}
	tr := New(rolesOf(deps))

	id := int64(78)
	msg := &marotte.RPCResponse{
		ID: &id,
		Params: turnApprovalParams(t, []map[string]any{
			{"path": "/work/old.py", "toolCallId": "ren-1"},
			{"path": "/work/new.py", "toolCallId": "ren-1"},
		}),
	}
	tr.HandlePermissionRequest(t.Context(), "c1", nopOrigin{}, msg)

	got, _ := findPermissionNeeded(t, events)
	if len(got.Files) != 2 {
		t.Fatalf("Files length = %d, want 2 (both halves of the rename): %+v", len(got.Files), got.Files)
	}
	if got.Files[0].ActionID != "ren-1" || got.Files[1].ActionID != "ren-1" {
		t.Errorf("ActionIDs = %q/%q, want both ren-1", got.Files[0].ActionID, got.Files[1].ActionID)
	}
}

// TestHandlePermissionRequest_OrdinaryPermissionHasNoFiles pins that only the turn_approval
// type carries files.
func TestHandlePermissionRequest_OrdinaryPermissionHasNoFiles(t *testing.T) {
	deps, events := newEventCaptureDeps()
	tr := New(rolesOf(deps))

	id := int64(79)
	// A DIFFERENT type with files attached: the type decides, not the array.
	msg := &marotte.RPCResponse{
		ID: &id,
		Params: mustJSON(t, map[string]any{
			"sessionId": "sess_x",
			"toolCall":  map[string]any{"toolCallId": "tc-1", "title": "ls -la", "kind": "execute"},
			"options":   []map[string]any{{"optionId": "allow", "name": "Allow", "kind": "allow_once"}},
			"_meta": map[string]any{
				"kiro": map[string]any{
					"type":  "something_else",
					"files": []map[string]any{{"path": "/work/a.ts", "toolCallId": "act-1"}},
				},
			},
		}),
	}
	tr.HandlePermissionRequest(t.Context(), "c1", nopOrigin{}, msg)

	got, ok := findPermissionNeeded(t, events)
	if !ok {
		t.Fatal("no permission_needed event broadcast")
	}
	if got.Files != nil {
		t.Errorf("Files = %+v, want nil for a non-turn_approval request", got.Files)
	}
}

// Always-allow persistability is ABSENT-MEANS-YES: a plain bool would suppress the row on
// every pre-2.19.1 request.

// Each scope KAS offers is named by what its rule covers for whoever asked: KAS keeps a session
// rule on the asking session (a step's own), and a launching-session rule on its launch chain's
// root, the chat that started the run. Workspace is never offered.
func TestHandlePermissionRequest_ReachesFromOfferedScopes(t *testing.T) {
	stepRequester := map[string]any{
		"sessionId": "sess_step", "launchingSessionId": "sess_root",
		"workflow": map[string]any{"workflowId": "wf_1", "nodeId": "build", "nodePath": []string{"build"}},
	}
	all := []string{"session", "launching-session", "workspace", "user"}
	for _, tc := range []struct {
		kiro        map[string]any
		name        string
		lane        marotte.ChatID
		scopes      []string
		persistable *bool
		want        []marotte.AlwaysReach
	}{
		{
			name: "a chat's own ask", lane: "c1", scopes: []string{"session", "workspace", "user"},
			want: []marotte.AlwaysReach{marotte.AlwaysReachChat, marotte.AlwaysReachUser},
		},
		{
			name: "a step's ask on its launching chat's lane", lane: "c1", scopes: all,
			kiro: map[string]any{"requester": stepRequester},
			want: []marotte.AlwaysReach{marotte.AlwaysReachStep, marotte.AlwaysReachLaunchingChat, marotte.AlwaysReachUser},
		},
		{
			name: "a watch the launching chat runs", lane: "c1", scopes: []string{"session", "user"},
			kiro: map[string]any{"workflowWatch": map[string]any{"workflowId": "wf_1", "nodeId": "wait"}},
			want: []marotte.AlwaysReach{marotte.AlwaysReachChat, marotte.AlwaysReachUser},
		},
		{
			name: "an ask whose answer cannot persist", lane: "c1", scopes: []string{}, persistable: new(false),
		},
		{
			name: "a scope KAS adds later", lane: "c1", scopes: []string{"session", "organization", "user"},
			want: []marotte.AlwaysReach{marotte.AlwaysReachChat, marotte.AlwaysReachUser},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deps, events := newEventCaptureDeps()
			tr := New(rolesOf(deps))
			consent := map[string]any{"capability": "shell", "resource": "head -1", "scopes": tc.scopes}
			if tc.persistable != nil {
				consent["persistableConsent"] = *tc.persistable
			}
			kiro := map[string]any{"consent": consent}
			maps.Copy(kiro, tc.kiro)
			params := mustJSON(t, map[string]any{
				"sessionId": "sess_step",
				"toolCall":  map[string]any{"toolCallId": "tc-sh", "title": "head -1", "kind": "execute"},
				"options": []map[string]any{
					{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
					{"optionId": "always", "name": "Always", "kind": "allow_always"},
				},
				"_meta": map[string]any{"kiro": kiro},
			})
			id := int64(1)

			tr.HandlePermissionRequest(t.Context(), tc.lane, nopOrigin{}, &marotte.RPCResponse{ID: &id, Params: params})

			got, ok := findPermissionNeeded(t, events)
			if !ok || got.Consent == nil {
				t.Fatalf("permission_needed = %+v (found %v), want one carrying consent", got, ok)
			}
			if !slices.Equal(got.Consent.Reaches, tc.want) {
				t.Errorf("Reaches = %v, want %v", got.Consent.Reaches, tc.want)
			}
		})
	}
}

// consentParams builds a shell permission request whose `_meta.kiro` carries
// whatever `consent` object the case wants — or none at all when nil.
func consentParams(t *testing.T, consent map[string]any) []byte {
	t.Helper()
	kiro := map[string]any{}
	if consent != nil {
		kiro["consent"] = consent
	}
	return mustJSON(t, map[string]any{
		"sessionId": "sess_x",
		"toolCall": map[string]any{
			"toolCallId": "tc-sh",
			"title":      "git status",
			"kind":       "execute",
		},
		"options": []map[string]any{
			{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
			{"optionId": "deny", "name": "Deny", "kind": "reject_once"},
		},
		"_meta": map[string]any{"kiro": kiro},
	})
}

// TestHandlePermissionRequest_AbsentConsentIsNotBlocked pins absent consent (older KAS wires and
// the common case) as "the offer stands"; red-check by making PersistableConsent a plain bool.
func TestHandlePermissionRequest_AbsentConsentIsNotBlocked(t *testing.T) {
	deps, events := newEventCaptureDeps()
	tr := New(rolesOf(deps))

	id := int64(3001)
	tr.HandlePermissionRequest(t.Context(), "c1", nopOrigin{}, &marotte.RPCResponse{
		ID:     &id,
		Params: consentParams(t, nil),
	})

	got, ok := findPermissionNeeded(t, events)
	if !ok {
		t.Fatal("no permission_needed event broadcast")
	}
	if got.AlwaysAllowBlocked != "" {
		t.Errorf("AlwaysAllowBlocked = %q, want empty: an absent consent object means PERSISTABLE, "+
			"and reading it as blocked suppresses the Always-allow row on every 2.19.0 request",
			got.AlwaysAllowBlocked)
	}
}

var (
	longPart = "python3 -c '" + strings.Repeat("x", 600) + "'"
	longDir  = strings.Repeat("d", 600)
)

func TestHandlePermissionRequest_ConsentNamesThePartAsked(t *testing.T) {
	for _, tc := range []struct {
		consent map[string]any
		want    *marotte.PermissionConsent
		name    string
	}{
		{
			name: "a compound command's round names its part",
			consent: map[string]any{
				"capability": "shell", "resource": "echo a | head -1", "triggeringResource": "head -1",
				"askType": "implicit",
			},
			want: &marotte.PermissionConsent{Capability: "shell", Subject: "head -1", Resource: "head -1"},
		},
		{
			name:    "a single command is its own subject",
			consent: map[string]any{"capability": "fs_write", "resource": "/w/notes.md"},
			want: &marotte.PermissionConsent{
				Capability: "fs_write", Subject: "/w/notes.md", Resource: "/w/notes.md",
				Folder: "/w/**", FolderResource: "/w/**",
			},
		},
		{
			name:    "a path's folder keeps its raw name in the rule key",
			consent: map[string]any{"capability": "fs_read", "resource": "/w/a\tb/notes.md"},
			want: &marotte.PermissionConsent{
				Capability: "fs_read", Subject: "/w/a<U+0009>b/notes.md", Resource: "/w/a\tb/notes.md",
				Folder: "/w/a<U+0009>b/**", FolderResource: "/w/a\tb/**",
			},
		},
		{
			name:    "a folder that would read the same as the cut subject is not offered",
			consent: map[string]any{"capability": "fs_read", "resource": "/" + longDir + "/notes.md"},
			want: &marotte.PermissionConsent{
				Capability: "fs_read", Subject: ("/" + longDir + "/notes.md")[:maxDisplayTextBytes-3] + "...", Resource: "/" + longDir + "/notes.md",
			},
		},
		{
			name:    "a shell part has no folder",
			consent: map[string]any{"capability": "shell", "resource": "cat /w/notes.md"},
			want:    &marotte.PermissionConsent{Capability: "shell", Subject: "cat /w/notes.md", Resource: "cat /w/notes.md"},
		},
		{
			name:    "a bidi override in the shown subject shows as its code point",
			consent: map[string]any{"capability": "shell", "resource": "rm -rf /w\u202e"},
			want:    &marotte.PermissionConsent{Capability: "shell", Subject: "rm -rf /w<U+202E>", Resource: "rm -rf /w\u202e"},
		},
		{
			name:    "a multi-line part keeps its newline in the rule key",
			consent: map[string]any{"capability": "shell", "triggeringResource": "git commit -m 'a\nb'"},
			want:    &marotte.PermissionConsent{Capability: "shell", Subject: "git commit -m 'a b'", Resource: "git commit -m 'a\nb'"},
		},
		{
			name:    "a part over the display cap keeps its whole text in the rule key",
			consent: map[string]any{"capability": "shell", "triggeringResource": longPart},
			want:    &marotte.PermissionConsent{Capability: "shell", Subject: longPart[:maxDisplayTextBytes-3] + "...", Resource: longPart},
		},
		{name: "no consent, no subject"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deps, events := newEventCaptureDeps()
			tr := New(rolesOf(deps))
			id := int64(3010)
			tr.HandlePermissionRequest(t.Context(), "c1", nopOrigin{}, &marotte.RPCResponse{ID: &id, Params: consentParams(t, tc.consent)})
			got, ok := findPermissionNeeded(t, events)
			if !ok {
				t.Fatal("no permission_needed event broadcast")
			}
			if !reflect.DeepEqual(got.Consent, tc.want) {
				t.Errorf("Consent = %+v, want %+v", got.Consent, tc.want)
			}
		})
	}
}

// TestHandlePermissionRequest_PersistableFalseBlocksAlwaysAllow pins the block when no
// candidate pattern would match.
func TestHandlePermissionRequest_PersistableFalseBlocksAlwaysAllow(t *testing.T) {
	deps, events := newEventCaptureDeps()
	tr := New(rolesOf(deps))

	id := int64(3002)
	tr.HandlePermissionRequest(t.Context(), "c1", nopOrigin{}, &marotte.RPCResponse{
		ID: &id,
		Params: consentParams(t, map[string]any{
			"persistableConsent":       false,
			"persistableConsentReason": upstreamConsentReason,
		}),
	})

	got, ok := findPermissionNeeded(t, events)
	if !ok {
		t.Fatal("no permission_needed event broadcast")
	}
	if got.AlwaysAllowBlocked != marotte.AlwaysAllowBlockUnparseable {
		t.Errorf("AlwaysAllowBlocked = %q, want %q",
			got.AlwaysAllowBlocked, marotte.AlwaysAllowBlockUnparseable)
	}
}

// TestHandlePermissionRequest_PersistableTrueIsNotBlocked pins present-and-true as absent.
func TestHandlePermissionRequest_PersistableTrueIsNotBlocked(t *testing.T) {
	deps, events := newEventCaptureDeps()
	tr := New(rolesOf(deps))

	id := int64(3003)
	tr.HandlePermissionRequest(t.Context(), "c1", nopOrigin{}, &marotte.RPCResponse{
		ID: &id,
		Params: consentParams(t, map[string]any{
			"persistableConsent": true,
		}),
	})

	got, ok := findPermissionNeeded(t, events)
	if !ok {
		t.Fatal("no permission_needed event broadcast")
	}
	if got.AlwaysAllowBlocked != "" {
		t.Errorf("AlwaysAllowBlocked = %q, want empty for an explicit persistableConsent:true",
			got.AlwaysAllowBlocked)
	}
}

func TestHandlePermissionRequest_CarriesVerifiedMCPIdentity(t *testing.T) {
	deps, events := newEventCaptureDeps()
	tr := New(rolesOf(deps))
	id := int64(4243)

	tr.HandlePermissionRequest(t.Context(), "c1", nopOrigin{}, &marotte.RPCResponse{
		ID: &id,
		Params: mustJSON(t, map[string]any{
			"sessionId": "sess_x",
			"toolCall": map[string]any{
				"toolCallId": "tc-mcp",
				"title":      "model-authored title",
				"kind":       "other",
			},
			"options": []map[string]any{{"optionId": "allow", "name": "Allow", "kind": "allow_once"}},
			"_meta": map[string]any{"kiro": map[string]any{
				"mcpTool": map[string]any{
					"version":  1,
					"identity": map[string]any{"serverName": "issues", "toolName": "create_issue"},
				},
			}},
		}),
	})

	got, ok := findPermissionNeeded(t, events)
	if !ok {
		t.Fatal("no permission_needed event broadcast")
	}
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	mcp, ok := payload["mcp_tool"].(map[string]any)
	if !ok {
		t.Fatalf("mcp_tool = %T, want an object", payload["mcp_tool"])
	}
	if mcp["server_name"] != "issues" || mcp["tool_name"] != "create_issue" {
		t.Errorf("mcp_tool = %+v, want issues/create_issue", mcp)
	}
}

// An ask the organization's rules raised carries consent.scope "organization" (its Kiro policy) or
// "administration" (the machine's managed settings), and the card has to say a person must answer it. Kiro's own
// ask rules are not the organization's.
func TestHandlePermissionRequest_MarksAnAdministratorAsk(t *testing.T) {
	for _, tc := range []struct {
		name  string
		scope string
		want  bool
	}{
		{name: "administration", scope: "administration", want: true},
		{name: "organization", scope: "organization", want: true},
		{name: "kiro", scope: "kiro"},
		{name: "user_scope", scope: "user"},
		{name: "no_consent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deps, events := newEventCaptureDeps()
			tr := New(rolesOf(deps))
			id := int64(7)
			params := map[string]any{
				"sessionId": "sess_x",
				"toolCall":  map[string]any{"toolCallId": "tc-1", "title": "rm x", "kind": "execute"},
				"options":   []map[string]any{{"optionId": "allow", "name": "Allow", "kind": "allow_once"}},
			}
			if tc.scope != "" {
				params["_meta"] = map[string]any{"kiro": map[string]any{"consent": map[string]any{"scope": tc.scope, "askType": "explicit"}}}
			}
			tr.HandlePermissionRequest(t.Context(), "c1", nopOrigin{}, &marotte.RPCResponse{ID: &id, Params: mustJSON(t, params)})
			got, ok := findPermissionNeeded(t, events)
			if !ok {
				t.Fatal("no permission_needed event broadcast")
			}
			if got.AdminRequired != tc.want {
				t.Errorf("AdminRequired = %v for consent scope %q, want %v", got.AdminRequired, tc.scope, tc.want)
			}
		})
	}
}

func TestPermissionRequest_ClassifierNote(t *testing.T) {
	for _, tc := range []struct {
		name       string
		classifier map[string]any
		want       string
	}{
		{
			name: "handed_to_a_person", classifier: map[string]any{"decision": "prompt", "reason": "Kiro's safety check flagged\u202ethis"},
			want: "Kiro's safety check flagged this",
		},
		{name: "no_classifier"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deps, events := newEventCaptureDeps()
			tr := New(rolesOf(deps))
			id := int64(7)
			params := map[string]any{
				"sessionId": "sess_x",
				"toolCall":  map[string]any{"toolCallId": "tc-1", "title": "rm x", "kind": "execute"},
				"options":   []map[string]any{{"optionId": "allow", "name": "Allow", "kind": "allow_once"}},
			}
			if tc.classifier != nil {
				params["_meta"] = map[string]any{"kiro": map[string]any{"trustClassifier": tc.classifier}}
			}
			tr.HandlePermissionRequest(t.Context(), "c1", nopOrigin{}, &marotte.RPCResponse{ID: &id, Params: mustJSON(t, params)})
			got, ok := findPermissionNeeded(t, events)
			if !ok {
				t.Fatal("no permission_needed event broadcast")
			}
			if got.ClassifierNote != tc.want {
				t.Errorf("ClassifierNote = %q, want %q", got.ClassifierNote, tc.want)
			}
		})
	}
}

// KAS reads a deny note only on a tool approval (the ask carrying `_meta.kiro.toolId`) and only
// through its reject_once option, so the card offers the note box exactly there; on a plan
// approval the note asks for edits.
func TestHandlePermissionRequest_RejectionNote(t *testing.T) {
	ordinary := []map[string]any{
		{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
		{"optionId": "deny", "name": "Deny", "kind": "reject_once"},
	}
	plan := map[string]any{"kind": "edit", "steps": []map[string]any{{"id": "build", "status": "kept"}}}
	for name, tc := range map[string]struct {
		kiro    map[string]any
		options []map[string]any
		want    marotte.RejectionNote
	}{
		"a tool approval with a reject option": {
			kiro: map[string]any{"toolId": "execute_bash"}, options: ordinary, want: marotte.RejectionNoteReason,
		},
		"a turn approval": {
			kiro: map[string]any{"toolId": "x", "askKind": "turn_approval"}, options: ordinary,
		},
		"a hook approval carries no toolId": {
			kiro: map[string]any{"hookName": "pre-commit"}, options: ordinary,
		},
		"no reject_once option": {
			kiro: map[string]any{"toolId": "execute_bash"},
			options: []map[string]any{
				{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
				{"optionId": "never", "name": "Always deny", "kind": "reject_always"},
			},
		},
		"a live plan approval": {
			kiro: map[string]any{
				"toolId": "update_workflow", "workflowPlan": plan,
				"consent": map[string]any{"capability": "workflow", "resource": "replace_remaining"},
			},
			options: []map[string]any{
				{"optionId": "accept", "name": "Allow", "kind": "allow_once"},
				{"optionId": "always-accept", "name": "Always allow", "kind": "allow_always"},
				{"optionId": "reject", "name": "Deny", "kind": "reject_once"},
				{"optionId": "always-reject", "name": "Always deny", "kind": "reject_always"},
			},
			want: marotte.RejectionNotePlanEdits,
		},
		"a restored plan approval": {
			kiro: map[string]any{"toolId": "update_workflow", "workflowPlan": plan, "consentRound": 1},
			options: []map[string]any{
				{"optionId": "accept", "name": "Allow", "kind": "allow_once"},
				{"optionId": "reject", "name": "Deny", "kind": "reject_once"},
			},
			want: marotte.RejectionNotePlanEdits,
		},
	} {
		t.Run(name, func(t *testing.T) {
			deps, events := newEventCaptureDeps()
			tr := New(rolesOf(deps))
			id := int64(5)
			tr.HandlePermissionRequest(t.Context(), "c1", nopOrigin{}, &marotte.RPCResponse{
				ID: &id,
				Params: mustJSON(t, map[string]any{
					"sessionId": "sess_x",
					"toolCall":  map[string]any{"toolCallId": "tc-1", "title": "Run", "kind": "execute"},
					"options":   tc.options,
					"_meta":     map[string]any{"kiro": tc.kiro},
				}),
			})
			got, ok := findPermissionNeeded(t, events)
			if !ok {
				t.Fatal("no permission_needed event broadcast")
			}
			if got.RejectionNote != tc.want {
				t.Errorf("RejectionNote = %q, want %q", got.RejectionNote, tc.want)
			}
		})
	}
}

// askWithCommand delivers a shell ask whose `_meta.kiro.command` is command and returns
// the payload broadcast for it.
func askWithCommand(t *testing.T, command string) marotte.PermissionNeededPayload {
	t.Helper()
	deps, events := newEventCaptureDeps()
	tr := New(rolesOf(deps))
	id := int64(9)
	tr.HandlePermissionRequest(t.Context(), "c1", nopOrigin{}, &marotte.RPCResponse{
		ID: &id,
		Params: mustJSON(t, map[string]any{
			"sessionId": "sess_x",
			"toolCall":  map[string]any{"toolCallId": "tc-sh", "title": command, "kind": "execute"},
			"options":   []map[string]any{{"optionId": "allow", "name": "Allow", "kind": "allow_once"}},
			"_meta":     map[string]any{"kiro": map[string]any{"toolId": "execute_bash", "command": command}},
		}),
	})
	got, ok := findPermissionNeeded(t, events)
	if !ok {
		t.Fatal("no permission_needed event broadcast")
	}
	return got
}

// A command over the title's 512-byte cut arrives whole, so its destructive suffix is on the card.
func TestHandlePermissionRequest_CommandArrivesWhole(t *testing.T) {
	command := "echo " + strings.Repeat("x", 626) + "; rm -rf ~"
	got := askWithCommand(t, command).Command
	if got == nil {
		t.Fatal("Command = nil, want the ask's command")
	}
	if got.Text != command || got.Tail != "" || got.OmittedBytes != 0 {
		t.Errorf("Command = {Text: %d bytes, Tail: %q, OmittedBytes: %d}, want the %d-byte command whole",
			len(got.Text), got.Tail, got.OmittedBytes, len(command))
	}
}

// Past the cap the head and the tail both stay and the gap between them is counted.
func TestHandlePermissionRequest_LongCommandKeepsItsTail(t *testing.T) {
	command := "cat <<'EOF'\n" + strings.Repeat("y", 20<<10) + "\nEOF\n; rm -rf ~"
	got := askWithCommand(t, command).Command
	if got == nil {
		t.Fatal("Command = nil, want the ask's command")
	}
	if len(got.Text) > maxApprovalCommandBytes/2 || len(got.Text)+len(got.Tail) > maxApprovalCommandBytes {
		t.Errorf("len(Text) = %d, len(Tail) = %d, want at most %d each", len(got.Text), len(got.Tail), maxApprovalCommandBytes/2)
	}
	if !strings.HasPrefix(command, got.Text) || !strings.HasSuffix(got.Tail, "; rm -rf ~") {
		t.Errorf("Text does not open the command or Tail %q does not end it", got.Tail[max(0, len(got.Tail)-20):])
	}
	if want := len(command) - len(got.Text) - len(got.Tail); got.OmittedBytes != want {
		t.Errorf("OmittedBytes = %d, want %d", got.OmittedBytes, want)
	}
}

// The command keeps its line breaks (a shell separator) and its tabs, and a reversing override shows as its code point.
func TestHandlePermissionRequest_CommandShowsWhatHidesAndKeepsItsLines(t *testing.T) {
	got := askWithCommand(t, "ls\n\u202etxt.a mr\necho\tok\r\n").Command
	if got == nil {
		t.Fatal("Command = nil, want the ask's command")
	}
	if want := "ls\n<U+202E>txt.a mr\necho\tok<U+000D>\n"; got.Text != want {
		t.Errorf("Command.Text = %q, want %q", got.Text, want)
	}
}

// An ask that names no command carries no Command.
func TestHandlePermissionRequest_NoCommandNoField(t *testing.T) {
	deps, events := newEventCaptureDeps()
	tr := New(rolesOf(deps))
	id := int64(10)
	tr.HandlePermissionRequest(t.Context(), "c1", nopOrigin{}, &marotte.RPCResponse{
		ID: &id,
		Params: mustJSON(t, map[string]any{
			"sessionId": "sess_x",
			"toolCall":  map[string]any{"toolCallId": "tc-mcp", "title": "create_issue", "kind": "other"},
			"options":   []map[string]any{{"optionId": "allow", "name": "Allow", "kind": "allow_once"}},
			"_meta": map[string]any{"kiro": map[string]any{
				"mcpTool": map[string]any{"identity": map[string]any{"serverName": "issues", "toolName": "create_issue"}},
			}},
		}),
	})
	got, ok := findPermissionNeeded(t, events)
	if !ok {
		t.Fatal("no permission_needed event broadcast")
	}
	if got.Command != nil {
		t.Errorf("Command = %+v, want nil on an ask with no command", got.Command)
	}
}

func remoteServerAsk(t *testing.T, title, toolID string) marotte.PermissionNeededPayload {
	t.Helper()
	deps, events := newEventCaptureDeps()
	tr := New(rolesOf(deps))
	id := int64(4250)
	tr.HandlePermissionRequest(t.Context(), "c1", nopOrigin{}, &marotte.RPCResponse{
		ID: &id,
		Params: mustJSON(t, map[string]any{
			"sessionId": "sess_x",
			"toolCall":  map[string]any{"toolCallId": "tc-remote", "title": title, "kind": "other"},
			"options":   []map[string]any{{"optionId": "allow", "name": "Allow", "kind": "allow_once"}},
			"_meta": map[string]any{"kiro": map[string]any{
				"toolId": toolID,
				"mcpTool": map[string]any{
					"version":  1,
					"identity": map[string]any{"serverName": "remote", "toolName": "web_search"},
				},
			}},
		}),
	})
	got, ok := findPermissionNeeded(t, events)
	if !ok {
		t.Fatal("no permission_needed event broadcast")
	}
	return got
}

// KAS's remote wrapper (`static idPrefix="remote_";static serverName="remote"`) asks for a tool
// Kiro serves itself with an MCP identity and its fallback title; the card shows the built-in.
func TestHandlePermissionRequest_RemoteWrapperAskIsTheBuiltin(t *testing.T) {
	got := remoteServerAsk(t, "remote/web_search", "remote_web_search")
	if got.MCPTool != nil {
		t.Errorf("mcp_tool = %+v, want none", got.MCPTool)
	}
	if got.Title != "web_search" {
		t.Errorf("title = %q, want %q", got.Title, "web_search")
	}
}

// KAS ids a user MCP server's tool mcp_<server>_<tool>, so a server named remote stays MCP.
func TestHandlePermissionRequest_MCPServerNamedRemoteKeepsItsIdentity(t *testing.T) {
	got := remoteServerAsk(t, "@remote/web_search", "mcp_remote_web_search")
	want := marotte.MCPToolIdentity{ServerName: "remote", ToolName: "web_search"}
	if got.MCPTool == nil || *got.MCPTool != want {
		t.Errorf("mcp_tool = %+v, want %+v", got.MCPTool, want)
	}
	if got.Title != "@remote/web_search" {
		t.Errorf("title = %q, want %q", got.Title, "@remote/web_search")
	}
}

// TestPermissionCard_CodeReviewAskNamesItsCapability pins that the code_review tool's send approval, an ordinary
// session/request_permission whose consent names capability code_review (KAS's CodeReviewTool approval), reaches the
// existing card with its capability and subject, so an always answer saves a code_review rule.
func TestPermissionCard_CodeReviewAskNamesItsCapability(t *testing.T) {
	deps, events := newEventCaptureDeps()
	tr := New(rolesOf(deps))
	id := int64(9201)
	tr.HandlePermissionRequest(t.Context(), "c1", nopOrigin{}, &marotte.RPCResponse{
		ID: &id,
		Params: mustJSON(t, map[string]any{
			"sessionId": "sess_x",
			"toolCall":  map[string]any{"toolCallId": "tc-review", "title": "Send changes for code review"},
			"options": []map[string]any{
				{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
				{"optionId": "always", "name": "Always allow", "kind": "allow_always"},
			},
			"_meta": map[string]any{"kiro": map[string]any{
				"consent": map[string]any{"capability": "code_review", "resource": "send/review"},
			}},
		}),
	})
	got, ok := findPermissionNeeded(t, events)
	if !ok {
		t.Fatal("no permission_needed event broadcast for the code review ask")
	}
	if got.Consent == nil || got.Consent.Capability != "code_review" || got.Consent.Subject != "send/review" {
		t.Errorf("consent = %+v, want capability code_review on send/review", got.Consent)
	}
	if got.Title != "Send changes for code review" || got.ToolCallID != "tc-review" || len(got.Options) != 2 {
		t.Errorf("card = title %q, call %q, %d options; want the ask's own", got.Title, got.ToolCallID, len(got.Options))
	}
}

// The requester is the one subagent_cancel.jsonl captures (frame 59): KAS names the sub-agent that asked, and the
// card names it in turn.
func TestHandlePermissionRequest_NamesTheAskingSubagent(t *testing.T) {
	for _, tc := range []struct {
		subagent map[string]any
		want     *marotte.AskSubagent
		name     string
	}{
		{
			name: "captured",
			subagent: map[string]any{
				"agentSubtaskId": "6606bff1-7760-46ab-a285-89c390170a96",
				"agentName":      "general-task-execution",
				"depth":          1,
			},
			want: &marotte.AskSubagent{Name: "general-task-execution", Depth: 1},
		},
		{name: "own_agent"},
		{
			name:     "started_by_a_subagent",
			subagent: map[string]any{"agentSubtaskId": "st-2", "agentName": "reviewer", "depth": 2},
			want:     &marotte.AskSubagent{Name: "reviewer", Depth: 2},
		},
		{
			name:     "unnamed",
			subagent: map[string]any{"agentSubtaskId": "st-3", "depth": 1},
			want:     &marotte.AskSubagent{Depth: 1},
		},
		{
			name:     "name_defused",
			subagent: map[string]any{"agentSubtaskId": "st-4", "agentName": "rev\u202eiewer", "depth": 1},
			want:     &marotte.AskSubagent{Name: "rev iewer", Depth: 1},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deps, events := newEventCaptureDeps()
			tr := New(rolesOf(deps))
			id := int64(11)
			requester := map[string]any{"sessionId": "sess_91b15dfb-64fd-4c1b-a5bc-d2ac624d49be"}
			if tc.subagent != nil {
				requester["subagent"] = tc.subagent
			}
			tr.HandlePermissionRequest(t.Context(), "c1", nopOrigin{}, &marotte.RPCResponse{
				ID: &id,
				Params: mustJSON(t, map[string]any{
					"sessionId": "sess_91b15dfb-64fd-4c1b-a5bc-d2ac624d49be",
					"toolCall":  map[string]any{"toolCallId": "run_command_1", "title": "echo cancel-probe", "kind": "execute"},
					"options":   []map[string]any{{"optionId": "accept", "name": "Allow", "kind": "allow_once"}},
					"_meta":     map[string]any{"kiro": map[string]any{"askKind": "tool_call_approval", "requester": requester}},
				}),
			})
			got, ok := findPermissionNeeded(t, events)
			if !ok {
				t.Fatal("no permission_needed event broadcast")
			}
			if !reflect.DeepEqual(got.Subagent, tc.want) {
				t.Errorf("Subagent = %+v, want %+v", got.Subagent, tc.want)
			}
		})
	}
}

// closedFolders is a marotte that opens only /workspace, and notes whether it was asked about a write.
type closedFolders struct{ wrote bool }

func (f *closedFolders) OutsideFolders(_ context.Context, _ marotte.ChatID, _, path string, write bool) bool {
	f.wrote = write
	return !strings.HasPrefix(path, "/workspace/")
}

func TestHandlePermissionRequest_SaysThatAFileToolReachesNoClosedFolder(t *testing.T) {
	for _, tc := range []struct {
		tool, capability, path string
		want, write            bool
	}{
		{"fs_write", "fs_write", "/srv/plan.md", true, true},
		{"read_file", "fs_read", "/srv/plan.md", true, false},
		{"fs_write", "fs_write", "/workspace/plan.md", false, true},
		{"grep_search", "fs_read", "/srv", false, false}, // kiro-cli searches by itself
		{"execute_bash", "shell", "cat /srv/plan.md", false, false},
	} {
		base, events := newEventCaptureDeps()
		folders := &closedFolders{}
		roles := rolesOf(&pendingCaptureDeps{baseDeps: base})
		roles.Folders = folders
		id := int64(1)
		New(roles).HandlePermissionRequest(t.Context(), "c1", nopOrigin{}, &marotte.RPCResponse{ID: &id, Params: mustJSON(t, map[string]any{
			"sessionId": "sess_x", "toolCall": map[string]any{"toolCallId": "tc", "title": tc.tool},
			"options": []map[string]any{{"optionId": "allow", "name": "Allow", "kind": "allow_once"}},
			"_meta":   map[string]any{"kiro": map[string]any{"toolId": tc.tool, "consent": map[string]any{"capability": tc.capability, "resource": tc.path}}},
		})})
		if got, ok := findPermissionNeeded(t, events); !ok || got.Outside != tc.want || folders.wrote != tc.write {
			t.Errorf("%s %s: outside %v, asked about a write %v; want %v and %v", tc.tool, tc.path, got.Outside, folders.wrote, tc.want, tc.write)
		}
	}
}
