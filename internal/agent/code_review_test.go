package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

func TestCodeReviewList_WalksPages(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	var tokens []any
	br.setOnCall(func(method string, params map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool) {
		if method != methodKiroCodeReviewList {
			return nil, nil, false
		}
		tokens = append(tokens, params["nextToken"])
		if params["nextToken"] == nil {
			return json.RawMessage(`{"reviews":[{"reviewId":"rev-000000000000000000000001","status":"COMPLETED","latestIteration":1}],"nextToken":"t2"}`), nil, true
		}
		return json.RawMessage(`{"reviews":[{"reviewId":"rev-000000000000000000000001","status":"COMPLETED"},` +
			`{"reviewId":"rev-000000000000000000000002","status":"RUNNING","repo":"marotte","headRef":"dev"}]}`), nil, true
	})

	mux := http.NewServeMux()
	h.config.registerCodeReviewRoutes(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/code-reviews", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/code-reviews = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	var body codeReviewListResponse
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if len(body.Reviews) != 2 || body.Reviews[0].ReviewID != "rev-000000000000000000000001" ||
		body.Reviews[1].Repo != "marotte" || body.Reviews[1].HeadRef != "dev" {
		t.Errorf("reviews = %+v, want the two reviews once each, in order", body.Reviews)
	}
	if len(tokens) != 2 || tokens[0] != nil || tokens[1] != "t2" {
		t.Errorf("list calls carried nextToken %v, want [<none> t2]", tokens)
	}
}

func TestCodeReviewGet_NotEnabledIsTheOffState(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		reason   string
		wantCode int
	}{
		{"the connection switch is off", codeReviewNotEnabledReason, http.StatusConflict},
		{"a review the service cannot find", codeReviewNotFoundReason, http.StatusNotFound},
		{"any other refusal", "SIGNED_OUT", http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, _, br := newTestHub()
			t.Cleanup(func() { shutdownHub(t, h) })
			br.callRPCErrs = map[string]*marotte.RPCError{methodKiroCodeReviewGet: {
				Code: -32000, Message: "The service said no.",
				Data: json.RawMessage(`{"reason":"` + tc.reason + `"}`),
			}}
			mux := http.NewServeMux()
			h.config.registerCodeReviewRoutes(mux)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/code-reviews/rev-0123456789abcdef01234567", nil))
			if rec.Code != tc.wantCode {
				t.Fatalf("GET = %d, want %d (%s)", rec.Code, tc.wantCode, rec.Body.String())
			}
			var body map[string]string
			if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			switch {
			case tc.reason == codeReviewNotEnabledReason && (body["code"] != codeReviewOffCode ||
				body["error"] != "Kiro reviewer is off. Turn it on in Settings, Agent capabilities."):
				t.Errorf("body = %v, want code %q and the switch's name", body, codeReviewOffCode)
			case tc.reason != codeReviewNotEnabledReason && body["error"] != "The service said no.":
				t.Errorf("body = %v, want KAS's message as the error", body)
			}
		})
	}
}

