package forges

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/logsafe"
)

// The action segment and query parameter the repository routes read.
const (
	stateClose   = "close"
	fieldHeadSHA = "head_sha"
	// fieldAccount is the sign-in the caller's row was read through. A change it asks for is made as that one or not at all.
	fieldAccount = "account"
)

// meantAnother reports a change that was asked for as another sign-in than account.
func meantAnother(r *http.Request, account string) bool {
	meant := r.URL.Query().Get(fieldAccount)
	return r.Method != http.MethodGet && meant != "" && meant != account
}

// The {repo_id} segment is decoded once on the connection's family. `?refresh=1` is the reader
// asking for the truth, as a `POST /api/git/status-all` fetch is on the local side.
func (h *HTTPHandler) handleRepos(w http.ResponseWriter, r *http.Request, id, rest string) {
	held, ok := h.handle(w, id)
	if !ok {
		return
	}
	rh := &held
	if meantAnother(r, rh.account) {
		writeMutationError(w, errAccountChanged)
		return
	}
	force := r.URL.Query().Get("refresh") == "1"
	if rest == "" {
		h.handleRepoList(w, r, rh, force)
		return
	}
	segment, sub, _ := splitFirst(rest)
	// The library accepts only the canonical encoding, so ref.ID is the id this
	// server mints and keys every cache entry on.
	ref, err := forgeapi.DecodeRepoRef(segment, rh.family)
	if err != nil {
		writeOpsError(w, r, err)
		return
	}
	if sub == "" {
		httpreply.BadRequest(w, "missing sub-resource (prs/issues/checks/releases/labels/affordances)")
		return
	}
	op, tail, _ := splitFirst(sub)
	switch op {
	case "prs":
		if tail == "" {
			h.handlePRCollection(w, r, rh, ref, force)
			return
		}
		if !strings.Contains(tail, "/") {
			handlePRDetail(w, r, rh.core, ref, tail)
			return
		}
		if numStr, op, _ := splitFirst(tail); op == "merge" {
			h.handleMerge(w, r, rh, ref, numStr)
			return
		}
		h.handlePRAction(w, r, rh, ref, tail)
	case "issues":
		h.handleIssues(w, r, rh, ref, tail)
	case "checks":
		handleChecks(w, r, rh.core, ref)
	case "releases":
		h.handleReleases(w, r, rh, ref)
	case "labels":
		handleLabels(w, r, rh.core, ref)
	case "affordances":
		h.handleAffordances(w, r, rh, ref, force)
	default:
		httpreply.NotFound(w, "unknown repo sub-resource")
	}
}

// mutated follows a successful mutation of ref: its cached lists go, and the
// inventory is asked to read the connection again. It answers the id of the
// cycle that reads the change.
func (h *HTTPHandler) mutated(rh *readHandle, ref forgeapi.RepoRef) string {
	h.manager.evictRepo(rh.id, ref.ID)
	return h.askCycle()
}

// writeChangeError answers a change of ref that failed. Where the site's answer was lost it may have been made all the
// same, so the lists are read again.
func (h *HTTPHandler) writeChangeError(w http.ResponseWriter, r *http.Request, rh *readHandle, ref forgeapi.RepoRef, err error) {
	if fe, ok := errors.AsType[*forgeapi.Error](err); ok && fe.Code == forgeapi.CodeOutcomeUnknown {
		h.mutated(rh, ref)
	}
	writeOpsError(w, r, err)
}

// askCycle asks for a cycle that begins after any in flight, which may have
// read the repository before the change, and answers its id. A handler no
// poller was wired to has no inventory and answers "0".
func (h *HTTPHandler) askCycle() string {
	if h.poller == nil {
		return "0"
	}
	return strconv.FormatUint(h.poller.cycles.ask(), 10)
}

// routeListStates are the filters `?state=` names, in the library's spellings.
var routeListStates = []forgeapi.ListState{
	forgeapi.ListStateOpen, forgeapi.ListStateClosed, forgeapi.ListStateMerged, forgeapi.ListStateAll,
}

