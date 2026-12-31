// Command load brings what a config folder holds as files into its database: the chats, their sub-agents, the logs of
// the workflows, the open tabs, Recently closed, the leases of the running workflows and whether the nightly backup is
// on, as a version before SQLite or synth/fixtures.py left them. It reads the rows back and compares them with the
// files, and leaves the files as they are. Every chat counts as used now, so none goes by age before Days kept is over
// once more. It makes the database itself and refuses a folder that has one. With -index the text index of the search
// over all chats is made too, which a running marotte otherwise makes beside its other work.
//
// Usage: load [-index] <config folder>
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/settings"
	"github.com/cplieger/marotte/internal/store"
)

func main() {
	index := flag.Bool("index", false, "make the text index of the search too")
	flag.Parse()
	if flag.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: load [-index] <config folder>")
		os.Exit(2)
	}
	if err := run(context.Background(), flag.Arg(0), *index); err != nil {
		fmt.Fprintln(os.Stderr, "load:", err)
		os.Exit(1)
	}
}

type loader struct {
	db                                            *store.DB
	dir                                           string
	chats, children, runs, lines, recounted, torn int
	tabs, recent, leases                          int
}

func run(ctx context.Context, dir string, index bool) (err error) {
	if dir, err = filepath.Abs(dir); err != nil {
		return err
	}
	if _, there := os.Lstat(filepath.Join(dir, store.DirName)); !errors.Is(there, fs.ErrNotExist) { //nolint:gosec // G703: the folder whoever runs it names
		return errors.Join(there, fmt.Errorf("%s has a database: load makes a new one only", dir))
	}
	db, err := store.Open(ctx, dir, "load", settings.Parts...)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close(ctx)) }()
	if err := db.Err(); err != nil {
		return err
	}
	l := &loader{db: db, dir: dir}
	if err := errors.Join(l.each(ctx, "chats", l.chat), l.each(ctx, "runs", l.workflow)); err != nil {
		return err
	}
	if err := errors.Join(l.openTabs(ctx), l.running(ctx), l.nightlyBackup(ctx)); err != nil {
		return err
	}
	if index {
		chats, err := chat.NewStore(db, filepath.Join(dir, "chats"))
		if err != nil {
			return err
		}
		if err := chats.IndexAll(ctx); err != nil {
			return fmt.Errorf("the index of the search: %w", err)
		}
	}
	fmt.Printf("%d chats, %d sub-agents, %d workflows, %d lines; %d lines counted anew, %d logs with a torn last line\n",
		l.chats, l.children, l.runs, l.lines, l.recounted, l.torn)
	fmt.Printf("%d open tabs, %d recently closed, %d running workflows\n", l.tabs, l.recent, l.leases)
	return nil
}

// nightlyBackup saves whether the nightly backup is on, as config.json has it. No other setting is taken over.
func (l *loader) nightlyBackup(ctx context.Context) error {
	patch := map[string]json.RawMessage{}
	if _, err := l.document("config.json", &patch); err != nil {
		return err
	}
	on, set := patch[settings.KeyNightlyBackup]
	if !set {
		return nil
	}
	st := settings.Open(ctx, l.db.Setup(), settings.AgentDirs{}, settings.Past{HasData: true})
	_, err := st.Patch(ctx, settings.ByProgram, map[string]json.RawMessage{settings.KeyNightlyBackup: on})
	return err
}

// document reads the JSON file name of the config folder into v, false when there is none.
func (l *loader) document(name string, v any) (bool, error) {
	data, err := os.ReadFile(filepath.Join(l.dir, name))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err == nil {
		err = json.Unmarshal(data, v)
	}
	if err != nil {
		return false, fmt.Errorf("%s: %w", name, err)
	}
	return true, nil
}

// savedTab is a tab as tabs.json held it.
type savedTab struct {
	marotte.TabSubject
	LaunchChats []string `json:"launch_chats"`
}

// named gives a workflow's or a sub-agent's tab the chat it belongs to, and reports whether marotte still has such tabs and the chat a
// chat's tab shows.
func (l *loader) named(ctx context.Context, t *savedTab) (there bool, err error) {
	if t.Kind == marotte.TabKindChat {
		_, there, err = l.db.Head(ctx, t.Ref)
		return there, err
	}
	switch {
	case t.Kind == marotte.TabKindSubagent:
		t.Chat, _, _ = strings.Cut(t.Ref, "/")
	case t.Kind == marotte.TabKindRun && len(t.LaunchChats) > 0:
		t.Chat = t.LaunchChats[0]
	}
	return t.Kind.Valid(), nil
}