func TestCodeReviewGet_ProjectsTheFindings(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	br.callResults = map[string]json.RawMessage{methodKiroCodeReviewGet: json.RawMessage(`{` +
		`"review":{"reviewId":"rev-0123456789abcdef01234567","level":"standard","iterationBudget":3,"latestIteration":2,"iterations":[{"number":1,"status":"COMPLETED"},{"number":2,"status":"COMPLETED"}]},` +
		`"iteration":{"number":2,"status":"PARTIAL","outcome":"findings","counts":{"total":1},"startedAt":"2025-12-15T10:00:00.000Z","completedAt":"2025-12-15T10:04:00.000Z",` +
		`"error":{"code":"E","stage":"verify","message":"One reviewer timed out."},` +
		`"completeness":{"reviewersPlanned":4,"reviewersSucceeded":3,"reviewersFailed":[{"reviewer":"r4","code":"TIMEOUT"}]}},` +
		`"findings":[{"findingId":"f-0123456789abcdef","file":"main.go","startLine":4,"endLine":6,"title":"Leak","explanation":"e","suggestion":"s","severity":"high","category":"bug","state":"open","blocking":true}]}`)}
	mux := http.NewServeMux()
	h.config.registerCodeReviewRoutes(mux)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/code-reviews/rev-0123456789abcdef01234567", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	raw := rec.Body.Bytes()
	var body codeReviewOneResponse
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	if body.Review.Status != "PARTIAL" || body.Review.LatestIteration != 2 || body.Iteration.Number != 2 {
		t.Errorf("review, iteration = %+v, %+v, want the latest iteration's status", body.Review, body.Iteration)
	}
	var wire struct {
		Review struct {
			IterationBudget int `json:"iteration_budget"`
		} `json:"review"`
		Iteration struct {
			StartedAt          string                   `json:"started_at"`
			CompletedAt        string                   `json:"completed_at"`
			Error              struct{ Message string } `json:"error"`
			ReviewersPlanned   int                      `json:"reviewers_planned"`
			ReviewersSucceeded int                      `json:"reviewers_succeeded"`
		} `json:"iteration"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	if wire.Review.IterationBudget != 3 {
		t.Errorf("review.iteration_budget = %d, want KAS's iterationBudget 3", wire.Review.IterationBudget)
	}
	if it := wire.Iteration; it.StartedAt != "2025-12-15T10:00:00.000Z" || it.CompletedAt != "2025-12-15T10:04:00.000Z" ||
		it.ReviewersPlanned != 4 || it.ReviewersSucceeded != 3 || it.Error.Message != "One reviewer timed out." {
		t.Errorf("iteration = %+v, want KAS's times, completeness counts and error message", it)
	}
	if len(body.Findings) != 1 || body.Findings[0].File != "main.go" || body.Findings[0].StartLine != 4 ||
		body.Findings[0].EndLine != 6 || body.Findings[0].Suggestion != "s" {
		t.Errorf("findings = %+v, want main.go:4-6 with its suggestion", body.Findings)
	}
	if got := br.paramsFor(methodKiroCodeReviewGet)["reviewId"]; got != "rev-0123456789abcdef01234567" {
		t.Errorf("get reviewId = %v", got)
	}

	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/code-reviews/not-a-review", nil))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("GET of a malformed id = %d, want 400 before any engine call", rec.Code)
	}
}

func TestCodeReviewChanged_BroadcastsForItsChat(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	if _, err := cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.RecordSession("sess_review")
		return true
	}); err != nil {
		t.Fatalf("seed chat: %v", err)
	}
	before := len(eventsOfType(h, marotte.EventCodeReviewChanged))
	msg := &marotte.RPCResponse{Method: methodKiroCodeReviewChanged, Params: json.RawMessage(
		`{"sessionId":"sess_review","reviewId":"rev-0123456789abcdef01234567","status":"COMPLETED","iteration":1}`,
	)}
	if !h.dispatchWorkspace(t.Context(), "", nil, msg) {
		t.Fatal("_kiro/codeReview/changed is not a workspace notification")
	}
	got := eventsOfType(h, marotte.EventCodeReviewChanged)
	if len(got) != before+1 {
		t.Fatalf("code_review_changed events = %d, want %d", len(got), before+1)
	}
	var p marotte.CodeReviewChangedPayload
	if err := json.Unmarshal(got[len(got)-1].Payload, &p); err != nil {
		t.Fatal(err)
	}
	if p.ChatID != "c1" || p.ReviewID != "rev-0123456789abcdef01234567" || p.Status != "COMPLETED" {
		t.Errorf("payload = %+v, want chat c1, the review id and COMPLETED", p)
	}
}

func TestCodeReviewChanged_TracksTheChatsReview(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	cs.seed(t, "c1", func(c *marotte.Chat) { c.RecordSession("sess_review") })
	changed := func(session, review, repo string) {
		t.Helper()
		msg := &marotte.RPCResponse{Method: methodKiroCodeReviewChanged, Params: json.RawMessage(
			`{"sessionId":"` + session + `","reviewId":"` + review + `","status":"RUNNING","iteration":1,"repo":"` + repo + `"}`,
		)}
		if !h.dispatchWorkspace(t.Context(), "", nil, msg) {
			t.Fatal("_kiro/codeReview/changed is not a workspace notification")
		}
	}
	reviews := func() []marotte.ChatCodeReview {
		t.Helper()
		c, found, err := cs.Lookup(t.Context(), "c1")
		if err != nil || !found {
			t.Fatalf("lookup c1: found %t, %v", found, err)
		}
		return c.CodeReviews
	}
	changed("sess_review", "rev-0123456789abcdef01234567", "marotte")
	changed("sess_review", "rev-0123456789abcdef01234567", "")
	changed("sess_other", "rev-fedcba9876543210fedcba98", "go")
	got := reviews()
	if len(got) != 1 || got[0] != (marotte.ChatCodeReview{ReviewID: "rev-0123456789abcdef01234567", Repo: "marotte"}) {
		t.Errorf("c1 code_reviews = %+v, want its own session's review once, with the repo its first change named", got)
	}
}

// A list Kiro keeps continuing past the page bound, or whose cursor repeats, is answered as partial; a list that ends
// is not.
func TestCodeReviewList_SaysWhenTheListIsPartial(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		next        func(call int) string
		wantPartial bool
		wantCalls   int
	}{
		"a list that ends":        {next: func(call int) string { return map[int]string{0: "t1"}[call] }, wantCalls: 2},
		"a cursor past the bound": {next: func(call int) string { return "t" + string(rune('a'+call)) }, wantPartial: true, wantCalls: codeReviewMaxPages},
		"a cursor that repeats":   {next: func(int) string { return "same" }, wantPartial: true, wantCalls: 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, _, br := newTestHub()
			t.Cleanup(func() { shutdownHub(t, h) })
			calls := 0
			br.setOnCall(func(method string, _ map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool) {
				if method != methodKiroCodeReviewList {
					return nil, nil, false
				}
				next := tc.next(calls)
				calls++
				return json.RawMessage(`{"reviews":[],"nextToken":"` + next + `"}`), nil, true
			})
			mux := http.NewServeMux()
			h.config.registerCodeReviewRoutes(mux)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/code-reviews", nil))
			var body struct {
				Partial bool `json:"partial"`
			}
			if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if body.Partial != tc.wantPartial || calls != tc.wantCalls {
				t.Errorf("partial = %t after %d calls, want %t after %d", body.Partial, calls, tc.wantPartial, tc.wantCalls)
			}
		})
	}
}