// listRequestOf reads a list route's `?state=` and `?after=`. An absent state is the library's default, open; any other
// text is the unknown member. The library refuses that as list_state_invalid and a malformed cursor as cursor_invalid
// before it asks the site.
func listRequestOf(q url.Values) listRequest {
	req := listRequest{after: forgeapi.Cursor(q.Get("after"))}
	if raw := q.Get("state"); raw != "" {
		req.named = true
		for _, s := range routeListStates {
			if s.String() == raw {
				req.state = s
			}
		}
	}
	return req
}

func (h *HTTPHandler) handleRepoList(w http.ResponseWriter, r *http.Request, rh *readHandle, force bool) {
	if r.Method != http.MethodGet {
		httpreply.MethodNotAllowed(w, http.MethodGet)
		return
	}
	req := listRequestOf(r.URL.Query())
	page, err := h.manager.repoPage(r.Context(), rh, &req, force)
	if err != nil {
		writeOpsError(w, r, err)
		return
	}
	httpserver.WriteJSON(w, page)
}

type createPRBody struct {
	Title        string   `json:"title"`
	Body         string   `json:"body,omitempty"`
	SourceBranch string   `json:"source_branch"`
	TargetBranch string   `json:"target_branch"`
	Labels       []string `json:"labels,omitempty"`
	Draft        bool     `json:"draft,omitempty"`
}

// handlePRCollection serves the repo-level PR endpoints: list (GET) and create
// (POST), which answers the new row.
func (h *HTTPHandler) handlePRCollection(w http.ResponseWriter, r *http.Request, rh *readHandle, ref forgeapi.RepoRef, force bool) {
	switch r.Method {
	case http.MethodGet:
		req := listRequestOf(r.URL.Query())
		page, err := h.manager.prPage(r.Context(), rh, ref, &req, force)
		if err != nil {
			writeOpsError(w, r, err)
			return
		}
		httpserver.WriteJSON(w, page)
	case http.MethodPost:
		var params createPRBody
		if err := httpserver.DecodeJSONInto(w, r, &params, httpserver.MaxJSONBody); err != nil {
			httpreply.BadRequest(w, "invalid json")
			return
		}
		created, err := rh.core.CreatePR(r.Context(), ref, forgeapi.NewPullRequest{
			Title: params.Title, Body: params.Body, SourceBranch: params.SourceBranch,
			TargetBranch: params.TargetBranch, Labels: params.Labels, Draft: params.Draft,
		})
		if err != nil {
			h.writeChangeError(w, r, rh, ref, err)
			return
		}
		h.mutated(rh, ref)
		httpserver.WriteJSON(w, prWire(&created))
	default:
		httpreply.MethodNotAllowed(w, http.MethodGet, http.MethodPost)
	}
}

// It is read on every open rather than cached, because it is the read a person makes to see the
// current state. A non-positive number is the library's to refuse.
func handlePRDetail(w http.ResponseWriter, r *http.Request, core site, ref forgeapi.RepoRef, numStr string) {
	if r.Method != http.MethodGet {
		httpreply.MethodNotAllowed(w, http.MethodGet)
		return
	}
	number, err := strconv.Atoi(numStr)
	if err != nil {
		httpreply.BadRequest(w, "invalid PR number")
		return
	}
	pr, err := core.ReadPR(r.Context(), ref, forgeapi.PRRef{Number: number}, noReviews)
	if err != nil {
		writeOpsError(w, r, err)
		return
	}
	detail := PRDetail{PR: prWire(&pr)}
	if pr.HeadSHA != "" {
		checks, statusErr := core.CommitStatus(r.Context(), ref, pr.HeadSHA)
		if statusErr != nil {
			writeOpsError(w, r, statusErr)
			return
		}
		folded := commitChecksWire(&checks)
		detail.Checks = &folded
	}
	httpserver.WriteJSON(w, detail)
}

