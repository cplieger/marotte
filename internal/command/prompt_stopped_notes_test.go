package command

import (
	"context"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

// recordingStopNotes logs its steer into the fixture's call log, with the session it was handed.
type recordingStopNotes struct {
	rec    *callRecorder
	caller SessionCaller
	chatID marotte.ChatID
}

func (n *recordingStopNotes) SteerStoppedProcesses(_ context.Context, chatID marotte.ChatID, caller SessionCaller) {
	n.rec.add("stop-notes")
	n.chatID, n.caller = chatID, caller
}

func TestPromptTurn_SteersTheStoppedProcessesNoteBeforeThePrompt(t *testing.T) {
	host, roles, join := newAdmissionFixture(t, marotte.TurnResult{}, false)
	notes := &recordingStopNotes{rec: host.rec}
	roles.stopNotes = notes

	if _, err := cmdPrompt(t.Context(), roles, promptReq(t, "c1", "carry on")); err != nil {
		t.Fatalf("CmdPrompt = %v, want the ack", err)
	}
	join.join()

	notesAt, promptAt := host.rec.indexOf("stop-notes"), host.rec.indexOf("call")
	if notesAt < 0 || promptAt < 0 || notesAt > promptAt {
		t.Fatalf("call log = %v, want the stopped-processes steer before the prompt", host.rec.snapshot())
	}
	if notes.chatID != "c1" || notes.caller != host.bridge {
		t.Errorf("steered chat %q through %v, want c1 through the turn's own bridge", notes.chatID, notes.caller)
	}
}
