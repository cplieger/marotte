package store

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/sqlitestore/storetest"
	"github.com/cplieger/marotte/internal/marotte"
)

func open(t *testing.T, configDir string) *DB {
	t.Helper()
	d, err := Open(t.Context(), configDir, "test")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = d.Close(context.Background()) })
	return d
}

func line(turn string, seq uint64, text string) *Line {
	return &Line{Turn: turn, Seq: seq, Kind: "text", Entry: fmt.Sprintf("%s:%d", turn, seq), JSON: fmt.Appendf(nil, `{"ts":%d,"text":%q}`, 1000+seq, text)}
}

func chat(t *testing.T, d *DB, id string) *Log {
	t.Helper()
	if err := d.PutHead(t.Context(), id, 1, []byte(`{"id":"`+id+`"}`)); err != nil {
		t.Fatalf("PutHead: %v", err)
	}
	return d.Log(LogKey{Kind: ChatLog, Owner: id})
}

func add(t *testing.T, l *Log, lines ...*Line) (ids []int64) {
	t.Helper()
	for _, line := range lines {
		id, err := l.Append(t.Context(), line)
		if err != nil {
			t.Fatalf("Append(%s:%d): %v", line.Turn, line.Seq, err)
		}
		ids = append(ids, id)
	}
	return ids
}

func texts(t *testing.T, l *Log) (out []string, rewrite int64) {
	t.Helper()
	rewrite, err := l.Scan(t.Context(), func(r Row) error { out = append(out, string(r.JSON)); return nil })
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	return out, rewrite
}

func want(lines ...*Line) (out []string) {
	for _, l := range lines {
		out = append(out, string(l.JSON))
	}
	return out
}

func TestSchema(t *testing.T) {
	storetest.Rules(t, chatsPart)
	d := open(t, t.TempDir())
	storetest.Schema(t, d.chats.db, "testdata/schema.sql")
	storetest.Queries(t, d.chats.db, ".")
	storetest.NoScan(t, d.chats.db, "entries", `select id, turn, line from entries where log = ? order by id`)
	storetest.NoScan(t, d.chats.db, "entries", `
select id, turn, line from entries
where log = ? and turn in (select value from json_each(?)) and seq >= ? and id <= ? order by id`)
	storetest.NoScan(t, d.chats.db, "entries", `delete from entries where id in (select id from entries where log = ? limit ?)`)
	storetest.NoScan(t, d.chats.db, "entries", `delete from entries where log = ? and turn in (select value from json_each(?))`)
}

