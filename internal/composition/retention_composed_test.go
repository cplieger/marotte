package composition

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/agent"
	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/kirosession"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/runlease"
	"github.com/cplieger/marotte/internal/testsupport"
)

// seamCell is one scenario over one or more boots of the composed stores. Each cell names the chats it builds;
// a chat's session is "sess_" plus its id.
type seamCell struct {
	run func(t *testing.T, root string, eng *seamEngine, logs *seamLogs)
}

func sess(id string) string { return "sess_" + id }

// TestRetention_Composed drives the composed retention wiring: every reason that keeps a chat coming and going, the
// races between them and the purge, and the regressions the purge has had.
func TestRetention_Composed(t *testing.T) {
	cells := map[string]seamCell{
		// The incident: a chat idle past retention with its tab open, across a restart.
		"original_regression": {func(t *testing.T, root string, eng *seamEngine, logs *seamLogs) {
			b1 := bootSeam(t, root, eng, logs)
			b1.create(t, "c-open", sess("c-open"))
			b1.shutdown(t)
			b := bootSeam(t, root, eng, logs)
			b.age(t, "c-open", seamIdle)
			b.pass(t)
			b.kept(t, "c-open", sess("c-open"))
			if b.tabOf(t, "c-open") == "" {
				t.Error("the open tab was lost")
			}
		}},
		"losses_are_what_goes": {func(t *testing.T, root string, eng *seamEngine, logs *seamLogs) {
			b := bootSeam(t, root, eng, logs)
			b.create(t, "c-open", sess("c-open"))
			b.seed(t, "c-1", sess("c-1"))
			b.onDisk(t, "wf_1", "completed", "sess_gone")
			eng.list(t, seamRow("wf_shown", "completed", sess("c-open")))
			eng.inspected(t, "wf_shown", "completed", sess("c-open"))
			b.onDisk(t, "wf_shown", "completed", sess("c-open"))
			if code, body := b.openTab(t, marotte.TabKindRun, "wf_shown", ""); code != http.StatusOK {
				t.Fatalf("Setup: open_tab = %d %v", code, body)
			}
			b.age(t, "c-open", 10*24*time.Hour)
			b.age(t, "c-1", 10*24*time.Hour)
			reaper := kirosession.New(b.sessionsDir, b.workDir, true)
			for days, want := range map[int]int{0: 1, 3: 2, 11: 2, 12: 0} {
				lost, err := countsLosses(b.chats, reaper, b.h.RunsThatGo)(t.Context(), days)
				if old := time.Since(lost.OldestAt).Round(24 * time.Hour); err != nil || lost.Count != want || want > 0 && old != 10*24*time.Hour {
					t.Errorf("%d days = %+v, %v; want %d, the oldest 10 days old", days, lost, err, want)
				}
			}
			if lost, err := countsLosses(b.chats, reaper, nil)(t.Context(), 3); err != nil || lost.Count != 1 {
				t.Errorf("where no workflow goes by age = %+v, %v; want the chat alone", lost, err)
			}
			b.pass(t)
			if _, err := os.Stat(filepath.Join(b.sessionsDir, "hash01", "workflows", "wf_1", "workflow-state.json")); b.present(t, "c-1") || !b.present(t, "c-open") || err == nil {
				t.Errorf("the purge: c-1 there %v, c-open there %v, the workflow: %v", b.present(t, "c-1"), b.present(t, "c-open"), err)
			}
		}},
		"tab_set": {func(t *testing.T, root string, eng *seamEngine, logs *seamLogs) {
			b := bootSeam(t, root, eng, logs)
			b.create(t, "c-1", sess("c-1"))
			b.age(t, "c-1", seamIdle)
			b.pass(t)
			b.kept(t, "c-1", sess("c-1"))
		}},
		"recently_closed_survives_a_restart": {func(t *testing.T, root string, eng *seamEngine, logs *seamLogs) {
			b1 := bootSeam(t, root, eng, logs)
			b1.create(t, "c-1", sess("c-1"))
			b1.create(t, "c-2", sess("c-2"))
			b1.personClose(t, "c-1")
			b1.closeTab(t, "c-2")
			before := b1.tabs.Recent()
			if len(before) != 2 || before[0].Ref != "c-2" || before[0].Name != "c-2" || before[1].Ref != "c-1" || before[1].Name != "c-1" {
				t.Fatalf("Setup: Recent() before the restart = %+v, want c-2 then c-1 under their names", before)
			}
			b1.shutdown(t)
			b := bootSeam(t, root, eng, logs)
			if got := b.tabs.Recent(); !slices.Equal(got, before) {
				t.Errorf("Recent() after the restart = %+v, want the previous boot's %+v", got, before)
			}
			b.pass(t)
			if got := b.tabs.Recent(); !slices.Equal(got, before) {
				t.Errorf("Recent() after the boot's purge pass = %+v, want the previous boot's %+v", got, before)
			}
		}},
		"recently_closed_lists_nothing_with_retention_off_across_a_restart": {func(t *testing.T, root string, eng *seamEngine, logs *seamLogs) {
			b1 := bootSeam(t, root, eng, logs)
			b1.create(t, "c-1", sess("c-1"))
			testsupport.Set(t, settingsAt(root), `{"chat_retention_days":0}`)
			b1.closeTab(t, "c-1")
			b1.shutdown(t)
			b := bootSeam(t, root, eng, logs)
			if got := b.tabs.Recent(); len(got) != 0 {
				t.Errorf("Recent() after a restart with retention off = %+v, want empty", got)
			}
			if b.present(t, "c-1") {
				t.Error("c-1 is back after a restart with retention off; want deleted")
			}
		}},
		"recently_closed_a_deleted_chat_never_returns": {func(t *testing.T, root string, eng *seamEngine, logs *seamLogs) {
			b1 := bootSeam(t, root, eng, logs)
			b1.create(t, "c-1", sess("c-1"))
			b1.create(t, "c-2", sess("c-2"))
			b1.closeTab(t, "c-1")
			b1.closeTab(t, "c-2")
			if code, body := b1.cmd(t, marotte.CmdDeleteChat, "c-1", b1.press(t, "c-1")); code != http.StatusOK {
				t.Fatalf("delete_chat c-1 = %d %v", code, body)
			}
			if got := b1.tabs.Recent(); len(got) != 1 || got[0].Ref != "c-2" {
				t.Errorf("Recent() after the delete = %+v, want c-2 alone", got)
			}
			b1.shutdown(t)
			b := bootSeam(t, root, eng, logs)
			if got := b.tabs.Recent(); len(got) != 1 || got[0].Ref != "c-2" {
				t.Errorf("Recent() after the restart = %+v, want c-2 alone", got)
			}
			if b.present(t, "c-1") {
				t.Error("the deleted c-1 is back after the restart")
			}
		}},
		"recently_closed_the_history_window_survives_a_restart": {func(t *testing.T, root string, eng *seamEngine, logs *seamLogs) {
			setWindow := func(hours int) {
				testsupport.Set(t, settingsAt(root), fmt.Sprintf(`{"chat_retention_days":%d,"history_window_hours":%d}`, seamRetentionDays, hours))
			}
			setWindow(72)
			b1 := bootSeam(t, root, eng, logs)
			b1.create(t, "c-1", sess("c-1"))
			b1.closeTab(t, "c-1")
			b1.shutdown(t)
			backdateRecent(t, root, "c-1", 30*time.Hour)

			b2 := bootSeam(t, root, eng, logs)
			if got := b2.tabs.Recent(); len(got) != 1 || got[0].Ref != "c-1" {
				t.Errorf("Recent() after a restart under 72h of a close 30h old = %+v, want c-1", got)
			}
			b2.shutdown(t)
			setWindow(24)
			b3 := bootSeam(t, root, eng, logs)
			if got := b3.tabs.Recent(); len(got) != 0 {
				t.Errorf("Recent() after a restart under 24h = %+v, want nothing", got)
			}
			if held := heldRecent(t, root); len(held) != 1 || held[0] != "c-1" {
				t.Errorf("the saved list under 24h = %v, want c-1 still held", held)
			}
			b3.shutdown(t)
			setWindow(72)
			b4 := bootSeam(t, root, eng, logs)
			if got := b4.tabs.Recent(); len(got) != 1 || got[0].Ref != "c-1" {
				t.Errorf("Recent() after a restart back under 72h = %+v, want c-1 again", got)
			}
		}},
		"recently_closed_lists_nothing_with_retention_off": {func(t *testing.T, root string, eng *seamEngine, logs *seamLogs) {
			b := bootSeam(t, root, eng, logs)
			b.create(t, "c-1", sess("c-1"))
			testsupport.Set(t, settingsAt(root), `{"chat_retention_days":0}`)
			b.closeTab(t, "c-1")
			if got := b.tabs.Recent(); len(got) != 0 {
				t.Errorf("Recent() after a close with retention off = %+v, want empty", got)
			}
			if b.present(t, "c-1") {
				t.Error("c-1 survived a close with retention off; want deleted")
			}
		}},
		"tab_unset": {func(t *testing.T, root string, eng *seamEngine, logs *seamLogs) {
			b := bootSeam(t, root, eng, logs)
			b.seed(t, "c-1", sess("c-1"))
			b.age(t, "c-1", seamIdle)
			b.pass(t)
			b.purged(t, "c-1", sess("c-1"))
		}},
		"turn_set": {func(t *testing.T, root string, eng *seamEngine, logs *seamLogs) {
			b := bootSeam(t, root, eng, logs)
			b.seed(t, "c-1", sess("c-1"))
			if _, ok := takeIdle(t, b.h, "c-1"); !ok {
				t.Fatal("Setup: the turn reservation was refused")
			}
			b.age(t, "c-1", seamIdle)
			b.pass(t)
			b.kept(t, "c-1", sess("c-1"))
		}},
		"turn_unset": {func(t *testing.T, root string, eng *seamEngine, logs *seamLogs) {
			b := bootSeam(t, root, eng, logs)
			b.seed(t, "c-1", sess("c-1"))
			res, ok := takeIdle(t, b.h, "c-1")
			if !ok {
				t.Fatal("Setup: the turn reservation was refused")
			}
			b.h.ReleaseTurnReservation(res)
			b.age(t, "c-1", seamIdle)
			b.pass(t)
			b.purged(t, "c-1", sess("c-1"))
		}},
		"turn_of_a_chat_it_made": {func(t *testing.T, root string, eng *seamEngine, logs *seamLogs) {
			b := bootSeam(t, root, eng, logs)
			res, ok := takeIdle(t, b.h, "c-1")
			if !ok {
				t.Fatal("Setup: the turn reservation was refused")
			}
			if _, err := b.h.OpenTurn(t.Context(), "c-1", command.TurnOpen{
				Source: marotte.TurnSourcePrompt, Admission: res.Token, Prompt: &marotte.EntryPrompt{ID: "m-1", Text: "hello"},
				Init: func(c *marotte.Chat) { c.Name = "c-1" },
			}); err != nil {
				t.Fatalf("Setup: OpenTurn = %v", err)
			}
			b.age(t, "c-1", seamIdle)
			b.pass(t)
			b.kept(t, "c-1", "")
		}},
		// A turn reserved and released with no Mutate still counts as use.
		"turn_no_mutate_tabless": {func(t *testing.T, root string, eng *seamEngine, logs *seamLogs) {
			b := bootSeam(t, root, eng, logs)
			b.seed(t, "c-1", sess("c-1"))
			b.age(t, "c-1", seamIdle)
			res, ok := takeIdle(t, b.h, "c-1")
			if !ok {
				t.Fatal("Setup: the turn reservation was refused")
			}
			b.h.ReleaseTurnReservation(res)
			b.pass(t)
			b.kept(t, "c-1", sess("c-1"))
		}},
		"run_set": {func(t *testing.T, root string, eng *seamEngine, logs *seamLogs) {
			b := bootSeam(t, root, eng, logs)
			b.seed(t, "c-1", sess("c-1"))
			b.runStart(t, "wf_1", sess("c-1"))
			eng.list(t, seamRow("wf_1", "running", sess("c-1")))
			b.age(t, "c-1", seamIdle)
			b.pass(t)
			b.kept(t, "c-1", sess("c-1"))
			if eng.called(t, kasDelete, "wf_1") {
				t.Error("the live run was deleted")
			}
		}},
		// The end of a run is a use of its chat, which then goes by its age like any other.
		"run_unset": {func(t *testing.T, root string, eng *seamEngine, logs *seamLogs) {
			b := bootSeam(t, root, eng, logs)
			b.seed(t, "c-1", sess("c-1"))
			b.runStart(t, "wf_1", sess("c-1"))
			b.age(t, "c-1", seamIdle)
			b.runComplete(t, "wf_1")
			b.pass(t)
			b.kept(t, "c-1", sess("c-1"))
			b.age(t, "c-1", seamIdle)
			b.pass(t)
			b.purged(t, "c-1", sess("c-1"))
		}},
		// A run that waits keeps its chat however long, also one marotte holds no lease of; a cancelled one keeps it like
		// any use, from its end on.
		"run_paused_on_disk": {func(t *testing.T, root string, eng *seamEngine, logs *seamLogs) {
			b := bootSeam(t, root, eng, logs)
			b.seed(t, "c-1", sess("c-1"))
			b.onDisk(t, "wf_1", "paused", sess("c-1"))
			b.age(t, "c-1", 10*seamIdle)
			b.pass(t)
			b.kept(t, "c-1", sess("c-1"))
			b.onDisk(t, "wf_1", "cancelled", sess("c-1"))
			b.pass(t)
			b.kept(t, "c-1", sess("c-1"))
			b.age(t, "c-1", seamIdle)
			b.pass(t)
			b.purged(t, "c-1", sess("c-1"))
		}},
		"runtab_set": {func(t *testing.T, root string, eng *seamEngine, logs *seamLogs) {
			b := bootSeam(t, root, eng, logs)
			b.seed(t, "c-1", sess("c-1"))
			eng.list(t, seamRow("wf_1", "completed", sess("c-1")))
			eng.inspected(t, "wf_1", "completed", sess("c-1"))
			b.onDisk(t, "wf_1", "completed", sess("c-1"))
			b.loneRunTab(t, "c-1", "wf_1")
			b.age(t, "c-1", seamIdle)
			b.pass(t)
			b.kept(t, "c-1", sess("c-1"))
		}},
		"runtab_unset": {func(t *testing.T, root string, eng *seamEngine, logs *seamLogs) {
			b := bootSeam(t, root, eng, logs)
			b.seed(t, "c-1", sess("c-1"))
			eng.list(t, seamRow("wf_1", "completed", sess("c-1")))
			eng.inspected(t, "wf_1", "completed", sess("c-1"))
			b.onDisk(t, "wf_1", "completed", sess("c-1"))
			b.loneRunTab(t, "c-1", "wf_1")
			b.closeTabID(t, b.runTabOf("wf_1"))
			b.age(t, "c-1", seamIdle)
			b.pass(t)
			b.purged(t, "c-1", sess("c-1"))
		}},
		"draft_set": {func(t *testing.T, root string, eng *seamEngine, logs *seamLogs) {
			b := bootSeam(t, root, eng, logs)
			b.seed(t, "c-1", sess("c-1"))
			if code, body := b.cmd(t, marotte.CmdSetDraft, "c-1", map[string]any{"text": "half a thought"}); code != http.StatusOK {
				t.Fatalf("Setup: set_draft = %d %v", code, body)
			}
			b.age(t, "c-1", seamIdle)
			b.pass(t)
			b.kept(t, "c-1", sess("c-1"))
		}},
		"recent_use": {func(t *testing.T, root string, eng *seamEngine, logs *seamLogs) {
			b := bootSeam(t, root, eng, logs)
			b.seed(t, "c-1", sess("c-1"))
			b.age(t, "c-1", seamIdle-48*time.Hour)
			b.pass(t)
			b.kept(t, "c-1", sess("c-1"))
		}},
		"r1_purge_then_open_tab": {func(t *testing.T, root string, eng *seamEngine, logs *seamLogs) {
			b := bootSeam(t, root, eng, logs)
			b.seed(t, "c-1", sess("c-1"))
			b.age(t, "c-1", seamIdle)
			b.pass(t)
			b.purged(t, "c-1", sess("c-1"))
			if code, _ := b.openTab(t, marotte.TabKindChat, "c-1", ""); code != http.StatusNotFound {
				t.Errorf("open_tab of a purged chat = %d, want 404", code)
			}
			if tab := b.tabOf(t, "c-1"); tab != "" {
				t.Errorf("a tab %s shows the purged chat", tab)
			}
		}},
		"r1_concurrent": {func(t *testing.T, root string, eng *seamEngine, logs *seamLogs) {
			b := bootSeam(t, root, eng, logs)
			for i := range 200 {
				id := fmt.Sprintf("c-%03d", i)
				b.seed(t, id, "")
				b.age(t, id, seamIdle)
				record := testsupport.RecordAt(t.Context(), b.chats, marotte.ChatID(id))
				var wg sync.WaitGroup
				wg.Go(func() {
					_, _ = b.h.Membership().OpenTab(t.Context(), marotte.OpenTab{Kind: marotte.TabKindChat, Ref: id}, "")
				})
				wg.Go(func() {
					_, _ = b.h.Membership().DeleteByAge(t.Context(), marotte.ChatID(id), record, time.Now().Add(-seamRetentionDays*24*time.Hour))
				})
				wg.Wait()
				tab := b.tabOf(t, id)
				if !b.present(t, id) && tab != "" {
					t.Fatalf("iteration %d: a tab shows a chat the purge removed", i)
				}
				if tab != "" {
					b.closeTabID(t, tab)
				}
			}
		}},
		"r5_prompt_after_purge": {func(t *testing.T, root string, eng *seamEngine, logs *seamLogs) {
			b := bootSeam(t, root, eng, logs)
			b.seed(t, "c-1", sess("c-1"))
			b.age(t, "c-1", seamIdle)
			b.pass(t)
			b.purged(t, "c-1", sess("c-1"))
			if _, err := b.h.Submit(t.Context(), "c-1", b.h.LifeStamp(), &command.Submission{
				Row: marotte.QueuedPrompt{ID: "m-1", Text: "hello"}, Origin: marotte.RunFromPrompt, Kind: marotte.SendPlain,
			}); !errors.Is(err, command.ErrChatNotFound) {
				t.Errorf("a prompt on the purged chat = %v, want ErrChatNotFound", err)
			}
			if _, ok := takeIdle(t, b.h, "c-1"); ok {
				t.Error("a turn was reserved on the purged chat")
			}
			if b.present(t, "c-1") {
				t.Error("the refused turn recreated the purged record")
			}
		}},
		// A prompt admitted (its reservation taken) before its turn opens holds the chat through a pass.
		"r5_prompt_parked_after_reservation": {func(t *testing.T, root string, eng *seamEngine, logs *seamLogs) {
			b := bootSeam(t, root, eng, logs)
			b.seed(t, "c-1", sess("c-1"))
			b.age(t, "c-1", seamIdle)
			if _, ok := takeIdle(t, b.h, "c-1"); !ok {
				t.Fatal("Setup: the chat's take was refused")
			}
			b.pass(t)
			b.kept(t, "c-1", sess("c-1"))
		}},
		"r9_engine_down": {func(t *testing.T, root string, eng *seamEngine, logs *seamLogs) {
			b := bootSeam(t, root, eng, logs)
			b.create(t, "c-held", sess("c-held"))
			b.seed(t, "c-idle", sess("c-idle"))
			b.age(t, "c-held", seamIdle)
			b.age(t, "c-idle", seamIdle)
			eng.down(t)
			b.pass(t)
			b.kept(t, "c-held", sess("c-held"))
			b.purged(t, "c-idle", sess("c-idle"))
			if eng.called(t, kasDelete, "") {
				t.Error("a run was deleted while the engine was down")
			}
		}},
		// Everything the deletion by age asks is marotte's own or on disk, so an engine that never starts holds back none.
		"r9_engine_down_at_boot": {func(t *testing.T, root string, eng *seamEngine, logs *seamLogs) {
			b1 := bootSeam(t, root, eng, logs)
			b1.seed(t, "c-1", sess("c-1"))
			b1.seed(t, "c-wait", sess("c-wait"))
			b1.shutdown(t)
			b := bootSeamOn(t, root, installingEngine{}, eng, logs)
			b.onDisk(t, "wf_1", "paused", sess("c-wait"))
			b.age(t, "c-1", seamIdle)
			b.age(t, "c-wait", seamIdle)
			b.start()
			waitFor(t, "c-1's deletion", func() bool { return !b.present(t, "c-1") })
			b.kept(t, "c-wait", sess("c-wait"))
		}},
		// A run whose chat nobody can name may be any chat's, so no chat goes while it runs.
		"r10_run_unknown_launcher": {func(t *testing.T, root string, eng *seamEngine, logs *seamLogs) {
			b := bootSeam(t, root, eng, logs)
			b.seed(t, "c-1", sess("c-1"))
			b.runStart(t, "wf_orphan", "")
			b.age(t, "c-1", seamIdle)
			b.pass(t)
			b.kept(t, "c-1", sess("c-1"))
			b.runComplete(t, "wf_orphan")
			b.pass(t)
			b.purged(t, "c-1", sess("c-1"))
		}},
		"r11_unreadable_record": {func(t *testing.T, root string, eng *seamEngine, logs *seamLogs) {
			b := bootSeam(t, root, eng, logs)
			testsupport.SpoilChatHead(t, root, "c-garbage")
			b.pass(t)
			if testsupport.ChatHead(t, root, "c-garbage") == "" {
				t.Error("an unreadable record was purged")
			}
		}},
		// A tab of chat B that opens while the pass waits for chat A's teardown keeps B.
		"r12_a_tab_opens_mid_pass": {func(t *testing.T, root string, eng *seamEngine, logs *seamLogs) {
			b := bootSeam(t, root, eng, logs)
			for _, id := range []string{"c-a", "c-b"} {
				b.seed(t, id, sess(id))
				b.age(t, id, seamIdle)
			}
			entered, release := eng.block(t, kasSessDel)
			n := logs.count(seamPassLine)
			b.start()
			entered()
			first, second := "c-a", "c-b"
			if b.present(t, first) {
				first, second = second, first
			}
			if code, body := b.openTab(t, marotte.TabKindChat, second, ""); code != http.StatusOK {
				t.Fatalf("open_tab %s mid-pass = %d %v", second, code, body)
			}
			release()
			waitFor(t, "the parked pass", func() bool { return logs.count(seamPassLine) > n })
			b.purged(t, first, sess(first))
			b.kept(t, second, sess(second))
		}},
		// Deleting a chat from History closes the tabs nested under it, which then keep nothing.
		"close_tabs_for_releases_descendants": {func(t *testing.T, root string, eng *seamEngine, logs *seamLogs) {
			b := bootSeam(t, root, eng, logs)
			parent := b.create(t, "c-p", sess("c-p"))
			b.seed(t, "c-f", sess("c-f"))
			if code, body := b.openTab(t, marotte.TabKindChat, "c-f", parent); code != http.StatusOK {
				t.Fatalf("Setup: nest c-f = %d %v", code, body)
			}
			b.seed(t, "c-r", sess("c-r"))
			eng.list(t, seamRow("wf_r", "completed", sess("c-r")))
			eng.inspected(t, "wf_r", "completed", sess("c-r"))
			b.onDisk(t, "wf_r", "completed", sess("c-r"))
			if code, body := b.openTab(t, marotte.TabKindRun, "wf_r", parent); code != http.StatusOK {
				t.Fatalf("Setup: nest the run tab = %d %v", code, body)
			}
			if code, body := b.cmd(t, marotte.CmdDeleteChat, "c-p", b.press(t, "c-p")); code != http.StatusOK {
				t.Fatalf("delete_chat c-p = %d %v", code, body)
			}
			b.awaitTeardown(t, "c-f")
			b.age(t, "c-f", seamIdle)
			b.age(t, "c-r", seamIdle)
			b.pass(t)
			b.purged(t, "c-f", sess("c-f"))
			b.purged(t, "c-r", sess("c-r"))
		}},
		// A create replayed after its tab closed holds the tab again; a supplied existing id likewise.
		"create_replay_after_close": {func(t *testing.T, root string, eng *seamEngine, logs *seamLogs) {
			b := bootSeam(t, root, eng, logs)
			code, body := b.cmd(t, marotte.CmdCreateChat, "", map[string]any{"op_id": "op-x"})
			if code != http.StatusOK {
				t.Fatalf("Setup: create = %d %v", code, body)
			}
			chatObj, _ := body["chat"].(map[string]any)
			id, _ := chatObj["id"].(string)
			b.closeTab(t, id)
			if code, body := b.cmd(t, marotte.CmdCreateChat, "", map[string]any{"op_id": "op-x"}); code != http.StatusOK {
				t.Fatalf("replay = %d %v", code, body)
			}
			b.age(t, id, seamIdle)
			b.pass(t)
			b.kept(t, id, "")
		}},
		"create_supplied_existing_id": {func(t *testing.T, root string, eng *seamEngine, logs *seamLogs) {
			b := bootSeam(t, root, eng, logs)
			b.seed(t, "c-1", sess("c-1"))
			if code, body := b.cmd(t, marotte.CmdCreateChat, "c-1", nil); code != http.StatusOK {
				t.Fatalf("create with the existing id = %d %v", code, body)
			}
			b.age(t, "c-1", seamIdle)
			b.pass(t)
			b.kept(t, "c-1", sess("c-1"))
		}},
		"resume_claimed_session": {func(t *testing.T, root string, eng *seamEngine, logs *seamLogs) {
			b := bootSeam(t, root, eng, logs)
			b.seed(t, "c-a", sess("c-a"))
			code, _ := b.cmd(t, marotte.CmdResumeSession, "", map[string]any{"session_id": sess("c-a")})
			if code != http.StatusConflict {
				t.Errorf("resume_session of a held session = %d, want 409", code)
			}
		}},
		// The purge teardown parked in its session delete: every claimant on the chain is refused.
		"g6_1_claimants_during_teardown": {func(t *testing.T, root string, eng *seamEngine, logs *seamLogs) {
			b := bootSeam(t, root, eng, logs)
			b.seed(t, "c-1", sess("c-1"))
			// A run kiro-cli can still resume, so its tab is refused for the teardown and not for being gone.
			eng.list(t, seamRow("wf_1", "cancelled", sess("c-1")))
			eng.inspected(t, "wf_1", "cancelled", sess("c-1"))
			b.age(t, "c-1", seamIdle)
			entered, release := eng.block(t, kasSessDel)
			n := logs.count(seamPassLine)
			b.start()
			entered()
			if b.present(t, "c-1") {
				t.Fatal("Setup: the record was not removed before the teardown")
			}
			if code, body := b.openTab(t, marotte.TabKindRun, "wf_1", ""); code != http.StatusConflict {
				t.Errorf("g6_1_run_tab: run tab during the teardown = %d %v, want 409", code, body)
			}
			if code, body := b.cmd(t, marotte.CmdCreateChat, "c-1", nil); code != http.StatusConflict {
				t.Errorf("create with the purged id = %d %v, want 409", code, body)
			}
			if code, body := b.cmd(t, marotte.CmdResumeSession, "", map[string]any{"session_id": sess("c-1")}); code != http.StatusConflict {
				t.Errorf("r15: resume of a chain session = %d %v, want 409", code, body)
			}
			if _, ok := takeIdle(t, b.h, "c-1"); ok {
				t.Error("a turn was reserved on the chat in teardown")
			}
			if b.runTabOf("wf_1") != "" || b.present(t, "c-1") {
				t.Error("a claimant wrote state for the chain in teardown")
			}
			release()
			waitFor(t, "the parked pass", func() bool { return logs.count(seamPassLine) > n })
			if !eng.called(t, kasDelete, "wf_1") {
				t.Error("r6: the teardown did not delete the chain's run")
			}
			if b.chats.SessionInTeardown(sess("c-1")) {
				t.Error("the chain is still in teardown after it ended")
			}
		}},
		// A run tab whose launcher cannot be read is refused, even under an open supplied parent.
		"c6_1_launcher_unread": {func(t *testing.T, root string, eng *seamEngine, logs *seamLogs) {
			b := bootSeam(t, root, eng, logs)
			parent := b.create(t, "c-p", sess("c-p"))
			eng.fail(t, kasList, "", "engine draining")
			code, body := b.openTab(t, marotte.TabKindRun, "wf_1", parent)
			if code != http.StatusServiceUnavailable {
				t.Errorf("run tab with an unreadable launcher = %d %v, want 503", code, body)
			}
			if tab := b.runTabOf("wf_1"); tab != "" {
				t.Errorf("a run tab %s was written for a run whose launcher is unknown", tab)
			}
		}},
		"tab_across_boots": {func(t *testing.T, root string, eng *seamEngine, logs *seamLogs) {
			b1 := bootSeam(t, root, eng, logs)
			b1.create(t, "c-open", sess("c-open"))
			b1.seed(t, "c-closed", sess("c-closed"))
			b1.shutdown(t)
			b := bootSeam(t, root, eng, logs)
			b.age(t, "c-open", seamIdle)
			b.age(t, "c-closed", seamIdle)
			b.pass(t)
			b.kept(t, "c-open", sess("c-open"))
			b.purged(t, "c-closed", sess("c-closed"))
		}},
		// A run whose lease the previous boot held keeps its chat across boots, and its end, seen at a later boot, is a use.
		"run_across_boots": {func(t *testing.T, root string, eng *seamEngine, logs *seamLogs) {
			b1 := bootSeam(t, root, eng, logs)
			b1.seed(t, "c-1", sess("c-1"))
			b1.runStart(t, "wf_1", sess("c-1"))
			b1.shutdown(t)

			eng.list(t, seamRow("wf_1", "running", sess("c-1")))
			b := bootSeam(t, root, eng, logs)
			b.age(t, "c-1", seamIdle)
			b.pass(t)
			b.kept(t, "c-1", sess("c-1"))
			b.shutdown(t)

			eng.list(t, seamRow("wf_1", "completed", sess("c-1")))
			b3 := bootSeam(t, root, eng, logs)
			waitFor(t, "the ended run's lease released", func() bool { _, held := b3.leases.Get("wf_1"); return !held })
			b3.pass(t)
			b3.kept(t, "c-1", sess("c-1"))
			b3.age(t, "c-1", seamIdle)
			b3.pass(t)
			b3.purged(t, "c-1", sess("c-1"))
		}},
		// A person's close stops every run the chat launched, a paused one included: a refused cancel is retried until
		// the run reads back terminal.
		"close_by_person_stops_runs": {func(t *testing.T, root string, eng *seamEngine, logs *seamLogs) {
			b := bootSeam(t, root, eng, logs)
			b.create(t, "c-1", sess("c-1"))
			eng.list(t, seamRow("wf_run", "running", sess("c-1")), seamRow("wf_park", "paused", sess("c-1")))
			b.runStart(t, "wf_run", sess("c-1"))
			eng.inspected(t, "wf_run", "cancelled", sess("c-1"))
			eng.inspected(t, "wf_park", "paused", sess("c-1"))
			eng.fail(t, kasCancel, "wf_park", "owner pid 979344 is live")

			b.personClose(t, "c-1")

			if !eng.called(t, kasCancel, "wf_run") || !eng.called(t, kasCancel, "wf_park") {
				t.Fatal("a person's close did not cancel both the running and the paused run")
			}
			eng.answer(t, kasCancel, "wf_park", map[string]any{})
			waitFor(t, "the paused run's refused cancel retried", func() bool { return eng.countFor(t, kasCancel, "wf_park") >= 2 })
			eng.inspected(t, "wf_park", "cancelled", sess("c-1"))
			for _, wf := range []string{"wf_run", "wf_park"} {
				waitFor(t, wf+"'s confirmed stop", func() bool { return logs.has("close: stopped a run the closed chat launched", "workflow_id="+wf) })
			}
			if eng.called(t, kasDelete, "") {
				t.Error("a run whose cancel was confirmed was deleted")
			}
		}},
		// Closes no person made stop nothing: an API caller's close, the deletion by age and a restart.
		"close_not_by_person_stops_nothing": {func(t *testing.T, root string, eng *seamEngine, logs *seamLogs) {
			b1 := bootSeam(t, root, eng, logs)
			b1.create(t, "c-api", sess("c-api"))
			b1.create(t, "c-purged", sess("c-purged"))
			b1.create(t, "c-restart", sess("c-restart"))
			eng.list(t, seamRow("wf_api", "running", sess("c-api")), seamRow("wf_purged", "running", sess("c-purged")),
				seamRow("wf_restart", "running", sess("c-restart")))
			b1.runStart(t, "wf_api", sess("c-api"))
			b1.closeTab(t, "c-api")
			b1.closeTab(t, "c-purged")
			b1.age(t, "c-purged", seamIdle)
			b1.pass(t)
			b1.purged(t, "c-purged", sess("c-purged"))
			b1.shutdown(t)

			b := bootSeam(t, root, eng, logs)
			b.quiet(t)
			if eng.count(t, kasCancel) != 0 {
				t.Errorf("a close no person made cancelled %d runs, want 0", eng.count(t, kasCancel))
			}
			if _, held := b.leases.Get("wf_api"); !held {
				t.Error("the run of a chat an API caller closed holds no lease any more")
			}
		}},
		// A run whose launching chat has no open tab is not retried; with the tab open, the closed-chat refusal does
		// not apply.
		"retry_closed_launcher_refused": {func(t *testing.T, root string, eng *seamEngine, logs *seamLogs) {
			b := bootSeam(t, root, eng, logs)
			b.create(t, "c-1", sess("c-1"))
			eng.list(t, seamRow("wf_1", "failed", sess("c-1")))
			eng.inspected(t, "wf_1", "failed", sess("c-1"))
			b.onDisk(t, "wf_1", "failed", sess("c-1"))
			if _, body := b.serve(t, http.MethodPost, "/api/runs/wf_1/retry", nil); fmt.Sprint(body) != "" &&
				strings.Contains(fmt.Sprint(body), "is closed") {
				t.Errorf("a retry with the launching chat's tab open was refused as closed: %v", body)
			}
			b.closeTab(t, "c-1")
			code, body := b.serve(t, http.MethodPost, "/api/runs/wf_1/retry", nil)
			if code != http.StatusConflict || !strings.Contains(fmt.Sprint(body), "is closed") {
				t.Errorf("retry with no tab on the launching chat = %d %v, want 409 naming the closed chat", code, body)
			}
		}},
		// A pass while a person's close still lists or cancels the runs to stop keeps the chat, since the close is a use
		// of it; it goes once its run ended and it is old again.
		"close_purge_during_the_stop": {func(t *testing.T, root string, eng *seamEngine, logs *seamLogs) {
			b := bootSeam(t, root, eng, logs)
			b.create(t, "c-1", sess("c-1"))
			eng.list(t, seamRow("wf_1", "paused", sess("c-1")))
			b.runStart(t, "wf_1", sess("c-1"))
			b.age(t, "c-1", seamIdle)
			entered, release := eng.block(t, kasCancel)
			done := make(chan struct{})
			go func() {
				defer close(done)
				b.personClose(t, "c-1")
			}()
			entered()
			b.pass(t)
			b.kept(t, "c-1", sess("c-1"))
			eng.inspected(t, "wf_1", "cancelled", sess("c-1"))
			release()
			<-done
			b.runComplete(t, "wf_1")
			b.pass(t)
			b.kept(t, "c-1", sess("c-1"))
			b.age(t, "c-1", seamIdle)
			b.pass(t)
			b.purged(t, "c-1", sess("c-1"))
		}},
		// Chats, tabs and runs that cannot be read are no reason to delete anything.
		"nothing_readable": {func(t *testing.T, root string, eng *seamEngine, logs *seamLogs) {
			b1 := bootSeam(t, root, eng, logs)
			b1.seed(t, "c-1", sess("c-1"))
			b1.age(t, "c-1", seamIdle)
			testsupport.CloseChatDB(t, root)
			b1.pass(t)
			b1.shutdown(t)
			b := bootSeam(t, root, eng, logs)
			b.kept(t, "c-1", sess("c-1"))
			b.pass(t)
			b.purged(t, "c-1", sess("c-1"))
		}},
		// A person's close of a chat whose record cannot be read still stops the run its lease names it as launching.
		"close_unreadable_record_stops_leased_runs": {func(t *testing.T, root string, eng *seamEngine, logs *seamLogs) {
			b := bootSeam(t, root, eng, logs)
			b.create(t, "c-1", sess("c-1"))
			eng.list(t, seamRow("wf_1", "running", sess("c-1")))
			eng.inspected(t, "wf_1", "cancelled", sess("c-1"))
			// The lease marotte's own launch from c-1 grants.
			if err := b.leases.Put(t.Context(), &runlease.Lease{
				WorkflowID: "wf_1", ChatID: "c-1", ParentSessionID: sess("c-1"),
				StartedAt: time.Now(),
			}); err != nil {
				t.Fatalf("Setup: lease: %v", err)
			}
			testsupport.SpoilChatHead(t, root, "c-1")

			b.personClose(t, "c-1")

			if !eng.called(t, kasCancel, "wf_1") {
				t.Error("a person's close of an unreadable chat did not cancel the run its lease names")
			}
			if !logs.has("close: the chat could not be read; stopping only the runs its leases name") {
				t.Error("the unreadable record was not reported on the close path")
			}
		}},
	}
	for name, cell := range cells {
		t.Run(name, func(t *testing.T) {
			root := seamRoot(t)
			eng := newSeamEngine(t)
			logs := captureSeamLogs(t)
			cell.run(t, root, eng, logs)
		})
	}
}

// takeIdle takes chatID for a revert, as a test's stand-in for a turn holding the chat's slot.
func takeIdle(t *testing.T, h *agent.Runtime, chatID marotte.ChatID) (command.Reservation, bool) {
	t.Helper()
	out, res, _ := h.TakeIdle(t.Context(), chatID, command.IdleRevert, h.LifeStamp())
	return res, out == command.IdleAcquired
}
