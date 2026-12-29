package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/runlease"
	"github.com/cplieger/marotte/internal/testsupport"
)

// newOwnerRig is a runtime over a real chat store whose c-launcher holds sess_launcher, with the engine answering
// the given list and inspect replies.
func newOwnerRig(t *testing.T, results map[string]json.RawMessage, rpcErrs map[string]*marotte.RPCError) *Runtime {
	t.Helper()
	h, _ := newEngineRig(t, results, rpcErrs, nil)
	h.chatStore.(*testChatStore).seed(t, "c-launcher", func(c *marotte.Chat) { c.RecordSession("sess_launcher") })
	return h
}

func TestRunOwner_AnswersOneVerdictPerSource(t *testing.T) {
	t.Parallel()
	inspect := func(parent string) json.RawMessage {
		raw, _ := json.Marshal(map[string]any{"workflowId": "wf_1", "state": map[string]any{
			"workflowId": "wf_1", "status": "paused", "parentSessionId": parent,
		}})
		return raw
	}
	notFound := map[string]*marotte.RPCError{methodKiroWorkflowInspect: workflowNotFoundErr()}
	listDown := &marotte.RPCError{Code: -32603, Message: "engine draining"}
	cases := []struct {
		name    string
		results map[string]json.RawMessage
		rpcErrs map[string]*marotte.RPCError
		lease   *runlease.Lease
		want    command.RunOwner
		wantErr bool
	}{
		{
			name:    "a run of the chat's session",
			results: map[string]json.RawMessage{methodKiroWorkflowInspect: inspect("sess_launcher")},
			want:    command.RunOwner{Verdict: command.RunOwned, Chat: "c-launcher", Session: "sess_launcher"},
		},
		{
			name:    "a run of a session no chat holds",
			results: map[string]json.RawMessage{methodKiroWorkflowInspect: inspect("sess_host")},
			want:    command.RunOwner{Verdict: command.RunNoChat, Session: "sess_host"},
		},
		{
			name:    "a run is read by key, so an unreadable inventory does not matter",
			results: map[string]json.RawMessage{methodKiroWorkflowInspect: inspect("sess_launcher")},
			rpcErrs: map[string]*marotte.RPCError{methodKiroWorkflowList: listDown},
			want:    command.RunOwner{Verdict: command.RunOwned, Chat: "c-launcher", Session: "sess_launcher"},
		},
		{
			name:    "a run kiro-cli cannot find is unknown, never one with no chat",
			rpcErrs: notFound,
			want:    command.RunOwner{Verdict: command.RunUnknown},
		},
		{
			name:    "a leased run answers from its lease",
			rpcErrs: notFound,
			lease:   &runlease.Lease{WorkflowID: "wf_1", ParentSessionID: "sess_launcher", ChatID: "c-lane"},
			want:    command.RunOwner{Verdict: command.RunOwned, Chat: "c-lane", Session: "sess_launcher"},
		},
		{
			name:    "a leased run with no chat yet answers from the chats",
			rpcErrs: notFound,
			lease:   &runlease.Lease{WorkflowID: "wf_1", ParentSessionID: "sess_launcher"},
			want:    command.RunOwner{Verdict: command.RunOwned, Chat: "c-launcher", Session: "sess_launcher"},
		},
		{
			name:    "a read kiro-cli refuses is an error, not an unknown run",
			rpcErrs: map[string]*marotte.RPCError{methodKiroWorkflowInspect: listDown},
			wantErr: true,
		},
		{
			name:    "a run naming no launching session is an error",
			results: map[string]json.RawMessage{methodKiroWorkflowInspect: inspect("")},
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newOwnerRig(t, tc.results, tc.rpcErrs)
			if tc.lease != nil {
				if err := h.runs.leaseStore().Put(t.Context(), tc.lease); err != nil {
					t.Fatalf("Setup: Put lease: %v", err)
				}
			}
			got, err := h.runs.RunOwner(t.Context(), "wf_1")
			if (err != nil) != tc.wantErr {
				t.Fatalf("RunOwner(wf_1) error = %v, want error %v", err, tc.wantErr)
			}
			if got != tc.want {
				t.Errorf("RunOwner(wf_1) = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// A read of the run kiro-cli did not answer leaves its owner unknown: an error, never the RunUnknown verdict.
func TestRunOwner_AnUnansweredReadIsAnError(t *testing.T) {
	t.Parallel()
	h, rig := newEngineRig(t, map[string]json.RawMessage{}, nil, nil)
	rig.setAnswer(func(method string, _ map[string]any) (json.RawMessage, bool, error) {
		if method != methodKiroWorkflowInspect {
			return nil, false, nil
		}
		return nil, true, fmt.Errorf("workflow inspect call: %w", context.DeadlineExceeded)
	})

	got, err := h.runs.RunOwner(t.Context(), "wf_1")

	if err == nil || got.Verdict == command.RunUnknown {
		t.Errorf("RunOwner(wf_1) = (%+v, %v), want an error and no verdict", got, err)
	}
}

func TestRunOwner_AnIncompleteScanWithNoHolderIsAnError(t *testing.T) {
	t.Parallel()
	h := newOwnerRig(t, map[string]json.RawMessage{
		methodKiroWorkflowList: purgeRuns(t, purgeRow("wf_1", "completed", "sess_unread", time.Now())),
	}, nil)
	h.chatStore.(*testChatStore).ownerScan = func(_ context.Context, s chat.OwnerScan) chat.OwnerScan {
		s.Complete, s.Skipped = false, []marotte.ChatID{"c-unreadable"}
		return s
	}

	_, err := h.runs.RunOwner(t.Context(), "wf_1")

	if !errors.Is(err, errRunOwnersUnread) {
		t.Errorf("RunOwner(wf_1) over an incomplete scan = %v, want errRunOwnersUnread: an unread chat may own the run", err)
	}
}

// The purge teardown deletes the runs launched from the chat's sessions, and no other.
func TestDeleteForSessions_DeletesExactlyTheRunsOfTheChatsSessions(t *testing.T) {
	t.Parallel()
	rows := purgeRuns(t,
		purgeRow("wf_own", "paused", "sess_launcher", time.Now()),
		purgeRow("wf_retired", "completed", "sess_retired", time.Now()),
		purgeRow("wf_other", "running", "sess_other", time.Now()),
		purgeRow("wf_none", "completed", "", time.Now()),
	)
	h, rig := newPurgeRigScan(t, rows, nil)

	h.runs.deleteForSessions(t.Context(), "c-purged", []string{"sess_retired", "sess_launcher"}, runStop{})

	if got, want := deletedRunIDs(rig), []string{"wf_own", "wf_retired"}; !slices.Equal(got, want) {
		t.Errorf("deleteForSessions deleted %v, want %v", got, want)
	}
}

func TestRunsParentedBy_NamesLiveAndShownCandidates(t *testing.T) {
	t.Parallel()
	rows := purgeRuns(t,
		purgeRow("wf_running", "running", "sess_s", time.Now()),
		purgeRow("wf_done", "completed", "sess_s", time.Now()),
		purgeRow("wf_elsewhere", "running", "sess_other", time.Now()),
	)
	h, _ := newPurgeRigScan(t, rows, nil)

	if err := h.runs.leaseStore().Put(t.Context(), &runlease.Lease{
		WorkflowID: "wf_leased", ParentSessionID: "sess_s",
	}); err != nil {
		t.Fatalf("Setup: Put lease: %v", err)
	}
	live, all, err := h.runs.RunsParentedBy(t.Context(), "sess_s")
	if err != nil {
		t.Fatalf("RunsParentedBy = %v", err)
	}
	if want := []string{"wf_leased", "wf_running"}; !slices.Equal(live, want) {
		t.Errorf("live = %v, want %v", live, want)
	}
	if want := []string{"wf_done", "wf_leased", "wf_running"}; !slices.Equal(all, want) {
		t.Errorf("all = %v, want %v", all, want)
	}
}

func TestRunsParentedBy_LeasesNobodyCouldReadAreAnError(t *testing.T) {
	t.Parallel()
	h, _ := newPurgeRigScan(t, purgeRuns(t), nil)
	h.runs.leases = unreadLeases(t)

	if _, _, err := h.runs.RunsParentedBy(t.Context(), "sess_s"); !errors.Is(err, errRunLeasesUnread) {
		t.Errorf("RunsParentedBy with the leases unread = %v, want errRunLeasesUnread", err)
	}
}

// unreadLeases is the lease store of a start that could not read the leases.
func unreadLeases(t *testing.T) *runlease.Store {
	t.Helper()
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	st, err := runlease.NewStore(ended, testsupport.ChatDB(t, t.TempDir()))
	if err == nil {
		t.Fatal("Setup: the leases were read")
	}
	return st
}
