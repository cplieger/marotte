package chat

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/cplieger/marotte/internal/marotte"
)

// LostJobEnds answers the ends of session's background jobs that its agent never heard of: kiro-cli emptied its buffer
// of the job's notice, unread, with a turn that failed (kirodotdev/Kiro#11857). marotte tells them with the chat's next
// prompt, so only the failed turns since the last prompt that did not fail count, and of those none that read the
// notice or marotte's note (marotte.LostJobNoteID). After a clean end or a stop kiro-cli tells its agent itself.
func (s *Store) LostJobEnds(ctx context.Context, chatID marotte.ChatID, session string) ([]marotte.EntryJobEnded, error) {
	var ends []marotte.EntryJobEnded
	err := s.readLog(ctx, chatID, func(l *EntryLog) error {
		turns := l.brokenSinceLastPrompt()
		if len(turns) == 0 {
			return nil
		}
		entries, err := l.SnapshotTurns(turns, 0).Entries(ctx)
		if err != nil {
			return err
		}
		ends = lostJobEnds(entries, session)
		return nil
	})
	return ends, err
}

// brokenSinceLastPrompt is the surviving turns that failed or broke off since the newest prompt that ended any other way, oldest
// first. A turn kiro-cli opened itself carries no note of marotte's, so a clean one ends nothing.
func (l *EntryLog) brokenSinceLastPrompt() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var broken []string
	for _, id := range slices.Backward(l.survivingOrderLocked()) {
		st := l.turns[id]
		switch {
		case !st.closed:
		case st.outcome == marotte.TurnOutcomeFailed, st.outcome == marotte.TurnOutcomeInterrupted:
			broken = append(broken, id)
		case st.source == marotte.TurnOpenNamePrompt, st.source == marotte.TurnOpenNameEmptyRetry:
			slices.Reverse(broken)
			return broken
		}
	}
	slices.Reverse(broken)
	return broken
}

// lostJobEnds leaves a row that does not decode out.
func lostJobEnds(entries []marotte.Entry, session string) []marotte.EntryJobEnded {
	var cleared, read []string
	var ended []marotte.EntryJobEnded
	for i := range entries {
		switch e := &entries[i]; e.Kind {
		case marotte.EntryKindSteerCleared:
			var c marotte.EntrySteerCleared
			if json.Unmarshal(e.Payload, &c) == nil && c.Session == session && c.Cause == marotte.SteerClearCauseBoundary {
				cleared = append(cleared, c.IDs...)
			}
		case marotte.EntryKindSteer:
			var st marotte.EntrySteer
			if json.Unmarshal(e.Payload, &st) == nil && st.State == marotte.SteerStateRead {
				read = append(read, e.ID)
			}
		case marotte.EntryKindJobEnded:
			var end marotte.EntryJobEnded
			if json.Unmarshal(e.Payload, &end) == nil {
				ended = append(ended, end)
			}
		}
	}
	return slices.DeleteFunc(ended, func(end marotte.EntryJobEnded) bool {
		notice := marotte.JobNoticeID(end.JobID)
		return !slices.Contains(cleared, notice) || slices.Contains(read, notice) || slices.Contains(read, marotte.LostJobNoteID(end.JobID))
	})
}
