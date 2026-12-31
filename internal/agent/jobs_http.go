package agent

// The background jobs' routes: the running list the jobs tracker and the chat list read, and a job's Stop and output,
// each sent on the chat's own session (KAS keys jobs by session).

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/ids"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rpcerr"
	"github.com/cplieger/marotte/internal/sanitize"
	"github.com/cplieger/marotte/internal/translate"
)

// jobReadBudget bounds a read of a job's output, which KAS answers from a 128 KiB log tail.
const jobReadBudget = 15 * time.Second

// jobStopBudget bounds a stop. KAS waits up to 31 s for the job's end (its stopWaitMs), the page 30 s for an answer. A
// var for its test.
var jobStopBudget = 28 * time.Second

// KAS's default and ceiling for _kiro/job/output's line count.
const (
	jobOutputDefaultLines = 100
	jobOutputMaxLines     = 1000
)

// jobOutputWindowBytes is the log tail KAS reads _kiro/job/output's lines from (its readTail).
const jobOutputWindowBytes = 128 << 10

// rpcInvalidParams is JSON-RPC's invalid-params code, KAS's answer for a job id its session does not hold.
const rpcInvalidParams = -32602

// maxJobRefBytes bounds a job or tool call id; KAS's ids are short.
const maxJobRefBytes = 256

func (rt *Runtime) registerJobRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/jobs", rt.handleJobs)
	mux.HandleFunc("POST /api/chats/{id}/jobs/{job}/cancel", rt.handleJobCancel)
	mux.HandleFunc("GET /api/chats/{id}/jobs/{job}/output", rt.handleJobOutput)
}

// liveJobs is every chat's running jobs whose session is still the chat's: a chat's jobs end with its session.
func (rt *Runtime) liveJobs() map[marotte.ChatID][]marotte.BackgroundJobPayload {
	out := map[marotte.ChatID][]marotte.BackgroundJobPayload{}
	for chatID, c := range rt.translator.RunningJobs() {
		if sb := rt.coord.bridgeFor(chatID); sb != nil && sb.hasSession() && string(sb.SessionID()) == c.Session {
			out[chatID] = c.Jobs
		}
	}
	return out
}

func (rt *Runtime) handleJobs(w http.ResponseWriter, _ *http.Request) {
	out := marotte.BackgroundJobsView{Jobs: []marotte.BackgroundJobPayload{}}
	jobs := rt.liveJobs()
	for _, chatID := range slices.Sorted(maps.Keys(jobs)) {
		for _, j := range jobs[chatID] {
			j.ChatID = chatID
			out.Jobs = append(out.Jobs, j)
		}
	}
	httpserver.WriteJSON(w, out)
}

type kasJobCancelResult struct {
	Jobs []struct {
		JobID      string `json:"jobId"`
		WasRunning bool   `json:"wasRunning"`
		Confirmed  bool   `json:"confirmed"`
	} `json:"jobs"`
}

// handleJobCancel asks kiro-cli to stop a job and answers 202: the end arrives as job_update. A stop still under way
// when jobStopBudget ends is unconfirmed, as one kiro-cli says it could not confirm. A job kiro-cli no longer runs or
// holds is dropped from the list.
func (rt *Runtime) handleJobCancel(w http.ResponseWriter, r *http.Request) {
	chatID, jobID, sb, ok := rt.jobTarget(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), jobStopBudget)
	defer cancel()
	var out kasJobCancelResult
	err := jobCall(ctx, sb, methodKiroJobCancel, map[string]any{"jobId": jobID}, &out)
	if err != nil && ctx.Err() != nil && r.Context().Err() == nil {
		httpserver.WriteJSONStatus(w, http.StatusAccepted, marotte.BackgroundJobStop{Unconfirmed: true})
		return
	}
	if err != nil {
		rt.answerJobCallError(w, r, chatID, jobID, err, "kiro-cli did not stop the job.")
		return
	}
	stop := marotte.BackgroundJobStop{Unconfirmed: true}
	for _, j := range out.Jobs {
		if j.JobID != jobID {
			continue
		}
		if !j.WasRunning {
			rt.translator.DropJob(r.Context(), chatID, jobID)
			httpreply.Conflict(w, "The job had already ended.")
			return
		}
		stop.Unconfirmed = !j.Confirmed
	}
	httpserver.WriteJSONStatus(w, http.StatusAccepted, stop)
}

