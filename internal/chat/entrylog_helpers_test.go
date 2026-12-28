package chat

import (
	"context"

	"github.com/cplieger/marotte/internal/marotte"
)

// decodedWindow is a window with its read decoded.
type decodedWindow struct {
	Entries []marotte.Entry
	HasMore bool
}

func readWindow(l *EntryLog, turns int, before string, maxBytes int64) (decodedWindow, error) {
	w, err := l.window(turns, before, maxBytes)
	if err != nil {
		return decodedWindow{}, err
	}
	entries, err := w.Entries(context.Background())
	return decodedWindow{Entries: entries, HasMore: w.HasMore}, err
}

// turnPage is the range read of turn from seq from inclusive, with the seq the page speaks for.
func turnPage(l *EntryLog, turn string, from uint64) ([]marotte.Entry, uint64, error) {
	read, err := l.snapshotTurn(turn, from)
	if err != nil {
		return nil, 0, err
	}
	page, err := read.Entries(context.Background())
	if err != nil {
		return nil, 0, err
	}
	return page, pageNewestSeq(page, from), nil
}

// turnRange is turnPage without the page's seq.
func turnRange(l *EntryLog, turn string, from uint64) ([]marotte.Entry, error) {
	entries, _, err := turnPage(l, turn, from)
	return entries, err
}

// counters reads the header caches as the log states them.
func counters(l *EntryLog) (turnCount uint64, last marotte.TurnOutcome) {
	l.mu.Lock()
	defer l.mu.Unlock()
	c := l.countersLocked()
	return c.N, c.Last
}
