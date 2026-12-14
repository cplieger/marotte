//go:build linux

package kirosession

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/kirocli"
)

// cliFile writes sessions/cli/name, aged by age.
func cliFile(t *testing.T, sessions, name string, age time.Duration) string {
	t.Helper()
	dir := filepath.Join(sessions, kirocli.CLIDirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	when := time.Now().Add(-age)
	if err := os.Chtimes(p, when, when); err != nil {
		t.Fatal(err)
	}
	return p
}

// cliObjects answers, per folder entry session id, the sidecar names its intents record and whether each was freed.
func cliObjects(t *testing.T, sessions string) map[string]map[string]bool {
	t.Helper()
	out := map[string]map[string]bool{}
	subject := map[string]string{}
	names := map[string]map[int]string{}
	for _, row := range journalOps(t, sessions) {
		switch {
		case row.Op == opBegin && row.Kind == kindFolder:
			subject[row.E] = row.SessionID
			names[row.E] = map[int]string{}
		case row.Op == opIntent && row.Obj == objSidecar && subject[row.E] != "":
			if row.ID != subject[row.E] {
				t.Errorf("sidecar intent %q names session %q in the entry of %q", row.Src.Name, row.ID, subject[row.E])
			}
			names[row.E][row.N] = row.Src.Name
			if out[row.ID] == nil {
				out[row.ID] = map[string]bool{}
			}
			out[row.ID][row.Src.Name] = false
		case row.Op == opFreed && names[row.E][row.N] != "":
			out[subject[row.E]][names[row.E][row.N]] = true
		}
	}
	return out
}

func TestReap_AStrandedSidecarIsJournaled(t *testing.T) {
	old := 30 * time.Minute

	t.Run("a stranded sidecar and a v2 file are journaled and freed under their ids", func(t *testing.T) {
		_, sessions := store(t)
		stranded := cliFile(t, sessions, "sess_stranded.history", old)
		v2 := cliFile(t, sessions, "abc.json", old)

		testReaper(t, sessions, testWorkspace).sweep(map[string]struct{}{"sess_live": {}})

		if exists(t, stranded) || exists(t, v2) {
			t.Fatalf("stranded sidecar present %v, v2 file present %v; want both moved and freed", exists(t, stranded), exists(t, v2))
		}
		got := cliObjects(t, sessions)
		if !got["sess_stranded"]["sess_stranded.history"] || !got["abc"]["abc.json"] {
			t.Errorf("journaled cli files = %v; want sess_stranded.history under sess_stranded and abc.json under abc, both freed", got)
		}
	})

	t.Run("a v2 file whose stem gives no entry id is left with no journal line", func(t *testing.T) {
		_, sessions := store(t)
		dot := cliFile(t, sessions, ".json", old)
		slash := cliFile(t, sessions, `a\b.json`, old)
		logs := captureLogs(t)

		testReaper(t, sessions, testWorkspace).sweep(map[string]struct{}{"sess_live": {}})

		if !exists(t, dot) || !exists(t, slash) {
			t.Error("a cli file whose stem gives no entry id was removed")
		}
		if got := cliObjects(t, sessions); len(got) != 0 {
			t.Errorf("journaled cli files = %v; want none", got)
		}
		out := logs.String()
		for _, name := range []string{".json", `a\b.json`} {
			if !strings.Contains(out, "kirosession sweep: left a cli file whose name gives no entry id") || !strings.Contains(out, name) {
				t.Errorf("log %q does not name the left file %q", out, name)
			}
		}
	})

	t.Run("a crash after the intent leaves the file recoverable", func(t *testing.T) {
		_, sessions := store(t)
		stranded := cliFile(t, sessions, "sess_stranded.history", old)
		r := testReaper(t, sessions, testWorkspace)
		crash := errors.New("crash")
		r.settleHook = func(point string, _ int) error {
			if point == pointSource {
				return crash
			}
			return nil
		}

		r.sweep(map[string]struct{}{"sess_live": {}})

		if !exists(t, stranded) {
			t.Fatal("the file moved though the remover stopped after its intent")
		}
		if got := cliObjects(t, sessions); len(got["sess_stranded"]) != 1 || got["sess_stranded"]["sess_stranded.history"] {
			t.Fatalf("journaled cli files = %v; want the recorded intent, not yet freed", got)
		}
		r.settleHook = nil
		if _, err := r.Settle(); err != nil {
			t.Fatalf("Settle: %v", err)
		}
		if exists(t, stranded) || !cliObjects(t, sessions)["sess_stranded"]["sess_stranded.history"] {
			t.Error("recovery did not free the recorded file")
		}
	})

	t.Run("a sidecar whose session folder exists is put back", func(t *testing.T) {
		_, sessions := store(t)
		makeSessionIn(t, sessions, "otherhash", "sess_dup", old, `{"workspacePaths":["/other/ws"]}`)
		sidecar := filepath.Join(sessions, kirocli.CLIDirName, "sess_dup.history")
		r := testReaper(t, sessions, testWorkspace)

		n, err := r.trashCLIFiles("sess_dup", []string{"sess_dup.history"})

		if err != nil || n != 0 || !exists(t, sidecar) {
			t.Errorf("trashCLIFiles() = %d, %v, sidecar present %v; want 0, nil and the sidecar kept for its folder", n, err, exists(t, sidecar))
		}
	})

	t.Run("a reap whose folder is already gone still takes its sidecar", func(t *testing.T) {
		_, sessions := store(t)
		stranded := cliFile(t, sessions, "sess_gone.history", 0)

		testReaper(t, sessions, testWorkspace).Reap("sess_gone")

		if exists(t, stranded) || !cliObjects(t, sessions)["sess_gone"]["sess_gone.history"] {
			t.Error("the reaped id's stranded sidecar was not journaled and freed")
		}
	})

	t.Run("a reaped folder's sidecars are objects of its entry", func(t *testing.T) {
		_, sessions := store(t)
		makeSession(t, sessions, "h", "sess_gone", 0)
		sidecar := filepath.Join(sessions, kirocli.CLIDirName, "sess_gone.history")

		testReaper(t, sessions, testWorkspace).Reap("sess_gone")

		if exists(t, sidecar) || exists(t, filepath.Join(sessions, "h", "sess_gone")) {
			t.Fatal("the reaped session or its sidecar is still in place")
		}
		var folderEntry string
		for _, row := range journalOps(t, sessions) {
			if row.Op == opIntent && row.Obj == objFolder {
				folderEntry = row.E
				if len(row.Sidecars) != 1 || row.Sidecars[0].Name != "sess_gone.history" {
					t.Errorf("folder intent sidecars = %+v, want sess_gone.history", row.Sidecars)
				}
			}
			if row.Op == opIntent && row.Obj == objSidecar && row.E != folderEntry {
				t.Errorf("sidecar %q journaled in entry %q, want the folder's entry %q", row.Src.Name, row.E, folderEntry)
			}
		}
		if !cliObjects(t, sessions)["sess_gone"]["sess_gone.history"] {
			t.Error("the folder's sidecar was not freed through its entry")
		}
	})
}