// Marotte's own refusals on the merge route, in the forge error envelope.
const (
	// codeMergeInvalid answers a body that is not JSON of the merge's shape, or
	// whose intent is not one of the library's spellings.
	codeMergeInvalid = "merge_invalid"
	// codeMergePathGone answers a merge confirmed for a queue or a stack that the site has no longer.
	codeMergePathGone = "merge_path_gone"
)

// mergeBody is the merge the person confirmed, with the values of the row they saw.
type mergeBody struct {
	Stack        *PRStack `json:"stack"`
	Intent       string   `json:"intent"`
	Strategy     string   `json:"strategy"`
	HeadSHA      string   `json:"head_sha"`
	TargetBranch string   `json:"target_branch"`
	MergePath    string   `json:"merge_path"`
	RepoForgeID  int64    `json:"repo_forge_id"`
	Auto         bool     `json:"auto"`
	// LatestHead says they were told that an armed merge takes later pushes too.
	LatestHead   bool `json:"latest_head"`
	DeleteBranch bool `json:"delete_branch"`
}

// mergeIntents are the intents a merge body may name, in the library's spellings.
var mergeIntents = []forgeapi.MergeIntent{forgeapi.IntentDefault, forgeapi.IntentSquash, forgeapi.IntentNoSquash}

// handleMerge serves one pull request's merge: POST merges it and answers the
// outcome, GET reads its merge state back, the read that follows an accepted or
// queued merge, with its place unless `?merge_path=` says that it goes another way. Neither is cached.
func (h *HTTPHandler) handleMerge(w http.ResponseWriter, r *http.Request, rh *readHandle, ref forgeapi.RepoRef, numStr string) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		httpreply.MethodNotAllowed(w, http.MethodGet, http.MethodPost)
		return
	}
	number, err := strconv.Atoi(numStr)
	if err != nil {
		httpreply.BadRequest(w, "invalid PR number")
		return
	}
	pr := forgeapi.PRRef{Number: number}
	key := fmt.Sprintf("%s %s %d", rh.id, ref.ID, number)
	if r.Method == http.MethodGet {
		h.readMerge(w, r, rh.core, ref, pr, key)
		return
	}
	req, ok := mergeRequestOf(w, r)
	if !ok {
		return
	}
	if held := h.merges.of(key); held.refused != "" {
		h.merges.learn(key, held, heldMerge{}) // the reason of the try before says nothing about this one
	}
	answer, err := rh.core.Merge(r.Context(), ref, pr, req)
	if err == nil && answer.refusal != nil {
		err = answer.refusal
	}
	if fe, ok := errors.AsType[*forgeapi.Error](err); ok && fe.Code == forgeapi.CodeCapabilityUnsupported && req.path != pathDirect {
		writeMergeRefusal(w, http.StatusConflict, codeMergePathGone,
			"this pull request no longer goes through a queue or a stack, so nothing was merged; read the list again and merge it")
		return
	}
	if err != nil {
		h.writeChangeError(w, r, rh, ref, err)
		return
	}
	h.merges.begin(key, answer.ticket)
	cycle := h.mutated(rh, ref)
	httpserver.WriteJSON(w, MergeResult{Outcome: mergeOutcomeWire(&answer), CycleID: cycle})
}

// refusal is why the site gave up the merge that key holds, "" while it is at it and where it holds none.
func (h *HTTPHandler) refusal(ctx context.Context, core site, ref forgeapi.RepoRef, pr forgeapi.PRRef, repoForgeID int64, key string) string {
	held := h.merges.of(key)
	if held.ticket == "" {
		return held.refused
	}
	end, err := core.MergeEnd(ctx, ref, pr, repoForgeID, held.ticket)
	if err != nil {
		return "" // the ticket stays good, so the next read asks again
	}
	next := heldMerge{at: held.at, ticket: end.ticket}
	if end.refusal != nil {
		next.refused = logsafe.Field(sentenceOf(end.refusal))
	}
	h.merges.learn(key, held, next)
	return next.refused
}

