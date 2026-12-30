package kirosession

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/kirocli"
	"golang.org/x/sys/unix"
)

// fixtureRun is one run on a temp store: its state, sessions.json and step folders.
type fixtureRun struct {
	ended      time.Time
	id, bucket string
	status     string
	parent     string
	// workspace is the state's workspacePath: nil takes writeRun's ws, omitted drops the member, any other value is
	// written as is.
	workspace any
	steps     []string
}

// omitted is fixtureRun.workspace's value for a state with no workspacePath.
type omitted struct{}

// store is a temp Kiro home with an empty sessions folder.
func store(t *testing.T) (home, sessions string) {
	t.Helper()
	home = t.TempDir()
	sessions = filepath.Join(home, "sessions")
	if err := os.MkdirAll(sessions, 0o755); err != nil {
		t.Fatal(err)
	}
	return home, sessions
}

func testReaper(t *testing.T, sessions, ws string) *Reaper {
	t.Helper()
	return New(sessions, ws, true)
}

func stepRecordIn(ws, workflowID string) string {
	return `{"workspacePaths":["` + ws + `","/data"],"_meta":{"kiro":{"workflow":{"workflowId":"` + workflowID + `"}}}}`
}

func stateBody(f fixtureRun) string {
	children := make([]map[string]any, 0, len(f.steps))
	for i, id := range f.steps {
		children = append(children, map[string]any{"nodeId": "s" + strconv.Itoa(i), "type": "step", "sessionId": id})
	}
	root := map[string]any{"nodeId": f.id, "type": "sequence", "status": f.status, "children": children}
	if f.status == "completed" {
		root["endedAt"] = f.ended.UTC().Format(time.RFC3339Nano)
	}
	m := map[string]any{"workflowId": f.id, "status": f.status, "parentSessionId": f.parent, "root": root}
	if _, omit := f.workspace.(omitted); f.workspace != nil && !omit {
		m["workspacePath"] = f.workspace
	}
	data, _ := json.MarshalIndent(m, "", "  ")
	return string(data)
}

// writeRun lays f out under sessions (or under ws's .kiro when f.bucket is empty) with its step folders in the bucket
// "steps", and answers the run's directory.
func writeRun(t *testing.T, sessions, ws string, f fixtureRun) string {
	t.Helper()
	base := filepath.Join(sessions, f.bucket)
	if f.bucket == "" {
		base = filepath.Join(ws, ".kiro")
	}
	if f.workspace == nil {
		f.workspace = ws
	}
	statePath := writeRunState(t, base, f.id, stateBody(f))
	dir := filepath.Dir(statePath)
	list := map[string]any{"workflowId": f.id, "sessions": []map[string]any{}}
	for _, id := range f.steps {
		list["sessions"] = append(list["sessions"].([]map[string]any), map[string]any{"sessionId": id})
		makeSessionIn(t, sessions, "steps", id, time.Hour, stepRecordIn(ws, f.id))
	}
	data, _ := json.Marshal(list)
	writeFile(t, filepath.Join(dir, sessionsListName), string(data))
	setMtime(t, statePath, f.ended)
	return dir
}

func setMtime(t *testing.T, path string, when time.Time) {
	t.Helper()
	if err := os.Chtimes(path, when, when); err != nil {
		t.Fatal(err)
	}
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func liveStamp() string {
	return `{"v":1,"pid":` + strconv.Itoa(os.Getpid()) + `,"parentPid":1,"hostId":"` + hostID() + `"}`
}

// nothingWaits reports whether the store's deleting folder holds nothing.
func nothingWaits(t *testing.T, home string) bool {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(home, deletingDirName))
	return errors.Is(err, os.ErrNotExist) || err == nil && len(entries) == 0
}

var (
	longAgo = time.Now().Add(-8 * 24 * time.Hour)
	cutoff  = time.Now().Add(-7 * 24 * time.Hour)
	noChats = map[string]struct{}{}
)

// heldIDs is what RemoveSteps asks, for chats that hold ids.
func heldIDs(ids ...string) func() map[string]struct{} {
	out := map[string]struct{}{}
	for _, id := range ids {
		out[id] = struct{}{}
	}
	return func() map[string]struct{} { return out }
}

// removeNow is Remove and, once what it moved has rested, Finish with held.
func removeNow(t *testing.T, r *Reaper, o RemoveOptions, held map[string]struct{}) (Removed, error) {
	t.Helper()
	got, err := r.Remove("wf_a", o)
	rested(t, r)
	if done, fErr := r.Finish(held); fErr != nil || err == nil && done.Entries != 1 {
		t.Errorf("Finish() = %+v, %v; want the removed run finished", done, fErr)
	}
	return got, err
}

// rested lets MovedRest pass for everything that was moved.
func rested(t *testing.T, r *Reaper) {
	t.Helper()
	for _, store := range []string{r.sessionsDir, r.ownRuns()} {
		entries, _ := filepath.Glob(filepath.Join(deletingBeside(store), "*"))
		for _, e := range entries {
			setMtime(t, e, time.Now().Add(-MovedRest))
		}
	}
}

