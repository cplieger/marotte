package agent

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport"
)

// A message is taken in only once the chat's record holds it. While the record cannot be written, a send that would wait
// is refused, so the page keeps the words, and nothing of it is sent later.
func TestSubmit_AMessageThatCannotBeSavedIsRefused(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, kind, payload string }{
		{"a prompt that queues", string(marotte.CmdPrompt), `{"text":"later","message_id":"m-late","interrupt_mode":"queue"}`},
		{"a prompt that steers", string(marotte.CmdPrompt), `{"text":"later","message_id":"m-late","interrupt_mode":"steer"}`},
		{"a follow-up", string(marotte.CmdQueuePrompt), `{"text":"later","message_id":"m-late"}`},
		{"a steer", string(marotte.CmdSteer), `{"text":"later","message_id":"m-late"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h, cs, br, _ := idleAfterFirstTurn(t, "/tmp/work")
			turnID, _ := h.stagePromptTurn(t, "c1")
			testsupport.ChatSQL(t, cs.Dir(), `create trigger full before update on chats begin select raise(abort, 'disk full'); end`)

			rec := postCmd(t, h, marotte.ClientCommand{Type: marotte.CommandType(tc.kind), ChatID: "c1", Payload: json.RawMessage(tc.payload)})

			if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "could not save this message") {
				t.Errorf("answer = %d %s, want a 500 that says the message was not saved", rec.Code, rec.Body.String())
			}
			testsupport.ChatSQL(t, cs.Dir(), `drop trigger full`)
			if view := h.coord.RunView(t.Context(), "c1"); strings.Contains(string(mustJSON(t, view)), "m-late") {
				t.Errorf("the run list still holds the refused message: %s", mustJSON(t, view))
			}
			endTurn(t, h, "c1", turnID)
			staysFalse(t, 300*time.Millisecond, func() bool {
				for _, id := range promptIDs(t, cs, "c1") {
					if id == "m-late" {
						return true
					}
				}
				return steerWrites(br) != 0
			}, "the refused message was sent all the same")
		})
	}
}