func (h *HTTPHandler) readMerge(w http.ResponseWriter, r *http.Request, core site, ref forgeapi.RepoRef, pr forgeapi.PRRef, key string) {
	status, err := core.MergeStatus(r.Context(), ref, pr, repoForgeIDOf(r))
	if err != nil {
		writeOpsError(w, r, err)
		return
	}
	place, refused := noPlace, ""
	if status.State == forgeapi.PRStateOpen {
		place.state = placeUnknown
		if path := r.URL.Query().Get("merge_path"); path == "" || path == pathQueue {
			if target, err := core.MergeTarget(r.Context(), ref, pr); err == nil {
				place = target.place
			}
		}
		if place.position < 0 {
			refused = h.refusal(r.Context(), core, ref, pr, repoForgeIDOf(r), key)
		}
	}
	out := mergeStatusWire(&status, place)
	out.Refused = refused
	httpserver.WriteJSON(w, out)
}

// repoForgeIDOf is the repository's own number at its site as the caller's row showed it, which the library compares.
func repoForgeIDOf(r *http.Request) int64 {
	n, _ := strconv.ParseInt(r.URL.Query().Get("repo_forge_id"), 10, 64)
	return n
}

// mergeRequestOf reads the merge body, answering the refusal itself and false
// when the body does not say what to merge. The pins, the strategy's
// spelling and whether the repository needs one named are the library's to check.
func mergeRequestOf(w http.ResponseWriter, r *http.Request) (*confirmed, bool) {
	var body mergeBody
	if err := httpserver.DecodeJSONInto(w, r, &body, httpserver.MaxJSONBody); err != nil {
		writeMergeRefusal(w, http.StatusBadRequest, codeMergeInvalid,
			"the body must be {intent, strategy?, head_sha, target_branch, repo_forge_id, merge_path, stack?, auto?, latest_head?, delete_branch?}")
		return nil, false
	}
	i := slices.IndexFunc(mergeIntents, func(in forgeapi.MergeIntent) bool { return in.String() == body.Intent })
	if i < 0 {
		writeMergeRefusal(w, http.StatusBadRequest, codeMergeInvalid, "intent must be default, squash or no_squash")
		return nil, false
	}
	if !slices.Contains([]string{"", pathDirect, pathQueue, pathStack, pathUnknown}, body.MergePath) {
		writeMergeRefusal(w, http.StatusBadRequest, codeMergeInvalid, "merge_path must be direct, queue, stack or unknown")
		return nil, false
	}
	throughSite := body.MergePath == pathQueue || body.MergePath == pathStack
	// An auto-merge keeps its method for the day the queue is gone.
	if body.DeleteBranch && throughSite || body.Strategy != "" && body.MergePath == pathQueue && !body.Auto {
		writeMergeRefusal(w, http.StatusBadRequest, codeMergeInvalid,
			"a queue picks the method, and only a direct merge deletes the branch: leave out strategy or delete_branch")
		return nil, false
	}
	return &confirmed{
		path: body.MergePath, stack: body.Stack,
		Intent: mergeIntents[i], Strategy: body.Strategy,
		HeadSHA: body.HeadSHA, BaseRef: body.TargetBranch, RepoForgeID: body.RepoForgeID,
		DeleteBranch: body.DeleteBranch, AutoMerge: body.Auto, ArmLatestHead: body.LatestHead,
	}, true
}

func writeMergeRefusal(w http.ResponseWriter, status int, code, msg string) {
	httpserver.WriteJSONStatus(w, status, httpreply.ErrorJSONWithCode(msg, code))
}

