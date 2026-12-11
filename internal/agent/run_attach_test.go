package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/marotte/internal/bridge"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/runlease"
	"github.com/cplieger/marotte/internal/testsupport"
)

// reportingChatGuide is the instruction every refusal of a launch's missing or unknown chat gives its caller.
const reportingChatGuide = "Pass chat_id, the chat the run reports to"

// The chat every attached launch here names, recorded on chatSession.
const attachChat marotte.ChatID = "c1"

const (
	chatSession   = "sess_chat"
	attachChatTag = "Ship it"
)

// attachHub is a test hub with a launchable bundled://publish (run wf_1) and the chat c1 recorded on sess_chat.
func attachHub(t *testing.T, opts ...Option) (*Runtime, *testChatStore, *fakeBridge) {
	t.Helper()
	h, cs, br := newTestHub(opts...)
	t.Cleanup(func() { shutdownHub(t, h) })
	launchableRecipe(br, "wf_1")
	seedAttachChat(t, cs)
	return h, cs, br
}

// stalledLaunch runs f in a synctest bubble, for a launch whose workflow/new the test holds. The steps before
// workflow/new share the answer budget, which on the bubble's clock passes only once every goroutine waits, so it
// ends at the held call however slowly a loaded host runs the steps before it.
func stalledLaunch(t *testing.T, f func(t *testing.T)) {
	t.Helper()
	synctest.Test(t, f)
}

// seedAttachChat records the chat c1 on sess_chat, the chat a POST /api/runs here names.
func seedAttachChat(tb testing.TB, cs *testChatStore) {
	tb.Helper()
	cs.seed(tb, attachChat, func(c *marotte.Chat) {
		c.Name = attachChatTag
		c.RecordSession(chatSession)
	})
}

// openAttachChat makes c1's session resident, as an open chat's is.
func openAttachChat(t *testing.T, h *Runtime) {
	t.Helper()
	if _, err := h.coord.openReleased(t.Context(), attachChat, ""); err != nil {
		t.Fatalf("Setup: opening the chat's session: %v", err)
	}
}

func postLaunch(t *testing.T, h *Runtime, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/runs", strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.runRoutes.handleLaunch(rec, req)
	return rec
}

// routedOwner is the session the router hands wf's frames to.
func routedOwner(h *Runtime, wf string) marotte.SessionID {
	_, gen := h.engine.current()
	return h.runs.router.route(&bridge.FrameHead{Method: methodWFNodeStart, WorkflowID: wf}, gen)
}

// An attached launch creates the run on the chat's own session, so the chat's session is its parent and the run is
// that chat's: no host session is opened, and the lease names the chat as an agent's run's does.
func TestLaunchAttached_ParentsTheRunOnTheChatsSession(t *testing.T) {
	t.Parallel()
	h, _, br := attachHub(t)
	openAttachChat(t, h)
	doors := br.startCount()

	rec := postLaunch(t, h, `{"source":"bundled://publish","chat_id":"c1"}`)

	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/runs = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if got := br.lastParamsFor(methodKiroWorkflowNew)["parentSessionId"]; got != chatSession {
		t.Errorf("workflow/new parentSessionId = %v, want the chat's session %s", got, chatSession)
	}
	if !br.called(methodKiroWorkflowInvoke) {
		t.Error("the run was created but never invoked")
	}
	if got := br.startCount() - doors; got != 0 {
		t.Errorf("the launch opened %d sessions, want none: the chat's resident session is the run's", got)
	}
	if h.bridge.mgr.get(marotte.RunHostChatID("wf_1")) != nil {
		t.Error("the attached run got a host session under run:wf_1, so it would show parentless")
	}
	l, held := h.runs.lease("wf_1")
	if !held {
		t.Fatal("the attached launch granted no lease")
	}
	if l.Origin != runlease.OriginAttached || l.ChatID != string(attachChat) || l.ParentSessionID != chatSession {
		t.Errorf("lease = origin %q chat %q parent %q, want attached c1 %s", l.Origin, l.ChatID, l.ParentSessionID, chatSession)
	}
	if l.Host != nil {
		t.Errorf("lease Host = %+v, want nil: the chat's session is not a host session", l.Host)
	}
	if !slices.Contains(l.KeepChats, string(attachChat)) {
		t.Errorf("lease KeepChats = %v, want the chat kept while its run lives", l.KeepChats)
	}
	if l.Unattended {
		t.Error("an attached run was marked unattended; the chat's agent answers its asks")
	}
	if got := routedOwner(h, "wf_1"); got != chatSession {
		t.Errorf("the run's frames route to %q, want the chat's session %s", got, chatSession)
	}
}

