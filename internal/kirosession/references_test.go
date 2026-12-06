//go:build linux

package kirosession

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// escapedParentState is a paused run whose parentSessionId spells sess_s2 with a JSON escape, which KAS's reader
// decodes to the plain id.
const escapedParentState = `{"workflowId":"wf_child","status":"paused","workspacePath":"` + testWorkspace +
	`","parentSessionId":"sess\u005fs2","root":{"nodeId":"wf_child","type":"sequence","status":"paused"}}`

func TestRemoveFinishedRun_KeepsALauncherNamedThroughAJSONEscape(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(r *Reaper) (RunRemoval, error)
	}{
		{name: "age removal", run: func(r *Reaper) (RunRemoval, error) {
			return r.RemoveFinishedRun("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true})
		}},
		{name: "cost trim", run: func(r *Reaper) (RunRemoval, error) {
			return r.TrimRunSteps("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true, Bucket: "steps"})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, sessions := store(t)
			writeRun(t, sessions, testWorkspace, fixtureRun{
				id: "wf_a", bucket: "b1", status: "completed", ended: longAgo, steps: []string{"sess_s1", "sess_s2"},
			})
			writeRunState(t, filepath.Join(sessions, "b1"), "wf_child", escapedParentState)

			got, err := tc.run(testReaper(t, sessions, testWorkspace))

			if err != nil || got.Steps != 1 {
				t.Errorf("= %+v, %v; want only sess_s1 removed", got, err)
			}
			if !exists(t, filepath.Join(sessions, "steps", "sess_s2")) {
				t.Error("sess_s2 was removed: a paused run names it as its parent through a JSON escape")
			}
		})
	}
}

func TestParentsNaming_ReadsEveryChangeOfAState(t *testing.T) {
	// Each rewrite keeps the file's size and puts its mtime back, so only the inode or the ctime tells it changed.
	for _, tc := range []struct {
		name    string
		rewrite func(t *testing.T, path string, body []byte)
	}{
		{name: "a replacement by rename", rewrite: func(t *testing.T, path string, body []byte) {
			tmp := path + ".tmp"
			if err := os.WriteFile(tmp, body, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(tmp, path); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "a write in place", rewrite: func(t *testing.T, path string, body []byte) {
			if err := os.WriteFile(path, body, 0o644); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, sessions := store(t)
			path := writeRunState(t, filepath.Join(sessions, "b1"), "wf_child", `{"parentSessionId":"sess_aa"}`)
			when := time.Now().Add(-time.Hour).Truncate(time.Second)
			setMtime(t, path, when)
			r := testReaper(t, sessions, testWorkspace)
			if got, err := r.parentsNaming(nil); err != nil || len(got) != 1 {
				t.Fatalf("Setup: parentsNaming() = %v, %v; want sess_aa", got, err)
			}

			tc.rewrite(t, path, []byte(`{"parentSessionId":"sess_bb"}`))
			setMtime(t, path, when)
			got, err := r.parentsNaming(nil)

			if _, named := got["sess_bb"]; err != nil || !named {
				t.Errorf("parentsNaming() = %v, %v; want sess_bb from the rewritten state", got, err)
			}
		})
	}
}

// A rewrite inside the timestamp tick of the last read keeps every field of the stamp, so a stamp whose ctime is
// that recent is read again; one well settled is served from the cache.
func TestParentsNaming_ARecentStampIsReadAgain(t *testing.T) {
	for _, tc := range []struct {
		name     string
		ctime    time.Duration
		wantRead bool
	}{
		{name: "a ctime in this tick", ctime: 0, wantRead: true},
		{name: "a ctime under the settle margin", ctime: -stampSettle / 2, wantRead: true},
		{name: "a settled ctime", ctime: -time.Hour, wantRead: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, sessions := store(t)
			path := writeRunState(t, filepath.Join(sessions, "b1"), "wf_child", `{"parentSessionId":"sess_aa"}`)
			held := stateStamp{dev: 1, ino: 2, size: 28, ctimeNs: time.Now().Add(tc.ctime).UnixNano()}
			prev := statState
			statState = func(string) (stateStamp, error) { return held, nil }
			t.Cleanup(func() { statState = prev })
			r := testReaper(t, sessions, testWorkspace)
			if got, err := r.parentsNaming(nil); err != nil || len(got) != 1 {
				t.Fatalf("Setup: parentsNaming() = %v, %v; want sess_aa", got, err)
			}

			if err := os.WriteFile(path, []byte(`{"parentSessionId":"sess_bb"}`), 0o644); err != nil {
				t.Fatal(err)
			}
			got, err := r.parentsNaming(nil)

			if _, read := got["sess_bb"]; err != nil || read != tc.wantRead {
				t.Errorf("parentsNaming() = %v, %v; read again %v, want %v", got, err, read, tc.wantRead)
			}
		})
	}
}

func TestParentsNaming_ReadsTheDecodedValue(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{name: "an escaped id", body: `{"parentSessionId":"sess\u005fx"}`, want: []string{"sess_x"}},
		{name: "a nested member", body: `{"root":{"children":[{"parentSessionId":"sess_n"}]}}`, want: []string{"sess_n"}},
		{name: "a non-string member", body: `{"parentSessionId":7}`},
		{name: "a differently-cased key", body: `{"ParentSessionId":"sess_c"}`},
		{name: "an undecodable state keeps its plain ids", body: `{"parentSessionId":"sess_t", "root":`, want: []string{"sess_t"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, sessions := store(t)
			writeRunState(t, filepath.Join(sessions, "b1"), "wf_child", tc.body)

			got, err := testReaper(t, sessions, testWorkspace).parentsNaming(nil)

			if err != nil || len(got) != len(tc.want) {
				t.Fatalf("parentsNaming() = %v, %v; want %v", got, err, tc.want)
			}
			for _, id := range tc.want {
				if _, ok := got[id]; !ok {
					t.Errorf("parentsNaming() = %v; want %s", got, id)
				}
			}
		})
	}
}
