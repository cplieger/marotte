// Command load brings the chats, sub-agents and workflow logs a config folder holds as files into its database: the
// folders of a version before SQLite, or a fixture of synth/fixtures.py. It reads every row back and compares it with
// its file, and leaves the files as they are. It makes the database itself and refuses a folder that has one.
//
// Usage: load <config folder>
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/cplieger/marotte/internal/store"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: load <config folder>")
		os.Exit(2)
	}
	if err := run(context.Background(), os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, "load:", err)
		os.Exit(1)
	}
}

type loader struct {
	db                                            *store.DB
	dir                                           string
	chats, children, runs, lines, recounted, torn int
}

func run(ctx context.Context, dir string) (err error) {
	if dir, err = filepath.Abs(dir); err != nil {
		return err
	}
	//nolint:gosec // G703: the folder is this program's argument
	if _, statErr := os.Lstat(filepath.Join(dir, store.DirName)); !errors.Is(statErr, fs.ErrNotExist) {
		return errors.Join(statErr, fmt.Errorf("%s has a database: load makes a new one only", dir))
	}
	db, err := store.Open(ctx, dir, "load")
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
	fmt.Printf("%d chats, %d sub-agents, %d workflows, %d lines; %d lines counted anew, %d logs with a torn last line\n",
		l.chats, l.children, l.runs, l.lines, l.recounted, l.torn)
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
	if err := l.db.PutHead(ctx, id, updatedAt, head); err != nil {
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
		if err := l.db.PutChild(ctx, id, session, bytes.TrimSpace(record)); err != nil {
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
