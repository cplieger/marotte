package kirosession

import (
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

func TestSweep_StrandedCLIFiles(t *testing.T) {
	const old = 30 * time.Minute
	_, sessions := store(t)
	gone := []string{cliFile(t, sessions, "sess_stranded.history", old), cliFile(t, sessions, "abc.json", old)}
	kept := []string{
		cliFile(t, sessions, "sess_live.history", old), cliFile(t, sessions, "sess_young.history", 0),
		cliFile(t, sessions, ".json", old), cliFile(t, sessions, `a\b.json`, old),
	}
	for _, id := range []string{"sess_orphan1", "sess_orphan2"} {
		makeSession(t, sessions, "h", id, old)
		gone = append(gone, filepath.Join(sessions, kirocli.CLIDirName, id+".history"))
	}
	logs := captureLogs(t)

	testReaper(t, sessions, testWorkspace).sweep(map[string]struct{}{"sess_live": {}}, time.Time{})

	for _, path := range gone {
		if exists(t, path) {
			t.Errorf("%s is still there, want it gone: no session of it is left", filepath.Base(path))
		}
	}
	for _, path := range kept {
		if !exists(t, path) {
			t.Errorf("%s went, want it kept", filepath.Base(path))
		}
	}
	for _, name := range []string{".json", `a\b.json`} {
		if out := logs.String(); !strings.Contains(out, "left a cli file whose name gives no entry id") || !strings.Contains(out, name) {
			t.Errorf("the log does not name the file it left, %q", name)
		}
	}
	if n := strings.Count(logs.String(), "file=.json"); n != 1 {
		t.Errorf("sessions/cli was listed %d times in one sweep, want once", n)
	}
}

func TestReap_ItsSidecar(t *testing.T) {
	t.Run("goes with the folder", func(t *testing.T) {
		_, sessions := store(t)
		makeSession(t, sessions, "h", "sess_gone", 0)
		testReaper(t, sessions, testWorkspace).Reap("sess_gone")
		if exists(t, filepath.Join(sessions, "h", "sess_gone")) || exists(t, filepath.Join(sessions, kirocli.CLIDirName, "sess_gone.history")) {
			t.Error("the session or its sidecar is still there")
		}
	})
	t.Run("goes when the folder is gone already", func(t *testing.T) {
		_, sessions := store(t)
		stranded := cliFile(t, sessions, "sess_gone.history", 0)
		testReaper(t, sessions, testWorkspace).Reap("sess_gone")
		if exists(t, stranded) {
			t.Error("the stranded sidecar is still there")
		}
	})
	t.Run("stays for a folder of another workspace", func(t *testing.T) {
		_, sessions := store(t)
		makeSessionIn(t, sessions, "otherhash", "sess_dup", time.Hour, `{"workspacePaths":["/other/ws"]}`)
		testReaper(t, sessions, testWorkspace).Reap("sess_dup")
		if !exists(t, filepath.Join(sessions, kirocli.CLIDirName, "sess_dup.history")) {
			t.Error("the sidecar went though the session's folder is there")
		}
	})
}
