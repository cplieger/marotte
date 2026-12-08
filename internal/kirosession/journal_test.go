//go:build linux

package kirosession

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

const testWF = "wf_abc"

func rOf(n int64) json.RawMessage { return json.RawMessage(strconv.FormatInt(n, 10)) }

var rNull = json.RawMessage("null")

func testEntry(t *testing.T, id string) string {
	t.Helper()
	e, err := newEntryName(id)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func beginRun(e string, buckets ...string) journalRow {
	var locs []runLocation
	for _, b := range buckets {
		locs = append(locs, runLocation{Loc: locBucket, Bucket: b, Exec: Exec{NodeID: "exec-" + b}, Claim: claimRecord{Kind: claimOwn}})
	}
	return journalRow{
		E: e, Op: opBegin, Kind: kindRun, WorkflowID: testWF, Locations: locs,
		Steps: []stepRef{{ID: "sess_1", Locs: []int{0}}},
	}
}

func runIntent(e string, n, loc int, bucket string) journalRow {
	return journalRow{
		E: e, Op: opIntent, N: n, Obj: objRun, Loc: &loc, Root: baseHome,
		Src: &srcRecord{Base: baseHome, Dir: "sessions/" + bucket + "/workflows", Name: testWF},
	}
}

func stepIntent(e string, n int, id string) journalRow {
	return journalRow{
		E: e, Op: opIntent, N: n, Obj: objStep, ID: id, Root: baseHome,
		Src: &srcRecord{Base: baseHome, Dir: "sessions/b1", Name: id},
	}
}

func line(t *testing.T, row journalRow) string {
	t.Helper()
	if row.V == 0 {
		row.V = journalVersion
	}
	b, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	return string(b) + "\n"
}

func configRoot(t *testing.T) (*dirHandle, string) {
	t.Helper()
	dir := t.TempDir()
	return openTestRoot(t, dir, kindConfig), dir
}

func openJournal(t *testing.T, config *dirHandle) *removalJournal {
	t.Helper()
	j, err := openRemovalJournal(config, nil)
	if err != nil {
		t.Fatalf("openRemovalJournal: %v", err)
	}
	t.Cleanup(j.Close)
	return j
}

func mustAppend(t *testing.T, j *removalJournal, rows ...journalRow) {
	t.Helper()
	for _, row := range rows {
		if err := j.Append(&row); err != nil {
			t.Fatalf("Append(%s %s): %v", row.Op, row.E, err)
		}
	}
}

func journalBytes(t *testing.T, dir string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, journalName))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// closedRun is a run entry whose one location was removed and whose removal closed at r.
func closedRun(t *testing.T, e string, r json.RawMessage) []journalRow {
	t.Helper()
	return []journalRow{
		beginRun(e, "b1"), runIntent(e, 1, 0, "b1"),
		{E: e, Op: opMoved, N: 1},
		{E: e, Op: opFreeing, N: 1},
		{E: e, Op: opFreed, N: 1},
		{E: e, Op: opDone, R: r},
	}
}

func abandoned(e string, r json.RawMessage) []journalRow {
	return []journalRow{beginRun(e, "b1"), {E: e, Op: opAbandon, R: r}}
}

