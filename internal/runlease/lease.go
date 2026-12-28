// Package runlease holds what marotte knows about a workflow run KAS owns: the ENVELOPE
// (whose chat it reports to, how long it may execute, what its ending is called).
//
// There is one lease per run marotte's engine started. A run from kiro-cli in a shell has none.
package runlease

import (
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/cplieger/marotte/internal/ids"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/marotte"
)

// Lease is marotte's record of one run. Field order is govet fieldalignment's.
type Lease struct {
	// StartedAt is when marotte put the run on the wire.
	StartedAt time.Time `json:"started_at"`
	// Deadline is the ONE instant this run is cancelled. Mutable: re-stamped on every start,
	// cleared on every pause, rolled forward by progress. ZERO means marotte is not bounding it.
	Deadline time.Time `json:"deadline,omitzero"`
	// FirstAbsentAt starts the continuous-absence clock. A listed run clears it.
	FirstAbsentAt time.Time `json:"first_absent_at,omitzero"`
	// AutoResumeStoppedAt is when marotte stopped resuming the run on its own after repeated involuntary pauses;
	// zero while it still does. Recorded here, not as a KAS pause, because KAS attributes every pause to the user.
	AutoResumeStoppedAt time.Time `json:"auto_resume_stopped_at,omitzero"`
	// WorkflowID is KAS's id for the run, and the lease's key.
	WorkflowID string `json:"workflow_id"`
	// ChatID is the chat whose session parents the run. Empty while the chat could not be named.
	ChatID string `json:"chat_id,omitempty"`
	// ParentSessionID is the run's parent session as marotte recorded it at launch or from `run_start`, the chat's
	// session a driving verb is written on.
	ParentSessionID string `json:"parent_session_id,omitempty"`
	// Recipe is the run's recipe NAME, which is what the single-run rule keys on.
	Recipe string `json:"recipe"`
	// KeepChats is every chat holding this run's keep fact, which each sign of life rewrites. It only grows.
	KeepChats []string `json:"keep_chats,omitempty"`
	// StoppedProcesses is, per step session, the note owed about the terminals a reload of the chat's session
	// stopped, sent when that step's turn is next bound.
	StoppedProcesses []marotte.StoppedProcessNote `json:"stopped_processes,omitempty"`
	// Depth is the chain depth of the turn whose agent launched the run, 0 for a run a person launched.
	Depth int `json:"depth,omitempty"`
	// Unattributed marks a live run whose launching chat could not be named, which keeps every chat until it is.
	Unattributed bool `json:"unattributed,omitempty"`
}

// clone copies l, its notes included, so no caller shares the store's slices.
func (l *Lease) clone() Lease {
	out := *l
	out.KeepChats = slices.Clone(l.KeepChats)
	out.StoppedProcesses = slices.Clone(l.StoppedProcesses)
	for i := range out.StoppedProcesses {
		out.StoppedProcesses[i].Processes = slices.Clone(out.StoppedProcesses[i].Processes)
	}
	return out
}

// addKeepChats unions add into KeepChats, sorted, and reports whether it grew.
func (l *Lease) addKeepChats(add []string) bool {
	merged := slices.Clone(l.KeepChats)
	for _, id := range add {
		if !slices.Contains(merged, id) {
			merged = append(merged, id)
		}
	}
	if len(merged) == len(l.KeepChats) {
		return false
	}
	slices.Sort(merged)
	l.KeepChats = merged
	return true
}

// validKeepChats drops a holder id that could not name a chat, with a WARN.
func validKeepChats(workflowID string, chats []string) []string {
	return slices.DeleteFunc(chats, func(id string) bool {
		if ids.ValidChatID(id) {
			return false
		}
		slog.Warn("run lease: dropped a keep holder that names no chat", "workflow_id", workflowID, "holder", logsafe.Field(id))
		return true
	})
}

// check refuses a lease the store cannot act on, on Put and on load alike, so the store never writes
// a lease its own load would refuse.
func (l *Lease) check() error {
	if !ids.ValidChatID(l.WorkflowID) {
		return fmt.Errorf("lease workflow id %q is not a valid workflow id", logsafe.Field(l.WorkflowID))
	}
	return nil
}

// Bounded reports whether marotte believes the run to be EXECUTING under a deadline it set.
func (l *Lease) Bounded() bool { return !l.Deadline.IsZero() }

// Row is one lease as the live-runs inventory shows it.
type Row struct {
	StartedAt  time.Time
	WorkflowID string
	ChatID     string
	Executing  bool
}

// Row projects the lease onto its inventory row; every reader of the inventory projects through it.
func (l *Lease) Row() Row {
	return Row{StartedAt: l.StartedAt, WorkflowID: l.WorkflowID, ChatID: l.ChatID, Executing: l.Bounded()}
}
