package composition

import (
	"os"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/agent"
	"github.com/cplieger/marotte/internal/testsupport"
)

func writeConfig(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// Days kept 0 deletes a chat at its close, so nothing is left for its age, and a workflow soon after its end. While
// nobody knows what was chosen (settings.Store.DaysKept), nothing goes by age.
func TestRetention_FollowsDaysKept(t *testing.T) {
	const day = 24 * time.Hour
	for body, want := range map[string]struct {
		chats time.Duration
		runs  agent.RunRetention
	}{
		`{}`:                          {chats: 7 * day, runs: agent.RunRetention{Window: 7 * day, Enabled: true}},
		`{"chat_retention_days": 14}`: {chats: 14 * day, runs: agent.RunRetention{Window: 14 * day, Enabled: true}},
		`{"chat_retention_days": 0}`:  {runs: agent.RunRetention{Enabled: true}},
		`{"chat_retention_days": -1}`: {},
	} {
		set := testsupport.Settings(t, body)
		if chats, runs := chatRetention(t.Context(), set), runRetention(t.Context(), set); chats != want.chats || runs != want.runs {
			t.Errorf("%s: chats after %v, runs %+v; want %+v", body, chats, runs, want)
		}
	}
	set := testsupport.UnreadSettings(t)
	if chats, runs := chatRetention(t.Context(), set), runRetention(t.Context(), set); chats != 0 || runs != (agent.RunRetention{}) {
		t.Errorf("not read: chats after %v, runs %+v; want nothing deleted", chats, runs)
	}
}
