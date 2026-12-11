package agent

import (
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/runlease"
)

// TestChatHoldsLiveRun guards the false negative: a push claiming work finished while a
// launched run continues. Parked and restored leases read Bounded() false.
func TestChatHoldsLiveRun(t *testing.T) {
	t.Parallel()
	// Bounded() is Deadline non-zero: with one is executing, without is parked or restored.
	executing := runlease.Lease{WorkflowID: "wf_1", ChatID: "c1", Deadline: time.Now().Add(time.Hour)}
	parked := runlease.Lease{WorkflowID: "wf_2", ChatID: "c1"}
	parentless := runlease.Lease{WorkflowID: "wf_3"}
	otherChat := runlease.Lease{WorkflowID: "wf_4", ChatID: "c2", Deadline: time.Now().Add(time.Hour)}

	tests := map[string]struct {
		leases []runlease.Lease
		chatID marotte.ChatID
		want   bool
		why    string
	}{
		"an executing run of this chat holds it": {
			leases: []runlease.Lease{executing},
			chatID: "c1",
			want:   true,
			why:    "the launching turn ended and the run did not",
		},
		"a PARKED run of this chat holds it too": {
			leases: []runlease.Lease{parked},
			chatID: "c1",
			want:   true,
			why: "a run stopped on a person is exactly what a finished notification must not " +
				"claim is over; Bounded() reads false here, which is why it is not consulted",
		},
		"a run of a DIFFERENT chat does not hold it": {
			leases: []runlease.Lease{otherChat},
			chatID: "c1",
			want:   false,
			why:    "one chat's run may never withhold another chat's notification",
		},
		"a parentless run holds nothing": {
			leases: []runlease.Lease{parentless},
			chatID: "c1",
			want:   false,
			why:    "a manual or scheduled launch has no chat, so its empty ChatID matches nobody",
		},
		"an empty chat id matches no lease": {
			leases: []runlease.Lease{parentless, executing},
			chatID: "",
			want:   false,
			why:    "the empty id is not a chat, and it must not collide with a parentless lease",
		},
		"no leases at all": {
			leases: nil,
			chatID: "c1",
			want:   false,
			why:    "nothing on the wire means nothing outstanding",
		},
		"this chat's run is found behind other chats' runs": {
			leases: []runlease.Lease{otherChat, parentless, parked},
			chatID: "c1",
			want:   true,
			why:    "the scan reads every lease rather than only the first",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := chatHoldsLiveRun(tc.leases, tc.chatID); got != tc.want {
				t.Errorf("chatHoldsLiveRun(%d leases, %q) = %v, want %v (%s)",
					len(tc.leases), tc.chatID, got, tc.want, tc.why)
			}
		})
	}
}

func TestReturnSession(t *testing.T) {
	t.Parallel()
	lease := func(wf, chat, parent string) runlease.Lease {
		return runlease.Lease{WorkflowID: wf, ChatID: chat, ParentSessionID: parent}
	}
	tests := map[string]struct {
		leases  []runlease.Lease
		current string
		prior   []string
		want    string
		why     string
	}{
		"no leases": {
			current: "s_now", prior: []string{"s_old"},
			why: "no run waits on an earlier session, so the chat stays where it is",
		},
		"one prior session launched a live run": {
			leases: []runlease.Lease{lease("wf_1", "c1", "s_old")}, current: "s_now", prior: []string{"s_old"},
			want: "s_old",
			why:  "only the launching session can drive the run, and the current one launched nothing",
		},
		"the current session launched a live run too": {
			leases:  []runlease.Lease{lease("wf_1", "c1", "s_old"), lease("wf_2", "c1", "s_now")},
			current: "s_now", prior: []string{"s_old"},
			why: "leaving the current session would orphan its own run",
		},
		"a lease with no recorded parent blocks the return": {
			leases:  []runlease.Lease{lease("wf_1", "c1", "s_old"), lease("wf_2", "c1", "")},
			current: "s_now", prior: []string{"s_old"},
			why: "that run may be the current session's",
		},
		"two prior sessions launched live runs": {
			leases:  []runlease.Lease{lease("wf_1", "c1", "s_a"), lease("wf_2", "c1", "s_b")},
			current: "s_now", prior: []string{"s_a", "s_b"},
			why: "the chat can go back to only one of them, and neither is the better pick",
		},
		"several runs of one prior session": {
			leases:  []runlease.Lease{lease("wf_1", "c1", "s_old"), lease("wf_2", "c1", "s_old")},
			current: "s_now", prior: []string{"s_first", "s_old"},
			want: "s_old",
			why:  "one session launching many runs is still one session to go back to",
		},
		"a detached chat returns past a lease with no recorded parent": {
			leases:  []runlease.Lease{lease("wf_1", "c1", "s_old"), lease("wf_2", "c1", "")},
			current: "", prior: []string{"s_old"},
			want: "s_old",
			why:  "with no current session there is none to protect, and a new one would orphan the named run",
		},
		"a prior session's run the engine lane leased": {
			leases: []runlease.Lease{lease("wf_1", "", "s_old")}, current: "s_now", prior: []string{"s_old"},
			want: "s_old",
			why:  "that lease names no chat, and its launching session is this chat's",
		},
		"another chat's run of the same id": {
			leases: []runlease.Lease{lease("wf_1", "c2", "s_old")}, current: "s_now", prior: []string{"s_old"},
			why: "one chat's run never moves another chat",
		},
		"a run of a session outside the chain": {
			leases: []runlease.Lease{lease("wf_1", "c1", "s_elsewhere")}, current: "s_now", prior: []string{"s_old"},
			why: "only a session the chat ran can be gone back to",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := returnSession(tc.leases, "c1", tc.current, tc.prior); got != tc.want {
				t.Errorf("returnSession(current %q, prior %v) = %q, want %q (%s)", tc.current, tc.prior, got, tc.want, tc.why)
			}
		})
	}
}