type kasJobOutput struct {
	Gap    *json.RawMessage `json:"gap"`
	Status string           `json:"status"`
	Lines  []string         `json:"lines"`
}

// handleJobOutput answers a job's last lines; lines is clamped to 1..1000 before the call, 100 when absent.
func (rt *Runtime) handleJobOutput(w http.ResponseWriter, r *http.Request) {
	chatID, jobID, sb, ok := rt.jobTarget(w, r)
	if !ok {
		return
	}
	lines, ok := jobOutputLineCount(r.URL.Query().Get("lines"))
	if !ok {
		httpreply.BadRequest(w, "lines is a whole number.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), jobReadBudget)
	defer cancel()
	var out kasJobOutput
	err := jobCall(ctx, sb, methodKiroJobOutput, map[string]any{"jobId": jobID, "lines": lines}, &out)
	if err != nil {
		rt.answerJobCallError(w, r, chatID, jobID, err, "kiro-cli did not read the job's output.")
		return
	}
	view := marotte.BackgroundJobOutput{
		Status:  translate.JobState(out.Status),
		Lines:   make([]string, 0, len(out.Lines)),
		Gap:     out.Gap != nil,
		Cut:     len(out.Lines) >= lines || tailFillsWindow(out.Lines),
		LogFile: rt.translator.JobLogFile(chatID, jobID),
	}
	for _, l := range out.Lines {
		view.Lines = append(view.Lines, sanitize.Output(l))
	}
	httpserver.WriteJSON(w, view)
}

// tailFillsWindow reports lines that fill KAS's read window, so the log runs on before them. Each line lost a
// newline and at most a carriage return to the split, and up to 3 bytes of a cut rune were skipped.
func tailFillsWindow(lines []string) bool {
	n := 3
	for _, l := range lines {
		n += len(l) + 2
	}
	return n >= jobOutputWindowBytes
}

func jobOutputLineCount(raw string) (int, bool) {
	if raw == "" {
		return jobOutputDefaultLines, true
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, false
	}
	return min(max(n, 1), jobOutputMaxLines), true
}

// jobTarget validates the path's chat and job and finds the chat's open session; false once it answered.
func (rt *Runtime) jobTarget(w http.ResponseWriter, r *http.Request) (marotte.ChatID, string, *sharedBridge, bool) {
	jobID := r.PathValue("job")
	if !validJobRef(jobID) {
		httpreply.BadRequest(w, "The job id is not valid.")
		return "", "", nil, false
	}
	id := r.PathValue("id")
	if !ids.ValidChatID(id) {
		httpreply.BadRequest(w, ids.ErrMsgInvalidChatID)
		return "", "", nil, false
	}
	chatID := marotte.ChatID(id)
	sb := rt.coord.bridgeFor(chatID)
	if sb == nil || !sb.hasSession() {
		httpreply.Conflict(w, "The chat has no open session, so its jobs have ended.")
		return "", "", nil, false
	}
	return chatID, jobID, sb, true
}

// validJobRef is a job or tool call id marotte passes to kiro-cli: non-empty, bounded, trimmed, no control characters.
func validJobRef(ref string) bool {
	return ref != "" && len(ref) <= maxJobRefBytes && !strings.ContainsFunc(ref, unicode.IsControl) &&
		strings.TrimSpace(ref) == ref
}

func jobCall(ctx context.Context, sb *sharedBridge, method string, extra map[string]any, out any) error {
	return sb.use(ctx, func(ctx context.Context, s engineSession) error {
		raw, err := observerCall(ctx, s, method, method, extra)
		if err != nil {
			return err
		}
		return json.Unmarshal(raw, out)
	})
}

// answerJobCallError answers a job verb's failed call: kiro-cli's own refusal as a 409, else 502 with failed. A
// refusal naming a job the session does not hold also drops its row.
func (rt *Runtime) answerJobCallError(w http.ResponseWriter, r *http.Request, chatID marotte.ChatID, jobID string, err error, failed string) {
	if rpc, ok := errors.AsType[*marotte.RPCError](err); ok {
		httpreply.Conflict(w, rpcerr.Text(rpc))
		if rpc.Code == rpcInvalidParams {
			rt.translator.DropJob(r.Context(), chatID, jobID)
		}
		return
	}
	if r.Context().Err() != nil {
		return
	}
	slog.Warn("background job: "+failed, "chat_id", chatID, "job_id", jobID, "error", err)
	httpserver.WriteJSONStatus(w, http.StatusBadGateway, httpreply.ErrorJSON(failed))
}