// handlePRAction serves the per-PR mutations, all POST-only: close and reopen
// answer the row as the forge left it, rerun answers ok.
func (h *HTTPHandler) handlePRAction(w http.ResponseWriter, r *http.Request, rh *readHandle, ref forgeapi.RepoRef, tail string) {
	numStr, op, _ := splitFirst(tail)
	number, err := strconv.Atoi(numStr)
	if err != nil {
		httpreply.BadRequest(w, "invalid PR number")
		return
	}
	if r.Method != http.MethodPost {
		httpreply.MethodNotAllowed(w, http.MethodPost)
		return
	}
	pr := forgeapi.PRRef{Number: number}
	var row forgeapi.PullRequest
	switch op {
	case stateClose:
		row, err = rh.core.ClosePR(r.Context(), ref, pr)
	case "reopen":
		row, err = rh.core.ReopenPR(r.Context(), ref, pr)
	case "rerun":
		h.handlePRRerun(w, r, rh, ref, pr)
		return
	default:
		httpreply.NotFound(w, "unknown PR action")
		return
	}
	if err != nil {
		h.writeChangeError(w, r, rh, ref, err)
		return
	}
	cycle := h.mutated(rh, ref)
	httpserver.WriteJSON(w, PRChanged{PR: prWire(&row), CycleID: cycle})
}

// handlePRRerun re-runs a PR's failed CI (on Forgejo 17 and later its whole
// run, passed jobs included) pinned to `?head_sha=`, the head the caller's row
// displayed: a re-run can trigger a deployment, so the library refuses one for
// any other commit. No pin re-runs the head as it is now. A re-run changes no
// forge object, so it evicts nothing; the checks it restarts are the cycle's to
// read.
func (h *HTTPHandler) handlePRRerun(w http.ResponseWriter, r *http.Request, rh *readHandle, ref forgeapi.RepoRef, pr forgeapi.PRRef) {
	if err := rh.core.RerunFailedChecks(r.Context(), ref, pr, r.URL.Query().Get(fieldHeadSHA)); err != nil {
		writeOpsError(w, r, err)
		return
	}
	if h.poller != nil {
		h.poller.refill(rh.id, ref.ID, pr.Number)
	}
	h.askCycle()
	httpserver.OK(w)
}

func (h *HTTPHandler) handleIssues(w http.ResponseWriter, r *http.Request, rh *readHandle, ref forgeapi.RepoRef, tail string) {
	if tail == "" {
		h.handleIssueCollection(w, r, rh, ref)
		return
	}
	h.handleIssueAction(w, r, rh, ref, tail)
}

type createIssueBody struct {
	Title  string   `json:"title"`
	Body   string   `json:"body,omitempty"`
	Labels []string `json:"labels,omitempty"`
}

// handleIssueCollection serves the repo-level issue endpoints: list (GET) and
// create (POST), which answers the new issue.
func (h *HTTPHandler) handleIssueCollection(w http.ResponseWriter, r *http.Request, rh *readHandle, ref forgeapi.RepoRef) {
	switch r.Method {
	case http.MethodGet:
		req := listRequestOf(r.URL.Query())
		page, err := rh.core.ListIssues(r.Context(), ref, req.options()...)
		if err != nil {
			writeOpsError(w, r, err)
			return
		}
		httpserver.WriteJSON(w, issueListWire(&page))
	case http.MethodPost:
		var params createIssueBody
		if err := httpserver.DecodeJSONInto(w, r, &params, httpserver.MaxJSONBody); err != nil {
			httpreply.BadRequest(w, "invalid json")
			return
		}
		created, err := rh.core.CreateIssue(r.Context(), ref, forgeapi.NewIssue{
			Title: params.Title, Body: params.Body, Labels: params.Labels,
		})
		if err != nil {
			h.writeChangeError(w, r, rh, ref, err)
			return
		}
		h.mutated(rh, ref)
		httpserver.WriteJSON(w, issueWire(&created))
	default:
		httpreply.MethodNotAllowed(w, http.MethodGet, http.MethodPost)
	}
}