// A chat whose session is not resident has it loaded before workflow/new, which then names that session.
func TestLaunchAttached_LoadsAnUnloadedChatSessionFirst(t *testing.T) {
	t.Parallel()
	h, _, br := attachHub(t)
	newBeforeLoad := make(chan bool, 4)
	br.onStart = func() { newBeforeLoad <- br.called(methodKiroWorkflowNew) }

	rec := postLaunch(t, h, `{"source":"bundled://publish","chat_id":"c1"}`)

	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/runs = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if len(newBeforeLoad) != 1 {
		t.Fatalf("the launch ran %d doors, want the one load of the chat's session", len(newBeforeLoad))
	}
	if <-newBeforeLoad {
		t.Error("workflow/new was sent before the chat's session was loaded")
	}
	so := br.lastSessionOpts()
	if so.SessionID != chatSession || so.Role != marotte.SessionRoleChat {
		t.Errorf("the door loaded session %q as %q, want %s as a chat session", so.SessionID, so.Role, chatSession)
	}
	if got := br.lastParamsFor(methodKiroWorkflowNew)["parentSessionId"]; got != chatSession {
		t.Errorf("workflow/new parentSessionId = %v, want the loaded session %s", got, chatSession)
	}
	if h.bridge.mgr.get(attachChat) == nil {
		t.Error("the chat's loaded session is not resident under the chat")
	}
}

// kasSessionRefusal is KAS's typed -32602 refusal of workflow/new's parent session, of the given class.
func kasSessionRefusal(class string) *marotte.RPCError {
	data, _ := json.Marshal(map[string]string{"errorType": class, "sessionId": chatSession})
	return &marotte.RPCError{Code: -32602, Message: "Invalid params: _kiro/workflow/new: parentSessionId '" +
		chatSession + "' cannot parent a workflow", Data: data}
}