func oldRun(steps ...string) fixtureRun {
	return fixtureRun{id: "wf_a", bucket: "b1", status: "completed", parent: "sess_chat", ended: longAgo, steps: steps}
}

func TestRemove_TakesTheRunItsStepsAndTheirSidecars(t *testing.T) {
	home, sessions := store(t)
	makeSession(t, sessions, "b0", "sess_chat", time.Hour)
	dir := writeRun(t, sessions, testWorkspace, oldRun("sess_s1", "sess_s2"))
	// Every listing of sessions/cli logs this name once.
	cliFile(t, sessions, ".stray", 0)
	logs := captureLogs(t)

	got, err := removeNow(t, testReaper(t, sessions, testWorkspace), RemoveOptions{Before: cutoff}, noChats)

	if err != nil || got.Steps != 2 || got.State.WorkflowID != "wf_a" || got.State.ParentSessionID != "sess_chat" {
		t.Errorf("Remove() = %+v, %v; want wf_a with its two steps", got, err)
	}
	for _, path := range []string{
		dir, filepath.Join(sessions, "steps", "sess_s1"), filepath.Join(sessions, "steps", "sess_s2"),
		filepath.Join(sessions, "cli", "sess_s1.history"), filepath.Join(sessions, "cli", "sess_s2.history"),
	} {
		if exists(t, path) {
			t.Errorf("%s is still there", path)
		}
	}
	if !exists(t, filepath.Join(sessions, "b0", "sess_chat")) {
		t.Error("the session the run was launched from went with it")
	}
	if !nothingWaits(t, home) {
		t.Error("something waits to be deleted after a complete removal")
	}
	if n := strings.Count(logs.String(), "file=.stray"); n != 1 {
		t.Errorf("sessions/cli was listed %d times for one run of two steps, want once", n)
	}
}

func TestRemove_AZeroLimitTakesARunThatEndedAMomentAgo(t *testing.T) {
	_, sessions := store(t)
	f := oldRun()
	f.ended = time.Now().Add(-10 * time.Second)
	dir := writeRun(t, sessions, testWorkspace, f)

	if _, err := testReaper(t, sessions, testWorkspace).Remove("wf_a", RemoveOptions{}); err != nil || exists(t, dir) {
		t.Errorf("Remove() = %v, run still there %v; want it gone", err, exists(t, dir))
	}
}

func TestRemove_KeepsTheRunWhole(t *testing.T) {
	status := func(s string) func(*fixtureRun) { return func(f *fixtureRun) { f.status = s } }
	beside := func(name, body string) func(*testing.T, string, string) {
		return func(t *testing.T, _, dir string) { writeFile(t, filepath.Join(dir, name), body) }
	}
	for name, tc := range map[string]struct {
		want  error
		alter func(*fixtureRun)
		after func(t *testing.T, sessions, dir string)
		keep  string
	}{
		"running":                    {want: ErrRunBusy, alter: status("running")},
		"paused":                     {want: ErrRunBusy, alter: status("paused")},
		"cancelled, still resumable": {want: ErrRunBusy, alter: status("cancelled")},
		"ended after the limit":      {want: ErrRunBusy, alter: func(f *fixtureRun) { f.ended = time.Now().Add(-6 * 24 * time.Hour) }},
		"written a moment ago": {want: ErrRunBusy, after: func(t *testing.T, _, dir string) {
			setMtime(t, filepath.Join(dir, kirocli.RunStateName), time.Now())
		}},
		"an engine's beat":  {want: ErrRunBusy, after: beside(runBeatName, liveStamp())},
		"an engine's claim": {want: ErrRunBusy, after: beside(runClaimName, "{}")},
		"a step open in an engine": {want: ErrRunBusy, after: func(t *testing.T, sessions, _ string) {
			writeFile(t, filepath.Join(filepath.Dir(sessions), leasesDirName, "sess_s1"+leaseFileSuffix), liveStamp())
		}},
		"the caller keeps it":           {want: ErrRunKept, keep: "a tab shows it"},
		"another workspace's":           {want: ErrRunKept, alter: func(f *fixtureRun) { f.workspace = "/w2" }},
		"a state naming no workspace":   {want: ErrRunKept, alter: func(f *fixtureRun) { f.workspace = omitted{} }},
		"a workspace that is no string": {want: ErrRunKept, alter: func(f *fixtureRun) { f.workspace = 7 }},
		"a state that does not decode":  {want: ErrRunKept, after: beside(kirocli.RunStateName, "{")},
		"a second copy that still runs": {want: ErrRunBusy, after: func(t *testing.T, sessions, _ string) {
			f := oldRun()
			f.bucket, f.status = "b2", "running"
			writeRun(t, sessions, testWorkspace, f)
		}},
		"a second copy that ended after the limit": {want: ErrRunBusy, after: func(t *testing.T, sessions, _ string) {
			f := oldRun()
			f.bucket, f.ended = "b2", time.Now().Add(-6*24*time.Hour)
			writeRun(t, sessions, testWorkspace, f)
		}},
		"a second copy of another workspace": {want: ErrRunKept, after: func(t *testing.T, sessions, _ string) {
			f := oldRun()
			f.bucket, f.workspace = "b2", "/w2"
			writeRun(t, sessions, testWorkspace, f)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			home, sessions := store(t)
			f := oldRun("sess_s1")
			if tc.alter != nil {
				tc.alter(&f)
			}
			dir := writeRun(t, sessions, testWorkspace, f)
			if tc.after != nil {
				tc.after(t, sessions, dir)
			}

			_, err := testReaper(t, sessions, testWorkspace).Remove("wf_a", RemoveOptions{
				Before: cutoff, Keep: func(RunState) string { return tc.keep },
			})

			if !errors.Is(err, tc.want) {
				t.Errorf("Remove() = %v, want %v", err, tc.want)
			}
			if !exists(t, filepath.Join(dir, kirocli.RunStateName)) || !exists(t, filepath.Join(sessions, "steps", "sess_s1")) {
				t.Error("a part of the kept run is gone")
			}
			if !nothingWaits(t, home) {
				t.Error("a part of the kept run waits to be deleted")
			}
		})
	}
}