// handleIssueAction serves the per-issue action endpoints: close, which answers
// the issue as the forge left it.
func (h *HTTPHandler) handleIssueAction(w http.ResponseWriter, r *http.Request, rh *readHandle, ref forgeapi.RepoRef, tail string) {
	numStr, op, _ := splitFirst(tail)
	number, err := strconv.Atoi(numStr)
	if err != nil {
		httpreply.BadRequest(w, "invalid issue number")
		return
	}
	if op != stateClose {
		httpreply.NotFound(w, "unknown issue action")
		return
	}
	if r.Method != http.MethodPost {
		httpreply.MethodNotAllowed(w, http.MethodPost)
		return
	}
	closed, err := rh.core.CloseIssue(r.Context(), ref, forgeapi.IssueRef{Number: number}, forgeapi.IssueClose{})
	if err != nil {
		h.writeChangeError(w, r, rh, ref, err)
		return
	}
	h.mutated(rh, ref)
	httpserver.WriteJSON(w, issueWire(&closed))
}

// handleChecks answers the folded CI verdict of `?ref=`, a branch or a SHA. The
// library refuses an empty or malformed ref as ref_invalid before any request.
func handleChecks(w http.ResponseWriter, r *http.Request, core site, ref forgeapi.RepoRef) {
	if r.Method != http.MethodGet {
		httpreply.MethodNotAllowed(w, http.MethodGet)
		return
	}
	checks, err := core.CommitStatus(r.Context(), ref, r.URL.Query().Get("ref"))
	if err != nil {
		writeOpsError(w, r, err)
		return
	}
	httpserver.WriteJSON(w, commitChecksWire(&checks))
}

func (h *HTTPHandler) handleReleases(w http.ResponseWriter, r *http.Request, rh *readHandle, ref forgeapi.RepoRef) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		httpreply.MethodNotAllowed(w, http.MethodGet, http.MethodPost)
		return
	}
	if r.Method == http.MethodPost {
		h.createRelease(w, r, rh, ref)
		return
	}
	req := listRequestOf(r.URL.Query())
	page, err := rh.core.ListReleases(r.Context(), ref, req.options()...)
	if err != nil {
		writeOpsError(w, r, err)
		return
	}
	httpserver.WriteJSON(w, releaseListWire(&page))
}

type createReleaseBody struct {
	TagName    string `json:"tag_name"`
	Name       string `json:"name,omitempty"`
	Body       string `json:"body,omitempty"`
	Target     string `json:"target,omitempty"` // commit SHA or branch
	Draft      bool   `json:"draft,omitempty"`
	Prerelease bool   `json:"prerelease,omitempty"`
}

func (h *HTTPHandler) createRelease(w http.ResponseWriter, r *http.Request, rh *readHandle, ref forgeapi.RepoRef) {
	var params createReleaseBody
	if err := httpserver.DecodeJSONInto(w, r, &params, httpserver.MaxJSONBody); err != nil {
		httpreply.BadRequest(w, "invalid json")
		return
	}
	created, err := rh.core.CreateRelease(r.Context(), ref, forgeapi.NewRelease{
		TagName: params.TagName, Name: params.Name, Body: params.Body, Target: params.Target,
		Draft: params.Draft, Prerelease: params.Prerelease,
	})
	if err != nil {
		h.writeChangeError(w, r, rh, ref, err)
		return
	}
	h.mutated(rh, ref)
	httpserver.WriteJSON(w, releaseWire(&created))
}

// A mutation of the repository evicts the cached answer with its lists.
func (h *HTTPHandler) handleAffordances(w http.ResponseWriter, r *http.Request, rh *readHandle, ref forgeapi.RepoRef, force bool) {
	if r.Method != http.MethodGet {
		httpreply.MethodNotAllowed(w, http.MethodGet)
		return
	}
	aff, err := h.manager.repoAffordances(r.Context(), rh, ref, force)
	if err != nil {
		writeOpsError(w, r, err)
		return
	}
	httpserver.WriteJSON(w, aff)
}

func handleLabels(w http.ResponseWriter, r *http.Request, core site, ref forgeapi.RepoRef) {
	if r.Method != http.MethodGet {
		httpreply.MethodNotAllowed(w, http.MethodGet)
		return
	}
	req := listRequestOf(r.URL.Query())
	page, err := core.ListLabels(r.Context(), ref, req.options()...)
	if err != nil {
		writeOpsError(w, r, err)
		return
	}
	httpserver.WriteJSON(w, labelListWire(&page))
}