// Each attached launch the chat cannot take answers its own code with nothing created: no lease, no host session,
// and, before KAS's own refusals, no workflow/new.
func TestLaunchAttached_RefusesWithItsCode(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		arrange func(h *Runtime, cs *testChatStore, br *fakeBridge)
		name    string
		chatID  string
		code    string
		guide   string
		status  int
		sentNew bool
	}{
		{name: "no chat id", status: http.StatusBadRequest, code: "chat_required", guide: reportingChatGuide},
		{name: "an id no chat has", chatID: "c-missing", status: http.StatusBadRequest, code: "chat_not_found", guide: reportingChatGuide},
		{name: "a malformed id", chatID: "c1/../x", status: http.StatusBadRequest, code: "chat_not_found", guide: reportingChatGuide},
		{name: "a run's own lane id", chatID: "run:wf_9", status: http.StatusBadRequest, code: "chat_not_found", guide: reportingChatGuide},
		{
			name: "a chat no tab shows", chatID: "c1", status: http.StatusConflict, code: "chat_closed",
			arrange: func(h *Runtime, _ *testChatStore, _ *fakeBridge) {
				h.coord.chatHasTab = func(marotte.ChatID) bool { return false }
			},
		},
		{
			name: "a session that cannot be loaded", chatID: "c1", status: http.StatusServiceUnavailable,
			code: "chat_session_unavailable",
			arrange: func(_ *Runtime, _ *testChatStore, br *fakeBridge) {
				br.mu.Lock()
				br.startErr = errors.New("kiro-cli refused the session")
				br.mu.Unlock()
			},
		},
		{
			name: "a record unreadable before its door", chatID: "c1", status: http.StatusServiceUnavailable,
			code: "chat_session_unavailable",
			arrange: func(_ *Runtime, cs *testChatStore, _ *fakeBridge) {
				fault := errors.New("chat header unreadable")
				cs.lookupFault.Store(&fault)
			},
		},
		{
			name: "a chat removed during its door", chatID: "c1", status: http.StatusBadRequest, code: "chat_not_found",
			guide: reportingChatGuide,
			arrange: func(_ *Runtime, cs *testChatStore, br *fakeBridge) {
				br.onStart = func() { _, _ = testsupport.DeleteCurrent(context.Background(), cs, attachChat) }
			},
		},
		{
			name: "a chat closed during its door", chatID: "c1", status: http.StatusConflict, code: "chat_closed",
			arrange: func(_ *Runtime, _ *testChatStore, br *fakeBridge) {
				br.mu.Lock()
				br.startErr = fmt.Errorf("session/load: %w", marotte.ErrChatClosedDuringCall)
				br.mu.Unlock()
			},
		},
		{
			name: "a Bot not yet created", chatID: "c1", status: http.StatusServiceUnavailable,
			code: "chat_session_unavailable",
			arrange: func(_ *Runtime, cs *testChatStore, _ *fakeBridge) {
				_, _ = cs.Mutate(context.Background(), attachChat, func(c *marotte.Chat, _ bool) bool {
					c.Bot = &marotte.Bot{Goal: "keep the docs tidy"}
					return true
				})
			},
		},
		{
			name: "a record unreadable once its session opened", chatID: "c1", status: http.StatusServiceUnavailable,
			code: "chat_session_unavailable",
			arrange: func(_ *Runtime, cs *testChatStore, br *fakeBridge) {
				fault := errors.New("chat header unreadable")
				br.onStart = func() { cs.lookupFault.Store(&fault) }
			},
		},
		{
			name: "a chat in Autonomous mode", chatID: "c1", status: http.StatusConflict, code: "chat_autonomous",
			arrange: func(_ *Runtime, _ *testChatStore, br *fakeBridge) {
				br.mu.Lock()
				br.currentMode = marotte.AutonomousModeID
				br.mu.Unlock()
			},
		},
		{
			name: "a session with no folder", chatID: "c1", status: http.StatusConflict, code: "chat_no_folder",
			sentNew: true,
			arrange: func(_ *Runtime, _ *testChatStore, br *fakeBridge) {
				br.setCallRPCErr(methodKiroWorkflowNew, kasSessionRefusal("WorkflowSessionRootlessError"))
			},
		},
		{
			name: "a session kiro-cli does not hold", chatID: "c1", status: http.StatusServiceUnavailable,
			code: "chat_session_unavailable", sentNew: true,
			arrange: func(_ *Runtime, _ *testChatStore, br *fakeBridge) {
				br.setCallRPCErr(methodKiroWorkflowNew, kasSessionRefusal("WorkflowSessionUnknownError"))
			},
		},
		{
			name: "a recipe with a live run", chatID: "c1", status: http.StatusConflict, code: "recipe_busy",
			arrange: liveRunOfPublish,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h, cs, br := attachHub(t)
			if tc.arrange != nil {
				tc.arrange(h, cs, br)
			}
			body, _ := json.Marshal(marotte.RunLaunchRequest{Source: "bundled://publish", ChatID: tc.chatID})

			rec := postLaunch(t, h, string(body))

			var got struct {
				Error string `json:"error"`
				Code  string `json:"code"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("POST /api/runs answered %d %q, not the error envelope: %v", rec.Code, rec.Body.String(), err)
			}
			if rec.Code != tc.status || got.Code != tc.code {
				t.Errorf("POST /api/runs = %d code %q, want %d code %q (%s)", rec.Code, got.Code, tc.status, tc.code, got.Error)
			}
			if got.Error == "" {
				t.Error("the refusal carries no sentence naming its fix")
			}
			if !strings.Contains(got.Error, tc.guide) {
				t.Errorf("error = %q, want it to tell the caller %q", got.Error, tc.guide)
			}
			if sent := br.called(methodKiroWorkflowNew); sent != tc.sentNew {
				t.Errorf("workflow/new sent = %v, want %v", sent, tc.sentNew)
			}
			if _, held := h.runs.lease("wf_1"); held {
				t.Error("a refused launch left a lease")
			}
			if so := br.lastSessionOpts(); so != nil && so.Role == marotte.SessionRoleHost {
				t.Error("a refused launch opened a host session")
			}
		})
	}
}

// liveRunOfPublish lists a running run of publish, which the one-live-run rule refuses a second beside.
func liveRunOfPublish(_ *Runtime, _ *testChatStore, br *fakeBridge) {
	br.setCallResult(methodKiroWorkflowList, json.RawMessage(
		`{"runs":[{"workflowId":"wf_live","name":"publish","workflowName":"publish","status":"running"}]}`,
	))
}

// A launch naming no chat is refused as the request it is, before anything touches the engine: no door, no RPC, no
// lease, and a sentence telling the caller to pass the chat.
func TestLaunch_ARequestNamingNoChatLaunchesNothing(t *testing.T) {
	t.Parallel()
	for name, body := range map[string]string{
		"no chat_id":             `{"source":"bundled://publish","inputs":{"lane":"a"}}`,
		"an empty chat_id":       `{"source":"bundled://publish","chat_id":""}`,
		"a model and no chat_id": `{"source":"bundled://publish","model":"claude-sonnet-4.5","effort":"high"}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, _, br := attachHub(t)
			doors := br.startCount()

			rec := postLaunch(t, h, body)

			var got struct {
				Error string `json:"error"`
				Code  string `json:"code"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("POST /api/runs answered %d %q, not the error envelope: %v", rec.Code, rec.Body.String(), err)
			}
			if rec.Code != http.StatusBadRequest || got.Code != "chat_required" {
				t.Errorf("POST /api/runs = %d code %q, want 400 chat_required", rec.Code, got.Code)
			}
			if !strings.Contains(got.Error, reportingChatGuide) {
				t.Errorf("error = %q, want it to tell the caller %q", got.Error, reportingChatGuide)
			}
			if calls := br.callLog(); len(calls) != 0 {
				t.Errorf("the refused launch called the engine: %v", calls)
			}
			if n := br.startCount() - doors; n != 0 {
				t.Errorf("the refused launch opened %d sessions, want none", n)
			}
			if _, held := h.runs.lease("wf_1"); held {
				t.Error("the refused launch left a lease")
			}
		})
	}
}

// An attached run's completion reaches its chat exactly as a run its chat's agent launched does: the lease ends, the
// chat gets run_finished, and the push names the chat.
func TestLaunchAttached_CompletionReachesTheChatAsAnAgentRunsDoes(t *testing.T) {
	t.Parallel()
	for name, launch := range map[string]func(t *testing.T, h *Runtime){
		"a run the chat's agent launched": func(t *testing.T, h *Runtime) {
			t.Helper()
			startOnChat(h)
		},
		"an attached run": func(t *testing.T, h *Runtime) {
			t.Helper()
			if rec := postLaunch(t, h, `{"source":"bundled://publish","chat_id":"c1"}`); rec.Code != http.StatusOK {
				t.Fatalf("Setup: POST /api/runs = %d %s", rec.Code, rec.Body.String())
			}
			startOnChat(h)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fp := newRunOutcomePush()
			h, _, _ := attachHub(t, WithPush(fp))
			openAttachChat(t, h)
			launch(t, h)
			if _, held := h.runs.lease("wf_1"); !held {
				t.Fatal("Setup: the run holds no lease")
			}
			before := h.bus.fanout.Position().Head

			h.translateACPEvent(attachChat, h.originOf(attachChat), runNotif(methodWFRunComplete, map[string]any{
				"workflowId": "wf_1", "status": "completed",
				"finalState": map[string]any{"workflowName": "publish"},
			}))

			if _, held := h.runs.lease("wf_1"); held {
				t.Error("the completed run still holds its lease")
			}
			finished := slices.ContainsFunc(bufferedEventsSince(h, before), func(e bufferedEvent) bool {
				return e.Type == string(marotte.EventRunFinished) && e.ChatID == string(attachChat)
			})
			if !finished {
				t.Error("the chat got no run_finished for its run")
			}
			if got := awaitRunPush(t, fp); got.body != "Workflow completed · from "+attachChatTag {
				t.Errorf("push body = %q, want the outcome from the chat %q", got.body, attachChatTag)
			}
		})
	}
}

// startOnChat delivers KAS's run_start for wf_1 on the chat's lane, parented on the chat's session.
func startOnChat(h *Runtime) {
	h.translateACPEvent(attachChat, h.originOf(attachChat), runNotif(methodWFRunStart, map[string]any{
		"workflowId": "wf_1", "workflowName": "publish", "parentSessionId": chatSession,
	}))
}

// Every reader of a lease's origin treats an attached run as it treats the chat's agent's run, and unlike a
// parentless one: its chat resumes it, its heal is addressed by its chat, its owners are known only through a
// holder, and the orphan backstop leaves it to its chat.
func TestOriginReaders_TreatAnAttachedRunAsChatParented(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		origin      runlease.Origin
		chatResumes bool
		healLane    marotte.ChatID
		known       bool
		orphanRead  bool
	}{
		{origin: runlease.OriginAgent, chatResumes: true},
		{origin: runlease.OriginAttached, chatResumes: true},
		{origin: runlease.OriginManual, healLane: marotte.RunHostChatID("wf_1"), known: true, orphanRead: true},
	} {
		t.Run(string(tc.origin), func(t *testing.T) {
			t.Parallel()
			h, _, br := newTestHub()
			t.Cleanup(func() { shutdownHub(t, h) })
			l := runlease.Lease{WorkflowID: "wf_1", Recipe: "publish", Origin: tc.origin}
			if err := h.runs.leaseStore().Put(t.Context(), &l); err != nil {
				t.Fatalf("Setup: Put: %v", err)
			}
			if got := h.runs.chatResumes("wf_1"); got != tc.chatResumes {
				t.Errorf("chatResumes = %v, want %v", got, tc.chatResumes)
			}
			if got := h.runs.parentlessRunChat("wf_1"); got != tc.healLane {
				t.Errorf("parentlessRunChat = %q, want %q", got, tc.healLane)
			}
			if _, known := RunHolders(nil, &l, nil); known != tc.known {
				t.Errorf("RunHolders known = %v, want %v", known, tc.known)
			}
			h.runs.clearBlockingOrphan(t.Context(), "wf_1", marotte.RunStatusPaused)
			if read := br.called(methodKiroWorkflowInspect); read != tc.orphanRead {
				t.Errorf("the orphan backstop read the run = %v, want %v", read, tc.orphanRead)
			}
		})
	}
}

// An engine that outlives the launch's prepare budget, in the chat's door or in what follows it, is engine_slow, the
// retryable answer, never a refusal of the chat; nothing is created.
func TestLaunchAttached_AnEngineOutlivingTheBudgetIsEngineSlow(t *testing.T) {
	t.Parallel()
	// Long enough for a loaded runner to finish the chat's door inside it: the after-the-door case needs that.
	const engineSlowBudget = time.Second
	for _, tc := range []struct {
		arrange func(t *testing.T, h *Runtime, br *fakeBridge)
		name    string
	}{
		{name: "in the door", arrange: func(t *testing.T, _ *Runtime, br *fakeBridge) {
			t.Helper()
			gate := make(chan struct{})
			t.Cleanup(func() { close(gate) })
			br.mu.Lock()
			br.startGate = gate
			br.mu.Unlock()
		}},
		{name: "after the door", arrange: func(_ *testing.T, h *Runtime, _ *fakeBridge) {
			h.coord.syncLive = func(ctx context.Context) { <-ctx.Done() }
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h, _, br := attachHub(t)
			tc.arrange(t, h, br)

			_, _, _, err := h.runs.launchAs(t.Context(), "bundled://publish", nil, marotte.RunDefaults{},
				attachedLaunch(attachChat), &launchRequest{prepareBy: engineSlowBudget, chatStamp: h.coord.turns.gates.stamp()})

			if !errors.Is(err, errEngineSlow) {
				t.Fatalf("launch = %v, want errEngineSlow", err)
			}
			rec := httptest.NewRecorder()
			writeLaunchErr(rec, err)
			if !strings.Contains(rec.Body.String(), `"code":"`+engineSlowCode+`"`) || rec.Code != http.StatusServiceUnavailable ||
				rec.Header().Get("Retry-After") == "" {
				t.Errorf("answer = %d %s Retry-After %q, want 503 %s with a Retry-After",
					rec.Code, rec.Body.String(), rec.Header().Get("Retry-After"), engineSlowCode)
			}
			if br.called(methodKiroWorkflowNew) {
				t.Error("workflow/new was sent past the prepare budget")
			}
			if _, held := h.runs.lease("wf_1"); held {
				t.Error("a launch that created nothing left a lease")
			}
		})
	}
}

// A run KAS created and then refused to invoke is deleted, attached or on a schedule's host session: KAS lists such a
// run as running (testdata/kas-probe/cancel-uninvoked.json), so left behind unleased it would refuse every later launch
// of its recipe. One KAS will not delete stays leased under its deadline and answers 502 (errLaunchUnremoved), as a run
// that may exist.
func TestLaunch_AnInvokeRefusalDeletesTheCreatedRun(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		chatID    marotte.ChatID
		deleteErr *marotte.RPCError
	}{
		{name: "attached", chatID: attachChat},
		{name: "scheduled"},
		{name: "attached, delete refused", chatID: attachChat, deleteErr: &marotte.RPCError{Code: -32603, Message: "delete refused"}},
		{name: "scheduled, delete refused", deleteErr: &marotte.RPCError{Code: -32603, Message: "delete refused"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h, _, br := attachHub(t)
			if tc.chatID != "" {
				openAttachChat(t, h)
			}
			br.setCallRPCErr(methodKiroWorkflowInvoke, &marotte.RPCError{Code: -32603, Message: "invoke refused"})
			if tc.deleteErr != nil {
				br.setCallRPCErr(methodKiroWorkflowDelete, tc.deleteErr)
			}
			var deleted atomic.Bool
			br.setOnCall(func(method string, _ map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool) {
				switch {
				case method == methodKiroWorkflowDelete:
					deleted.Store(true)
				case method == methodKiroWorkflowList && br.called(methodKiroWorkflowNew) && !deleted.Load():
					return json.RawMessage(`{"runs":[{"workflowId":"wf_1","workflowName":"publish","status":"running"}]}`),
						nil, true
				}
				return nil, nil, false
			})

			launchRefused(t, h, tc.chatID, tc.deleteErr != nil)

			if got := br.paramsFor(methodKiroWorkflowDelete)[keyWorkflowID]; got != "wf_1" {
				t.Errorf("workflow/delete params id = %v, want the created run wf_1", got)
			}
			l, held := h.runs.lease("wf_1")
			if tc.deleteErr != nil {
				if !held || !l.Bounded() {
					t.Errorf("the run KAS kept: lease held %v bounded %v, want it held under a deadline", held, l.Bounded())
				}
				return
			}
			if held {
				t.Error("the deleted run's lease survived")
			}
			if tc.chatID != "" && h.bridge.mgr.get(attachChat) == nil {
				t.Error("deleting the attached run closed the chat's own session")
			}
			br.mu.Lock()
			delete(br.callRPCErrs, methodKiroWorkflowInvoke)
			br.mu.Unlock()
			launchAgain(t, h, tc.chatID)
		})
	}
}

// launchRefused launches publish attached to chatID, or as a schedule's fire when chatID is empty, and fails t unless
// the launch was refused, as a run marotte could not remove when unremoved.
func launchRefused(t *testing.T, h *Runtime, chatID marotte.ChatID, unremoved bool) {
	t.Helper()
	if chatID == "" {
		_, _, err := launchHosted(t, h, "bundled://publish")
		if err == nil || errors.Is(err, errLaunchUnremoved) != unremoved {
			t.Fatalf("LaunchScheduled = %v, want a refusal, errLaunchUnremoved %v", err, unremoved)
		}
		return
	}
	want := http.StatusBadRequest
	if unremoved {
		want = http.StatusBadGateway
	}
	if rec := postLaunch(t, h, `{"source":"bundled://publish","chat_id":"`+string(chatID)+`"}`); rec.Code != want {
		t.Fatalf("POST /api/runs = %d %s, want %d", rec.Code, rec.Body.String(), want)
	}
}

// launchAgain launches publish as launchRefused does and fails t unless it launched.
func launchAgain(t *testing.T, h *Runtime, chatID marotte.ChatID) {
	t.Helper()
	if chatID == "" {
		if _, _, err := launchHosted(t, h, "bundled://publish"); err != nil {
			t.Errorf("the next launch = %v, want it launched", err)
		}
		return
	}
	if rec := postLaunch(t, h, `{"source":"bundled://publish","chat_id":"`+string(chatID)+`"}`); rec.Code != http.StatusOK {
		t.Errorf("the next launch = %d %s, want it launched", rec.Code, rec.Body.String())
	}
}

// A run whose host session lane is already taken when workflow/new returns is never started, so it is deleted as an
// invoke refusal's run is; one KAS will not delete stays leased under its deadline (errLaunchUnremoved).
func TestLaunch_ATakenLaneDeletesTheCreatedRun(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		deleteErr *marotte.RPCError
		name      string
	}{
		{name: "deleted"},
		{name: "delete refused", deleteErr: &marotte.RPCError{Code: -32603, Message: "delete refused"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h, _, br := attachHub(t)
			if !h.bridge.mgr.insert(marotte.RunHostChatID("wf_1"), newSharedBridge(admitAllLife{})) {
				t.Fatal("Setup: run:wf_1 was already taken")
			}
			if tc.deleteErr != nil {
				br.setCallRPCErr(methodKiroWorkflowDelete, tc.deleteErr)
			}
			var deleted atomic.Bool
			br.setOnCall(func(method string, _ map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool) {
				switch {
				case method == methodKiroWorkflowDelete:
					deleted.Store(true)
				case method == methodKiroWorkflowList && br.called(methodKiroWorkflowNew) && !deleted.Load():
					return json.RawMessage(`{"runs":[{"workflowId":"wf_1","workflowName":"publish","status":"running"}]}`),
						nil, true
				}
				return nil, nil, false
			})

			launchRefused(t, h, "", tc.deleteErr != nil)

			if got := br.paramsFor(methodKiroWorkflowDelete)[keyWorkflowID]; got != "wf_1" {
				t.Errorf("workflow/delete params id = %v, want the created run wf_1", got)
			}
			if br.called(methodKiroWorkflowInvoke) {
				t.Error("a run whose lane was taken was invoked")
			}
			l, held := h.runs.lease("wf_1")
			if tc.deleteErr != nil {
				if !held || !l.Bounded() {
					t.Errorf("the run KAS kept: lease held %v bounded %v, want it held under a deadline", held, l.Bounded())
				}
				return
			}
			if held {
				t.Error("the deleted run's lease survived")
			}
			launchAgain(t, h, "")
		})
	}
}

// refusalEnvelope decodes a POST /api/runs refusal's envelope.
func refusalEnvelope(t *testing.T, rec *httptest.ResponseRecorder) (code, text string) {
	t.Helper()
	var got struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("POST /api/runs answered %d %q, not the error envelope: %v", rec.Code, rec.Body.String(), err)
	}
	return got.Code, got.Error
}

// A launch naming a deleted chat is refused as chat_not_found before its model override is checked against the
// catalog, so it makes no engine call at all.
func TestLaunchAttached_ADeletedChatIsRefusedBeforeItsModel(t *testing.T) {
	t.Parallel()
	h, cs, br := attachHub(t)
	if _, err := testsupport.DeleteCurrent(t.Context(), cs, attachChat); err != nil {
		t.Fatalf("Setup: deleting the chat: %v", err)
	}

	rec := postLaunch(t, h, `{"source":"bundled://publish","chat_id":"c1","model":"claude-sonnet-4.5","effort":"high"}`)

	code, text := refusalEnvelope(t, rec)
	if rec.Code != http.StatusBadRequest || code != "chat_not_found" {
		t.Errorf("POST /api/runs = %d code %q, want 400 chat_not_found (%s)", rec.Code, code, text)
	}
	if calls := br.callLog(); len(calls) != 0 {
		t.Errorf("the refused launch called the engine: %v", calls)
	}
}

// A refusal of a launch logs and answers its fixed code only: nothing the request sent (its chat_id, its source, an
// agent's name) and nothing kiro-cli answered reaches the log or the body, since either can carry a credential.
func TestLaunch_ARefusalEchoesNothingTheRequestOrTheEngineSent(t *testing.T) {
	const secret = "ghp_testtoken0000000000000000000000" // gitleaks:allow
	for _, tc := range []struct {
		arrange func(br *fakeBridge)
		req     marotte.RunLaunchRequest
		name    string
		code    string
	}{
		{
			name: "a chat_id no chat has", code: "chat_not_found",
			req: marotte.RunLaunchRequest{Source: "bundled://publish", ChatID: secret},
		},
		{
			name: "a malformed chat_id", code: "chat_not_found",
			req: marotte.RunLaunchRequest{Source: "bundled://publish", ChatID: "x/" + secret},
		},
		{
			name: "a source no recipe has", code: "recipe_unknown",
			req: marotte.RunLaunchRequest{Source: "https://u:" + secret + "@example.invalid/r.yaml", ChatID: "c1"},
		},
		{
			name: "an invalid agent name", code: "agent_name_invalid",
			req: marotte.RunLaunchRequest{Source: "agent://" + secret + "/x", ChatID: "c1", Inputs: map[string]string{"prompt": "go"}},
		},
		{
			name: "kiro-cli's own refusal", code: "launch_refused",
			req: marotte.RunLaunchRequest{Source: "bundled://publish", ChatID: "c1"},
			arrange: func(br *fakeBridge) {
				br.setCallRPCErr(methodKiroWorkflowNew, &marotte.RPCError{
					Code:    -32602,
					Message: "Invalid params: token " + secret, Data: json.RawMessage(`{"details":"near ` + secret + `"}`),
				})
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureLogs(t)
			h, _, br := attachHub(t)
			openAttachChat(t, h)
			if tc.arrange != nil {
				tc.arrange(br)
			}
			body, _ := json.Marshal(tc.req)

			rec := postLaunch(t, h, string(body))

			if code, text := refusalEnvelope(t, rec); code != tc.code {
				t.Errorf("POST /api/runs = %d code %q, want code %s (%s)", rec.Code, code, tc.code, text)
			}
			if strings.Contains(rec.Body.String(), secret) {
				t.Errorf("the body echoes the secret: %s", rec.Body.String())
			}
			if strings.Contains(logs.String(), secret) {
				t.Errorf("the log echoes the secret: %s", logs.String())
			}
		})
	}
}

// A launch kiro-cli refuses after its request was answered still_applying logs the same fixed code a refusal it
// answered would: the late failure has no request left to answer, and kiro-cli's words can still carry a credential.
func TestLaunch_ARefusalAfterStillApplyingLogsNothingTheEngineSent(t *testing.T) {
	const secret = "ghp_testtoken0000000000000000000000" // gitleaks:allow
	stalledLaunch(t, func(t *testing.T) {
		logs := captureLogs(t)
		h, _, br := attachHub(t, withAnswerBudget(50*time.Millisecond))
		openAttachChat(t, h)
		refuse := make(chan struct{})
		t.Cleanup(func() {
			select {
			case <-refuse:
			default:
				close(refuse)
			}
		})
		br.mu.Lock()
		br.onCallFails = func(method string, _ map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool, error) {
			if method != methodKiroWorkflowNew {
				return nil, nil, false, nil
			}
			<-refuse
			_, err := refusedCall(&marotte.RPCError{Code: -32602, Message: "Invalid params: token " + secret})
			return nil, nil, false, err
		}
		br.mu.Unlock()
		reqCtx, walkAway := context.WithCancel(context.Background())
		defer walkAway()
		req := httptest.NewRequestWithContext(reqCtx, http.MethodPost, "/api/runs", strings.NewReader(attachLaunchBody))

		rec := answeredWithin(t, func(w http.ResponseWriter) { h.runRoutes.handleLaunch(w, req) })
		assertStillApplying(t, rec)
		walkAway()
		close(refuse)
		waitUntil(t, "the late refusal's log line", func() bool {
			return strings.Contains(logs.String(), "failed after its request was told it is still applying")
		})

		if !strings.Contains(logs.String(), string(marotte.RunLaunchRefused)) {
			t.Errorf("the late refusal's log names no %s code: %s", marotte.RunLaunchRefused, logs.String())
		}
		if strings.Contains(logs.String(), secret) {
			t.Errorf("the log echoes kiro-cli's late refusal: %s", logs.String())
		}
	})
}
