package marotte

import "cmp"

// BackgroundJobState is a kiro-cli background job's state: running, then one outcome. marotte maps a value
// outside the set to outcome_unknown, so the set stays closed for the client's validators.
type BackgroundJobState string

// BackgroundJobRunning and the following constants are the valid BackgroundJobState values.
const (
	BackgroundJobRunning        BackgroundJobState = "running"
	BackgroundJobCompleted      BackgroundJobState = "completed"
	BackgroundJobFailed         BackgroundJobState = "failed"
	BackgroundJobCancelled      BackgroundJobState = "cancelled"
	BackgroundJobTimedOut       BackgroundJobState = "timed_out"
	BackgroundJobOutcomeUnknown BackgroundJobState = "outcome_unknown"
	// BackgroundJobDetached is a forked chat's copy of a job that was running at the fork: it keeps running in the
	// parent chat's session, and the fork's session does not track it.
	BackgroundJobDetached BackgroundJobState = "detached"
)

// BackgroundJobMoveOutcome is kiro-cli's answer to POST /api/chats/{id}/jobs: the call became a job, it had already
// ended, or it cannot become one.
type BackgroundJobMoveOutcome string

// BackgroundJobMoved and the following constants are the valid BackgroundJobMoveOutcome values.
const (
	BackgroundJobMoved      BackgroundJobMoveOutcome = "moved"
	BackgroundJobMoveEnded  BackgroundJobMoveOutcome = "ended"
	BackgroundJobNotMovable BackgroundJobMoveOutcome = "not_movable"
)

// BackgroundJobMoveRequest is the body of POST /api/chats/{id}/jobs: the running tool call to move into a job.
type BackgroundJobMoveRequest struct {
	ToolCallID string `json:"tool_call_id"`
}

// BackgroundJobMove answers POST /api/chats/{id}/jobs. JobID is set when Outcome is moved.
type BackgroundJobMove struct {
	Outcome BackgroundJobMoveOutcome `json:"outcome"`
	JobID   string                   `json:"job_id,omitempty"`
}

// BackgroundJob marks a tool call kiro-cli moved into a background job (_meta.kiro.job). End is nil while
// the job runs.
type BackgroundJob struct {
	End *BackgroundJobEnd `json:"end,omitempty"`
	ID  string            `json:"id"`
}

// BackgroundJobEnd is how a job ended (_meta.kiro.job.end, or a job notice's jobEnd). Status is never
// running. StopReason is kiro-cli's model, user, session_close or shutdown, kept as sent; the times are
// RFC 3339.
type BackgroundJobEnd struct {
	Status     BackgroundJobState `json:"status"`
	StopReason string             `json:"stop_reason,omitempty"`
	StartedAt  string             `json:"started_at,omitempty"`
	EndedAt    string             `json:"ended_at,omitempty"`
	DurationMs int64              `json:"duration_ms"`
}

// EntryJobEnded is a background job's end, filed once per job (JobEndedID) from the card's end update or
// kiro-cli's job notice, whichever arrives first. ToolCallID names the card when the end came from it,
// and Output is the tail of the job's result.
type EntryJobEnded struct {
	JobID       string           `json:"job_id"`
	ToolCallID  string           `json:"tool_call_id,omitempty"`
	Description string           `json:"description,omitempty"`
	Output      string           `json:"output,omitempty"`
	End         BackgroundJobEnd `json:"end"`
}

// FillFrom fills each fact e lacks from another source's account of the same job's end: the notice knows the
// description, the card's result the output and card, and either may carry the end's facts. An outcome_unknown status
// counts as lacking.
func (e *EntryJobEnded) FillFrom(o *EntryJobEnded) {
	e.ToolCallID = cmp.Or(e.ToolCallID, o.ToolCallID)
	e.Description = cmp.Or(e.Description, o.Description)
	e.Output = cmp.Or(e.Output, o.Output)
	if e.End.Status == "" || e.End.Status == BackgroundJobOutcomeUnknown {
		e.End.Status = cmp.Or(o.End.Status, e.End.Status)
	}
	e.End.StopReason = cmp.Or(e.End.StopReason, o.End.StopReason)
	e.End.StartedAt = cmp.Or(e.End.StartedAt, o.End.StartedAt)
	e.End.EndedAt = cmp.Or(e.End.EndedAt, o.End.EndedAt)
	e.End.DurationMs = cmp.Or(e.End.DurationMs, o.End.DurationMs)
}

// JobEndedID is the id of a job's job_ended entry.
func JobEndedID(jobID string) string { return "job:" + jobID + ":ended" }

// BackgroundJobPayload is the payload for type="job_update" (_kiro/job/update) and one row of GET
// /api/jobs. Kind is kiro-cli's job kind (shell), kept as sent. ChatID is set on a GET row only: an
// event names its chat on the envelope.
type BackgroundJobPayload struct {
	ChatID      ChatID             `json:"chat_id,omitempty"`
	ID          string             `json:"id"`
	Kind        string             `json:"kind,omitempty"`
	Description string             `json:"description"`
	Status      BackgroundJobState `json:"status"`
	StartedAt   string             `json:"started_at,omitempty"`
	EndedAt     string             `json:"ended_at,omitempty"`
}

// BackgroundJobsView is GET /api/jobs: every chat's running jobs, by chat then oldest first.
type BackgroundJobsView struct {
	Jobs []BackgroundJobPayload `json:"jobs"`
}

// BackgroundJobOutput is GET /api/chats/{id}/jobs/{job}/output: the last lines of the job's log. Gap is set
// when kiro-cli skipped lines it could not read whole, Cut when the lines are the log's end and not all of it.
// LogFile is the whole log's path on the engine's host, "" when marotte does not know it.
type BackgroundJobOutput struct {
	Status  BackgroundJobState `json:"status"`
	LogFile string             `json:"log_file,omitempty"`
	Lines   []string           `json:"lines"`
	Gap     bool               `json:"gap,omitempty"`
	Cut     bool               `json:"cut,omitempty"`
}

// SubagentTranscript is GET /api/chats/{id}/subagents/{session}: a sub-agent session's log under the chat, with the
// in-memory tails of its open turn. Working is whether the child can still act (its job runs, a turn is open, or a
// redirect is being sent), so it takes a redirect or a stop.
type SubagentTranscript struct {
	Session     string      `json:"session"`
	Entries     []Entry     `json:"entries"`
	OpenEntries []OpenEntry `json:"open_entries"`
	Working     bool        `json:"working"`
}

// SubagentPromptRequest is the body of POST /api/chats/{id}/subagents/{session}/prompt: the words that redirect the
// sub-agent.
type SubagentPromptRequest struct {
	Text string `json:"text"`
}