func TestRemove_AbsentAndMalformed(t *testing.T) {
	_, sessions := store(t)
	for _, id := range []string{"wf_none", "", "..", "a/b"} {
		if _, err := testReaper(t, sessions, testWorkspace).Remove(id, RemoveOptions{}); !errors.Is(err, ErrRunAbsent) {
			t.Errorf("Remove(%q) = %v, want ErrRunAbsent", id, err)
		}
	}
}

// Whatever stands at a run's name is no proof that the run is gone.
func TestRemove_AStateThatCannotBeReadIsNotAbsent(t *testing.T) {
	for name, path := range map[string]string{
		"a file at the run's name":     "wf_a",
		"a state that does not decode": "wf_a/" + kirocli.RunStateName,
	} {
		t.Run(name, func(t *testing.T) {
			_, sessions := store(t)
			writeFile(t, filepath.Join(sessions, "b1", kirocli.WorkflowsDirName, path), "{")
			r := testReaper(t, sessions, testWorkspace)

			if _, err := r.Remove("wf_a", RemoveOptions{}); !errors.Is(err, ErrRunKept) {
				t.Errorf("Remove() = %v, want ErrRunKept", err)
			}
			if r.GoneFromDisk("wf_a") {
				t.Error("GoneFromDisk() = true for a name that is there")
			}
		})
	}
}

// An engine that takes the run after the look at it, by a retry from another program for example, finds it where it was.
func TestRemove_AnEngineThatTakesTheRunMeanwhileKeepsIt(t *testing.T) {
	for name, take := range map[string]func(t *testing.T, dir string){
		"a new state": func(t *testing.T, dir string) {
			f := oldRun("sess_s1")
			f.status, f.workspace = "running", testWorkspace
			writeFile(t, filepath.Join(dir, kirocli.RunStateName), stateBody(f))
		},
		"a claim": func(t *testing.T, dir string) { writeFile(t, filepath.Join(dir, runClaimName), "{}") },
	} {
		t.Run(name, func(t *testing.T) {
			home, sessions := store(t)
			dir := writeRun(t, sessions, testWorkspace, oldRun("sess_s1"))

			_, err := testReaper(t, sessions, testWorkspace).Remove("wf_a", RemoveOptions{
				// Keep is asked after the look and before the move.
				Before: cutoff, Keep: func(RunState) string { take(t, dir); return "" },
			})

			if !errors.Is(err, ErrRunBusy) {
				t.Errorf("Remove() = %v, want ErrRunBusy", err)
			}
			if !exists(t, filepath.Join(dir, kirocli.RunStateName)) || !exists(t, filepath.Join(sessions, "steps", "sess_s1")) {
				t.Error("the engine's run is not whole where it was")
			}
			if !nothingWaits(t, home) {
				t.Error("a part of the engine's run waits to be deleted")
			}
		})
	}
}

