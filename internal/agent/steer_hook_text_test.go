package agent

import (
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/translate"
)

// A steer's UserPromptSubmit hook additions are joined into the words KAS buffers, so
// steering_injected carries them; steering_queued and the session/load replay carry the user's words alone
// (`_meta.kiro.displayText`). The transcript shows the user's words on both paths, as one steer.
func TestSteerRead_ShowsTheUsersWordsWithoutTheHooksAdditions(t *testing.T) {
	t.Parallel()
	const words = "for the compose do it and push"
	const withHook = words + "\n\n<HOOK_INSTRUCTION>\ngrelot: 1 new; run grelot inbox\n</HOOK_INSTRUCTION>"
	s, cs, _ := steerOpsHub(t)
	at := s.h.originOf("c1")
	id, _ := s.h.stagePromptTurn(t, "c1")
	s.h.translateACPEvent("c1", at, newPromptTurnStartMsg(id))
	s.h.translateACPEvent("c1", at, newSessionInfoMsg(map[string]any{
		"kind": "user_message_id_assigned", "userMessageId": "kas-p",
	}))
	s.userSteer(t, "steer-a", words)
	s.h.translateACPEvent("c1", at, newSessionInfoMsg(map[string]any{
		"kind": "steering_queued", "messageId": "steer-a", "content": words,
	}))

	s.h.translateACPEvent("c1", at, injectedMsg("steer-a", withHook))

	live := steerEntriesOf(t, cs)["steer-a"]
	if len(live) != 1 || live[0].Text != words {
		t.Fatalf("live steer entries = %+v, want one carrying only %q", live, words)
	}

	s.h.translateACPEvent("c1", at, newTurnEndMsg("end_turn"))
	s.h.coord.releaseTurn("c1", id)
	sid := ""
	for _, b := range bindsOf(t, logOf(t, cs, "c1")) {
		if b.KASMessageID == "kas-p" {
			sid = b.SessionID
		}
	}
	ts := time.Now().UTC().Format(time.RFC3339Nano)
	proj := translate.NewEntryProjection(newMessageID, s.h.replay.workDir)
	proj.Ingest(kasReplayFrame(t, "user_message_chunk", map[string]any{"messageId": "kas-p", "timestamp": ts}, "prompt"))
	proj.Ingest(kasReplayFrame(t, marotte.ACPUpdateSessionInfo, map[string]any{"kind": "turn_start", "turnStart": true}, ""))
	proj.Ingest(kasReplayFrame(t, "user_message_chunk", map[string]any{
		"messageId": "steer-a", "timestamp": ts, "source": "steer", "displayText": words,
	}, words))
	proj.Ingest(kasReplayFrame(t, marotte.ACPUpdateSessionInfo, map[string]any{
		"kind": "turn_end", "turnEnd": map[string]any{"stopReason": "end_turn"},
	}, ""))

	merged, _ := mergeEntries(recordTurnsOf(logOf(t, cs, "c1"), nil), proj.Turns(), sid)
	var shown []marotte.EntrySteer
	for _, mt := range merged {
		for _, e := range mt.Entries {
			if e.Kind == marotte.EntryKindSteer && e.ID == "steer-a" {
				var st marotte.EntrySteer
				decodePayload(t, e, &st)
				shown = append(shown, st)
			}
		}
	}
	if len(shown) != 1 || shown[0].Text != words {
		t.Errorf("merged steer entries = %+v, want one carrying only %q:\n%s", shown, words, dumpMerged(merged))
	}
}