func TestJournal_RefusesAnInvalidLine(t *testing.T) {
	config, dir := configRoot(t)
	good := testEntry(t, testWF)
	cases := map[string]func(e string) []string{
		"version 2": func(e string) []string {
			row := beginRun(e, "b1")
			row.V = 2
			return []string{line(t, row)}
		},
		"unknown op": func(e string) []string {
			return []string{line(t, beginRun(e, "b1")), line(t, journalRow{E: e, Op: "vanish", N: 1})}
		},
		"id not the entry's prefix": func(e string) []string {
			row := beginRun(e, "b1")
			row.WorkflowID = "wf_other"
			return []string{line(t, row)}
		},
		"dot-dot source": func(e string) []string {
			in := runIntent(e, 1, 0, "b1")
			in.Src.Dir = "sessions/../workflows"
			return []string{line(t, beginRun(e, "b1")), line(t, in)}
		},
		"root outside the three": func(e string) []string {
			in := runIntent(e, 1, 0, "b1")
			in.Root = "/elsewhere"
			return []string{line(t, beginRun(e, "b1")), line(t, in)}
		},
		"duplicate n": func(e string) []string {
			return []string{
				line(t, beginRun(e, "b1")), line(t, runIntent(e, 1, 0, "b1")),
				line(t, stepIntent(e, 1, "sess_1")),
			}
		},
		"unknown field": func(e string) []string {
			return []string{strings.Replace(line(t, beginRun(e, "b1")), `"v":1`, `"v":1,"extra":true`, 1)}
		},
		"held with no reason": func(e string) []string {
			return []string{
				line(t, beginRun(e, "b1")), line(t, runIntent(e, 1, 0, "b1")),
				line(t, journalRow{E: e, Op: opHeld, N: 1}),
			}
		},
		"log identity on a trim": func(e string) []string {
			return []string{line(t, journalRow{E: e, Op: opBegin, Kind: kindTrim, WorkflowID: testWF, Bucket: "b1", Log: &logIdentity{Dev: 1, Ino: 2}})}
		},
		"a step's sidecar named for another session": func(e string) []string {
			in := stepIntent(e, 1, "sess_1")
			in.Sidecars = []sidecarRecord{{Name: "sess_2.history"}}
			return []string{line(t, beginRun(e, "b1")), line(t, in)}
		},
		"a sidecar set on a run intent": func(e string) []string {
			in := runIntent(e, 1, 0, "b1")
			in.Sidecars = []sidecarRecord{{Name: "sess_1.history"}}
			return []string{line(t, beginRun(e, "b1")), line(t, in)}
		},
		"a sidecar intent named for another session": func(e string) []string {
			return []string{line(t, beginRun(e, "b1")), line(t, journalRow{
				E: e, Op: opIntent, N: 1, Obj: objSidecar, ID: "sess_1", Root: baseHome,
				Src: &srcRecord{Base: baseHome, Dir: "sessions/cli", Name: "sess_2.history"},
			})}
		},
		"row before begin": func(e string) []string {
			return []string{line(t, journalRow{E: e, Op: opMoved, N: 1})}
		},
		"stamp with no close": func(e string) []string {
			return []string{line(t, beginRun(e, "b1")), line(t, journalRow{E: e, Op: opStamp, R: rOf(5)})}
		},
		"null stamp": func(e string) []string {
			return append([]string{}, line(t, beginRun(e, "b1")), line(t, journalRow{E: e, Op: opAbandon, R: rNull}),
				line(t, journalRow{E: e, Op: opStamp, R: rNull}))
		},
	}
	var body strings.Builder
	body.WriteString(line(t, beginRun(good, "b1")))
	names := map[string]string{}
	for name, rows := range cases {
		e := testEntry(t, testWF)
		names[name] = e
		for _, l := range rows(e) {
			body.WriteString(l)
		}
	}
	body.WriteString(line(t, runIntent(good, 1, 0, "b1")))
	body.WriteString(`{"v":1,"e":"` + good + `","op":"mov`)
	mustWrite(t, filepath.Join(dir, journalName), body.String())

	j := openJournal(t, config)
	for name, e := range names {
		t.Run(name, func(t *testing.T) {
			got, ok := j.Entry(e)
			if !ok || !got.Bad {
				t.Errorf("entry %s: present %v, bad %v; want a present, unreadable entry", e, ok, ok && got.Bad)
			}
			if err := j.Append(&journalRow{E: e, Op: opAbandon, R: rNull}); !errors.Is(err, errBadRow) {
				t.Errorf("Append to the unreadable entry: err = %v, want errBadRow", err)
			}
		})
	}
	t.Run("good entry", func(t *testing.T) {
		e, _ := j.Entry(good)
		if e.Bad || len(e.Objects) != 1 || e.Objects[1].Phase != opIntent {
			t.Errorf("good entry: bad %v, objects %v; want readable with its intent", e.Bad, e.Objects)
		}
	})
	t.Run("torn last line cut", func(t *testing.T) {
		if got := journalBytes(t, dir); !strings.HasSuffix(got, line(t, runIntent(good, 1, 0, "b1"))) {
			t.Errorf("journal does not end at its last complete line: %q", got[max(0, len(got)-80):])
		}
	})
	t.Run("an unreadable entry is kept by compaction", func(t *testing.T) {
		before := journalBytes(t, dir)
		j.size += journalCompactSize
		if _, err := j.Compact(R(time.Hour*48), true, func(string) bool { return false }); err != nil {
			t.Fatal(err)
		}
		for name, e := range names {
			if !strings.Contains(journalBytes(t, dir), e) {
				t.Errorf("%s: compaction dropped the unreadable entry", name)
			}
		}
		if journalBytes(t, dir) != before {
			t.Errorf("compaction rewrote a journal with only open or unreadable entries")
		}
	})
}

