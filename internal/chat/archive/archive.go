// Package archive deletes the chats nobody used for longer than Days kept, and times the passes that do. Nothing is
// archived and no chat moves: "archived" is a chat's age against that window, never a state that is stored.
package archive

import (
	"context"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
)

// Verdict is what the store says about one chat.
type Verdict struct {
	LastUse time.Time
	// KeptBy names what keeps a chat that is past its age.
	KeptBy string
	// Record is the chat's record, "" when there is none.
	Record marotte.RecordID
	Goes   bool
}

// Chats is what a pass needs from the chat store.
type Chats interface {
	ChatIDs(ctx context.Context) ([]marotte.ChatID, error)
	// Judge says whether a chat goes, see chat.Store.Judge.
	Judge(ctx context.Context, chatID marotte.ChatID, cutoff time.Time, unfinished map[string]struct{}) (Verdict, error)
}

// Config is what the scheduler runs with; every function but the side passes is required.
type Config struct {
	Chats Chats
	// Retention answers how long an unused chat stays; zero or less keeps every chat.
	Retention func() time.Duration
	// Unfinished answers the sessions that started a workflow which kiro-cli has not finished, or has since then. While
	// it fails no chat goes.
	Unfinished func(since time.Time) (map[string]struct{}, error)
	// Delete removes chatID while it is still record and nobody used it since cutoff, false when that is no longer so. It
	// returns when the chat's sessions are closed, or have taken too long.
	Delete func(ctx context.Context, chatID marotte.ChatID, record marotte.RecordID, cutoff time.Time) (bool, error)
	// SidePasses run on every wake whatever Retention answers, each reading its own setting; their deadlines and counts
	// merge into the chat pass's.
	SidePasses []func(context.Context) PurgeResult
}