func TestRemove_LeavesTheStepsSomebodyElseHolds(t *testing.T) {
	_, sessions := store(t)
	writeRun(t, sessions, testWorkspace, oldRun("sess_plain", "sess_chat_took", "sess_launcher", "sess_other_run", "sess_other_ws"))
	child := fixtureRun{id: "wf_child", bucket: "b2", status: "paused", parent: "sess_launcher", ended: longAgo}
	writeRun(t, sessions, testWorkspace, child)
	makeSessionIn(t, sessions, "steps", "sess_other_run", time.Hour, stepRecordIn(testWorkspace, "wf_b"))
	makeSessionIn(t, sessions, "steps", "sess_other_ws", time.Hour, stepRecordIn("/w2", "wf_a"))

	if _, err := removeNow(t, testReaper(t, sessions, testWorkspace), RemoveOptions{}, map[string]struct{}{"sess_chat_took": {}}); err != nil {
		t.Errorf("Remove() = %v", err)
	}
	for id, want := range map[string]bool{
		"sess_plain": false, "sess_chat_took": true, "sess_launcher": true, "sess_other_run": true, "sess_other_ws": true,
	} {
		if got := exists(t, filepath.Join(sessions, "steps", id)); got != want {
			t.Errorf("%s is there = %v, want %v", id, got, want)
		}
	}
}

func TestRemove_AnotherRunKeepsItsLauncherThroughAJSONEscape(t *testing.T) {
	_, sessions := store(t)
	writeRun(t, sessions, testWorkspace, oldRun("sess_s1", "sess_s2"))
	writeRunState(t, filepath.Join(sessions, "b1"), "wf_child", `{"status":"paused","parentSessionId":"sess\u005fs2"}`)

	_, err := removeNow(t, testReaper(t, sessions, testWorkspace), RemoveOptions{}, noChats)

	if err != nil || exists(t, filepath.Join(sessions, "steps", "sess_s1")) || !exists(t, filepath.Join(sessions, "steps", "sess_s2")) {
		t.Errorf("Remove() = %v; want sess_s1 gone and sess_s2 kept, a paused run names it", err)
	}
}

func TestRemove_ALauncherNamedSinceTheLastRemovalStays(t *testing.T) {
	_, sessions := store(t)
	r := testReaper(t, sessions, testWorkspace)
	before := oldRun("sess_s0")
	before.id = "wf_before"
	writeRun(t, sessions, testWorkspace, before)
	writeRun(t, sessions, testWorkspace, oldRun("sess_s1", "sess_s2"))
	if _, err := r.RemoveSteps("wf_before", "steps", heldIDs(), RemoveOptions{}); err != nil || exists(t, filepath.Join(sessions, "steps", "sess_s0")) {
		t.Fatalf("Setup: RemoveSteps() = %v; want sess_s0 gone", err)
	}
	child := fixtureRun{id: "wf_child", bucket: "b1", status: "running", parent: "sess_s2", ended: longAgo}
	writeRun(t, sessions, testWorkspace, child)

	_, err := removeNow(t, r, RemoveOptions{}, noChats)

	if err != nil || exists(t, filepath.Join(sessions, "steps", "sess_s1")) || !exists(t, filepath.Join(sessions, "steps", "sess_s2")) {
		t.Errorf("Remove() = %v; want sess_s1 gone and sess_s2 kept, a run started since names it", err)
	}
}

// The run goes at once. Its steps rest, for an engine that was just loading it.
func TestFinish_StepsRest(t *testing.T) {
	home, sessions := store(t)
	dir := writeRun(t, sessions, testWorkspace, oldRun("sess_s1", "sess_s2"))
	r := testReaper(t, sessions, testWorkspace)
	step := func(id string) bool { return exists(t, filepath.Join(sessions, "steps", id)) }

	if got, err := r.Remove("wf_a", RemoveOptions{Before: cutoff}); err != nil || got.Steps != 2 {
		t.Fatalf("Remove() = %+v, %v; want the run with its two steps", got, err)
	}
	if exists(t, dir) || !r.GoneFromDisk("wf_a") || !step("sess_s1") {
		t.Error("want the run gone from where kiro-cli finds it, and its steps still there")
	}
	if done, err := r.Finish(noChats); done.Entries != 0 || len(done.Runs) != 0 || err != nil || !step("sess_s1") || time.Until(done.Next) <= 0 {
		t.Errorf("Finish() at once = %+v, %v; want the steps to rest, and when they are due", done, err)
	}
	if moved, err := r.MovedRuns(); err != nil || len(moved) != 1 {
		t.Errorf("MovedRuns() = %v, %v; want wf_a", moved, err)
	}
	rested(t, r)

	if done, err := r.Finish(map[string]struct{}{"sess_s2": {}}); done.Entries != 1 || !slices.Equal(done.Runs, []string{"wf_a"}) || err != nil {
		t.Errorf("Finish() = %+v, %v; want wf_a finished", done, err)
	}
	if step("sess_s1") || !step("sess_s2") {
		t.Error("want sess_s1 gone and sess_s2, which a chat holds, kept")
	}
	if !nothingWaits(t, home) {
		t.Error("the finished entry is still there")
	}
}