// standing answers the tabs that marotte still opens, in their order: what a tab shows is there, and so is the tab it
// hangs under, which can stand behind it.
func (l *loader) standing(ctx context.Context, tabs []savedTab) (open []marotte.TabSubject, err error) {
	gone := map[string]bool{}
	for i := range tabs {
		there, err := l.named(ctx, &tabs[i])
		if err != nil {
			return nil, err
		}
		gone[tabs[i].ID] = !there
	}
	for again := true; again; {
		again = false
		for i := range tabs {
			if t := &tabs[i]; !gone[t.ID] && gone[t.Parent] {
				gone[t.ID], again = true, true
			}
		}
	}
	for i := range tabs {
		if !gone[tabs[i].ID] {
			open = append(open, tabs[i].TabSubject)
		}
	}
	return open, nil
}

// openTabs saves the tabs and Recently closed of tabs.json, without a tab of a kind marotte no longer has, of a chat
// that is gone, or under such a tab.
func (l *loader) openTabs(ctx context.Context) error {
	var doc struct {
		Tabs   []savedTab            `json:"tabs"`
		Recent []marotte.RecentClose `json:"recent"`
	}
	if found, err := l.document("tabs.json", &doc); err != nil || !found {
		return err
	}
	open, err := l.standing(ctx, doc.Tabs)
	if err != nil {
		return err
	}
	if err = l.db.Save(ctx, func(ctx context.Context, c *store.Change) error { return c.PutTabs(ctx, open, doc.Recent) }); err != nil {
		return fmt.Errorf("tabs.json: %w", err)
	}
	saved, recent, err := l.db.Tabs(ctx)
	if err != nil {
		return err
	}
	if !slices.Equal(saved, open) {
		return fmt.Errorf("tabs.json: %d tabs were to be saved, and other %d are there", len(open), len(saved))
	}
	l.tabs, l.recent = len(saved), len(recent)
	return nil
}

// running saves the leases of runs.json.
func (l *loader) running(ctx context.Context) error {
	var doc struct {
		Leases []json.RawMessage `json:"leases"`
	}
	if found, err := l.document("runs.json", &doc); err != nil || !found {
		return err
	}
	for _, lease := range doc.Leases {
		var known struct {
			Workflow string `json:"workflow_id"`
			Chat     string `json:"chat_id"`
		}
		if err := json.Unmarshal(lease, &known); err != nil {
			return fmt.Errorf("runs.json: %w", err)
		}
		if err := l.db.Save(ctx, func(ctx context.Context, c *store.Change) error {
			return c.PutLease(ctx, &store.Lease{Workflow: known.Workflow, Chat: known.Chat, JSON: lease})
		}); err != nil {
			return fmt.Errorf("runs.json: %s: %w", known.Workflow, err)
		}
		l.leases++
	}
	return nil
}

// each calls one for every folder in name, a folder that is missing being empty.
func (l *loader) each(ctx context.Context, name string, one func(ctx context.Context, id, path string) error) error {
	entries, err := os.ReadDir(filepath.Join(l.dir, name))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if err := one(ctx, e.Name(), filepath.Join(l.dir, name, e.Name())); err != nil {
			return fmt.Errorf("%s/%s: %w", name, e.Name(), err)
		}
	}
	return nil
}

