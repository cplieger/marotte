package agent

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/go/sse/v3"
	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/subject"
)

const (
	// digestConcurrency bounds resolutions in flight: four slots for four waking devices.
	digestConcurrency = 4
	// digestTimeout is POST /api/sync's RouteTimeout.
	digestTimeout = 10 * time.Second
)

// everyTopic is the grant of every caller: whoever reaches marotte may read all of it.
func everyTopic(*http.Request) sse.Scope { return sse.All() }

// digestHandler is POST /api/sync's handler. DigestHandler fails only on a nil resolver or a bad
// option, and this passes neither, so an error is a build defect, as with New's MustNew.
func (rt *Runtime) digestHandler() http.Handler {
	h, err := rt.bus.fanout.DigestHandler(everyTopic, rt.resolveDigest)
	if err != nil {
		panic(err)
	}
	return h
}

// resolveDigest is the hub's Resolver: one State per Held, from the registry writers mint
// into. It takes no lock held across I/O, and a per-chat store mutex only to prove an absence.
// A subject whose verdict cannot be read fails the whole digest, which the hub answers with
// must_refetch: a gone for an unread subject would make the client forget it.
func (rt *Runtime) resolveDigest(ctx context.Context, held []sse.Held) ([]sse.State, error) {
	if err := rt.digestSlots.acquire(ctx); err != nil {
		return nil, err
	}
	defer rt.digestSlots.release()
	if rt.digestHook != nil {
		rt.digestHook()
	}
	out := make([]sse.State, 0, len(held))
	for i := range held {
		st, err := rt.resolveOne(ctx, &held[i])
		if err != nil {
			return nil, fmt.Errorf("digest: %s %q: %w", held[i].Kind, held[i].Ref, err)
		}
		out = append(out, st)
	}
	return out, nil
}

// An unserved kind is gone, so the client forgets it.
func (rt *Runtime) resolveOne(ctx context.Context, h *sse.Held) (sse.State, error) {
	st := sse.State{Subject: h.Subject}
	switch subject.Kind(h.Kind) {
	case subject.KindChat:
		gone, err := rt.chatStore.ChatGone(ctx, marotte.ChatID(h.Ref))
		if err != nil {
			return st, err
		}
		if gone {
			st.Status = sse.StatusGone
			return st, nil
		}
		st.Version, _ = rt.versions.Current(subject.KindChat, h.Ref)
	case subject.KindChats, subject.KindPending, subject.KindRuns, subject.KindCatalog, subject.KindStatus,
		subject.KindForgeInventory, subject.KindMCPStatus, subject.KindMCPIdentityProvider:
		st.Version, _ = rt.versions.Current(subject.Kind(h.Kind), h.Ref)
	case subject.KindLiveTurn:
		// The ref is a turn id: the registry names the chat holding it, the store its newest sealed seq.
		chatID, held := rt.coord.turns.holdsTurn(h.Ref)
		if !held {
			st.Status = sse.StatusGone
			return st, nil
		}
		seq, ok, err := rt.chatStore.TurnSeq(ctx, chatID, h.Ref)
		switch {
		case errors.Is(err, chat.ErrChatNotFound), errors.Is(err, chat.ErrTombstoned):
			st.Status = sse.StatusGone
			return st, nil
		case err != nil:
			return st, err
		case !ok:
			st.Status = sse.StatusGone
			return st, nil
		}
		st.Version = turnVersion(h.Ref, seq)
	case subject.KindRunTurn:
		wf, turn, _ := strings.Cut(h.Ref, "/")
		seq, open := rt.runs.openSeq(wf, turn)
		if !open {
			st.Status = sse.StatusGone
			return st, nil
		}
		st.Version = turnVersion(turn, seq)
	case subject.KindTabs:
		var version uint64
		if rt.tabs != nil {
			_, version = rt.tabs.List()
		}
		st.Version = strconv.FormatUint(version, 10)
	default:
		st.Status = sse.StatusGone
	}
	return st, nil
}

// digestSemaphore is a context-aware counting semaphore: an expired waiter fails with ctx.Err().
type digestSemaphore chan struct{}

func newDigestSemaphore(n int) digestSemaphore { return make(chan struct{}, n) }

func (s digestSemaphore) acquire(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case s <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s digestSemaphore) release() { <-s }

// turnVersion is a turn stamp's version: turn id and newest sealed seq.
func turnVersion(turn string, seq uint64) string {
	return turn + ":" + strconv.FormatUint(seq, 10)
}