// Finish goes on from whatever point a kill left: after the move, between two steps, inside a folder's own deletion.
func TestFinish_GoesOnAfterAKill(t *testing.T) {
	home, sessions := store(t)
	r := testReaper(t, sessions, testWorkspace)
	dir := writeRun(t, sessions, testWorkspace, oldRun("sess_s1", "sess_s2"))
	if err := os.RemoveAll(filepath.Join(sessions, "steps", "sess_s1")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.move(dir); err != nil {
		t.Fatal(err)
	}
	makeSession(t, sessions, "b1", "sess_moved", time.Hour)
	if _, err := r.move(filepath.Join(sessions, "b1", "sess_moved")); err != nil {
		t.Fatal(err)
	}
	for _, rest := range []string{"half/wf_b/steps/log", "empty"} {
		if err := os.MkdirAll(filepath.Join(home, deletingDirName, rest), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	rested(t, r)

	done, err := New(sessions, testWorkspace, true).Finish(noChats)

	if done.Entries != 4 || err != nil {
		t.Errorf("Finish() = %+v, %v; want all four entries", done, err)
	}
	if exists(t, filepath.Join(sessions, "steps", "sess_s2")) || !nothingWaits(t, home) {
		t.Error("something of the interrupted removals is left")
	}
}

// kiro-cli read the run before it was moved and writes its state back afterwards, or a second copy of it could not be
// moved: its steps wait until that is gone too, so nobody sees the run without them.
func TestFinish_ARunThatStandsInTheStoreAgainKeepsItsSteps(t *testing.T) {
	home, sessions := store(t)
	r := testReaper(t, sessions, testWorkspace)
	dir := writeRun(t, sessions, testWorkspace, oldRun("sess_s1"))
	if _, err := r.move(dir); err != nil {
		t.Fatal(err)
	}
	f := oldRun("sess_s1")
	f.workspace = testWorkspace
	setMtime(t, writeRunState(t, filepath.Join(sessions, "b1"), "wf_a", stateBody(f)), longAgo)
	rested(t, r)

	if done, err := r.Finish(noChats); done.Entries != 0 || err != nil || !exists(t, filepath.Join(sessions, "steps", "sess_s1")) {
		t.Fatalf("Finish() = %+v, %v; want the run's steps kept while it is listed", done, err)
	}
	if got, err := r.Remove("wf_a", RemoveOptions{Before: cutoff}); err != nil || got.Steps != 1 {
		t.Errorf("Remove() of the run written back = %+v, %v; want it with its step", got, err)
	}
	rested(t, r)
	if done, err := r.Finish(noChats); done.Entries != 2 || err != nil || !nothingWaits(t, home) || exists(t, filepath.Join(sessions, "steps", "sess_s1")) {
		t.Errorf("Finish() = %+v, %v; want both copies and the step gone", done, err)
	}
}

// A repository can carry a link where marotte keeps what goes. What it points at is not marotte's to delete, and nothing
// is moved there.
func TestFinish_ALinkedDeletingFolderIsLeftAlone(t *testing.T) {
	_, sessions := store(t)
	ws, elsewhere := t.TempDir(), t.TempDir()
	for _, path := range []string{"chats/c1/chat.json", "x/wf_b/" + kirocli.RunStateName} {
		writeFile(t, filepath.Join(elsewhere, path), stateBody(oldRun()))
	}
	setMtime(t, filepath.Join(elsewhere, "x"), longAgo)
	makeSessionIn(t, sessions, "b0", "sess_chat", time.Hour, `{"workspacePaths":["`+ws+`"]}`)
	f := oldRun("sess_s1")
	f.bucket = ""
	dir := writeRun(t, sessions, ws, f)
	link := filepath.Join(ws, ".kiro", deletingDirName)
	if err := os.Symlink(elsewhere, link); err != nil {
		t.Fatal(err)
	}
	r := testReaper(t, sessions, ws)

	done, err := r.Finish(noChats)
	if err == nil || done.Entries != 0 {
		t.Errorf("Finish() = %+v, %v; want the link refused", done, err)
	}
	if _, err := r.Remove("wf_a", RemoveOptions{Before: cutoff}); err == nil || !exists(t, dir) {
		t.Errorf("Remove() = %v, run there %v; want it refused and the run left", err, exists(t, dir))
	}
	if !exists(t, filepath.Join(elsewhere, "chats", "c1", "chat.json")) || !exists(t, filepath.Join(elsewhere, "x", "wf_b")) {
		t.Error("something the link points at was deleted")
	}
	if entries, _ := os.ReadDir(elsewhere); len(entries) != 2 {
		t.Errorf("%d entries where the link points, want the two that were there", len(entries))
	}

	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if done, err := r.Finish(noChats); err != nil || done.Entries != 0 || !exists(t, filepath.Join(dir, kirocli.RunStateName)) ||
		!exists(t, filepath.Join(sessions, "steps", "sess_s1")) {
		t.Errorf("Finish() after the refused removal = %+v, %v; want the run and its step whole", done, err)
	}
}

// The workspace and the Kiro home are two mounts in the image, so what goes from the workspace is moved inside it.
func TestRemove_ARunInTheWorkspaceFolder(t *testing.T) {
	home, sessions := store(t)
	ws := t.TempDir()
	makeSessionIn(t, sessions, "b0", "sess_chat", time.Hour, `{"workspacePaths":["`+ws+`"]}`)
	f := oldRun("sess_s1")
	f.bucket = ""
	dir := writeRun(t, sessions, ws, f)
	moved := ""
	r := testReaper(t, sessions, ws)

	got, err := r.Remove("wf_a", RemoveOptions{Before: cutoff})
	if matches, _ := filepath.Glob(filepath.Join(ws, ".kiro", deletingDirName, "*", "wf_a")); len(matches) == 1 {
		moved = matches[0]
	}
	if err != nil || exists(t, dir) || moved == "" || !nothingWaits(t, home) {
		t.Fatalf("Remove() = %+v, %v; run there %v, moved to %q; want it moved within the workspace", got, err, exists(t, dir), moved)
	}

	rested(t, r)
	if done, err := r.Finish(noChats); done.Entries != 1 || err != nil || exists(t, filepath.Join(sessions, "steps", "sess_s1")) {
		t.Errorf("Finish() = %+v, %v; want the run and its step gone", done, err)
	}
	if exists(t, filepath.Join(ws, ".kiro", deletingDirName)) {
		t.Error("an empty folder of marotte's stays in the user's workspace")
	}
}

// Another Kiro home can use the same workspace; its runs there are not this marotte's to delete.
func TestRemove_KeepsAWorkspaceRunOfAnotherHome(t *testing.T) {
	_, sessions := store(t)
	ws := t.TempDir()
	f := oldRun()
	f.bucket = ""
	dir := writeRun(t, sessions, ws, f)

	if _, err := testReaper(t, sessions, ws).Remove("wf_a", RemoveOptions{Before: cutoff}); !errors.Is(err, ErrRunKept) || !exists(t, dir) {
		t.Errorf("Remove() = %v, run there %v; want it kept", err, exists(t, dir))
	}
}

func TestRemove_InAHomeThatIsNotOursTouchesNothing(t *testing.T) {
	home, sessions := store(t)
	dir := writeRun(t, sessions, testWorkspace, oldRun("sess_s1"))
	if err := os.MkdirAll(filepath.Join(home, deletingDirName, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	r := New(sessions, testWorkspace, false)

	if _, err := r.Remove("wf_a", RemoveOptions{}); !errors.Is(err, ErrNotOurs) {
		t.Errorf("Remove() = %v, want ErrNotOurs", err)
	}
	if _, err := r.RemoveSteps("wf_a", "steps", heldIDs(), RemoveOptions{}); !errors.Is(err, ErrNotOurs) {
		t.Errorf("RemoveSteps() = %v, want ErrNotOurs", err)
	}
	if done, err := r.Finish(noChats); done.Entries != 0 || err != nil {
		t.Errorf("Finish() = %+v, %v; want nothing done", done, err)
	}
	if !exists(t, dir) || !exists(t, filepath.Join(home, deletingDirName, "x")) {
		t.Error("something went")
	}
}

func TestRemove_SessionsJSONAbsentOrUnreadable(t *testing.T) {
	for _, tc := range []struct {
		name, list string
		wantWarn   bool
	}{
		{name: "absent"},
		{name: "undecodable", list: "{", wantWarn: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, sessions := store(t)
			dir := writeRun(t, sessions, testWorkspace, oldRun("sess_s1"))
			listPath := filepath.Join(dir, sessionsListName)
			if err := os.Remove(listPath); err != nil {
				t.Fatal(err)
			}
			if tc.list != "" {
				writeFile(t, listPath, tc.list)
			}
			logs := captureLogs(t)

			got, err := removeNow(t, testReaper(t, sessions, testWorkspace), RemoveOptions{Before: cutoff}, noChats)

			if err != nil || got.Steps != 1 {
				t.Errorf("Remove() = %+v, %v; want the step the state names removed", got, err)
			}
			if warned := strings.Contains(logs.String(), "sessions.json cannot be read"); warned != tc.wantWarn {
				t.Errorf("a warning = %v, want %v", warned, tc.wantWarn)
			}
		})
	}
}

func TestRemoveSteps_TakesOneBucketAndLeavesTheRun(t *testing.T) {
	home, sessions := store(t)
	dir := writeRun(t, sessions, testWorkspace, oldRun("sess_s1", "sess_s2"))
	makeSessionIn(t, sessions, "other", "sess_s1", time.Hour, stepRecordIn(testWorkspace, "wf_a"))
	r := testReaper(t, sessions, testWorkspace)

	got, err := r.RemoveSteps("wf_a", "steps", heldIDs(), RemoveOptions{Before: cutoff})

	if err != nil || got.Steps != 2 {
		t.Errorf("RemoveSteps() = %+v, %v; want two steps", got, err)
	}
	if !exists(t, filepath.Join(dir, kirocli.RunStateName)) || !exists(t, filepath.Join(sessions, "other", "sess_s1")) {
		t.Error("the run or a step in another bucket went")
	}
	if !exists(t, filepath.Join(sessions, "cli", "sess_s1.history")) || exists(t, filepath.Join(sessions, "cli", "sess_s2.history")) {
		t.Error("want the sidecar kept for sess_s1, which has a folder left, and gone for sess_s2")
	}
	if !nothingWaits(t, home) {
		t.Error("something waits to be deleted")
	}
	if _, err := r.RemoveSteps("wf_a", "other", heldIDs(), RemoveOptions{Before: longAgo.Add(-time.Hour)}); !errors.Is(err, ErrRunBusy) {
		t.Errorf("RemoveSteps() before the limit = %v, want ErrRunBusy", err)
	}
}

func TestReap_LeavesNothingBehind(t *testing.T) {
	home, sessions := store(t)
	makeSession(t, sessions, "h", "sess_gone", 0)
	first := firstChange(t, filepath.Join(sessions, "h", "sess_gone"))

	testReaper(t, sessions, testWorkspace).Reap("sess_gone")

	if mask := first(); mask&unix.IN_MOVE_SELF == 0 {
		t.Errorf("the folder's first change was %#x, want it moved away before a part of it is deleted", mask)
	}

	if exists(t, filepath.Join(sessions, "h", "sess_gone")) || !nothingWaits(t, home) {
		t.Error("a part of the deleted session is left")
	}
}

// firstChange watches dir and answers the inotify mask of what happened to it first, 0 for nothing.
func firstChange(t *testing.T, dir string) func() uint32 {
	t.Helper()
	fd, err := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
	if err != nil {
		t.Fatalf("inotify_init1: %v", err)
	}
	t.Cleanup(func() { _ = unix.Close(fd) })
	if _, err := unix.InotifyAddWatch(fd, dir, unix.IN_MOVE_SELF|unix.IN_DELETE|unix.IN_DELETE_SELF); err != nil {
		t.Fatalf("inotify_add_watch: %v", err)
	}
	return func() uint32 {
		buf := make([]byte, 4096)
		if n, err := unix.Read(fd, buf); err != nil || n < unix.SizeofInotifyEvent {
			t.Errorf("read inotify: %d bytes, %v", n, err)
			return 0
		}
		return binary.NativeEndian.Uint32(buf[4:])
	}
}

func TestRemoveDir_AFolderSomebodyElseTookIsNoError(t *testing.T) {
	home, sessions := store(t)
	r := testReaper(t, sessions, testWorkspace)

	if err := r.removeDir(filepath.Join(sessions, "h", "sess_taken")); err != nil || !nothingWaits(t, home) {
		t.Errorf("removeDir() of a folder that is gone = %v, want nil and nothing left", err)
	}

	makeSession(t, sessions, "h", "sess_stands", 0)
	if err := os.RemoveAll(filepath.Join(home, deletingDirName)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, "nowhere"), filepath.Join(home, deletingDirName)); err != nil {
		t.Fatal(err)
	}
	if err := r.removeDir(filepath.Join(sessions, "h", "sess_stands")); err == nil {
		t.Error("removeDir() of a folder that still stands = nil, want its error")
	}
}

func TestFinishedRuns_OldestEndFirstAndOnlyThisWorkspaces(t *testing.T) {
	_, sessions := store(t)
	for i, f := range []fixtureRun{
		{id: "wf_new", bucket: "b1", status: "completed"},
		{id: "wf_old", bucket: "b2", status: "failed"},
		{id: "wf_runs", bucket: "b1", status: "running"},
		{id: "wf_elsewhere", bucket: "b1", status: "completed", workspace: "/w2"},
		{id: "wf_old", bucket: "b1", status: "failed"},
	} {
		f.ended = longAgo.Add(-time.Duration(i) * time.Hour)
		writeRun(t, sessions, testWorkspace, f)
	}

	got, err := testReaper(t, sessions, testWorkspace).FinishedRuns()

	ids := make([]string, len(got))
	for i := range got {
		ids[i] = got[i].WorkflowID
	}
	if err != nil || !slices.Equal(ids, []string{"wf_old", "wf_new"}) {
		t.Errorf("FinishedRuns() = %v, %v; want wf_old, wf_new", ids, err)
	}
	if len(got) == 2 && !got[1].EndedAt.Equal(longAgo.UTC().Round(0)) {
		t.Errorf("wf_new ended at %v, want the state's own endedAt %v", got[1].EndedAt, longAgo)
	}
}

// A workflow that is over lets go of the session that started it; any other status, and a state that does not decode, hold
// it, whatever folder it stands in.
func TestUnfinishedParents(t *testing.T) {
	_, sessions := store(t)
	for i, status := range []string{"running", "paused", "cancelled", "completed", "failed", "aborted"} {
		writeRun(t, sessions, testWorkspace, fixtureRun{
			id: fmt.Sprintf("wf_%d", i), bucket: "b1", status: status, parent: "sess_" + status, workspace: "/elsewhere", ended: longAgo,
		})
	}
	writeRun(t, sessions, testWorkspace, fixtureRun{
		id: "wf_now", bucket: "b1", status: "completed", parent: "sess_ended_now", workspace: "/elsewhere", ended: time.Now(),
	})
	writeRunState(t, filepath.Join(sessions, "b2"), "wf_torn", `{"parentSessionId":"sess_torn","sta`)
	r := testReaper(t, sessions, testWorkspace)

	got, err := r.UnfinishedParents(time.Now().Add(-time.Hour))

	want := []string{"sess_ended_now", "sess_paused", "sess_running", "sess_torn"}
	if ids := slices.Sorted(maps.Keys(got)); err != nil || !slices.Equal(ids, want) {
		t.Errorf("UnfinishedParents() = %v, %v; want %v", ids, err, want)
	}

	writeFile(t, filepath.Join(sessions, "b3"), "")
	if err := os.MkdirAll(filepath.Join(runStateIn(filepath.Join(sessions, "b4"), "wf_dir"), kirocli.RunStateName), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := r.UnfinishedParents(time.Now().Add(-time.Hour)); err == nil {
		t.Errorf("UnfinishedParents() with a state that cannot be read = %v, want an error", got)
	}
}

func TestDecodeRunState(t *testing.T) {
	written := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name, body string
		ended      time.Time
		ok         bool
	}{
		{name: "an endedAt", body: `{"status":"completed","root":{"endedAt":"2026-11-01T10:00:00.000Z"}}`, ok: true, ended: time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)},
		{name: "an endedAt that is no time", body: `{"status":"completed","root":{"endedAt":"soon"}}`, ok: true, ended: written},
		{name: "no root", body: `{"status":"failed"}`, ok: true, ended: written},
		{name: "a root that is not an object", body: `{"status":"failed","root":7}`, ended: written},
		{name: "an endedAt that is not a string", body: `{"status":"failed","root":{"endedAt":7}}`, ended: written},
		{name: "a status that is not a string", body: `{"status":1}`, ended: written},
		{name: "not an object", body: `[]`, ended: written},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, ok := decodeRunState([]byte(tc.body), written)
			if ok != tc.ok || !s.EndedAt.Equal(tc.ended) {
				t.Errorf("decodeRunState() = %v, %v; want ended %v, ok %v", s.EndedAt, ok, tc.ended, tc.ok)
			}
		})
	}
}