func TestJournal_UnreadableRemovesNothing(t *testing.T) {
	t.Run("a line naming no removal", func(t *testing.T) {
		config, dir := configRoot(t)
		mustWrite(t, filepath.Join(dir, journalName), `{"v":1,"e":"../x","op":"begin"}`+"\n")
		if _, err := openRemovalJournal(config, nil); !errors.Is(err, ErrJournalUnread) {
			t.Errorf("openRemovalJournal: err = %v, want ErrJournalUnread", err)
		}
	})
	t.Run("a line that is not json", func(t *testing.T) {
		config, dir := configRoot(t)
		mustWrite(t, filepath.Join(dir, journalName), "garbage\n")
		if _, err := openRemovalJournal(config, nil); !errors.Is(err, ErrJournalUnread) {
			t.Errorf("openRemovalJournal: err = %v, want ErrJournalUnread", err)
		}
	})
	t.Run("a symlinked journal", func(t *testing.T) {
		config, dir := configRoot(t)
		mustWrite(t, filepath.Join(dir, "elsewhere"), "")
		if err := os.Symlink("elsewhere", filepath.Join(dir, journalName)); err != nil {
			t.Fatal(err)
		}
		if _, err := openRemovalJournal(config, nil); !errors.Is(err, ErrJournalUnread) {
			t.Errorf("openRemovalJournal: err = %v, want ErrJournalUnread", err)
		}
	})
	t.Run("a journal others can read", func(t *testing.T) {
		config, dir := configRoot(t)
		mustWrite(t, filepath.Join(dir, journalName), "")
		if err := os.Chmod(filepath.Join(dir, journalName), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := openRemovalJournal(config, nil); !errors.Is(err, ErrJournalUnread) {
			t.Errorf("openRemovalJournal: err = %v, want ErrJournalUnread", err)
		}
	})
	t.Run("never renamed aside", func(t *testing.T) {
		config, dir := configRoot(t)
		mustWrite(t, filepath.Join(dir, journalName), "garbage\n")
		_, _ = openRemovalJournal(config, nil)
		if got := journalBytes(t, dir); got != "garbage\n" {
			t.Errorf("the unreadable journal changed: %q", got)
		}
	})
}

// TestJournal_AFailedAppendCommitsNothing: a row is in effect only once it is durable, and a failed append stops
// every later row it was to allow.
func TestJournal_AFailedAppendCommitsNothing(t *testing.T) {
	t.Run("a failed sync", func(t *testing.T) {
		config, _ := configRoot(t)
		j := openJournal(t, config)
		e := testEntry(t, testWF)
		mustAppend(t, j, beginRun(e, "b1"))
		prev := fsync
		fsync = func(int) error { return unix.EIO }
		err := j.Append(new(runIntent(e, 1, 0, "b1")))
		fsync = prev
		if !errors.Is(err, ErrJournalUnread) {
			t.Errorf("Append with a failed sync: err = %v, want ErrJournalUnread", err)
		}
		if got, _ := j.Entry(e); len(got.Objects) != 0 {
			t.Errorf("the unsynced intent is recorded: %v", got.Objects)
		}
		if err := j.Append(&journalRow{E: e, Op: opAbandon, R: rNull}); !errors.Is(err, ErrJournalUnread) {
			t.Errorf("Append after the failure: err = %v, want ErrJournalUnread", err)
		}
	})
	t.Run("a refused row writes nothing", func(t *testing.T) {
		config, dir := configRoot(t)
		j := openJournal(t, config)
		e := testEntry(t, testWF)
		mustAppend(t, j, beginRun(e, "b1"))
		before := journalBytes(t, dir)
		for name, row := range map[string]journalRow{
			"moved of no intent":  {E: e, Op: opMoved, N: 4},
			"intent of no source": {E: e, Op: opIntent, N: 1, Obj: objRun},
			"unknown entry":       {E: testEntry(t, testWF), Op: opMoved, N: 1},
		} {
			if err := j.Append(&row); !errors.Is(err, errBadRow) {
				t.Errorf("%s: err = %v, want errBadRow", name, err)
			}
		}
		if got := journalBytes(t, dir); got != before {
			t.Errorf("refused rows reached the disk: %q", got[len(before):])
		}
		if err := j.Err(); err != nil {
			t.Errorf("a refused row closed the journal: %v", err)
		}
	})
}

func TestJournal_ATornTailIsCutBeforeTheNextAppend(t *testing.T) {
	config, dir := configRoot(t)
	e := testEntry(t, testWF)
	full := line(t, beginRun(e, "b1")) + line(t, runIntent(e, 1, 0, "b1"))
	torn := line(t, journalRow{E: e, Op: opMoved, N: 1})
	mustWrite(t, filepath.Join(dir, journalName), full+torn[:len(torn)/2])

	j, err := openRemovalJournal(config, nil)
	if err != nil {
		t.Fatal(err)
	}
	mustAppend(t, j, journalRow{E: e, Op: opMoved, N: 1})
	j.Close()
	if got := journalBytes(t, dir); got != full+torn {
		t.Errorf("journal after the cut and one append:\n%q\nwant\n%q", got, full+torn)
	}

	j = openJournal(t, config)
	got, _ := j.Entry(e)
	if got.Bad || got.Closed != "" || got.Objects[1].Phase != opMoved {
		t.Errorf("after a second restart: bad %v, closed %q, phase %q; want an open entry at moved",
			got.Bad, got.Closed, got.Objects[1].Phase)
	}
}

func TestJournal_CompactsOnlyClosedEntries(t *testing.T) {
	day := R(24 * time.Hour)
	keepNone := func(string) bool { return false }

	t.Run("an open entry holds back the TTL compaction", func(t *testing.T) {
		config, dir := configRoot(t)
		j := openJournal(t, config)
		old, open := testEntry(t, testWF), testEntry(t, testWF)
		mustAppend(t, j, abandoned(old, rOf(0))...)
		mustAppend(t, j, beginRun(open, "b1"))
		before := journalBytes(t, dir)
		if did, err := j.Compact(3*day, true, keepNone); did || err != nil {
			t.Errorf("Compact = %v, %v; want nothing done", did, err)
		}
		if journalBytes(t, dir) != before {
			t.Errorf("the journal changed")
		}
	})
	t.Run("every entry closed and aged", func(t *testing.T) {
		config, dir := configRoot(t)
		j := openJournal(t, config)
		gone, kept := testEntry(t, testWF), testEntry(t, testWF)
		mustAppend(t, j, closedRun(t, gone, rOf(0))...)
		mustAppend(t, j, closedRun(t, kept, rOf(0))...)
		before := journalBytes(t, dir)
		if did, err := j.Compact(2*day, true, func(string) bool { return true }); did || err != nil {
			t.Errorf("Compact with both facts still needed = %v, %v; want nothing done", did, err)
		}
		if journalBytes(t, dir) != before {
			t.Errorf("a compaction that dropped nothing changed the journal")
		}
		did, err := j.Compact(2*day, true, keepNone)
		if !did || err != nil {
			t.Fatalf("Compact = %v, %v; want done", did, err)
		}
		if got := journalBytes(t, dir); got != "" {
			t.Errorf("aged closed entries kept: %q", got)
		}
	})
	t.Run("a null close never ages until its stamp", func(t *testing.T) {
		config, _ := configRoot(t)
		j := openJournal(t, config)
		e, dated := testEntry(t, testWF), testEntry(t, testWF)
		mustAppend(t, j, abandoned(e, rNull)...)
		mustAppend(t, j, closedRun(t, dated, rOf(int64(9*day)))...)
		if did, _ := j.Compact(100*day, true, func(string) bool { return true }); did {
			t.Errorf("an entry with only a null r was compacted")
		}
		if err := j.Stamp(10 * day); err != nil {
			t.Fatal(err)
		}
		if err := j.Stamp(11 * day); err != nil {
			t.Fatal(err)
		}
		got, _ := j.Entry(e)
		if !got.Stamped || got.r != 10*day {
			t.Errorf("stamped %v at %d; want one stamp at %d", got.Stamped, got.r, 10*day)
		}
		if d, _ := j.Entry(dated); d.Stamped || d.r != 9*day {
			t.Errorf("an entry closed with an r was stamped %v, dated %d; want unstamped at %d", d.Stamped, d.r, 9*day)
		}
		if did, _ := j.Compact(10*day+day/2, true, keepNone); did {
			t.Errorf("compacted half a TTL after the stamp")
		}
		if did, err := j.Compact(11*day, true, keepNone); !did || err != nil {
			t.Errorf("Compact a TTL after the stamp = %v, %v; want done", did, err)
		}
		if _, ok := j.Entry(e); ok {
			t.Errorf("the stamped entry outlived its TTL")
		}
	})
	t.Run("no computable R ages nothing", func(t *testing.T) {
		config, _ := configRoot(t)
		j := openJournal(t, config)
		mustAppend(t, j, abandoned(testEntry(t, testWF), rOf(0))...)
		if did, _ := j.Compact(0, false, keepNone); did {
			t.Errorf("compacted with no computable R")
		}
	})
	t.Run("over the size bound", func(t *testing.T) {
		config, dir := configRoot(t)
		open, young, kept := testEntry(t, testWF), testEntry(t, testWF), testEntry(t, "wf_kept")
		var body strings.Builder
		for body.Len() <= journalCompactSize {
			for _, row := range closedRun(t, testEntry(t, testWF), rOf(0)) {
				body.WriteString(line(t, row))
			}
		}
		for _, row := range closedRun(t, young, rOf(int64(3*day))) {
			body.WriteString(line(t, row))
		}
		keptRows := closedRun(t, kept, rOf(0))
		keptRows[0].WorkflowID = "wf_kept"
		keptRows[1].Src.Name = "wf_kept"
		for _, row := range keptRows {
			body.WriteString(line(t, row))
		}
		body.WriteString(line(t, beginRun(open, "b1")))
		mustWrite(t, filepath.Join(dir, journalName), body.String())
		j := openJournal(t, config)
		did, err := j.Compact(3*day+day/2, true, func(id string) bool { return id == "wf_kept" })
		if !did || err != nil {
			t.Fatalf("Compact = %v, %v; want done", did, err)
		}
		got := journalBytes(t, dir)
		if len(got) > 4096 {
			t.Errorf("journal still %d bytes", len(got))
		}
		for name, e := range map[string]string{"open": open, "young": young, "kept by a copy": kept} {
			if _, ok := j.Entry(e); !ok || !strings.Contains(got, e) {
				t.Errorf("%s entry dropped", name)
			}
		}
		if facts := j.Removed("wf_kept"); len(facts) != 1 {
			t.Errorf("Removed(wf_kept) = %v; want its one fact", facts)
		}
	})
}

func TestJournal_AppendAfterCompactionIsRead(t *testing.T) {
	config, _ := configRoot(t)
	j, err := openRemovalJournal(config, nil)
	if err != nil {
		t.Fatal(err)
	}
	mustAppend(t, j, abandoned(testEntry(t, testWF), rOf(0))...)
	if did, err := j.Compact(R(48*time.Hour), true, func(string) bool { return false }); !did || err != nil {
		t.Fatalf("Compact = %v, %v", did, err)
	}
	e := testEntry(t, testWF)
	mustAppend(t, j, beginRun(e, "b1"), runIntent(e, 1, 0, "b1"), journalRow{E: e, Op: opMoved, N: 1})
	j.Close()

	fresh := openJournal(t, config)
	got, ok := fresh.Entry(e)
	if !ok || got.Objects[1] == nil || got.Objects[1].Phase != opMoved {
		t.Fatalf("a fresh read lost the rows appended after compaction: %v", got)
	}
	if facts := fresh.Removed(testWF); len(facts) != 1 || facts[0].Loc.Exec.NodeID != "exec-b1" {
		t.Errorf("Removed = %v; want the moved location's fact", facts)
	}
}

func TestJournal_ALeftoverNextDoesNotBlockCompaction(t *testing.T) {
	config, dir := configRoot(t)
	j := openJournal(t, config)
	open := testEntry(t, testWF)
	mustAppend(t, j, abandoned(testEntry(t, testWF), rOf(0))...)
	mustAppend(t, j, beginRun(open, "b1"))
	mustWrite(t, filepath.Join(dir, journalName+nextSuffix), "junk that is never read")
	big := strings.Repeat("x", journalCompactSize)
	j.size += len(big) // the size trigger, without writing a megabyte
	did, err := j.Compact(R(time.Hour), true, func(string) bool { return false })
	if !did || err != nil {
		t.Fatalf("Compact with a leftover .next = %v, %v", did, err)
	}
	if got := journalBytes(t, dir); got != line(t, beginRun(open, "b1")) {
		t.Errorf("journal after compaction: %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, journalName+nextSuffix)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the .next stage is left: %v", err)
	}
}

func TestJournal_AFailedReopenRemovesNothing(t *testing.T) {
	config, _ := configRoot(t)
	j, err := openRemovalJournal(config, nil)
	if err != nil {
		t.Fatal(err)
	}
	open := testEntry(t, testWF)
	mustAppend(t, j, abandoned(testEntry(t, testWF), rOf(0))...)
	mustAppend(t, j, beginRun(open, "b1"))
	j.size += journalCompactSize
	prev := reopenAppend
	reopenAppend = func(*dirHandle, string, bool) (appender, error) { return appender{}, unix.EIO }
	_, err = j.Compact(R(time.Hour), true, func(string) bool { return false })
	reopenAppend = prev
	if !errors.Is(err, ErrJournalUnread) {
		t.Fatalf("Compact with a failed reopen: err = %v, want ErrJournalUnread", err)
	}
	if err := j.Append(&journalRow{E: open, Op: opAbandon, R: rNull}); !errors.Is(err, ErrJournalUnread) {
		t.Errorf("Append after the failed reopen: err = %v, want ErrJournalUnread", err)
	}
	fresh := openJournal(t, config)
	if got, ok := fresh.Entry(open); !ok || got.Closed != "" {
		t.Errorf("the open entry after a fresh read: present %v; want present and open", ok)
	}
}

func TestJournal_ReopenRefusesAnotherInode(t *testing.T) {
	config, _ := configRoot(t)
	j, err := openRemovalJournal(config, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(j.Close)
	mustAppend(t, j, abandoned(testEntry(t, testWF), rOf(0))...)
	prev := reopenAppend
	reopenAppend = func(dir *dirHandle, name string, create bool) (appender, error) {
		if err := replacePrivate(dir, journalName, nil); err != nil {
			return appender{}, err
		}
		return openAppendPrivate(dir, name, create)
	}
	_, err = j.Compact(R(48*time.Hour), true, func(string) bool { return false })
	reopenAppend = prev
	if !errors.Is(err, ErrJournalUnread) || !errors.Is(err, errLost) {
		t.Errorf("Compact onto a replaced name: err = %v, want ErrJournalUnread and errLost", err)
	}
	if err := j.Append(new(beginRun(testEntry(t, testWF), "b1"))); !errors.Is(err, ErrJournalUnread) {
		t.Errorf("Append after the refused reopen: err = %v, want ErrJournalUnread", err)
	}
}

func TestJournal_AHeldObjectSurvivesCompaction(t *testing.T) {
	config, dir := configRoot(t)
	j, err := openRemovalJournal(config, nil)
	if err != nil {
		t.Fatal(err)
	}
	e := testEntry(t, testWF)
	mustAppend(t, j, beginRun(e, "b1"), runIntent(e, 1, 0, "b1"), journalRow{E: e, Op: opHeld, N: 1, Why: "source taken"})
	mustAppend(t, j, abandoned(testEntry(t, testWF), rOf(0))...)
	if err := j.Append(&journalRow{E: e, Op: opDone, R: rOf(1)}); !errors.Is(err, errBadRow) {
		t.Errorf("done while an object is held: err = %v, want errBadRow", err)
	}
	keepNone := func(string) bool { return false }
	if did, _ := j.Compact(R(48*time.Hour), true, keepNone); did {
		t.Errorf("the TTL trigger compacted while an entry is held open")
	}
	j.size += journalCompactSize
	if did, err := j.Compact(R(48*time.Hour), true, keepNone); !did || err != nil {
		t.Fatalf("size-triggered Compact = %v, %v", did, err)
	}
	j.Close()

	j = openJournal(t, config)
	got, ok := j.Entry(e)
	if !ok || got.Objects[1].Phase != opHeld || got.Objects[1].Why != "source taken" {
		t.Fatalf("after compaction and a restart the held object is %v", got)
	}
	if !bytes.Contains([]byte(journalBytes(t, dir)), []byte(`"src":{"base":"home","dir":"sessions/b1/workflows"`)) {
		t.Errorf("the held object's source identity is gone from the journal")
	}
	mustAppend(t, j, journalRow{E: e, Op: opResolved, N: 1}, journalRow{E: e, Op: opDone, R: rOf(1)})
}

func TestJournal_RemovedNamesEachDecidedLocation(t *testing.T) {
	config, _ := configRoot(t)
	j := openJournal(t, config)
	e := testEntry(t, testWF)
	mustAppend(t, j, beginRun(e, "b1", "b2"), runIntent(e, 1, 0, "b1"), runIntent(e, 2, 1, "b2"),
		journalRow{E: e, Op: opMoved, N: 1}, journalRow{E: e, Op: opBack, N: 2})
	facts := j.Removed(testWF)
	if len(facts) != 1 || facts[0].Loc.Bucket != "b1" || facts[0].Loc.Exec.NodeID != "exec-b1" {
		t.Errorf("Removed = %+v; want only the moved b1 location", facts)
	}
	if got := j.Removed("wf_other"); len(got) != 0 {
		t.Errorf("Removed(another id) = %v", got)
	}
	undecided := testEntry(t, testWF)
	mustAppend(t, j, beginRun(undecided, "b1"), runIntent(undecided, 1, 0, "b1"))
	if got := len(j.RemovedFacts()); got != 1 {
		t.Errorf("RemovedFacts counts %d; an intent alone is no removal", got)
	}
}

func TestJournal_EntryNames(t *testing.T) {
	for name, tc := range map[string]struct {
		in string
		ok bool
	}{
		"workflow":     {"wf_ab-1700000000000000000-0a1b2c3d", true},
		"session":      {"sess_ab-17-deadbeef", true},
		"short suffix": {"wf_ab-17-0a1b2c", false},
		"upper hex":    {"wf_ab-17-0A1B2C3D", false},
		"no nanos":     {"wf_ab--0a1b2c3d", false},
		"bare id":      {"wf_ab", false},
		"dot-dot":      {"..-17-0a1b2c3d", false},
		"v2 file stem": {"abc-17-0a1b2c3d", true},
		"stem with \\": {`a\b-17-0a1b2c3d`, false},
	} {
		t.Run(name, func(t *testing.T) {
			if _, ok := entryID(tc.in); ok != tc.ok {
				t.Errorf("entryID(%q) ok = %v, want %v", tc.in, ok, tc.ok)
			}
		})
	}
	t.Run("NextN never reuses an index", func(t *testing.T) {
		config, _ := configRoot(t)
		j := openJournal(t, config)
		e := testEntry(t, testWF)
		mustAppend(t, j, beginRun(e, "b1"), runIntent(e, 1, 0, "b1"),
			journalRow{E: e, Op: opStage, N: 3, Root: baseHome, Name: e + ".claim-3", SHA256: strings.Repeat("0", 64)})
		got, _ := j.Entry(e)
		if n := got.NextN(); n != 4 {
			t.Errorf("NextN = %d, want 4", n)
		}
	})
}
