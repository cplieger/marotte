package command

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport"
)

// rowRun is a run order that keeps every submission's row.
type rowRun struct {
	runQueue
	mu   sync.Mutex
	rows []marotte.QueuedPrompt
}

func (q *rowRun) Submit(_ context.Context, _ marotte.ChatID, _ uint64, s *Submission) (SubmitAnswer, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.rows = append(q.rows, s.Row)
	return SubmitAnswer{As: SubmitStarted}, nil
}

// TestCommandDoor_RecordsReaderOriginOnlyForTheComposersOwnWords: a prompt, steer or queued row is recorded as typed
// only when its payload carries the composer's field, with no caller and no display label. A command the request
// headers classify as the page's (From nil) but without the field, which any program can send, is not typed.
func TestCommandDoor_RecordsReaderOriginOnlyForTheComposersOwnWords(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	seedEmptyChat(t, store, "c1")
	roles := promptRolesOf(newTestHost(t, store))
	run := &rowRun{}
	roles.runq = run
	grelot := &marotte.Caller{Label: "grelot"}
	cmdOf := func(typ marotte.CommandType, from *marotte.Caller, payload string) *marotte.ClientCommand {
		return &marotte.ClientCommand{Type: typ, ChatID: "c1", Payload: json.RawMessage(payload), From: from}
	}
	for _, tc := range []struct {
		name    string
		from    *marotte.Caller
		payload string
		want    bool
	}{
		{"the composer's prompt", nil, `{"text":"hi","message_id":"m-1","composer":true}`, true},
		{"a page-classified program's prompt", nil, `{"text":"hi","message_id":"m-1"}`, false},
		{"an API caller's prompt", grelot, `{"text":"hi","message_id":"m-1","composer":true}`, false},
		{"a labelled send", nil, `{"text":"hi","message_id":"m-1","display_text":"Spec: task 2","composer":true}`, false},
	} {
		run.rows = nil
		if _, err := cmdPrompt(t.Context(), roles, cmdOf(marotte.CmdPrompt, tc.from, tc.payload)); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if len(run.rows) != 1 || run.rows[0].Typed != tc.want {
			t.Errorf("%s: rows %+v, want one with Typed %v", tc.name, run.rows, tc.want)
		}
	}
	for _, tc := range []struct {
		name    string
		from    *marotte.Caller
		payload string
		want    bool
	}{
		{"the composer's steer", nil, `{"text":"and this","message_id":"m-steer","composer":true}`, true},
		{"a page-classified program's steer", nil, `{"text":"and this","message_id":"m-steer"}`, false},
		{"an API caller's steer", grelot, `{"text":"and this","message_id":"m-steer","composer":true}`, false},
	} {
		run.rows = nil
		if _, err := cmdSteer(t.Context(), roles, cmdOf(marotte.CmdSteer, tc.from, tc.payload)); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if len(run.rows) != 1 || run.rows[0].Typed != tc.want {
			t.Errorf("%s: rows %+v, want one with Typed %v", tc.name, run.rows, tc.want)
		}
	}
	for _, tc := range []struct {
		name    string
		from    *marotte.Caller
		payload string
		want    bool
	}{
		{"the composer's queued row", nil, `{"text":"later","message_id":"m-q","composer":true}`, true},
		{"a page-classified program's queued row", nil, `{"text":"later","message_id":"m-q"}`, false},
		{"an API caller's", grelot, `{"text":"later","message_id":"m-q","composer":true}`, false},
		{"a labelled one", nil, `{"text":"later","message_id":"m-q","display_text":"Spec","composer":true}`, false},
	} {
		row, err := queuedRow(cmdOf(marotte.CmdQueuePrompt, tc.from, tc.payload))
		if err != nil || row.Typed != tc.want {
			t.Errorf("%s: row %+v, %v; want Typed %v", tc.name, row, err, tc.want)
		}
	}
}

// The turn_open a row opens carries its reader-origin record.
func TestPromptEntry_CarriesTheReaderOrigin(t *testing.T) {
	for _, typed := range []bool{true, false} {
		if got := promptEntry(&marotte.PromptCommand{Text: "hi", MessageID: "m-1", Typed: typed}, nil); got.Typed != typed {
			t.Errorf("promptEntry(Typed %v).Typed = %v", typed, got.Typed)
		}
	}
}

// A carrier prompt's turn_open keeps the words and typed record of each steer it carries.
func TestPromptEntry_CarriesItsParts(t *testing.T) {
	parts := []marotte.PromptPart{{ID: "a", Text: "alpha", Typed: true}, {ID: "b", Text: "beta"}}
	got := promptEntry(&marotte.PromptCommand{Text: "alpha\n\nbeta", MessageID: "m-1", Parts: parts}, nil)
	if !slices.Equal(got.Parts, parts) {
		t.Errorf("promptEntry Parts = %+v, want %+v", got.Parts, parts)
	}
}