func TestFinishedStatus(t *testing.T) {
	for status, want := range map[string]bool{
		"completed": true, "failed": true, "aborted": true,
		"running": false, "paused": false, "cancelled": false, "": false, "pending": false,
	} {
		if got := FinishedStatus(status); got != want {
			t.Errorf("FinishedStatus(%q) = %v, want %v", status, got, want)
		}
	}
}

func TestParentsBeside_ReadsTheDecodedValue(t *testing.T) {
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
			r := testReaper(t, sessions, testWorkspace)

			got, err := r.parentsBeside("wf_a")
			if err != nil || len(got) != len(tc.want) {
				t.Fatalf("parentsBeside() = %v, %v; want %v", got, err, tc.want)
			}
			for _, id := range tc.want {
				if _, ok := got[id]; !ok {
					t.Errorf("parentsBeside() = %v; want %s", got, id)
				}
			}
			if own, err := r.parentsBeside("wf_child"); err != nil || len(own) != 0 {
				t.Errorf("parentsBeside(the run itself) = %v, %v; want none", own, err)
			}
		})
	}
}

// A rewrite inside the tick of the last read keeps the size and the mtime, so a state written that recently is read
// again; one long settled is served from the cache.
func TestEachState_AStateWrittenAMomentAgoIsReadAgain(t *testing.T) {
	for name, tc := range map[string]struct {
		written  time.Time
		wantRead bool
	}{
		"just now":    {written: time.Now(), wantRead: true},
		"an hour ago": {written: time.Now().Add(-time.Hour)},
	} {
		t.Run(name, func(t *testing.T) {
			_, sessions := store(t)
			path := writeRunState(t, filepath.Join(sessions, "b1"), "wf_child", `{"parentSessionId":"sess_aa"}`)
			setMtime(t, path, tc.written)
			r := testReaper(t, sessions, testWorkspace)
			if got, err := r.parentsBeside(""); err != nil || len(got) != 1 {
				t.Fatalf("Setup: parentsBeside() = %v, %v; want sess_aa", got, err)
			}
			writeFile(t, path, `{"parentSessionId":"sess_bb"}`)
			setMtime(t, path, tc.written)

			got, err := r.parentsBeside("")

			if _, read := got["sess_bb"]; err != nil || read != tc.wantRead {
				t.Errorf("parentsBeside() = %v, %v; read again %v, want %v", got, err, read, tc.wantRead)
			}
		})
	}
}