// The tabs that kept a chat so far do not come along into the file, so an old chat is not to go right after the update.
func TestOpen_EveryChatOfTheFirstVersionCountsAsUsedAtTheUpdate(t *testing.T) {
	dir := t.TempDir()
	first := chatsPart
	first.Steps, first.NoBackup, first.NotBack = first.Steps[:1], nil, nil
	set, err := sqlitestore.Create(t.Context(), sqlitestore.Config{
		Dir: filepath.Join(dir, DirName), Version: "test", Files: []sqlitestore.File{{Name: ChatsFile, Parts: []sqlitestore.Part{first}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	old, err := set.DB(ChatsFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(old.Save(t.Context(), func(ctx context.Context, tx *sqlitestore.Tx) error {
		_, err := tx.ExecContext(ctx, `insert into chats(id, head, updated_at) values('c-1', '{}', 1)`)
		return err
	}), set.Close(t.Context())); err != nil {
		t.Fatal(err)
	}

	k, found, err := open(t, dir).Keeper(t.Context(), "c-1")

	if err != nil || !found || time.Since(time.UnixMilli(k.LastUse)) > time.Minute {
		t.Errorf("Keeper = %+v, %v, %v; want a use of just now", k, found, err)
	}
}

func TestHeads(t *testing.T) {
	d := open(t, t.TempDir())
	for id, at := range map[string]int64{"c-old": 1, "c-new": 3, "c-mid": 2} {
		if err := d.PutHead(t.Context(), id, at, []byte(`{"id":"`+id+`"}`)); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.PutHead(t.Context(), "c-old", 4, []byte(`{"id":"c-old","name":"used again"}`)); err != nil {
		t.Fatal(err)
	}
	heads, err := d.Heads(t.Context())
	var ids []string
	for _, h := range heads {
		ids = append(ids, h.ID)
	}
	if err != nil || !slices.Equal(ids, []string{"c-old", "c-new", "c-mid"}) {
		t.Errorf("Heads() = %v, %v; want the one used last in front", ids, err)
	}
	if head, found, err := d.Head(t.Context(), "c-old"); err != nil || !found || string(head) != `{"id":"c-old","name":"used again"}` {
		t.Errorf("Head() = %s, %v, %v", head, found, err)
	}
	if _, found, err := d.Head(t.Context(), "c-none"); err != nil || found {
		t.Errorf("Head of no chat = %v, %v; want not found and no error", found, err)
	}
	if err := d.PutHead(t.Context(), "c-bad", 1, []byte(`{`)); err == nil {
		t.Error("a head that is no JSON was saved")
	}
}

func TestLog_AppendScanAndReplace(t *testing.T) {
	d := open(t, t.TempDir())
	l := chat(t, d, "c-1")
	other := chat(t, d, "c-2")
	a, b, c := line("t-1", 0, "a"), line("t-1", 1, "b"), line("t-2", 0, "c")
	add(t, l, a, b, c)
	add(t, other, line("t-1", 0, "other"))

	if got, _ := texts(t, l); !slices.Equal(got, want(a, b, c)) {
		t.Errorf("Scan = %v, want the lines in their order", got)
	}
	if _, err := l.Append(t.Context(), line("t-1", 1, "twice")); err == nil {
		t.Error("a second line with the same seq of a turn was saved")
	}
	x, y := line("t-2", 0, "x"), line("t-3", 0, "y")
	if err := l.Replace(t.Context(), []string{"t-2"}, []Line{*x, *y}); err != nil {
		t.Fatalf("Replace: %v", err)
	}
	got, rewrite := texts(t, l)
	if !slices.Equal(got, want(a, b, x, y)) || rewrite != 1 {
		t.Errorf("after Replace = %v, rewrite %d; want the turn replaced and counted", got, rewrite)
	}
	if err := l.Replace(t.Context(), []string{"t-2"}, []Line{*x, *x}); err == nil {
		t.Error("Replace with two equal lines saved")
	}
	if got, _ := texts(t, l); !slices.Equal(got, want(a, b, x, y)) {
		t.Errorf("after a refused Replace = %v, want the log as it was", got)
	}
	if got, _ := texts(t, other); len(got) != 1 {
		t.Errorf("another chat's log = %v, want it untouched", got)
	}
}

func TestLog_ReadsARangeOfItsMoment(t *testing.T) {
	d := open(t, t.TempDir())
	l := chat(t, d, "c-1")
	call := line("t-1", 1, "call")
	call.Kind, call.Entry = "tool_call", "tc-1"
	first, result, second := line("t-1", 0, "open"), line("t-1", 2, "result"), line("t-2", 0, "second")
	ids := add(t, l, first, call, second, result)
	g := &Range{Turns: []string{"t-1"}, FromSeq: 2, UpTo: ids[3]}
	add(t, l, line("t-1", 3, "later"))

	rows, err := l.Read(t.Context(), g)
	if err != nil || len(rows) != 1 || string(rows[0].JSON) != string(result.JSON) {
		t.Errorf("Read = %v, %v; want the one line of the turn from seq 2, without the later one", rows, err)
	}
	if rows, err := l.Read(t.Context(), &Range{Turns: g.Turns, FromSeq: math.MaxUint64, UpTo: g.UpTo}); err != nil || len(rows) != 0 {
		t.Errorf("Read from the largest seq = %v, %v; want nothing", rows, err)
	}
	below, err := l.Below(t.Context(), g, "tool_call", []string{"tc-1"})
	if err != nil || len(below) != 1 || below[0].ID != ids[1] {
		t.Errorf("Below = %v, %v; want the call", below, err)
	}
	if err := l.Replace(t.Context(), []string{"t-1", "t-2"}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Read(t.Context(), g); !errors.Is(err, ErrRewritten) {
		t.Errorf("Read after a rewrite = %v, want ErrRewritten", err)
	}
}

func dropChat(ctx context.Context, d *DB, id string) (found bool, err error) {
	err = d.Save(ctx, func(ctx context.Context, c *Change) error {
		found, err = c.DropChat(ctx, id)
		return err
	})
	return found, err
}

func TestDropChat_TakesItsLogsAndNothingBringsThemBack(t *testing.T) {
	d := open(t, t.TempDir())
	l := chat(t, d, "c-1")
	kept := chat(t, d, "c-2")
	add(t, l, line("t-1", 0, "a"))
	add(t, kept, line("t-1", 0, "kept"))
	if err := d.PutChild(t.Context(), "c-1", "sess_a", []byte(`{"session":"sess_a"}`), ""); err != nil {
		t.Fatal(err)
	}
	child := d.Log(LogKey{Kind: ChildLog, Owner: "c-1", Session: "sess_a"})
	for i := range uint64(2*sweepRows + 1) {
		if i%500 == 0 || i > 2*sweepRows-2 {
			add(t, child, line("t-1", i, "child"))
		}
	}

	if found, err := dropChat(t.Context(), d, "c-1"); err != nil || !found {
		t.Fatalf("DropChat = %v, %v", found, err)
	}
	if _, err := l.Append(t.Context(), line("t-1", 1, "late")); !errors.Is(err, ErrNoChat) {
		t.Errorf("a late line = %v, want ErrNoChat", err)
	}
	if err := d.PutChild(t.Context(), "c-1", "sess_b", []byte(`{}`), ""); !errors.Is(err, ErrNoChat) {
		t.Errorf("a late sub-agent = %v, want ErrNoChat", err)
	}
	if got, _ := texts(t, l); len(got) != 0 {
		t.Errorf("the deleted chat's log = %v, want nothing", got)
	}
	if found, err := dropChat(t.Context(), d, "c-1"); err != nil || found {
		t.Errorf("a second DropChat = %v, %v; want not found", found, err)
	}
	// A chat made anew with the id begins empty, whether the old rows are gone yet or not.
	again := chat(t, d, "c-1")
	add(t, again, line("t-1", 0, "again"))
	for {
		more, err := d.sweep(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if !more {
			break
		}
	}
	if got, _ := texts(t, again); !slices.Equal(got, want(line("t-1", 0, "again"))) {
		t.Errorf("the new chat's log = %v", got)
	}
	if got := count(t, d, `select count(*) from entries`); got != 2 {
		t.Errorf("%d entries are left, want the new chat's and the kept one's", got)
	}
	if got := count(t, d, `select count(*) from logs`); got != 2 {
		t.Errorf("%d logs are left, want 2", got)
	}
}

func count(t *testing.T, d *DB, query string) (n int64) {
	t.Helper()
	if err := d.read(t.Context(), func(ctx context.Context, tx *sqlitestore.Tx) (err error) {
		n, _, err = one(ctx, tx, query)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestRunLogs(t *testing.T) {
	d := open(t, t.TempDir())
	run := d.Log(LogKey{Kind: RunLog, Owner: "wf_1"})
	if there, err := run.Exists(t.Context()); err != nil || there {
		t.Errorf("Exists before the first line = %v, %v", there, err)
	}
	add(t, run, line("t-1", 0, "a"), line("t-1", 5, "b"))
	ids, err := d.RunIDs(t.Context())
	if err != nil || len(ids) != 1 || ids["wf_1"] != 1005 {
		t.Errorf("RunIDs = %v, %v; want wf_1 with its last line's time", ids, err)
	}
	if found, err := d.DropRun(t.Context(), "wf_1"); err != nil || !found {
		t.Errorf("DropRun = %v, %v", found, err)
	}
	if there, err := run.Exists(t.Context()); err != nil || there {
		t.Errorf("Exists after DropRun = %v, %v", there, err)
	}
}

func TestChildren_InTheOrderTheyWereMade(t *testing.T) {
	d := open(t, t.TempDir())
	chat(t, d, "c-1")
	for _, s := range []string{"sess_b", "sess_a", "sess_b"} {
		if err := d.PutChild(t.Context(), "c-1", s, []byte(`{"session":"`+s+`"}`), ""); err != nil {
			t.Fatal(err)
		}
	}
	children, err := d.Children(t.Context(), "c-1")
	if err != nil || len(children) != 2 || children[0].Session != "sess_b" || children[1].Session != "sess_a" {
		t.Errorf("Children = %v, %v; want sess_b then sess_a", children, err)
	}
}

func TestRun_DeletesWhatAStopLeft(t *testing.T) {
	dir := t.TempDir()
	d := open(t, dir)
	add(t, chat(t, d, "c-1"), line("t-1", 0, "a"))
	if _, err := dropChat(t.Context(), d, "c-1"); err != nil {
		t.Fatal(err)
	}
	if err := d.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	d = open(t, dir)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); d.Run(ctx) }()
	for deadline := time.Now().Add(10 * time.Second); count(t, d, `select count(*) from logs`) != 0; {
		if time.Now().After(deadline) {
			t.Fatal("the deleted chat's rows are still there")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
}

// A save whose end nobody knows is looked up after the file was opened again, and runs once more when it is not there.
func TestSave_AnUnknownEndIsLookedUp(t *testing.T) {
	for name, tc := range map[string]struct {
		end  bool
		save func(d *DB, l *Log) error
	}{
		"a line that arrived":     {storetest.Stored, func(_ *DB, l *Log) error { _, err := l.Append(context.Background(), line("t-1", 1, "b")); return err }},
		"a line that was lost":    {storetest.Lost, func(_ *DB, l *Log) error { _, err := l.Append(context.Background(), line("t-1", 1, "b")); return err }},
		"a head that arrived":     {storetest.Stored, func(d *DB, _ *Log) error { return d.PutHead(context.Background(), "c-1", 9, []byte(`{"n":2}`)) }},
		"a head that was lost":    {storetest.Lost, func(d *DB, _ *Log) error { return d.PutHead(context.Background(), "c-1", 9, []byte(`{"n":2}`)) }},
		"a deletion that arrived": {storetest.Stored, func(d *DB, _ *Log) error { _, err := dropChat(context.Background(), d, "c-1"); return err }},
		"a deletion that was lost": {storetest.Lost, func(d *DB, _ *Log) error {
			_, err := dropChat(context.Background(), d, "c-1")
			return err
		}},
		"a rewrite that arrived": {storetest.Stored, func(_ *DB, l *Log) error {
			return l.Replace(context.Background(), []string{"t-1", "t-9"}, []Line{*line("t-9", 0, "z")})
		}},
		"a rewrite that was lost": {storetest.Lost, func(_ *DB, l *Log) error {
			return l.Replace(context.Background(), []string{"t-1", "t-9"}, []Line{*line("t-9", 0, "z")})
		}},
		"a child that arrived":  {storetest.Stored, func(d *DB, _ *Log) error { return d.PutChild(context.Background(), "c-1", "sess_a", []byte(`{}`), "") }},
		"a child that was lost": {storetest.Lost, func(d *DB, _ *Log) error { return d.PutChild(context.Background(), "c-1", "sess_a", []byte(`{}`), "") }},
	} {
		t.Run(name, func(t *testing.T) {
			d := open(t, t.TempDir())
			l := chat(t, d, "c-1")
			add(t, l, line("t-1", 0, "a"))
			storetest.LoseTrack(t, d.chats.db, tc.end)

			if err := tc.save(d, l); err != nil {
				t.Errorf("the save = %v", err)
			}
			if err := tc.save(d, l); strings.HasPrefix(name, "a line") != (err != nil) {
				t.Errorf("the same save again = %v, want only a line refused: it is there once", err)
			}
			if err := d.PutHead(t.Context(), "c-2", 1, []byte(`{}`)); err != nil {
				t.Errorf("a save afterwards = %v", err)
			}
		})
	}
}

// The save of a turn's items runs again after it was lost, and leaves none of them out.
func TestIndex_ALostSaveRunsAgainWhole(t *testing.T) {
	d := open(t, t.TempDir())
	l := chat(t, d, "c-1")
	closer := line("t-1", 1, "b")
	closer.Kind = "turn_close"
	add(t, l, line("t-1", 0, "a"), closer)
	turn, _, err := d.NextStale(t.Context(), 0)
	if err != nil || turn == nil {
		t.Fatalf("NextStale = %v, %v", turn, err)
	}
	storetest.LoseTrack(t, d.chats.db, storetest.Lost)

	if err := d.Index(t.Context(), turn, []Item{{Text: "alpha"}, {Text: "bravo"}}, nil); err != nil {
		t.Fatalf("Index: %v", err)
	}
	for _, word := range []string{"alpha", "bravo"} {
		found, err := d.Search(t.Context(), []string{`"` + word + `"`}, HooksShown)
		if err != nil || found["c-1"] == nil || len(found["c-1"].Hits) != 1 {
			t.Errorf("Search(%s) = %+v, %v; want the turn", word, found["c-1"], err)
		}
	}
}

// A save that waited behind one whose end is unknown never ran, so nobody may say it was lost.
func TestSave_OneBehindALostOneRunsOnTheFileOpenedAgain(t *testing.T) {
	d := open(t, t.TempDir())
	l := chat(t, d, "c-1")
	storetest.LoseTrack(t, d.chats.db, storetest.Stored)
	if err := d.chats.db.Save(t.Context(), func(context.Context, *sqlitestore.Tx) error { return nil }); !errors.Is(err, sqlitestore.ErrUnknown) {
		t.Fatalf("Setup: the lost save = %v", err)
	}

	if _, err := l.Append(t.Context(), line("t-1", 0, "a")); err != nil {
		t.Errorf("the save behind it = %v", err)
	}
	if got, _ := texts(t, l); len(got) != 1 {
		t.Errorf("the log = %v, want the line once", got)
	}
}

// The second run of a save that first only waited can lose track too: then it is looked up like any other.
func TestSave_ASecondRunWhoseEndIsUnknownIsLookedUp(t *testing.T) {
	d := open(t, t.TempDir())
	storetest.LoseTrack(t, d.chats.db, storetest.Stored)
	if err := d.chats.db.Save(t.Context(), func(context.Context, *sqlitestore.Tx) error { return nil }); !errors.Is(err, sqlitestore.ErrUnknown) {
		t.Fatalf("Setup: the lost save = %v", err)
	}
	runs := 0

	err := d.save(t.Context(), func(context.Context, *sqlitestore.Tx) error {
		runs++
		storetest.LoseTrack(t, d.chats.db, storetest.Stored)
		return nil
	})

	if err != nil || runs != 1 {
		t.Errorf("save = %v after %d runs, want nil after 1", err, runs)
	}
}

// A file that cannot tell how a save ended leaves marotte's picture of the chats in doubt, so nothing may be saved on
// top of it.
func TestSave_ALostSaveThatCannotBeLookedUpShutsTheStore(t *testing.T) {
	dir := t.TempDir()
	d := open(t, dir)
	chat(t, d, "c-1")
	storetest.LoseTrack(t, d.chats.db, storetest.Stored)
	if err := d.chats.db.Save(t.Context(), func(context.Context, *sqlitestore.Tx) error { return nil }); !errors.Is(err, sqlitestore.ErrUnknown) {
		t.Fatalf("the save before = %v, want ErrUnknown", err)
	}
	if err := os.RemoveAll(filepath.Join(dir, DirName)); err != nil {
		t.Fatal(err)
	}

	err := d.PutHead(t.Context(), "c-1", 2, []byte(`{}`))

	if !errors.Is(err, ErrUnavailable) || !errors.Is(d.Err(), ErrUnavailable) {
		t.Errorf("PutHead = %v, Err = %v; want ErrUnavailable from both", err, d.Err())
	}
	if _, err := os.Stat(filepath.Join(dir, DirName)); !os.IsNotExist(err) {
		t.Errorf("an empty store lies in the place of the one that is away (%v)", err)
	}
}

// What one Save does lands together, or nothing of it.
func TestSave_LandsWholeOrNotAtAll(t *testing.T) {
	d := open(t, t.TempDir())
	chat(t, d, "c-1")
	tabs := []marotte.TabSubject{
		{ID: "t-1", Kind: marotte.TabKindChat, Ref: "c-1", Chat: "c-1", Seen: 7, Pinned: true, Owns: true},
		{ID: "t-2", Kind: marotte.TabKindRun, Ref: "wf_1", Parent: "t-1", Chat: "c-1"},
	}
	refused := errors.New("no")
	change := func(end error) error {
		return d.Save(t.Context(), func(ctx context.Context, c *Change) error {
			if err := errors.Join(c.PutHead(ctx, "c-2", 5, []byte(`{"name":"two","record":"r-2","bot":{}}`)), c.PutTabs(ctx, tabs,
				[]marotte.RecentClose{{Ref: "c-2", ClosedAt: 9, Pinned: true}}),
				c.PutLease(ctx, &Lease{Workflow: "wf_1", Chat: "c-1", JSON: []byte(`{"depth":1}`)})); err != nil {
				return err
			}
			if found, err := c.DropChat(ctx, "c-1"); err != nil || !found {
				return errors.Join(err, errors.New("no c-1"))
			}
			return end
		})
	}

	if err := change(refused); !errors.Is(err, refused) {
		t.Fatalf("Save = %v, want the refusal", err)
	}
	open, recent, err := d.Tabs(t.Context())
	leases, leaseErr := d.Leases(t.Context())
	if err != nil || leaseErr != nil || len(open)+len(recent)+len(leases) != 0 {
		t.Errorf("after a refused save: tabs %v, recent %v, leases %v, %v, %v; want nothing", open, recent, leases, err, leaseErr)
	}

	if err := change(nil); err != nil {
		t.Fatal(err)
	}
	open, recent, err = d.Tabs(t.Context())
	if err != nil || !slices.Equal(open, tabs) {
		t.Errorf("Tabs = %+v, %v; want %+v", open, err, tabs)
	}
	if want := []marotte.RecentClose{{Ref: "c-2", Name: "two", Record: "r-2", ClosedAt: 9, Pinned: true, Bot: true}}; !slices.Equal(recent, want) {
		t.Errorf("recent = %+v, want %+v", recent, want)
	}
	if leases, err = d.Leases(t.Context()); err != nil || len(leases) != 1 || leases[0].Chat != "c-1" || string(leases[0].JSON) != `{"depth":1}` {
		t.Errorf("Leases = %+v, %v; want the one of a chat that is gone", leases, err)
	}
	if _, found, err := d.Head(t.Context(), "c-1"); err != nil || found {
		t.Errorf("the deleted chat is there = %v, %v", found, err)
	}
	if _, err := dropChat(t.Context(), d, "c-2"); err != nil {
		t.Fatal(err)
	}
	if _, recent, err = d.Tabs(t.Context()); err != nil || len(recent) != 0 {
		t.Errorf("Recently closed after its chat went = %v, %v; want nothing", recent, err)
	}
}

// Each reason alone keeps a chat from being deleted by age.
func TestKeeper(t *testing.T) {
	for name, tc := range map[string]struct {
		keep func(ctx context.Context, c *Change) error
		want Keeper
	}{
		"nothing": {func(context.Context, *Change) error { return nil }, Keeper{LastUse: 1}},
		"a use":   {func(ctx context.Context, c *Change) error { return c.UseChat(ctx, "c-1", 9) }, Keeper{LastUse: 9}},
		"its record changed": {func(ctx context.Context, c *Change) error {
			return c.PutHead(ctx, "c-1", 9, []byte(`{}`))
		}, Keeper{LastUse: 9}},
		"its tab": {func(ctx context.Context, c *Change) error {
			return c.PutTabs(ctx, []marotte.TabSubject{{ID: "t", Kind: marotte.TabKindChat, Ref: "c-1"}}, nil)
		}, Keeper{LastUse: 1, By: KeptByTab}},
		"the tab of its workflow": {func(ctx context.Context, c *Change) error {
			return c.PutTabs(ctx, []marotte.TabSubject{{ID: "t", Kind: marotte.TabKindRun, Ref: "wf_1", Chat: "c-1"}}, nil)
		}, Keeper{LastUse: 1, By: KeptByTab}},
		"another chat's tab": {func(ctx context.Context, c *Change) error {
			return c.PutTabs(ctx, []marotte.TabSubject{{ID: "t", Kind: marotte.TabKindChat, Ref: "c-2"}}, nil)
		}, Keeper{LastUse: 1}},
		"a lease of its workflow": {func(ctx context.Context, c *Change) error {
			return c.PutLease(ctx, &Lease{Workflow: "wf_1", Chat: "c-1", JSON: []byte(`{}`)})
		}, Keeper{LastUse: 1, By: KeptByRun}},
		"a lease nobody can place": {func(ctx context.Context, c *Change) error {
			return c.PutLease(ctx, &Lease{Workflow: "wf_1", JSON: []byte(`{}`)})
		}, Keeper{LastUse: 1, By: KeptByRun}},
		"another chat's lease": {func(ctx context.Context, c *Change) error {
			return c.PutLease(ctx, &Lease{Workflow: "wf_1", Chat: "c-2", JSON: []byte(`{}`)})
		}, Keeper{LastUse: 1}},
	} {
		t.Run(name, func(t *testing.T) {
			d := open(t, t.TempDir())
			if err := d.PutHead(t.Context(), "c-1", 1, []byte(`{}`)); err != nil {
				t.Fatal(err)
			}
			var got Keeper
			if err := d.Save(t.Context(), func(ctx context.Context, c *Change) (err error) {
				if err = tc.keep(ctx, c); err != nil {
					return err
				}
				got, err = c.Keeper(ctx, "c-1")
				return err
			}); err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("Keeper = %+v, want %+v", got, tc.want)
			}
		})
	}
	d := open(t, t.TempDir())
	if err := d.Save(t.Context(), func(ctx context.Context, c *Change) error { return c.UseChat(ctx, "c-none", 1) }); !errors.Is(err, ErrNoChat) {
		t.Errorf("UseChat of no chat = %v, want ErrNoChat", err)
	}
}

// What is wrong with the disk must not read as "there is no such chat": the callers delete what belongs to one.
func TestOpen_AFolderThatLeadsNowhereIsNotAnEmptyStore(t *testing.T) {
	dir := t.TempDir()
	if err := os.Symlink(filepath.Join(dir, "unmounted"), filepath.Join(dir, DirName)); err != nil {
		t.Fatal(err)
	}
	d := open(t, dir)
	_, _, err := d.Head(t.Context(), "c-1")
	if !errors.Is(err, ErrUnavailable) || errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Head = %v, want ErrUnavailable and no trace of the missing folder's own error", err)
	}
}

func TestMadeAt_StaysAcrossOpenings(t *testing.T) {
	dir := t.TempDir()
	before := time.Now().Add(-time.Second)
	d := open(t, dir)
	at, err := d.MadeAt()
	if err != nil || at.Before(before) || at.After(time.Now()) {
		t.Errorf("MadeAt = %v, %v; want now", at, err)
	}
	when := at.Add(-24 * time.Hour)
	if err := os.WriteFile(filepath.Join(dir, madeFile), []byte(when.Format(time.RFC3339Nano)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := d.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	if at, err := open(t, dir).MadeAt(); err != nil || !at.Equal(when) {
		t.Errorf("MadeAt after another opening = %v, %v; want %v", at, err, when)
	}
}

// Chats that are gone must not read as an empty list, which would be every chat deleted: not at the first start after
// the loss, and not at the next one, which finds the empty files of the one before.
func TestOpen_ChatsThatAreGoneAreNotNew(t *testing.T) {
	for _, sign := range []string{madeFile, keyPath, filepath.Join(BackupDir, "marotte-chats-20270101T000000Z.db")} {
		t.Run(filepath.Base(sign), func(t *testing.T) {
			dir := t.TempDir()
			if err := errors.Join(os.MkdirAll(filepath.Dir(filepath.Join(dir, sign)), 0o700), os.WriteFile(filepath.Join(dir, sign), []byte("SQLite format 3\x00"), 0o600)); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				d := open(t, dir)
				if _, err := d.Heads(t.Context()); !errors.Is(err, ErrUnavailable) || !errors.Is(d.Err(), ErrUnavailable) || !d.Lost() {
					t.Errorf("Heads = %v, Err = %v, lost %v; want the chats shut and the loss known", err, d.Err(), d.Lost())
				}
				if err := d.PutHead(t.Context(), "c-2", 1, []byte(`{}`)); !errors.Is(err, ErrUnavailable) {
					t.Errorf("PutHead = %v, want ErrUnavailable", err)
				}
				_ = d.Close(t.Context())
			}

			d, before := open(t, dir), time.Now().Add(-time.Second)
			if text, left := d.LostText(t.Context()); !strings.Contains(text, "store restore") || len(left) != 1 || !strings.HasPrefix(filepath.Join(dir, sign), left[0]) {
				t.Errorf("LostText = %q, left %q; want the command, and the place of %s", text, left, sign)
			}
			if err := d.StartFresh(t.Context()); err != nil || d.Lost() {
				t.Fatalf("StartFresh = %v, still lost %v", err, d.Lost())
			}
			if err := d.StartFresh(t.Context()); !errors.Is(err, ErrNotLost) {
				t.Errorf("a second StartFresh = %v, want ErrNotLost", err)
			}
			_ = d.Close(t.Context())
			d = open(t, dir)
			if heads, err := d.Heads(t.Context()); err != nil || len(heads) != 0 || d.Lost() {
				t.Errorf("after the choice: Heads = %v, %v, lost %v", heads, err, d.Lost())
			}
			if at, err := d.MadeAt(); err != nil || at.Before(before) {
				t.Errorf("MadeAt = %v, %v; want the moment of the choice, since Kiro's sessions from before can be of the lost chats", at, err)
			}
		})
	}
}

func TestOpen_WhatIsNoLoss(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte("{}"), 0o600); err != nil { // of a version before the store
		t.Fatal(err)
	}
	d := open(t, dir)
	if err := d.Err(); err != nil || d.Lost() || !d.Created() {
		t.Errorf("Err = %v, lost %v, created %v; want a new store", err, d.Lost(), d.Created())
	}
}

// The disk was not mounted when marotte began, and is when a person presses "Start fresh" on the page from before.
func TestStartFresh_LeavesDataThatIsBack(t *testing.T) {
	dir := t.TempDir()
	d := open(t, dir)
	if err := errors.Join(d.PutHead(t.Context(), "c-1", 1, []byte(`{}`)), d.Close(t.Context())); err != nil {
		t.Fatal(err)
	}
	live, away := filepath.Join(dir, DirName), filepath.Join(dir, "away")
	if err := os.Rename(live, away); err != nil {
		t.Fatal(err)
	}
	d = open(t, dir)
	made, err := os.ReadFile(filepath.Join(dir, madeFile))
	if err != nil || !d.Lost() {
		t.Fatalf("lost %v, %v; want a loss", d.Lost(), err)
	}
	if err := errors.Join(os.Rename(live, filepath.Join(dir, "empty")), os.Rename(away, live)); err != nil {
		t.Fatal(err)
	}
	if err := d.StartFresh(t.Context()); !errors.Is(err, ErrBack) {
		t.Errorf("StartFresh = %v, want ErrBack", err)
	}
	if now, err := os.ReadFile(filepath.Join(dir, madeFile)); err != nil || !bytes.Equal(now, made) {
		t.Errorf("%s = %q, %v; want %q as before", madeFile, now, err, made)
	}
	_ = d.Close(t.Context())
	d = open(t, dir)
	if heads, err := d.Heads(t.Context()); err != nil || len(heads) != 1 || d.Lost() {
		t.Errorf("after a restart: %d chats, %v, lost %v; want the one from before", len(heads), err, d.Lost())
	}
}

func TestOpen_ASecondProcessIsRefused(t *testing.T) {
	dir := t.TempDir()
	open(t, dir)
	if _, err := Open(t.Context(), dir, "test"); !errors.Is(err, sqlitestore.ErrLocked) {
		t.Errorf("a second Open = %v, want ErrLocked", err)
	}
}

func TestUnasked(t *testing.T) {
	for name, row := range map[string]string{
		"a chat":                  `insert into chats(id, head, updated_at) values('c-1', '{}', 1)`,
		"a workflow's log, alone": `insert into logs(kind, owner) values('run', 'w-1')`,
	} {
		d := open(t, t.TempDir())
		unasked := func() bool {
			t.Helper()
			is, err := d.Unasked(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			return is
		}
		if unasked() {
			t.Errorf("%s: an empty store has something to ask about", name)
		}
		if err := d.save(t.Context(), func(ctx context.Context, tx *sqlitestore.Tx) error {
			_, err := tx.ExecContext(ctx, row)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if !unasked() {
			t.Errorf("%s asks for nothing", name)
		}
		if err := d.Asked(t.Context()); err != nil || unasked() {
			t.Errorf("%s: still not asked after Asked = %v", name, err)
		}
	}
}
