package chat

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
)

// decodeGate holds the first decode of a log whose path it matches until open is called.
type decodeGate struct {
	reached chan struct{}
	release chan struct{}
	enter   sync.Once
	leave   sync.Once
}

func (g *decodeGate) open() { g.leave.Do(func() { close(g.release) }) }

type gatedReaderAt struct {
	r io.ReaderAt
	g *decodeGate
}

func (r gatedReaderAt) ReadAt(p []byte, off int64) (int, error) {
	r.g.enter.Do(func() {
		close(r.g.reached)
		<-r.g.release
	})
	return r.r.ReadAt(p, off)
}

// gateDecodes routes every decode of a file whose path holds part through one gate.
func gateDecodes(t *testing.T, part string) *decodeGate {
	t.Helper()
	g := &decodeGate{reached: make(chan struct{}), release: make(chan struct{})}
	restore := readEntries
	readEntries = func(f *os.File) io.ReaderAt {
		if !strings.Contains(f.Name(), part) {
			return f
		}
		return gatedReaderAt{r: f, g: g}
	}
	t.Cleanup(func() {
		g.open()
		readEntries = restore
	})
	return g
}

// decodeFixture is a chat with a closed turn holding a sub-agent's card, that child's log, and an open turn an
// append can land in.
type decodeFixture struct {
	ctx  context.Context
	s    *Store
	id   marotte.ChatID
	card string
	live string
}

func newDecodeFixture(t *testing.T) *decodeFixture {
	t.Helper()
	s, _ := newTestStore(t)
	f := &decodeFixture{ctx: t.Context(), s: s, id: "c-parent"}
	f.card = seedCardChat(t, s, f.id, "sess_child", false)
	recordChild(t, s, f.id, "sess_child", marotte.BackgroundJobRunning)
	writeChildTurn(t, s, f.id, "sess_child", "the zanzibar ledger balances")
	opened, err := s.OpenTurn(t.Context(), f.id, &TurnSpec{
		Source: marotte.TurnOpenNamePrompt,
		Prompt: &marotte.EntryPrompt{ID: "m-live", Text: "keep going"},
	}, nil)
	if err != nil {
		t.Fatalf("Setup: OpenTurn: %v", err)
	}
	f.live = opened.Turn
	return f
}

func (f *decodeFixture) appendText(text string) error {
	return f.s.Append(f.ctx, f.id, entryOf(f.live, "", "say-"+text, marotte.EntryKindText, marotte.EntryText{Text: text}))
}

