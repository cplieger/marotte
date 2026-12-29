package kirosession

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/chat/chattest"
	"github.com/cplieger/marotte/internal/marotte"
)

// A child session older than the young-orphan guard survives the sweep of a freshly started process, because the
// chat store's record of it is on disk.
func TestOrphanSweep_SparesAWaitingChildAfterRestart(t *testing.T) {
	_, root := store(t)
	for _, id := range []string{"sess_parent", "sess_child", "sess_orphan"} {
		makeSession(t, root, "h", id, oldAge)
	}
	chats := t.TempDir()
	before, err := chattest.Open(t, chats)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := before.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.RecordSession("sess_parent")
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := before.RecordSubagent(t.Context(), "c1", &chat.SubagentChild{Session: "sess_child", State: marotte.BackgroundJobRunning}); err != nil {
		t.Fatal(err)
	}
	after, err := chattest.Open(t, chats)
	if err != nil {
		t.Fatal(err)
	}

	NewOrphanSweep(testReaper(t, root, testWorkspace), Holders{Records: []Holder{after}}, time.Time{}).once(t.Context())

	for _, id := range []string{"sess_parent", "sess_child"} {
		if !exists(t, filepath.Join(root, "h", id)) {
			t.Errorf("%s was reaped, though the chat store records it", id)
		}
	}
	if exists(t, filepath.Join(root, "h", "sess_orphan")) {
		t.Error("sess_orphan survived, though nothing records it")
	}
}
