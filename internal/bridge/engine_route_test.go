package bridge

import (
	"bufio"
	"encoding/json"
	"os"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

// recordedFrames is every inbound frame of a KAS capture (internal/translate/testdata/kas), in pipe order.
func recordedFrames(t *testing.T, name string) []*marotte.RPCResponse {
	t.Helper()
	f, err := os.Open("../translate/testdata/kas/" + name + ".jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 4<<20)
	var out []*marotte.RPCResponse
	for sc.Scan() {
		var l struct {
			Dir   string              `json:"dir"`
			Frame marotte.RPCResponse `json:"frame"`
		}
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if l.Dir == "in" {
			out = append(out, &l.Frame)
		}
	}
	return out
}

// recordedDelegation is the parent and child sessions of frames' first sub-agent job update, read from the capture
// so a re-capture moves them with it.
func recordedDelegation(t *testing.T, frames []*marotte.RPCResponse) (parent, child marotte.SessionID) {
	t.Helper()
	for _, msg := range frames {
		var p struct {
			SessionID marotte.SessionID `json:"sessionId"`
			ID        marotte.SessionID `json:"id"`
			Kind      string            `json:"kind"`
		}
		if msg.Method == methodJobUpdate && json.Unmarshal(msg.Params, &p) == nil && p.Kind == "subagent" {
			return p.SessionID, p.ID
		}
	}
	t.Fatal("the capture holds no sub-agent job update")
	return "", ""
}

// TestHeadOf_NamesTheSubagentJobOfRecordedFrames: kiro-cli 3.9.0's job update and the parent's move update both
// name the sub-agent job by its child session, under the parent's session.
func TestHeadOf_NamesTheSubagentJobOfRecordedFrames(t *testing.T) {
	t.Parallel()
	frames := recordedFrames(t, "subagent_session")
	parent, child := recordedDelegation(t, frames)
	var jobUpdates, moves int
	for _, msg := range frames {
		h := headOf(msg)
		switch {
		case msg.Method == methodJobUpdate:
			jobUpdates++
			if h.SessionID != parent || h.JobID != string(child) || h.JobKind != "subagent" {
				t.Errorf("job update head = %+v, want the parent's session naming subagent job %s", h, child)
			}
		case h.JobID != "":
			moves++
			if msg.Method != marotte.MethodSessionUpdate || h.SessionID != parent || h.JobID != string(child) || h.JobKind != "subagent" {
				t.Errorf("%s head = %+v, want the parent's move update naming subagent job %s", msg.Method, h, child)
			}
		}
	}
	if jobUpdates == 0 || moves == 0 {
		t.Errorf("read %d job updates and %d move updates, want both", jobUpdates, moves)
	}
}

func TestHeadOf_OtherMethodsNameNoJob(t *testing.T) {
	t.Parallel()
	h := headOf(&marotte.RPCResponse{Method: "_kiro/other", Params: json.RawMessage(`{"sessionId":"sess_a","id":"sess_b","kind":"subagent"}`)})
	if h.JobID != "" || h.JobKind != "" {
		t.Errorf("head = %+v, want no job for a method that is not a job update", h)
	}
}
