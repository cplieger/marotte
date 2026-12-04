//go:build linux

package kirosession

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/slogx/capture"
)

// testWorkspace is the workspace root every fixture session claims unless a case
// says otherwise. Every reap and every sweep is confined to it, so a fixture
// without a matching session.json is retained rather than reaped — which is what
// the mismatch and doubt cases below drive.
const testWorkspace = "/ws"

// makeSession creates a fake KAS session on disk belonging to testWorkspace.
func makeSession(t *testing.T, root, hash, id string, age time.Duration) {
	t.Helper()
	makeSessionIn(t, root, hash, id, age, `{"workspacePaths":["`+testWorkspace+`"]}`)
}

// withID adds KAS's "id" member to a record that is a JSON object without one.
func withID(record, id string) string {
	var m map[string]json.RawMessage
	if json.Unmarshal([]byte(record), &m) != nil || m == nil {
		return record
	}
	if _, ok := m["id"]; !ok {
		m["id"], _ = json.Marshal(id)
	}
	b, _ := json.Marshal(m)
	return string(b)
}

// makeSessionIn creates a fake KAS session on disk: a sessions/<hash>/<id>/ dir
// (with an inner file plus the session.json the workspace guard reads) and a
// sessions/cli/<id>.history sidecar, then back-dates both to age. record is
// written verbatim so a case can supply a foreign root, an empty list or
// undecodable bytes; an empty record writes no session.json at all.
func makeSessionIn(t *testing.T, root, hash, id string, age time.Duration, record string) {
	t.Helper()
	dir := filepath.Join(root, hash, id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if record != "" {
		if err := os.WriteFile(filepath.Join(dir, sessionRecordName), []byte(withID(record, id)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cliDir := filepath.Join(root, "cli")
	if err := os.MkdirAll(cliDir, 0o755); err != nil {
		t.Fatal(err)
	}
	hist := filepath.Join(cliDir, id+".history")
	if err := os.WriteFile(hist, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	when := time.Now().Add(-age)
	for _, p := range []string{dir, hist} {
		if err := os.Chtimes(p, when, when); err != nil {
			t.Fatal(err)
		}
	}
}

func exists(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Stat(path)
	return err == nil
}

func TestReap(t *testing.T) {
	_, root := store(t)
	makeSession(t, root, "hash1", "sess_keep", 0)
	makeSession(t, root, "hash1", "sess_gone", 0)

	testReaper(t, root, testWorkspace).Reap("sess_gone")

	if exists(t, filepath.Join(root, "hash1", "sess_gone")) {
		t.Error("reaped session dir still present")
	}
	if exists(t, filepath.Join(root, "cli", "sess_gone.history")) {
		t.Error("reaped session history sidecar still present")
	}
	if !exists(t, filepath.Join(root, "hash1", "sess_keep")) {
		t.Error("unrelated session dir was removed")
	}
	if !exists(t, filepath.Join(root, "cli", "sess_keep.history")) {
		t.Error("unrelated session sidecar was removed")
	}
}

func TestReapRejectsMalformedID(t *testing.T) {
	_, root := store(t)
	makeSession(t, root, "hash1", "sess_keep", 0)
	r := testReaper(t, root, testWorkspace)
	for _, bad := range []string{"", "sess_", "no-prefix", "sess_../keep", "sess_*"} {
		r.Reap(bad)
	}
	if !exists(t, filepath.Join(root, "hash1", "sess_keep")) {
		t.Error("a malformed-id Reap removed a real session")
	}
}

func TestSweep(t *testing.T) {
	_, root := store(t)
	old := 30 * time.Minute
	makeSession(t, root, "h", "sess_ref", old)
	makeSession(t, root, "h", "sess_orphan", old)
	makeSession(t, root, "h", "sess_young", 0)

	cliDir := filepath.Join(root, "cli")
	v2 := filepath.Join(cliDir, "0c2257a1-7898-869e-0000-000000000000.json")
	if err := os.WriteFile(v2, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	when := time.Now().Add(-old)
	if err := os.Chtimes(v2, when, when); err != nil {
		t.Fatal(err)
	}

	reaped := testReaper(t, root, testWorkspace).sweep(map[string]struct{}{"sess_ref": {}})

	if reaped != 1 {
		t.Errorf("reaped count = %d, want 1 (only sess_orphan)", reaped)
	}
	if !exists(t, filepath.Join(root, "h", "sess_ref")) {
		t.Error("referenced session was reaped")
	}
	if !exists(t, filepath.Join(root, "h", "sess_young")) {
		t.Error("young orphan was reaped despite the guard window")
	}
	if exists(t, filepath.Join(root, "h", "sess_orphan")) {
		t.Error("old orphan session dir survived the sweep")
	}
	if exists(t, filepath.Join(cliDir, "sess_orphan.history")) {
		t.Error("old orphan session sidecar survived the sweep")
	}
	if exists(t, v2) {
		t.Error("dead v2-engine file survived the sweep")
	}
}

func TestSweepEmptyDirIsNoop(t *testing.T) {
	if n := New(filepath.Join(t.TempDir(), "nonexistent"), testWorkspace).sweep(nil); n != 0 {
		t.Errorf("sweep of missing dir reaped %d, want 0", n)
	}
}

func TestNilReaperSafe(t *testing.T) {
	var r *Reaper
	r.Reap("sess_x")
	if n := r.sweep(nil); n != 0 {
		t.Errorf("nil reaper sweep = %d, want 0", n)
	}
}

// TestSweepRefusesEmptyKeepListAgainstPopulatedTree: an empty keep-list against a populated tree is
// refused, not obeyed, since a misdirected config dir would otherwise delete every session.
func TestSweepRefusesEmptyKeepListAgainstPopulatedTree(t *testing.T) {
	_, root := store(t)
	old := 30 * time.Minute
	for _, id := range []string{"sess_a", "sess_b", "sess_c"} {
		makeSession(t, root, "otherapp", id, old)
	}
	makeSession(t, root, "second_hash", "sess_d", old)

	for _, keep := range []map[string]struct{}{nil, {}} {
		if n := testReaper(t, root, testWorkspace).sweep(keep); n != 0 {
			t.Errorf("sweep(%v) reaped %d, want 0 — an empty keep-list must be refused", keep, n)
		}
	}

	for _, p := range []string{
		filepath.Join(root, "otherapp", "sess_a"),
		filepath.Join(root, "otherapp", "sess_b"),
		filepath.Join(root, "otherapp", "sess_c"),
		filepath.Join(root, "second_hash", "sess_d"),
	} {
		if !exists(t, p) {
			t.Errorf("%s was deleted by a zero-reference sweep", p)
		}
	}
}

// The refusal is scoped to "there is something to lose". A fresh volume has an
// empty keep-list AND an empty tree, which is an ordinary no-op — refusing there
// would be indistinguishable from working, but returning early on a populated
// tree only is what keeps the guard honest rather than a blanket disable.
func TestSweepEmptyKeepListOnEmptyTreeIsOrdinaryNoop(t *testing.T) {
	_, root := store(t)
	if err := os.MkdirAll(filepath.Join(root, "cli"), 0o755); err != nil {
		t.Fatal(err)
	}
	if n := testReaper(t, root, testWorkspace).sweep(map[string]struct{}{}); n != 0 {
		t.Errorf("reaped %d on an empty tree, want 0", n)
	}
}

// countSessions is what the guard keys on, so it must see sessions across every
// workspace-hash directory, and it counts SESSIONS rather than files: one session
// leaves a dir plus one or more cli/ sidecars, and its number is what the guard's
// log states as how much is at stake.
func TestCountSessionsSpansWorkspaceHashes(t *testing.T) {
	_, root := store(t)
	makeSession(t, root, "h1", "sess_1", 0)
	makeSession(t, root, "h1", "sess_2", 0)
	makeSession(t, root, "h2", "sess_3", 0)
	if err := os.WriteFile(filepath.Join(root, "cli", "1111-2222.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "cli", "sess_1.state"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}

	if got := testReaper(t, root, testWorkspace).countSessions(); got != 3 {
		t.Errorf("countSessions() = %d, want 3", got)
	}
}

// TestSweep_ReapingASessionTakesItsSidecarsWhateverTheirAge asserts that a reaped session dir counts, and its
// sidecars go with it.
func TestSweep_ReapingASessionTakesItsSidecarsWhateverTheirAge(t *testing.T) {
	_, root := store(t)
	makeSession(t, root, "h", "sess_orphan", 30*time.Minute)

	sidecar := filepath.Join(root, "cli", "sess_orphan.history")
	now := time.Now()
	if err := os.Chtimes(sidecar, now, now); err != nil {
		t.Fatal(err)
	}

	reaped := testReaper(t, root, testWorkspace).sweep(map[string]struct{}{"sess_live": {}})

	if reaped != 1 {
		t.Errorf("sweep() = %d, want 1: the session dir it removed must be counted", reaped)
	}
	if exists(t, filepath.Join(root, "h", "sess_orphan")) {
		t.Error("old orphan session dir survived the sweep")
	}
	if exists(t, sidecar) {
		t.Error("a reaped session's sidecar survived because it was young; nothing will ever reference it again")
	}
}

// TestSweep_CountsAStrandedSidecarAsAReapedSession asserts that a v3 sidecar whose session dir is already gone
// counts too.
func TestSweep_CountsAStrandedSidecarAsAReapedSession(t *testing.T) {
	_, root := store(t)
	cliDir := filepath.Join(root, "cli")
	if err := os.MkdirAll(cliDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stranded := filepath.Join(cliDir, "sess_stranded.history")
	if err := os.WriteFile(stranded, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	when := time.Now().Add(-30 * time.Minute)
	if err := os.Chtimes(stranded, when, when); err != nil {
		t.Fatal(err)
	}

	reaped := testReaper(t, root, testWorkspace).sweep(map[string]struct{}{"sess_live": {}})

	if reaped != 1 {
		t.Errorf("sweep() = %d, want 1: a stranded v3 sidecar is a session being reclaimed", reaped)
	}
	if exists(t, stranded) {
		t.Error("stranded sidecar survived the sweep")
	}
}

// TestReaperLogsOnlyWhatHappened pins every line this package emits, and its
// silence. Each reports an outcome the filesystem no longer shows, so the log is
// the whole record — and a line that fires when nothing went wrong is how a
// reader learns to skip all of them.
func TestReaperLogsOnlyWhatHappened(t *testing.T) {
	t.Run("a successful reap says nothing", func(t *testing.T) {
		_, root := store(t)
		makeSession(t, root, "h", "sess_gone", 0)
		logs := captureLogs(t)

		testReaper(t, root, testWorkspace).Reap("sess_gone")

		out := logs.String()
		if exists(t, filepath.Join(root, "h", "sess_gone")) {
			t.Fatal("the session dir survived, so this case is not testing the success path")
		}
		if strings.Contains(out, "kirosession: remove session dir") {
			t.Errorf("logs = %q, must not report a removal failure for a dir that was removed", out)
		}
		if strings.Contains(out, "kirosession: remove cli sidecar") {
			t.Errorf("logs = %q, must not report a sidecar failure for a sidecar that was removed", out)
		}
	})

	t.Run("a refused sweep names what is at stake", func(t *testing.T) {
		_, root := store(t)
		makeSession(t, root, "otherapp", "sess_a", 30*time.Minute)
		makeSession(t, root, "otherapp", "sess_b", 30*time.Minute)
		logs := captureLogs(t)

		if n := testReaper(t, root, testWorkspace).sweep(map[string]struct{}{}); n != 0 {
			t.Fatalf("sweep(empty keep-list) = %d, want 0", n)
		}
		out := logs.String()
		if !strings.Contains(out, "REFUSING orphan sweep") {
			t.Errorf("logs = %q, want the refusal recorded: it is the only trace of a misconfigured volume", out)
		}
		if !strings.Contains(out, "sessions_on_disk=2") {
			t.Errorf("logs = %q, want sessions_on_disk=2: the count is what an operator acts on", out)
		}
	})

	t.Run("an empty tree with no references is silent", func(t *testing.T) {
		_, root := store(t)
		if err := os.MkdirAll(filepath.Join(root, "cli"), 0o755); err != nil {
			t.Fatal(err)
		}
		logs := captureLogs(t)

		if n := testReaper(t, root, testWorkspace).sweep(map[string]struct{}{}); n != 0 {
			t.Fatalf("sweep() = %d, want 0", n)
		}
		if out := logs.String(); strings.Contains(out, "REFUSING orphan sweep") {
			t.Errorf("logs = %q, must not refuse on a fresh volume: there is nothing to lose", out)
		}
	})

	t.Run("a sweep that reaps reports its count, and one that does not stays quiet", func(t *testing.T) {
		_, root := store(t)
		makeSession(t, root, "h", "sess_live", 30*time.Minute)
		logs := captureLogs(t)

		if n := testReaper(t, root, testWorkspace).sweep(map[string]struct{}{"sess_live": {}}); n != 0 {
			t.Fatalf("sweep() = %d, want 0: the only session is referenced", n)
		}
		if out := logs.String(); strings.Contains(out, "orphan sweep reaped sessions") {
			t.Errorf("logs = %q, must not claim a reap when nothing was reaped", out)
		}

		makeSession(t, root, "h", "sess_orphan", 30*time.Minute)
		logs2 := captureLogs(t)
		if n := testReaper(t, root, testWorkspace).sweep(map[string]struct{}{"sess_live": {}}); n != 1 {
			t.Fatalf("sweep() = %d, want 1", n)
		}
		out := logs2.String()
		if !strings.Contains(out, "orphan sweep reaped sessions") {
			t.Errorf("logs = %q, want the reap recorded", out)
		}
		if !strings.Contains(out, "count=1") {
			t.Errorf("logs = %q, want count=1", out)
		}
	})
}

// captureLogs swaps the slog default to a buffer-backed debug handler for the test and restores it
// on cleanup; tests using it must not run in parallel.
func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	buf := &bytes.Buffer{}
	capture.SwapDefault(t, slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	return buf
}

// TestReap_SkipsASessionInAnotherWorkspacesBucket covers the DELETE path, which
// is the one an unguarded hash makes reachable without any collision: Reap
// locates a session by globbing sessions/*/sess_<id> and never reads the hash, so
// a bucket belonging to another workspace root under the same Kiro home is
// matched exactly like this workspace's own.
func TestReap_SkipsASessionInAnotherWorkspacesBucket(t *testing.T) {
	_, root := store(t)
	makeSessionIn(t, root, "ourhash", "sess_dup", 0, `{"workspacePaths":["`+testWorkspace+`"]}`)
	makeSessionIn(t, root, "otherhash", "sess_dup", 0, `{"workspacePaths":["/other/ws"]}`)

	testReaper(t, root, testWorkspace).Reap("sess_dup")

	if exists(t, filepath.Join(root, "ourhash", "sess_dup")) {
		t.Error("this workspace's own session survived the reap it asked for")
	}
	if !exists(t, filepath.Join(root, "otherhash", "sess_dup")) {
		t.Error("a session whose record names another workspace was reaped: the glob crossed buckets")
	}
}

// TestSweep_SkipsSessionsThatDoNotNameThisWorkspace protects every session another client in this
// Kiro home created: unreferenced by construction.
func TestSweep_SkipsSessionsThatDoNotNameThisWorkspace(t *testing.T) {
	_, root := store(t)
	old := 30 * time.Minute
	makeSessionIn(t, root, "h", "sess_ours", old, `{"workspacePaths":["`+testWorkspace+`"]}`)
	makeSessionIn(t, root, "h", "sess_theirs", old, `{"workspacePaths":["/other/ws"]}`)
	makeSessionIn(t, root, "elsewhere", "sess_ours_elsewhere", old,
		`{"workspacePaths":["/other/ws","`+testWorkspace+`"]}`)

	reaped := testReaper(t, root, testWorkspace).sweep(map[string]struct{}{"sess_live": {}})

	if reaped != 2 {
		t.Errorf("sweep() = %d, want 2: both sessions naming this workspace, and only those", reaped)
	}
	if exists(t, filepath.Join(root, "h", "sess_ours")) {
		t.Error("an orphan naming this workspace survived")
	}
	if exists(t, filepath.Join(root, "elsewhere", "sess_ours_elsewhere")) {
		t.Error("an orphan naming this workspace among several survived because its bucket looked foreign")
	}
	if !exists(t, filepath.Join(root, "h", "sess_theirs")) {
		t.Error("an orphan naming another workspace was deleted: that is another workspace's history")
	}
	// The sidecar carries no workspacePaths, so a guard on dirs alone would spare the session and
	// delete its sidecar.
	if !exists(t, filepath.Join(root, "cli", "sess_theirs.history")) {
		t.Error("another workspace's cli sidecar was deleted while its session dir was spared")
	}
}

// TestSweep_DoubtRetains pins the three doubt cases, the ones a future KAS
// version can produce by accident. Nothing distinguishes "KAS stopped writing
// workspacePaths" from "not ours" at the unlink, and reaping costs unrecoverable
// history, so retaining is the answer for all four.
func TestSweep_DoubtRetains(t *testing.T) {
	old := 30 * time.Minute
	for _, tc := range []struct {
		desc   string
		record string
	}{
		{desc: "no session.json at all", record: ""},
		{desc: "undecodable session.json", record: `{`},
		{desc: "absent workspacePaths", record: `{"id":"sess_x"}`},
		{desc: "empty workspacePaths", record: `{"workspacePaths":[]}`},
		{desc: "an empty entry in workspacePaths", record: `{"workspacePaths":[""]}`},
	} {
		t.Run(tc.desc, func(t *testing.T) {
			_, root := store(t)
			makeSessionIn(t, root, "h", "sess_doubt", old, tc.record)

			if n := testReaper(t, root, testWorkspace).sweep(map[string]struct{}{"sess_live": {}}); n != 0 {
				t.Errorf("sweep() = %d, want 0: doubt retains", n)
			}
			if !exists(t, filepath.Join(root, "h", "sess_doubt")) {
				t.Errorf("a session whose ownership could not be established (%s) was deleted", tc.desc)
			}
		})
	}
}

// TestReap_NonCanonicalWorkspaceRootsStillMatch pins the one normalization the guard does (trailing
// slash, interior "."), and its limit.
func TestReap_NonCanonicalWorkspaceRootsStillMatch(t *testing.T) {
	_, root := store(t)
	makeSessionIn(t, root, "h", "sess_slash", 0, `{"workspacePaths":["/ws/"]}`)
	makeSessionIn(t, root, "h", "sess_dot", 0, `{"workspacePaths":["/ws/./"]}`)

	r := testReaper(t, root, "/ws/")
	r.Reap("sess_slash")
	r.Reap("sess_dot")

	for _, id := range []string{"sess_slash", "sess_dot"} {
		if exists(t, filepath.Join(root, "h", id)) {
			t.Errorf("%s survived: a trailing slash made the same root read as a different one", id)
		}
	}
}

// stepRecord is a workflow STEP session's own session.json, in the shape measured
// on the live volume: workspacePaths beside a `_meta.kiro.workflow` block whose
// workflowId names the run that created the step.
func stepRecord(workflowID string) string {
	return `{"workspacePaths":["` + testWorkspace + `"],` +
		`"_meta":{"kiro":{"workflow":{"workflowId":"` + workflowID + `",` +
		`"nodeId":"implement","nodePath":["` + workflowID + `","loop","iter-0","implement"],"type":"step"}}}}`
}

// makeRunDir creates the run-state directory KAS keeps a workflow run in, inside
// one workspace-hash bucket.
func makeRunDir(t *testing.T, root, hash, workflowID string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, hash, workflowsDirName, workflowID), 0o755); err != nil {
		t.Fatal(err)
	}
}

// TestSweep_SparesAStepSessionWhoseRunStillExists asserts that a step session is referenced by no chat, and
// reaping it mid-run loses the step's transcript.
func TestSweep_SparesAStepSessionWhoseRunStillExists(t *testing.T) {
	old := 30 * time.Minute
	for _, tc := range []struct {
		desc    string
		record  string
		makeRun bool
		want    bool
	}{
		{
			desc:    "a step session whose run directory exists is SPARED",
			record:  stepRecord("wf_live"),
			makeRun: true,
			want:    false,
		},
		{
			desc:   "the same step session with no run directory is reaped",
			record: stepRecord("wf_gone"),
			want:   true,
		},
		{
			desc:   "a session with no _meta block is reaped as before",
			record: `{"workspacePaths":["` + testWorkspace + `"]}`,
			want:   true,
		},
		{
			desc:    "an empty workflowId is not a step, so the run tree does not spare it",
			record:  `{"workspacePaths":["` + testWorkspace + `"],"_meta":{"kiro":{"workflow":{"workflowId":""}}}}`,
			makeRun: true,
			want:    true,
		},
	} {
		t.Run(tc.desc, func(t *testing.T) {
			_, root := store(t)
			makeSessionIn(t, root, "h", "sess_step", old, tc.record)
			if tc.makeRun {
				makeRunDir(t, root, "h", "wf_live")
			}

			n := testReaper(t, root, testWorkspace).sweep(map[string]struct{}{"sess_live": {}})

			gone := !exists(t, filepath.Join(root, "h", "sess_step"))
			if gone != tc.want {
				t.Errorf("reaped = %v, want %v (sweep reported %d)", gone, tc.want, n)
			}
			hist := exists(t, filepath.Join(root, "cli", "sess_step.history"))
			if hist == tc.want {
				t.Errorf("sidecar present = %v, want %v", hist, !tc.want)
			}
		})
	}
}

// TestSweep_AStepSessionIsNotSparedByARunInAnotherBucket pins the containment
// half. A workspace-hash bucket is one workspace's tree, so a run directory in
// somebody else's bucket says nothing about whether this step's run still exists —
// and looking across buckets would let a foreign volume's run pin our disk
// indefinitely.
func TestSweep_AStepSessionIsNotSparedByARunInAnotherBucket(t *testing.T) {
	_, root := store(t)
	makeSessionIn(t, root, "h", "sess_step", 30*time.Minute, stepRecord("wf_live"))
	makeRunDir(t, root, "elsewhere", "wf_live")

	if n := testReaper(t, root, testWorkspace).sweep(map[string]struct{}{"sess_live": {}}); n != 1 {
		t.Errorf("sweep() = %d, want 1", n)
	}
	if exists(t, filepath.Join(root, "h", "sess_step")) {
		t.Error("a step session was spared by a same-named run in another workspace bucket")
	}
}

// TestSweep_AStepSessionInAForeignWorkspaceIsStillNotOurs pins the ORDER of the
// two questions orphanReapable asks off one read: the workspace check comes first,
// so the spare can never widen ownership. A foreign step session is skipped
// either way, and it must be skipped for the workspace reason.
func TestSweep_AStepSessionInAForeignWorkspaceIsStillNotOurs(t *testing.T) {
	_, root := store(t)
	makeSessionIn(t, root, "h", "sess_theirs", 30*time.Minute,
		`{"workspacePaths":["/other"],"_meta":{"kiro":{"workflow":{"workflowId":"wf_x"}}}}`)

	if n := testReaper(t, root, testWorkspace).sweep(map[string]struct{}{"sess_live": {}}); n != 0 {
		t.Errorf("sweep() = %d, want 0", n)
	}
	if !exists(t, filepath.Join(root, "h", "sess_theirs")) {
		t.Error("another workspace's step session was deleted")
	}
}

// TestReap_StillTakesAStepSession pins that the spare is the SWEEP's alone.
// Deleting a chat must still reap that chat's sessions, and the direct path is
// also what a run delete would use — so a spare there would make a step session
// unreclaimable by any gesture.
func TestReap_StillTakesAStepSession(t *testing.T) {
	_, root := store(t)
	makeSessionIn(t, root, "h", "sess_step", 0, stepRecord("wf_live"))
	makeRunDir(t, root, "h", "wf_live")

	testReaper(t, root, testWorkspace).Reap("sess_step")

	if exists(t, filepath.Join(root, "h", "sess_step")) {
		t.Error("a direct Reap spared a step session: the spare belongs to the sweep only")
	}
}

// TestReadSessionRecord pins the decode itself, including the two shapes the
// sweep's two answers come apart on.
func TestReadSessionRecord(t *testing.T) {
	for _, tc := range []struct {
		desc      string
		record    string
		wantPaths []string
		wantWfID  string
		wantOK    bool
	}{
		{desc: "no file", record: "", wantOK: false},
		{desc: "undecodable", record: `{`, wantOK: false},
		{
			desc:      "an ordinary session",
			record:    `{"workspacePaths":["/ws"]}`,
			wantPaths: []string{"/ws"},
			wantOK:    true,
		},
		{
			desc:      "a step session",
			record:    stepRecord("wf_7"),
			wantPaths: []string{testWorkspace},
			wantWfID:  "wf_7",
			wantOK:    true,
		},
		{
			// Present with no paths: ok is true and the caller decides, which keeps doubt-retains a
			// policy rather than a decode outcome.
			desc:   "readable but empty",
			record: `{}`,
			wantOK: true,
		},
	} {
		t.Run(tc.desc, func(t *testing.T) {
			dir := t.TempDir()
			if tc.record != "" {
				if err := os.WriteFile(filepath.Join(dir, sessionRecordName), []byte(tc.record), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			paths, wfID, ok := readSessionRecord(dir)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tc.wantOK)
			}
			if !slices.Equal(paths, tc.wantPaths) {
				t.Errorf("workspacePaths = %v, want %v", paths, tc.wantPaths)
			}
			if wfID != tc.wantWfID {
				t.Errorf("workflowID = %q, want %q", wfID, tc.wantWfID)
			}
		})
	}
}

// selfLoop plants a symlink pointing at itself, so a stat answers ELOOP whatever
// the euid.
func selfLoop(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("Setup: mkdir: %v", err)
	}
	if err := os.Symlink(filepath.Base(path), path); err != nil {
		t.Fatalf("Setup: symlink: %v", err)
	}
}

// Only a clean ENOENT says a step's run is gone: a run dir that exists but
// cannot be judged keeps the step session and its sidecar.
func TestSweep_SparesAStepSessionWhoseRunDirCannotBeStatted(t *testing.T) {
	_, root := store(t)
	makeSessionIn(t, root, "h", "sess_step", 30*time.Minute, stepRecord("wf_x"))
	selfLoop(t, filepath.Join(root, "h", workflowsDirName, "wf_x"))

	n := testReaper(t, root, testWorkspace).sweep(map[string]struct{}{"sess_live": {}})

	if !exists(t, filepath.Join(root, "h", "sess_step")) {
		t.Errorf("sweep() reaped %d; a step session whose run dir stat fails with ELOOP was deleted", n)
	}
	if !exists(t, filepath.Join(root, "cli", "sess_step.history")) {
		t.Error("sweep() removed the sidecar of a step session whose run dir could not be judged")
	}
}

func TestSweep_KeepsASidecarWhoseSessionDirCannotBeStatted(t *testing.T) {
	_, root := store(t)
	selfLoop(t, filepath.Join(root, "h", "sess_x"))
	cliDir := filepath.Join(root, "cli")
	if err := os.MkdirAll(cliDir, 0o755); err != nil {
		t.Fatalf("Setup: mkdir cli: %v", err)
	}
	hist := filepath.Join(cliDir, "sess_x.history")
	if err := os.WriteFile(hist, []byte("x"), 0o644); err != nil {
		t.Fatalf("Setup: write sidecar: %v", err)
	}
	when := time.Now().Add(-30 * time.Minute)
	if err := os.Chtimes(hist, when, when); err != nil {
		t.Fatalf("Setup: chtimes: %v", err)
	}

	testReaper(t, root, testWorkspace).sweep(map[string]struct{}{"sess_live": {}})

	if !exists(t, hist) {
		t.Error("sweep() removed a sidecar whose session dir exists but could not be stat'ed")
	}
}

func TestRunStates_ListsEveryBucketsRunDirectories(t *testing.T) {
	_, root := store(t)
	for _, d := range []string{
		filepath.Join("h1", workflowsDirName, "wf_a"),
		filepath.Join("h2", workflowsDirName, "wf_b"),
		filepath.Join("h2", workflowsDirName, ".index"),
		filepath.Join("h3"),
		filepath.Join("cli", workflowsDirName, "wf_cli"),
	} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatalf("Setup: mkdir %s: %v", d, err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "h1", workflowsDirName, "wf_file"), []byte("x"), 0o644); err != nil {
		t.Fatalf("Setup: write a stray file: %v", err)
	}
	work := t.TempDir()
	wsRuns := filepath.Join(work, ".kiro", workflowsDirName)
	if err := os.MkdirAll(filepath.Join(wsRuns, "wf_ws"), 0o755); err != nil {
		t.Fatalf("Setup: mkdir the workspace's run: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wsRuns, "x.workflow.json"), []byte("{}"), 0o644); err != nil {
		t.Fatalf("Setup: write a recipe: %v", err)
	}

	got, err := testReaper(t, root, work).RunStates()
	if err != nil {
		t.Fatalf("RunStates() error = %v", err)
	}
	if want := []string{"wf_a", "wf_b", "wf_ws"}; !slices.Equal(slices.Sorted(maps.Keys(got)), want) {
		t.Errorf("RunStates() = %v, want %v", slices.Sorted(maps.Keys(got)), want)
	}
}

func TestRunStates_AMissingSessionsDirHoldsNone(t *testing.T) {
	got, err := New(filepath.Join(t.TempDir(), "absent"), testWorkspace).RunStates()
	if err != nil || len(got) != 0 {
		t.Errorf("RunStates() = %v, %v, want none and no error", got, err)
	}
}

// A runs directory that exists but cannot be listed may hold a live run, so the answer is an error, not "none".
func TestRunStates_AnUnlistableRunsDirIsAnError(t *testing.T) {
	_, root := store(t)
	selfLoop(t, filepath.Join(root, "h", workflowsDirName))

	if got, err := testReaper(t, root, testWorkspace).RunStates(); err == nil {
		t.Errorf("RunStates() = %v, nil; want an error for a runs directory whose listing fails with ELOOP", got)
	}
}

func TestWorkspacePaths(t *testing.T) {
	sessions := t.TempDir()
	record := func(t *testing.T, id, body string) {
		t.Helper()
		dir := filepath.Join(sessions, "0123456789abcdef", id)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, sessionRecordName), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	record(t, "sess_two", `{"workspacePaths":["/workspace","/data"]}`)
	record(t, "sess_relative", `{"workspacePaths":["/workspace","data"]}`)
	record(t, "sess_empty", `{"workspacePaths":[]}`)
	record(t, "sess_garbled", `{`)
	tests := map[string]struct {
		id     string
		want   []string
		wantOK bool
	}{
		"the recorded roots, in order": {"sess_two", []string{"/workspace", "/data"}, true},
		"a relative root":              {"sess_relative", nil, false},
		"no roots":                     {"sess_empty", nil, false},
		"an undecodable record":        {"sess_garbled", nil, false},
		"no record":                    {"sess_absent", nil, false},
		"a glob-shaped id":             {"*", nil, false},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got, ok := WorkspacePaths(sessions, tc.id)
			if ok != tc.wantOK || !slices.Equal(got, tc.want) {
				t.Errorf("WorkspacePaths(%q) = (%q, %v), want (%q, %v)", tc.id, got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

// writeRunState writes body as run workflowID's state file under base, a bucket or the workspace's .kiro, and
// returns its path.
func writeRunState(t *testing.T, base, workflowID, body string) string {
	t.Helper()
	dir := runStateIn(base, workflowID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("Setup: mkdir %s: %v", dir, err)
	}
	path := filepath.Join(dir, runStateFileName)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("Setup: write %s: %v", path, err)
	}
	return path
}

func parentState(parent string) string {
	return `{"workflowId":"wf","status":"failed","` + stateParentKey + `":"` + parent + `"}`
}

func TestRunParents_HoldsEveryRunsParentInEveryBucket(t *testing.T) {
	root, work := t.TempDir(), t.TempDir()
	writeRunState(t, filepath.Join(root, "h1"), "wf_a", parentState("sess_a"))
	writeRunState(t, filepath.Join(root, "h2"), "wf_b", parentState("sess_b"))
	writeRunState(t, filepath.Join(work, ".kiro"), "wf_c", parentState("sess_c"))
	writeRunState(t, filepath.Join(root, "h2"), "wf_empty", parentState(""))
	if err := os.MkdirAll(runStateIn(filepath.Join(root, "h1"), "wf_nostate"), 0o755); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if err := os.WriteFile(filepath.Join(runStateIn(filepath.Join(root, "h1"), ""), "stray"), []byte("x"), 0o644); err != nil {
		t.Fatalf("Setup: %v", err)
	}

	held, corrupt, err := testReaper(t, root, work).runParents()
	if err != nil {
		t.Fatalf("runParents() error = %v", err)
	}
	if got, want := slices.Sorted(maps.Keys(held)), []string{"sess_a", "sess_b", "sess_c"}; !slices.Equal(got, want) {
		t.Errorf("runParents() held = %v, want %v", got, want)
	}
	if len(corrupt) != 0 {
		t.Errorf("runParents() corrupt = %v, want none", corrupt)
	}
}

// A state file that exists but cannot be read may name a live run's launcher, so the walk answers an error.
func TestRunParents_AStateThatCannotBeReadIsAnError(t *testing.T) {
	t.Run("a state file that is a self-loop symlink", func(t *testing.T) {
		_, root := store(t)
		state := filepath.Join(runStateIn(filepath.Join(root, "h"), "wf_loop"), runStateFileName)
		selfLoop(t, state)

		_, _, err := testReaper(t, root, t.TempDir()).runParents()

		if err == nil || !strings.Contains(err.Error(), state) {
			t.Errorf("runParents() error = %v, want one naming %s", err, state)
		}
	})
	t.Run("a runs directory that cannot be listed", func(t *testing.T) {
		_, root := store(t)
		selfLoop(t, runStateIn(filepath.Join(root, "h"), ""))

		if _, _, err := testReaper(t, root, t.TempDir()).runParents(); err == nil {
			t.Error("runParents() error = nil, want one for a runs directory whose listing fails with ELOOP")
		}
	})
}

func TestRunParents_ACorruptStateHoldsNothing(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{name: "not json", body: "{"},
		{name: "an array", body: "[]"},
		{name: "null", body: "null"},
		{name: "a parent that is not a string", body: `{"` + stateParentKey + `":7}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, root := store(t)
			writeRunState(t, filepath.Join(root, "h"), "wf_a", parentState("sess_a"))
			bad := writeRunState(t, filepath.Join(root, "h"), "wf_bad", tc.body)

			held, corrupt, err := testReaper(t, root, t.TempDir()).runParents()
			if err != nil {
				t.Fatalf("runParents() error = %v, want nil: a corrupt state is no doubt", err)
			}
			if got := slices.Sorted(maps.Keys(held)); !slices.Equal(got, []string{"sess_a"}) {
				t.Errorf("runParents() held = %v, want [sess_a]", got)
			}
			if !slices.Equal(corrupt, []string{bad}) {
				t.Errorf("runParents() corrupt = %v, want [%s]", corrupt, bad)
			}
		})
	}
}

// Go's struct-tag decode matches keys case-insensitively; KAS's reader does not, so neither may this one.
func TestRunParents_ReadsItsMemberThroughStateParentKey(t *testing.T) {
	_, root := store(t)
	writeRunState(t, filepath.Join(root, "h"), "wf_a", `{"`+stateParentKey+`":"sess_a"}`)
	writeRunState(t, filepath.Join(root, "h"), "wf_x", `{"parentSessionID":"sess_x"}`)

	held, _, err := testReaper(t, root, t.TempDir()).runParents()
	if err != nil {
		t.Fatalf("runParents() error = %v", err)
	}
	if got := slices.Sorted(maps.Keys(held)); !slices.Equal(got, []string{"sess_a"}) {
		t.Errorf("runParents() held = %v, want [sess_a]: only the exact key %q names a parent", got, stateParentKey)
	}
}

func TestRunsOnDisk_ReadsEachRunsParentAndStatusInEveryPlace(t *testing.T) {
	root, work := t.TempDir(), t.TempDir()
	writeRunState(t, filepath.Join(root, "h1"), "wf_a", `{"status":"running","parentSessionId":"sess_a"}`)
	writeRunState(t, filepath.Join(root, "h2"), "wf_b", `{"status":"completed","parentSessionId":"sess_b"}`)
	writeRunState(t, filepath.Join(work, ".kiro"), "wf_c", `{"status":"paused"}`)
	writeRunState(t, filepath.Join(root, "h1"), "wf_bad", `{"status":7,"parentSessionId":"sess_bad"}`)
	if err := os.MkdirAll(runStateIn(filepath.Join(root, "h1"), "wf_nostate"), 0o755); err != nil {
		t.Fatalf("Setup: %v", err)
	}

	got, err := testReaper(t, root, work).RunsOnDisk()
	if err != nil {
		t.Fatalf("RunsOnDisk() error = %v", err)
	}
	slices.SortFunc(got, func(a, b RunState) int { return strings.Compare(a.WorkflowID, b.WorkflowID) })
	for i := range got {
		if got[i].EndedAt.IsZero() {
			t.Errorf("RunsOnDisk()[%d].EndedAt is zero, want the state file's mtime", i)
		}
		got[i].EndedAt = time.Time{}
	}
	want := []RunState{
		{WorkflowID: "wf_a", ParentSessionID: "sess_a", Status: "running"},
		{WorkflowID: "wf_b", ParentSessionID: "sess_b", Status: "completed"},
		{WorkflowID: "wf_c", Status: "paused"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("RunsOnDisk() = %+v, want %+v: every decodable state, the undecodable one left out", got, want)
	}
}

// A state file that exists but cannot be read may name any session, so the read answers an error, not fewer runs.
func TestRunsOnDisk_AStateThatCannotBeReadIsAnError(t *testing.T) {
	_, root := store(t)
	writeRunState(t, filepath.Join(root, "h"), "wf_a", `{"status":"running","parentSessionId":"sess_a"}`)
	selfLoop(t, filepath.Join(runStateIn(filepath.Join(root, "h"), "wf_loop"), runStateFileName))

	if got, err := testReaper(t, root, t.TempDir()).RunsOnDisk(); err == nil {
		t.Errorf("RunsOnDisk() = %+v, nil; want an error for a state file whose read fails with ELOOP", got)
	}
}
