//go:build linux

package kirosession

import (
	"errors"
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

type settleEnv struct {
	r            *Reaper
	a            *Authority
	lease        func(workflowID string, startedAt time.Time) error
	j            *removalJournal
	home, cfg    string
	ws           string
	trashOfHome  string
	trashOfCfg   string
	sessionsPath string
}

func newSettleEnv(t *testing.T) *settleEnv {
	t.Helper()
	roots := newAuthRoots(t)
	asLocal(t, roots.cfg)
	newFakeClock(t)
	a := openTestAuthority(t, roots, true)
	j, err := openRemovalJournal(a.cfg, nil)
	if err != nil {
		t.Fatalf("openRemovalJournal: %v", err)
	}
	t.Cleanup(j.Close)
	e := &settleEnv{
		j: j, a: a, home: roots.home, cfg: roots.cfg, ws: t.TempDir(),
		trashOfHome: filepath.Join(roots.home, trashRootName), trashOfCfg: filepath.Join(roots.cfg, trashRootName),
		sessionsPath: filepath.Join(roots.home, kirocli.SessionsDirName),
	}
	e.r = New(e.sessionsPath, e.ws)
	e.attach()
	for _, d := range []string{"sessions/b1/workflows", "sessions/b2/workflows", "sessions/cli", "marotte-trash"} {
		if err := os.MkdirAll(filepath.Join(e.home, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []string{"runs", "marotte-trash"} {
		if err := os.MkdirAll(filepath.Join(e.cfg, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return e
}

func (e *settleEnv) attach() {
	e.r.attachRecovery(&recovery{
		Authority: e.a, Journal: e.j, Refs: func(string) (bool, error) { return false, nil },
		Clock: func() (R, bool) { return 100, true }, ReleaseLease: e.lease,
	})
}

// restart is a fresh reaper over the journal as it is on disk, as after a crash.
func (e *settleEnv) restart(t *testing.T) {
	t.Helper()
	e.j.Close()
	j, err := openRemovalJournal(e.a.cfg, nil)
	if err != nil {
		t.Fatalf("openRemovalJournal: %v", err)
	}
	t.Cleanup(j.Close)
	e.j = j
	e.r = New(e.sessionsPath, e.ws)
	e.attach()
}

func fid(t *testing.T, path string) fileID {
	t.Helper()
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		t.Fatal(err)
	}
	return fileID{Dev: uint64(st.Dev), Ino: st.Ino} //nolint:unconvert // Stat_t.Dev's width differs between architectures.
}

func present(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func (e *settleEnv) basePath(base string) string {
	if base == baseConfig {
		return e.cfg
	}
	return e.home
}

func (e *settleEnv) trashPath(base, entry string, n int) string {
	if base == baseConfig {
		return filepath.Join(e.trashOfCfg, trashName(entry, n))
	}
	return filepath.Join(e.trashOfHome, trashName(entry, n))
}

// intent records the object at base/dir/name as it is now.
func (e *settleEnv) intent(t *testing.T, entry string, n int, obj, base, dir, name string) journalRow {
	t.Helper()
	parent := filepath.Join(e.basePath(base), dir)
	id := fid(t, filepath.Join(parent, name))
	row := journalRow{
		E: entry, Op: opIntent, N: n, Obj: obj, Root: base, Dev: id.Dev, Ino: id.Ino,
		Src: &srcRecord{Base: base, Dir: dir, Name: name, ID: fid(t, parent)},
	}
	switch obj {
	case objStep:
		row.ID = name
	case objRun:
		loc := 0
		row.Loc = &loc
	case objSidecar:
		row.ID, _, _ = strings.Cut(name, ".")
		d := openTestRoot(t, parent, kindOther)
		st, err := stampAt(d, name)
		if err != nil {
			t.Fatal(err)
		}
		row.Size, row.MtimeNs, row.BtimeNs = st.Size, st.MtimeNs, st.BtimeNs
	}
	return row
}

func (e *settleEnv) makeStep(t *testing.T, bucket, id string) {
	t.Helper()
	mustWrite(t, filepath.Join(e.sessionsPath, bucket, id, kirocli.SessionRecordName), withID(stepRecordIn(e.ws, testWF), id))
	mustWrite(t, filepath.Join(e.sessionsPath, bucket, id, "messages.jsonl"), "{}\n")
}

// makeRun lays out a run dir with its own published claim and answers the begin location naming that claim.
func (e *settleEnv) makeRun(t *testing.T, bucket string) runLocation {
	t.Helper()
	dir := filepath.Join(e.sessionsPath, bucket, kirocli.WorkflowsDirName, testWF)
	mustWrite(t, filepath.Join(dir, kirocli.RunStateName), `{"status":"completed"}`)
	mustWrite(t, filepath.Join(dir, runClaimName), `{"owner":"marotte"}`)
	c := fid(t, filepath.Join(dir, runClaimName))
	return runLocation{Loc: locBucket, Bucket: bucket, Exec: Exec{NodeID: "x"}, Claim: claimRecord{Kind: claimOwn, Dev: c.Dev, Ino: c.Ino}}
}

func (e *settleEnv) settle(t *testing.T) SettleReport {
	t.Helper()
	rep, err := e.r.Settle()
	if err != nil {
		t.Fatalf("Settle: %v", err)
	}
	return rep
}

func phaseOf(t *testing.T, j *removalJournal, entry string, n int) string {
	t.Helper()
	en, ok := j.Entry(entry)
	if !ok || en.Objects[n] == nil {
		t.Fatalf("no object %d in entry %s", n, entry)
	}
	return en.Objects[n].Phase
}

// freedRun is a run entry's run object, already freed, so the entry is decided and its steps may go.
func freedRun(e string) []journalRow {
	return []journalRow{runIntent(e, 1, 0, "b1"), {E: e, Op: opMoved, N: 1}, {E: e, Op: opFreeing, N: 1}, {E: e, Op: opFreed, N: 1}}
}

// freedStep is a run entry's step folder of sess_1, already freed, so its recorded sidecars may go.
func freedStep(e string) []journalRow {
	return []journalRow{stepIntent(e, 9, "sess_1"), {E: e, Op: opMoved, N: 9}, {E: e, Op: opFreeing, N: 9}, {E: e, Op: opFreed, N: 9}}
}

// objectKind builds one kind of object at its source and the rows that come before its intent.
type objectKind struct {
	make func(t *testing.T, env *settleEnv, entry string) (begin []journalRow, base, dir, name string)
	name string
	obj  string
	file bool
}

var settleKinds = []objectKind{
	{name: "run dir", obj: objRun, make: func(t *testing.T, env *settleEnv, entry string) ([]journalRow, string, string, string) {
		loc := env.makeRun(t, "b1")
		begin := beginRun(entry, "b1")
		begin.Locations[0] = loc
		return []journalRow{begin}, baseHome, "sessions/b1/workflows", testWF
	}},
	{name: "step", obj: objStep, make: func(t *testing.T, env *settleEnv, entry string) ([]journalRow, string, string, string) {
		env.makeStep(t, "b1", "sess_1")
		return append([]journalRow{beginRun(entry, "b1")}, freedRun(entry)...), baseHome, "sessions/b1", "sess_1"
	}},
	{name: "sidecar", obj: objSidecar, file: true, make: func(t *testing.T, env *settleEnv, entry string) ([]journalRow, string, string, string) {
		mustWrite(t, filepath.Join(env.sessionsPath, kirocli.CLIDirName, "sess_1.history"), "h")
		return slices.Concat([]journalRow{beginRun(entry, "b1")}, freedRun(entry), freedStep(entry)), baseHome, "sessions/cli", "sess_1.history"
	}},
	{name: "folder", obj: objFolder, make: func(t *testing.T, env *settleEnv, entry string) ([]journalRow, string, string, string) {
		mustWrite(t, filepath.Join(env.sessionsPath, "b1", "sess_f", kirocli.SessionRecordName), `{"id":"sess_f","workspacePaths":["`+env.ws+`"]}`)
		return []journalRow{{E: entry, Op: opBegin, Kind: kindFolder, SessionID: "sess_f"}}, baseHome, "sessions/b1", "sess_f"
	}},
	{name: "log", obj: objLog, file: true, make: func(t *testing.T, env *settleEnv, entry string) ([]journalRow, string, string, string) {
		mustWrite(t, filepath.Join(env.cfg, "runs", testWF), "log\n")
		return append([]journalRow{beginRun(entry, "b1")}, freedRun(entry)...), baseConfig, "runs", testWF
	}},
}

func entryFor(t *testing.T, k objectKind) string {
	if k.obj == objFolder {
		return testEntry(t, "sess_f")
	}
	return testEntry(t, testWF)
}

func TestSettle_EveryObjectState(t *testing.T) {
	// Places: the recorded object at the source only, at the trash name only, at the trash name with a stranger at
	// the source, at both names (a file's second link), or at neither.
	places := []string{"source", "trash", "stranger", "both", "neither", "trash taken"}
	for _, k := range settleKinds {
		for _, phase := range []string{opIntent, opFreeing} {
			for _, place := range places {
				if place == "both" && !k.file {
					continue
				}
				t.Run(k.name+" "+phase+" "+place, func(t *testing.T) {
					env := newSettleEnv(t)
					logs := captureLogs(t)
					entry := entryFor(t, k)
					n := 2
					if k.obj == objRun {
						n = 1
					}
					rows, base, dir, name := k.make(t, env, entry)
					src := filepath.Join(env.basePath(base), dir, name)
					rows = append(rows, env.intent(t, entry, n, k.obj, base, dir, name))
					if phase == opFreeing {
						rows = append(rows, journalRow{E: entry, Op: opMoved, N: n}, journalRow{E: entry, Op: opFreeing, N: n})
					}
					mustAppend(t, env.j, rows...)
					trash := env.trashPath(base, entry, n)
					switch place {
					case "trash", "stranger":
						if err := os.Rename(src, trash); err != nil {
							t.Fatal(err)
						}
						if place == "stranger" {
							mustWrite(t, filepath.Join(src, "stranger"), "s")
						}
					case "both":
						if err := os.Link(src, trash); err != nil {
							t.Fatal(err)
						}
					case "neither":
						if err := os.RemoveAll(src); err != nil {
							t.Fatal(err)
						}
					case "trash taken":
						mustWrite(t, trash, "a fault in a private root")
					}
					rep := env.settle(t)
					got := phaseOf(t, env.j, entry, n)
					if rep.Failures != 0 {
						t.Errorf("Failures = %d, want 0", rep.Failures)
					}
					wantPhase, wantSrc, wantTrash := opFreed, false, false
					switch {
					case place == "trash taken":
						wantPhase, wantSrc, wantTrash = opHeld, true, true
					case place == "both" && phase == opIntent:
						wantPhase, wantSrc, wantTrash = opHeld, true, true
					case place == "both", place == "stranger":
						wantSrc = true
					case place == "source" && phase == opFreeing:
						wantSrc = true
					case place == "source" && k.obj == objRun:
						// An undecided run is never moved by recovery: the entry is abandoned, the run where KAS has it.
						wantPhase, wantSrc = opIntent, true
						if en, _ := env.j.Entry(entry); en.Closed != opAbandon {
							t.Errorf("closed = %q, want abandon", en.Closed)
						}
					}
					if got != wantPhase {
						t.Errorf("phase = %q, want %q", got, wantPhase)
					}
					if present(src) != wantSrc {
						t.Errorf("source present = %v, want %v", present(src), wantSrc)
					}
					if present(trash) != wantTrash {
						t.Errorf("trash present = %v, want %v", present(trash), wantTrash)
					}
					if place == "stranger" && !present(filepath.Join(src, "stranger")) {
						t.Error("the stranger at the source was touched")
					}
					if b, _ := os.ReadFile(trash); place == "trash taken" && string(b) != "a fault in a private root" {
						t.Error("the file at the trash name was touched")
					}
					if place == "neither" && phase == opIntent && !strings.Contains(logs.String(), "a recorded object is gone") {
						t.Errorf("no gone WARN in %s", logs)
					}
					if again := env.settle(t); again.Failures != 0 || phaseOf(t, env.j, entry, n) != wantPhase {
						t.Errorf("a second recovery changed the object: %+v, phase %q", again, phaseOf(t, env.j, entry, n))
					}
				})
			}
		}
	}
}

// heldEnv is a run entry with two locations whose moved dirs both fail the claim check (no run.claim inside).
func heldEnv(t *testing.T, firstTaken bool) (env *settleEnv, entry, srcA, srcB, trashA, trashB string) {
	t.Helper()
	env = newSettleEnv(t)
	entry = testEntry(t, testWF)
	for _, b := range []string{"b1", "b2"} {
		mustWrite(t, filepath.Join(env.sessionsPath, b, kirocli.WorkflowsDirName, testWF, kirocli.RunStateName), "{}")
	}
	begin := beginRun(entry, "b1", "b2")
	rows := []journalRow{begin}
	srcs := []string{
		filepath.Join(env.sessionsPath, "b1", kirocli.WorkflowsDirName, testWF),
		filepath.Join(env.sessionsPath, "b2", kirocli.WorkflowsDirName, testWF),
	}
	for i, b := range []string{"b1", "b2"} {
		row := env.intent(t, entry, i+1, objRun, baseHome, "sessions/"+b+"/workflows", testWF)
		loc := i
		row.Loc = &loc
		rows = append(rows, row)
	}
	mustAppend(t, env.j, rows...)
	trashes := []string{env.trashPath(baseHome, entry, 1), env.trashPath(baseHome, entry, 2)}
	for i := range srcs {
		if err := os.Rename(srcs[i], trashes[i]); err != nil {
			t.Fatal(err)
		}
	}
	a := 0
	if !firstTaken {
		a = 1
	}
	mustWrite(t, filepath.Join(srcs[a], "taken"), "t")
	return env, entry, srcs[a], srcs[1-a], trashes[a], trashes[1-a]
}

func TestSettle_HoldsArePerObject(t *testing.T) {
	for _, firstTaken := range []bool{true, false} {
		for _, crash := range []bool{false, true} {
			t.Run("first taken "+strconv.FormatBool(firstTaken)+" crash "+strconv.FormatBool(crash), func(t *testing.T) {
				env, entry, srcA, srcB, trashA, trashB := heldEnv(t, firstTaken)
				if crash {
					env.r.settleHook = func(point string, _ int) error {
						if point == pointCollision {
							env.r.settleHook = nil
							return errSettleStop
						}
						return nil
					}
					if _, err := env.r.Settle(); !errors.Is(err, errSettleStop) {
						t.Fatalf("Settle = %v, want the crash", err)
					}
					if strings.Contains(journalBytes(t, env.cfg), `"op":"held"`) {
						t.Error("a held row was written before the other put-back")
					}
				}
				env.settle(t)
				nA, nB := 1, 2
				if !firstTaken {
					nA, nB = 2, 1
				}
				if got := phaseOf(t, env.j, entry, nA); got != opHeld {
					t.Errorf("A phase = %q, want held", got)
				}
				if got := phaseOf(t, env.j, entry, nB); got != opBack {
					t.Errorf("B phase = %q, want back", got)
				}
				if !present(trashA) || !present(filepath.Join(srcA, "taken")) {
					t.Error("A's object or the name that took its source moved")
				}
				if !present(filepath.Join(srcB, kirocli.RunStateName)) || present(trashB) {
					t.Error("B did not go back")
				}
				if en, _ := env.j.Entry(entry); en.Closed != "" {
					t.Errorf("an entry with a held object closed: %q", en.Closed)
				}
			})
		}
	}
}

func TestSettle_PhaseDecidesRecovery(t *testing.T) {
	t.Run("a freeing step whose session.json is gone is freed", func(t *testing.T) {
		env := newSettleEnv(t)
		entry := testEntry(t, testWF)
		env.makeStep(t, "b1", "sess_1")
		rows := append([]journalRow{beginRun(entry, "b1")}, freedRun(entry)...)
		rows = append(rows, env.intent(t, entry, 2, objStep, baseHome, "sessions/b1", "sess_1"),
			journalRow{E: entry, Op: opMoved, N: 2}, journalRow{E: entry, Op: opFreeing, N: 2})
		mustAppend(t, env.j, rows...)
		trash := env.trashPath(baseHome, entry, 2)
		if err := os.Rename(filepath.Join(env.sessionsPath, "b1", "sess_1"), trash); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(trash, kirocli.SessionRecordName)); err != nil {
			t.Fatal(err)
		}
		env.settle(t)
		env.settle(t)
		if got := phaseOf(t, env.j, entry, 2); got != opFreed || present(trash) || present(filepath.Join(env.sessionsPath, "b1", "sess_1")) {
			t.Errorf("phase %q, trash %v, source %v: want freed with nothing put back", got, present(trash), present(filepath.Join(env.sessionsPath, "b1", "sess_1")))
		}
	})
	t.Run("a freeing run dir whose run.claim is gone is freed", func(t *testing.T) {
		env := newSettleEnv(t)
		entry := testEntry(t, testWF)
		loc := env.makeRun(t, "b1")
		begin := beginRun(entry, "b1")
		begin.Locations[0] = loc
		src := filepath.Join(env.sessionsPath, "b1", kirocli.WorkflowsDirName, testWF)
		mustAppend(t, env.j, begin, env.intent(t, entry, 1, objRun, baseHome, "sessions/b1/workflows", testWF),
			journalRow{E: entry, Op: opMoved, N: 1}, journalRow{E: entry, Op: opFreeing, N: 1})
		trash := env.trashPath(baseHome, entry, 1)
		if err := os.Rename(src, trash); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(trash, runClaimName)); err != nil {
			t.Fatal(err)
		}
		env.settle(t)
		env.settle(t)
		if got := phaseOf(t, env.j, entry, 1); got != opFreed || present(trash) || present(src) {
			t.Errorf("phase %q: want freed with nothing put back", got)
		}
	})
	for _, final := range []bool{false, true} {
		for _, claimChanged := range []bool{false, true} {
			t.Run("a trim folder, final "+strconv.FormatBool(final)+", claim changed "+strconv.FormatBool(claimChanged), func(t *testing.T) {
				env := newSettleEnv(t)
				entry := testEntry(t, testWF)
				env.makeRun(t, "b1")
				env.makeStep(t, "b1", "sess_1")
				rows := []journalRow{
					{E: entry, Op: opBegin, Kind: kindTrim, WorkflowID: testWF, Bucket: "b1"},
					env.intent(t, entry, 1, objStep, baseHome, "sessions/b1", "sess_1"),
					{E: entry, Op: opMoved, N: 1},
				}
				if final {
					rows = append(rows, journalRow{E: entry, Op: opFinal, N: 1})
				}
				mustAppend(t, env.j, rows...)
				src := filepath.Join(env.sessionsPath, "b1", "sess_1")
				trash := env.trashPath(baseHome, entry, 1)
				if err := os.Rename(src, trash); err != nil {
					t.Fatal(err)
				}
				if claimChanged {
					claim := filepath.Join(env.sessionsPath, "b1", kirocli.WorkflowsDirName, testWF, runClaimName)
					if err := os.Remove(claim); err != nil {
						t.Fatal(err)
					}
					mustWrite(t, claim, `{"owner":"kas"}`)
				}
				env.settle(t)
				env.settle(t)
				want, wantSrc, wantClose := opBack, true, opAbandon
				if final {
					want, wantSrc, wantClose = opFreed, false, opDone
				}
				if got := phaseOf(t, env.j, entry, 1); got != want || present(src) != wantSrc || present(trash) {
					t.Errorf("phase %q, source %v, trash %v: want %q, source %v, trash gone", got, present(src), present(trash), want, wantSrc)
				}
				if en, _ := env.j.Entry(entry); en.Closed != wantClose {
					t.Errorf("closed = %q, want %q", en.Closed, wantClose)
				}
			})
		}
	}
	t.Run("a trim folder whose put-back is unconfirmed is never freed", func(t *testing.T) {
		env := newSettleEnv(t)
		entry := testEntry(t, testWF)
		env.makeStep(t, "b1", "sess_1")
		mustAppend(t, env.j, journalRow{E: entry, Op: opBegin, Kind: kindTrim, WorkflowID: testWF, Bucket: "b1"},
			env.intent(t, entry, 1, objStep, baseHome, "sessions/b1", "sess_1"), journalRow{E: entry, Op: opMoved, N: 1})
		src := filepath.Join(env.sessionsPath, "b1", "sess_1")
		if err := os.Rename(src, env.trashPath(baseHome, entry, 1)); err != nil {
			t.Fatal(err)
		}
		failSyncOf(t, filepath.Join(env.sessionsPath, "b1"))
		if rep := env.settle(t); rep.Failures != 1 || phaseOf(t, env.j, entry, 1) != opMoved {
			t.Errorf("%+v, phase %q: want one failure and the object still owed", rep, phaseOf(t, env.j, entry, 1))
		}
		fsync = unix.Fsync
		env.settle(t)
		if got := phaseOf(t, env.j, entry, 1); got != opBack || !present(src) {
			t.Errorf("phase %q, source %v: want back at its source", got, present(src))
		}
	})
	t.Run("a trim folder whose move landed before its moved row goes back", func(t *testing.T) {
		env := newSettleEnv(t)
		entry := testEntry(t, testWF)
		env.makeStep(t, "b1", "sess_1")
		mustAppend(t, env.j, journalRow{E: entry, Op: opBegin, Kind: kindTrim, WorkflowID: testWF, Bucket: "b1"},
			env.intent(t, entry, 1, objStep, baseHome, "sessions/b1", "sess_1"))
		src := filepath.Join(env.sessionsPath, "b1", "sess_1")
		if err := os.Rename(src, env.trashPath(baseHome, entry, 1)); err != nil {
			t.Fatal(err)
		}
		env.settle(t)
		if got := phaseOf(t, env.j, entry, 1); got != opBack || !present(src) {
			t.Errorf("phase %q, source %v: want back at its source", got, present(src))
		}
	})
}

func TestSettle_UnrecordedNamesAreLeft(t *testing.T) {
	env := newSettleEnv(t)
	entry := testEntry(t, testWF)
	env.makeStep(t, "b1", "sess_1")
	rows := append([]journalRow{beginRun(entry, "b1")}, freedRun(entry)...)
	rows = append(rows, env.intent(t, entry, 2, objStep, baseHome, "sessions/b1", "sess_1"), journalRow{E: entry, Op: opMoved, N: 2})
	mustAppend(t, env.j, rows...)
	if err := os.Rename(filepath.Join(env.sessionsPath, "b1", "sess_1"), env.trashPath(baseHome, entry, 2)); err != nil {
		t.Fatal(err)
	}
	other := testEntry(t, testWF)
	sentinels := []string{
		filepath.Join(env.ws, ".kiro", kirocli.WorkflowsDirName, ".free-"+other+"-0123456789abcdef", "sentinel"),
		filepath.Join(env.ws, ".kiro", kirocli.WorkflowsDirName, ".claim-"+other),
		filepath.Join(env.ws, ".kiro", kirocli.WorkflowsDirName, ".removing-"+other, "sentinel"),
		filepath.Join(env.trashOfHome, trashName(entry, 3), "sentinel"),
		filepath.Join(env.trashOfHome, trashName(other, 1), "sentinel"),
		filepath.Join(env.sessionsPath, "b1", kirocli.WorkflowsDirName, ".removing-"+entry, "sentinel"),
	}
	for _, p := range sentinels {
		mustWrite(t, p, "keep")
	}
	env.settle(t)
	if got := phaseOf(t, env.j, entry, 2); got != opFreed {
		t.Errorf("the recorded object's phase = %q, want freed", got)
	}
	for _, p := range sentinels {
		if !present(p) {
			t.Errorf("%s was touched", p)
		}
	}
}

func TestSettle_TwoWorkersNeverSettleOneEntry(t *testing.T) {
	for _, k := range settleKinds {
		if k.obj == objSidecar || k.obj == objFolder {
			continue
		}
		t.Run(k.name, func(t *testing.T) {
			env := newSettleEnv(t)
			logs := captureLogs(t)
			entry := entryFor(t, k)
			n := 2
			if k.obj == objRun {
				n = 1
			}
			rows, base, dir, name := k.make(t, env, entry)
			rows = append(rows, env.intent(t, entry, n, k.obj, base, dir, name), journalRow{E: entry, Op: opMoved, N: n})
			mustAppend(t, env.j, rows...)
			trash := env.trashPath(base, entry, n)
			if err := os.Rename(filepath.Join(env.basePath(base), dir, name), trash); err != nil {
				t.Fatal(err)
			}
			inFree, release := make(chan struct{}), make(chan struct{})
			env.r.settleHook = func(point string, at int) error {
				if point == pointFree && at == n {
					close(inFree)
					<-release
				}
				return nil
			}
			first := make(chan SettleReport)
			go func() {
				rep, err := env.r.Settle()
				if err != nil {
					t.Errorf("first Settle: %v", err)
				}
				first <- rep
			}()
			<-inFree
			second, err := env.r.Settle()
			if err != nil {
				t.Fatalf("second Settle: %v", err)
			}
			if second.Closed != 0 || second.Failures != 0 {
				t.Errorf("second = %+v, want the entry skipped and no failure", second)
			}
			close(release)
			rep := <-first
			if rep.Failures != 0 {
				t.Errorf("first = %+v, want no failure", rep)
			}
			if got := phaseOf(t, env.j, entry, n); got != opFreed || present(trash) {
				t.Errorf("phase %q, trash %v: want freed", got, present(trash))
			}
			if out := logs.String(); strings.Contains(out, "level=WARN") || !strings.Contains(out, "another caller is working this removal") {
				t.Errorf("logs = %s, want the skip at DEBUG and no WARN", out)
			}
		})
	}
	t.Run("the object goes between reading the journal and opening its source", func(t *testing.T) {
		env := newSettleEnv(t)
		entry := testEntry(t, testWF)
		env.makeStep(t, "b1", "sess_1")
		rows := append([]journalRow{beginRun(entry, "b1")}, freedRun(entry)...)
		mustAppend(t, env.j, append(rows, env.intent(t, entry, 2, objStep, baseHome, "sessions/b1", "sess_1"))...)
		trash := env.trashPath(baseHome, entry, 2)
		if err := os.Rename(filepath.Join(env.sessionsPath, "b1", "sess_1"), trash); err != nil {
			t.Fatal(err)
		}
		env.r.settleHook = func(point string, _ int) error {
			if point == pointSource {
				return os.RemoveAll(trash)
			}
			return nil
		}
		rep := env.settle(t)
		if got := phaseOf(t, env.j, entry, 2); got != opFreed || rep.Failures != 0 {
			t.Errorf("phase %q, %+v: want freed by the neither row with no failure", got, rep)
		}
	})
}

// failSyncOf fails every fsync of a descriptor open on dir, as a disk that stops confirming writes there.
func failSyncOf(t *testing.T, dir string) {
	t.Helper()
	prev := fsync
	fsync = func(fd int) error {
		if p, err := os.Readlink("/proc/self/fd/" + strconv.Itoa(fd)); err == nil && p == dir {
			return unix.EIO
		}
		return prev(fd)
	}
	t.Cleanup(func() { fsync = prev })
}

func TestTrashfs_AMoveWithAFailedSyncStaysOwed(t *testing.T) {
	for _, side := range []string{"source", "destination"} {
		t.Run("a failed "+side+" sync is moved and unsynced", func(t *testing.T) {
			base := t.TempDir()
			mustWrite(t, filepath.Join(base, "from", "x"), "x")
			if err := os.Mkdir(filepath.Join(base, "to"), 0o700); err != nil {
				t.Fatal(err)
			}
			root := openTestRoot(t, base, kindHome)
			from, to := openTestDir(t, root, "from"), openTestDir(t, root, "to")
			failSyncOf(t, map[string]string{"source": from.path, "destination": to.path}[side])
			err := moveNoReplace(from, "x", to, "y")
			if !errors.Is(err, errMovedUnsynced) || errors.Is(err, errNotMoved) {
				t.Errorf("err = %v, want errMovedUnsynced alone", err)
			}
			if !present(filepath.Join(base, "to", "y")) {
				t.Error("the rename did not land")
			}
		})
	}
	t.Run("a refused rename is not moved", func(t *testing.T) {
		base := t.TempDir()
		mustWrite(t, filepath.Join(base, "a"), "a")
		mustWrite(t, filepath.Join(base, "b"), "b")
		root := openTestRoot(t, base, kindHome)
		err := moveNoReplace(root, "a", root, "b")
		if !errors.Is(err, errNotMoved) || !errors.Is(err, errExists) || errors.Is(err, errMovedUnsynced) {
			t.Errorf("err = %v, want errNotMoved wrapping errExists", err)
		}
	})
	t.Run("recovery syncs both parents before it trusts a landed move", func(t *testing.T) {
		env := newSettleEnv(t)
		entry := testEntry(t, testWF)
		env.makeStep(t, "b1", "sess_1")
		rows := append([]journalRow{beginRun(entry, "b1")}, freedRun(entry)...)
		mustAppend(t, env.j, append(rows, env.intent(t, entry, 2, objStep, baseHome, "sessions/b1", "sess_1"))...)
		if err := os.Rename(filepath.Join(env.sessionsPath, "b1", "sess_1"), env.trashPath(baseHome, entry, 2)); err != nil {
			t.Fatal(err)
		}
		// The second power loss: the reconciliation's own sync of the source parent fails.
		failSyncOf(t, filepath.Join(env.sessionsPath, "b1"))
		rep := env.settle(t)
		if got := phaseOf(t, env.j, entry, 2); got != opIntent || rep.Failures != 1 {
			t.Errorf("phase %q, %+v: want the intent kept and one failure", got, rep)
		}
		if strings.Contains(journalBytes(t, env.cfg), `"op":"moved","e":"`+entry+`","n":2`) {
			t.Error("moved was written over an unconfirmed rename")
		}
		fsync = unix.Fsync
		env.settle(t)
		if got := phaseOf(t, env.j, entry, 2); got != opFreed {
			t.Errorf("phase after the disk recovers = %q, want freed", got)
		}
	})
}

func TestSettle_AnIntentIsRetriedUnderItsChecks(t *testing.T) {
	// An intent whose move never landed is moved by recovery only when the live removal's check still passes.
	cases := []struct {
		setup    func(t *testing.T, env *settleEnv, entry string) (rows []journalRow, src string)
		name     string
		want     string
		n        int
		movesTo  bool
		folderID string
	}{
		{name: "a step naming another run", want: opBack, n: 2, setup: func(t *testing.T, env *settleEnv, entry string) ([]journalRow, string) {
			mustWrite(t, filepath.Join(env.sessionsPath, "b1", "sess_1", kirocli.SessionRecordName), withID(stepRecordIn(env.ws, "wf_other"), "sess_1"))
			return append([]journalRow{beginRun(entry, "b1")}, freedRun(entry)...), filepath.Join(env.sessionsPath, "b1", "sess_1")
		}},
		{name: "a step of another workspace", want: opBack, n: 2, setup: func(t *testing.T, env *settleEnv, entry string) ([]journalRow, string) {
			mustWrite(t, filepath.Join(env.sessionsPath, "b1", "sess_1", kirocli.SessionRecordName), withID(stepRecordIn("/other", testWF), "sess_1"))
			return append([]journalRow{beginRun(entry, "b1")}, freedRun(entry)...), filepath.Join(env.sessionsPath, "b1", "sess_1")
		}},
		{name: "a referenced step", want: opBack, n: 2, setup: func(t *testing.T, env *settleEnv, entry string) ([]journalRow, string) {
			env.makeStep(t, "b1", "sess_1")
			env.r.refs = func(id string) (bool, error) { return id == "sess_1", nil }
			return append([]journalRow{beginRun(entry, "b1")}, freedRun(entry)...), filepath.Join(env.sessionsPath, "b1", "sess_1")
		}},
		{name: "a step a copy names", want: opIntent, n: 2, setup: func(t *testing.T, env *settleEnv, entry string) ([]journalRow, string) {
			env.makeStep(t, "b1", "sess_1")
			mustWrite(t, filepath.Join(env.sessionsPath, "b2", kirocli.WorkflowsDirName, testWF, kirocli.RunStateName),
				`{"status":"completed","root":{"children":[{"sessionId":"sess_1"}]}}`)
			return append([]journalRow{beginRun(entry, "b1")}, freedRun(entry)...), filepath.Join(env.sessionsPath, "b1", "sess_1")
		}},
		{name: "a step whose location was not removed", want: opIntent, n: 2, setup: func(t *testing.T, env *settleEnv, entry string) ([]journalRow, string) {
			env.makeStep(t, "b1", "sess_1")
			return []journalRow{beginRun(entry, "b1")}, filepath.Join(env.sessionsPath, "b1", "sess_1")
		}},
		{name: "a step that passes", want: opFreed, n: 2, setup: func(t *testing.T, env *settleEnv, entry string) ([]journalRow, string) {
			env.makeStep(t, "b1", "sess_1")
			return append([]journalRow{beginRun(entry, "b1")}, freedRun(entry)...), filepath.Join(env.sessionsPath, "b1", "sess_1")
		}},
		{name: "a folder naming another session", want: opBack, n: 1, folderID: "sess_f", setup: func(t *testing.T, env *settleEnv, entry string) ([]journalRow, string) {
			mustWrite(t, filepath.Join(env.sessionsPath, "b1", "sess_f", kirocli.SessionRecordName), `{"id":"sess_g","workspacePaths":["`+env.ws+`"]}`)
			return []journalRow{{E: entry, Op: opBegin, Kind: kindFolder, SessionID: "sess_f"}}, filepath.Join(env.sessionsPath, "b1", "sess_f")
		}},
		{name: "a log while a copy exists", want: opIntent, n: 2, setup: func(t *testing.T, env *settleEnv, entry string) ([]journalRow, string) {
			mustWrite(t, filepath.Join(env.cfg, "runs", testWF), "log\n")
			mustWrite(t, filepath.Join(env.ws, ".kiro", kirocli.WorkflowsDirName, testWF), "not a directory")
			work := openTestRoot(t, env.ws, kindWork)
			env.r.roots.Work = map[string]*dirHandle{env.ws: work}
			return append([]journalRow{beginRun(entry, "b1")}, freedRun(entry)...), filepath.Join(env.cfg, "runs", testWF)
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			env := newSettleEnv(t)
			id := testWF
			if c.folderID != "" {
				id = c.folderID
			}
			entry := testEntry(t, id)
			rows, src := c.setup(t, env, entry)
			base := baseHome
			if strings.HasPrefix(src, env.cfg) {
				base = baseConfig
			}
			rel, err := filepath.Rel(env.basePath(base), filepath.Dir(src))
			if err != nil {
				t.Fatal(err)
			}
			obj := map[string]string{"sess_1": objStep, "sess_f": objFolder, testWF: objLog}[filepath.Base(src)]
			mustAppend(t, env.j, append(rows, env.intent(t, entry, c.n, obj, base, rel, filepath.Base(src)))...)
			env.settle(t)
			if got := phaseOf(t, env.j, entry, c.n); got != c.want {
				t.Errorf("phase = %q, want %q", got, c.want)
			}
			if present(src) != (c.want != opFreed) {
				t.Errorf("source present = %v, want %v", present(src), c.want != opFreed)
			}
		})
	}
	t.Run("a rewritten sidecar", func(t *testing.T) {
		env := newSettleEnv(t)
		entry := testEntry(t, testWF)
		side := filepath.Join(env.sessionsPath, kirocli.CLIDirName, "sess_1.history")
		mustWrite(t, side, "h")
		rows := slices.Concat([]journalRow{beginRun(entry, "b1")}, freedRun(entry), freedStep(entry))
		mustAppend(t, env.j, append(rows, env.intent(t, entry, 2, objSidecar, baseHome, "sessions/cli", "sess_1.history"))...)
		if err := os.WriteFile(side, []byte("longer"), 0o600); err != nil {
			t.Fatal(err)
		}
		env.settle(t)
		if got := phaseOf(t, env.j, entry, 2); got != opBack || !present(side) {
			t.Errorf("phase %q, present %v: want the rewritten sidecar left", got, present(side))
		}
	})
}

func TestSettle_AHoldResolvesOnlyOnceItsTrashNameIsEmpty(t *testing.T) {
	env, entry, _, _, trashA, _ := heldEnv(t, true)
	env.settle(t)
	if got := phaseOf(t, env.j, entry, 1); got != opHeld {
		t.Fatalf("phase = %q, want held", got)
	}
	env.settle(t)
	if got := phaseOf(t, env.j, entry, 1); got != opHeld {
		t.Errorf("phase after a second recovery = %q, want held", got)
	}
	if err := os.RemoveAll(trashA); err != nil {
		t.Fatal(err)
	}
	env.settle(t)
	if got := phaseOf(t, env.j, entry, 1); got != opResolved {
		t.Errorf("phase once a person freed it = %q, want resolved", got)
	}
	// Neither location passed its claim check, so nothing was removed: the entry closes undecided.
	if en, _ := env.j.Entry(entry); en.Closed != opAbandon {
		t.Errorf("closed = %q, want abandon", en.Closed)
	}
}
