package agent

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

// A job ends while a turn fails, in the order of kiro-cli 3.14.0: its notice waits in the buffer, the turn fails, and
// the buffer is emptied. The next prompt brings its agent the end once, and the one after nothing.
func TestPrompt_TellsTheAgentOfAJobThatEndedInAFailedTurn(t *testing.T) {
	t.Parallel()
	s, cs, br := steerOpsHub(t)
	k := kas320On(s.h, "c1", br)
	const job = "toolu_1"
	prompts := 0
	br.mu.Lock()
	br.onCallFails = func(method string, _ map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool, error) {
		if method != marotte.MethodPrompt {
			return nil, nil, false, nil
		}
		prompts++
		if prompts == 1 {
			k.fold(jobNoticeMsg(t, job, "a <b> & heron"))
			k.mu.Lock()
			k.buffer = append(k.buffer, kas320Steer{id: marotte.JobNoticeID(job), notice: true})
			k.mu.Unlock()
			return nil, nil, false, errors.New("the network is down")
		}
		for _, id := range k.holds() {
			k.fold(newSessionInfoMsg(map[string]any{
				"kind": "steering_injected", "messageId": id, "content": k.steered()[0], "notificationSeverity": "info",
			}))
		}
		k.boundary()
		return nil, nil, false, nil
	}
	br.mu.Unlock()

	runPrompt(t, s.h, cs, "c1", "m-1")
	k.boundary()
	if got := k.steered(); len(got) != 0 {
		t.Fatalf("steers before the next prompt = %q, want none: nothing wakes the agent", got)
	}
	runPrompt(t, s.h, cs, "c1", "m-2")
	runPrompt(t, s.h, cs, "c1", "m-3")

	got := k.steered()
	if len(got) != 1 {
		t.Fatalf("steers = %q, want the job's end once", got)
	}
	for _, want := range []string{"[notification/info] ", `status="failed"`, `description="Print &amp; go"`, "<result>\na &lt;b&gt; &amp; heron\n</result>"} {
		if !strings.Contains(got[0], want) {
			t.Errorf("the note lacks %q:\n%s", want, got[0])
		}
	}
}

func jobNoticeMsg(t *testing.T, job, result string) *marotte.RPCResponse {
	t.Helper()
	text := "[JOB NOTIFICATION]\n\n" + `<notification id="notify-job-` + job + `" jobId="` + job + `" description="Print &amp; go">` +
		"\n<result>\n" + strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(result) + "\n</result>\n</notification>"
	return &marotte.RPCResponse{Method: marotte.MethodSessionUpdate, Params: mustJSON(t, map[string]any{"update": map[string]any{
		"sessionUpdate": "user_message_chunk", "content": map[string]any{"type": "text", "text": text},
		"_meta": map[string]any{"kiro": map[string]any{
			"source": "steer", "messageId": marotte.JobNoticeID(job),
			"notification": map[string]any{
				"kind": "system-notification", "notifyId": marotte.JobNoticeID(job), "jobId": job, "bufferOnly": true,
				"jobEnd": map[string]any{"status": "failed", "durationMs": 40_000},
			},
		}},
	}})}
}