func (l *loader) chat(ctx context.Context, id, path string) error {
	head, err := os.ReadFile(filepath.Join(path, "chat.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	head, updatedAt, err := withRecord(head)
	if err != nil {
		return fmt.Errorf("chat.json: %w", err)
	}
	if err := l.db.Save(ctx, func(ctx context.Context, c *store.Change) error {
		if err := c.PutHead(ctx, id, updatedAt, head); err != nil {
			return err
		}
		return c.UseChat(ctx, id, time.Now().UnixMilli())
	}); err != nil {
		return err
	}
	l.chats++
	if err := l.log(ctx, store.LogKey{Kind: store.ChatLog, Owner: id}, path); err != nil {
		return err
	}
	return l.each(ctx, filepath.Join("chats", id, "subagents"), func(ctx context.Context, session, path string) error {
		record, err := os.ReadFile(filepath.Join(path, "child.json"))
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := l.db.PutChild(ctx, id, session, bytes.TrimSpace(record), ""); err != nil {
			return err
		}
		l.children++
		return l.log(ctx, store.LogKey{Kind: store.ChildLog, Owner: id, Session: session}, path)
	})
}

func (l *loader) workflow(ctx context.Context, id, path string) error {
	l.runs++
	return l.log(ctx, store.LogKey{Kind: store.RunLog, Owner: id}, path)
}

// withRecord is a chat's head with the number of its own that a deletion compares, made when an old one has none.
func withRecord(head []byte) (out []byte, updatedAt int64, err error) {
	var known struct {
		Record    string `json:"record"`
		UpdatedAt int64  `json:"updated_at"`
	}
	if err = json.Unmarshal(head, &known); err != nil || known.Record != "" {
		return bytes.TrimSpace(head), known.UpdatedAt, err
	}
	var b [12]byte
	_, _ = rand.Read(b[:]) // never fails
	out, err = with(head, "record", "r-"+hex.EncodeToString(b[:]))
	return out, known.UpdatedAt, err
}

// with is the JSON object text with one member set.
func with(text []byte, member string, value any) ([]byte, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(text, &fields); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	fields[member] = raw
	return json.Marshal(fields)
}

// log saves the lines of path's entries.jsonl as the log key names, and compares what the database then holds.
func (l *loader) log(ctx context.Context, key store.LogKey, path string) error {
	f, err := os.Open(filepath.Join(path, "entries.jsonl"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	lines, err := l.read(f)
	if err != nil || len(lines) == 0 {
		return err
	}
	rows := l.db.Log(key)
	if err := rows.Replace(ctx, nil, lines); err != nil {
		return err
	}
	l.lines += len(lines)
	at := 0
	if _, err := rows.Scan(ctx, func(row store.Row) error {
		if at >= len(lines) || !bytes.Equal(row.JSON, lines[at].JSON) {
			return fmt.Errorf("row %d is not line %d of its file", row.ID, at+1)
		}
		at++
		return nil
	}); err != nil {
		return err
	}
	if at != len(lines) {
		return fmt.Errorf("%d of %d lines arrived", at, len(lines))
	}
	return nil
}

// read is a file's lines. A last line that was cut off is left out, as marotte left it out.
func (l *loader) read(f *os.File) (lines []store.Line, err error) {
	count := counter{highest: map[string]uint64{}, seen: map[place]bool{}}
	in := bufio.NewReaderSize(f, 1<<20)
	for {
		text, readErr := in.ReadBytes('\n')
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return nil, readErr
		}
		text = bytes.TrimSpace(text)
		if len(text) > 0 && readErr != nil && !json.Valid(text) {
			l.torn++
			return lines, nil
		}
		if len(text) > 0 {
			line, lineErr := count.line(text)
			if lineErr != nil {
				return nil, fmt.Errorf("line %d: %w", len(lines)+1, lineErr)
			}
			lines = append(lines, line)
		}
		if readErr != nil {
			l.recounted += count.anew
			return lines, nil
		}
	}
}

type place struct {
	turn string
	seq  uint64
}

// counter gives a line whose turn and count an earlier one has a new count, past the highest of its turn: the table
// allows each once.
type counter struct {
	highest map[string]uint64
	seen    map[place]bool
	anew    int
}

func (c *counter) line(text []byte) (store.Line, error) {
	var e struct {
		ID   string `json:"id"`
		Turn string `json:"turn"`
		Kind string `json:"kind"`
		Seq  uint64 `json:"seq"`
	}
	if err := json.Unmarshal(text, &e); err != nil {
		return store.Line{}, err
	}
	if c.seen[place{e.Turn, e.Seq}] {
		c.anew++
		e.Seq = c.highest[e.Turn] + 1
		counted, err := with(text, "seq", e.Seq)
		if err != nil {
			return store.Line{}, err
		}
		text = counted
	}
	c.seen[place{e.Turn, e.Seq}], c.highest[e.Turn] = true, max(c.highest[e.Turn], e.Seq)
	return store.Line{Turn: e.Turn, Seq: e.Seq, Kind: e.Kind, Entry: e.ID, JSON: text}, nil
}