// assertAppendLandsDuringDecode runs read with its decode held at g, and an append to the same chat while it is held.
func assertAppendLandsDuringDecode(t *testing.T, f *decodeFixture, g *decodeGate, read func() error) {
	t.Helper()
	readDone := make(chan error, 1)
	go func() { readDone <- read() }()
	select {
	case <-g.reached:
	case err := <-readDone:
		t.Fatalf("the read answered (err %v) without decoding the gated log", err)
	case <-time.After(5 * time.Second):
		t.Fatal("the read never reached its decode")
	}
	wrote := make(chan error, 1)
	go func() { wrote <- f.appendText("wombat") }()
	landed := false
	select {
	case err := <-wrote:
		landed = true
		if err != nil {
			t.Errorf("append during the decode: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Error("an append to the chat waited on a read's decode")
	}
	g.open()
	if err := <-readDone; err != nil {
		t.Errorf("read: %v", err)
	}
	if !landed {
		if err := <-wrote; err != nil {
			t.Errorf("append after the decode: %v", err)
		}
	}
}

// Every read of a chat's logs decodes outside the chat's lock and its log's, so an append to the chat never waits on
// one, whichever of the chat's log or a sub-agent's log is being decoded.
func TestStoreReads_AnAppendLandsWhileTheReadDecodes(t *testing.T) {
	for _, tc := range []struct {
		name string
		log  string
		read func(f *decodeFixture) error
	}{
		{"window", EntriesFileName, func(f *decodeFixture) error {
			_, ok, err := f.s.page(f.ctx, f.id, 20, "")
			if err == nil && !ok {
				err = errors.New("no page")
			}
			return err
		}},
		{"range", EntriesFileName, func(f *decodeFixture) error {
			_, err := f.s.TurnPage(f.ctx, f.id, f.card, 2)
			return err
		}},
		{"whole log", EntriesFileName, func(f *decodeFixture) error {
			_, err := f.s.All(f.ctx, f.id)
			return err
		}},
		{"export", EntriesFileName, func(f *decodeFixture) error {
			_, _, err := f.s.transcript(f.ctx, f.id)
			return err
		}},
		{"export, child log", subagentDirName, func(f *decodeFixture) error {
			_, _, err := f.s.transcript(f.ctx, f.id)
			return err
		}},
		{"in-chat search", EntriesFileName, func(f *decodeFixture) error {
			_, _, _, err := f.s.searchable(f.ctx, f.id)
			return err
		}},
		{"in-chat search, child log", subagentDirName, func(f *decodeFixture) error {
			_, _, _, err := f.s.searchable(f.ctx, f.id)
			return err
		}},
		{"child entries", subagentDirName, func(f *decodeFixture) error {
			_, err := f.s.SubagentEntries(f.ctx, f.id, "sess_child")
			return err
		}},
		{"prompt target", EntriesFileName, func(f *decodeFixture) error {
			_, found, err := f.s.PromptTarget(f.ctx, f.id, "m-live")
			if err == nil && !found {
				err = errors.New("no target for m-live")
			}
			return err
		}},
		{"prompt receipt", EntriesFileName, func(f *decodeFixture) error {
			r, err := f.s.PromptReceipt(f.ctx, f.id, "m-live")
			if err == nil && !r.Opened {
				err = errors.New("m-live not opened")
			}
			return err
		}},
		{"prompt attachment paths", EntriesFileName, func(f *decodeFixture) error {
			_, err := f.s.PromptAttachmentPaths(f.ctx, f.id, "")
			return err
		}},
		{"prompt texts", EntriesFileName, func(f *decodeFixture) error {
			texts, err := f.s.PromptTexts(f.ctx, f.id)
			if err == nil && !slices.Contains(texts, "keep going") {
				err = fmt.Errorf("prompt texts %q lack the live prompt", texts)
			}
			return err
		}},
		{"empty compactions", EntriesFileName, func(f *decodeFixture) error {
			_, err := f.s.EmptyCompactions(f.ctx, f.id)
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newDecodeFixture(t)
			g := gateDecodes(t, tc.log)

			assertAppendLandsDuringDecode(t, f, g, func() error { return tc.read(f) })
		})
	}
}

// The cross-chat search decodes outside the chat's lock too, and an append that lands during the decode of the read
// that builds the chat's filter is found by the next search.
func TestSearchAll_AnAppendLandsWhileTheReadDecodes(t *testing.T) {
	for _, log := range []string{EntriesFileName, subagentDirName} {
		t.Run(log, func(t *testing.T) {
			f := newDecodeFixture(t)
			g := gateDecodes(t, log)
			var first SearchAllResult

			assertAppendLandsDuringDecode(t, f, g, func() error {
				first = f.s.searchAll(f.ctx, "zanzibar")
				return nil
			})

			if len(first.Matches) != 1 || first.Matches[0].ID != f.id {
				t.Errorf("searchAll(zanzibar) = %+v, want the parent chat", first.Matches)
			}
			if fl, ok := f.s.index.lookup(f.id); !ok || !fl.holdsAll(trigramsOf("wombat")) {
				t.Errorf("after a search whose build saw an append: filter held %v, holds the append %v, want both", ok, ok && fl.holdsAll(trigramsOf("wombat")))
			}
			if got := f.s.searchAll(f.ctx, "wombat"); len(got.Matches) != 1 || got.Matches[0].ID != f.id {
				t.Errorf("searchAll(wombat) after an append during the filter's read = %+v, want the parent chat", got.Matches)
			}
		})
	}
}

// A header write during the build's decode changes what the filter must hold, so that build stores no filter and the
// next search reads the new title.
func TestSearchAll_AHeaderWriteDuringTheBuildStoresNoFilter(t *testing.T) {
	f := newDecodeFixture(t)
	g := gateDecodes(t, EntriesFileName)
	done := make(chan SearchAllResult, 1)
	go func() { done <- f.s.searchAll(f.ctx, "zanzibar") }()
	select {
	case <-g.reached:
	case <-time.After(5 * time.Second):
		t.Fatal("the search never reached its decode")
	}
	if _, err := f.s.Mutate(f.ctx, f.id, func(c *marotte.Chat, _ bool) bool {
		c.Name = "quokka almanac"
		return true
	}); err != nil {
		t.Fatalf("Mutate during the build: %v", err)
	}
	g.open()
	<-done

	if _, ok := f.s.index.lookup(f.id); ok {
		t.Error("a build that saw a header write stored its filter")
	}
	if got := f.s.searchAll(f.ctx, "quokka"); len(got.Matches) != 1 || got.Matches[0].ID != f.id {
		t.Errorf("searchAll(quokka) after the rename = %+v, want the parent chat", got.Matches)
	}
}
