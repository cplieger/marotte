package agent

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/settings"
	"github.com/cplieger/marotte/internal/testsupport"
)

// agentRootsFixture is a canonical workspace, config directory and additional directory, with
// the additional directory granted in set.
type agentRootsFixture struct {
	set                 *settings.Store
	work, config, extra string
}

func newAgentRootsFixture(t *testing.T) agentRootsFixture {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := agentRootsFixture{
		set:    testsupport.Settings(t, `{}`),
		work:   filepath.Join(base, "workspace"),
		config: filepath.Join(base, "config"),
		extra:  filepath.Join(base, "data"),
	}
	for _, d := range []string{f.work, f.config, f.extra} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	writeSetting(t, f.set, settings.KeyAdditionalDirectories, []string{f.extra})
	return f
}

func TestSessionDoors_CarryTheGrantedAdditionalDirectories(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, session string }{
		{"a new chat", ""},
		{"a resumed chat", "sess_resume_probe"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newAgentRootsFixture(t)
			cs := newTestChatStore(t)
			h := newRuntimeOn(context.Background(), f.work,
				fakeEngineOf(func() engineSession { return newFakeBridge() }, nil), cs, WithConfigDir(f.config), WithSettings(f.set))
			cs.wire(h)
			t.Cleanup(func() { shutdownHub(t, h) })
			_, _ = cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
				c.Name = "A"
				c.ACPSessionID = tc.session
				return true
			})
			sb, err := h.coord.openReleased(t.Context(), "c1", "")
			if err != nil {
				t.Fatalf("OpenBridge: %v", err)
			}
			opts := fakeOf(sb).lastSessionOpts()
			if opts == nil || opts.SessionID != tc.session {
				t.Fatalf("the door was %+v, want one for session %q", opts, tc.session)
			}
			if !slices.Equal(opts.AdditionalDirectories, []string{f.extra}) {
				t.Errorf("the chat door carried %v, want [%s]", opts.AdditionalDirectories, f.extra)
			}
		})
	}

	t.Run("an observer pass", func(t *testing.T) {
		f := newAgentRootsFixture(t)
		observer := newFakeBridge()
		src := fakeEngineOf(func() engineSession { return newFakeBridge() }, nil)
		src.observer = func() engineSession { return observer }
		cs := newTestChatStore(t)
		h := newRuntimeOn(context.Background(), f.work, src, cs, WithConfigDir(f.config), WithSettings(f.set))
		cs.wire(h)
		t.Cleanup(func() { shutdownHub(t, h) })
		if err := h.observe(t.Context(), func(context.Context, engineSession) error { return nil }); err != nil {
			t.Fatalf("observer pass: %v", err)
		}
		opts := observer.lastSessionOpts()
		if opts == nil || !slices.Equal(opts.AdditionalDirectories, []string{f.extra}) {
			t.Errorf("the observer door was %+v, want additional directories [%s]", opts, f.extra)
		}
	})
}

// TestSessionDoors_StateTheirMemoryChoice pins which doors take kiro-cli's device Memory choice: an observer pass sends
// memory off, a regular chat takes the device choice.
func TestSessionDoors_StateTheirMemoryChoice(t *testing.T) {
	t.Parallel()
	t.Run("an observer pass", func(t *testing.T) {
		observer := newFakeBridge()
		src := fakeEngineOf(func() engineSession { return newFakeBridge() }, nil)
		src.observer = func() engineSession { return observer }
		cs := newTestChatStore(t)
		h := newRuntimeOn(context.Background(), "/tmp/work", src, cs)
		cs.wire(h)
		t.Cleanup(func() { shutdownHub(t, h) })
		if err := h.observe(t.Context(), func(context.Context, engineSession) error { return nil }); err != nil {
			t.Fatalf("observer pass: %v", err)
		}
		if opts := observer.lastSessionOpts(); opts == nil || opts.MemoryFromDevice {
			t.Errorf("the observer door was %+v, want memory off", opts)
		}
	})

	t.Run("a regular chat", func(t *testing.T) {
		h, cs, _ := newTestHub(t)
		t.Cleanup(func() { shutdownHub(t, h) })
		cs.seed(t, "c1", func(c *marotte.Chat) { c.Name = "A" })
		sb, err := h.coord.openReleased(t.Context(), "c1", "")
		if err != nil {
			t.Fatalf("OpenBridge: %v", err)
		}
		if opts := fakeOf(sb).lastSessionOpts(); opts == nil || !opts.MemoryFromDevice {
			t.Errorf("the chat door was %+v, want the device Memory choice", opts)
		}
	})
}

// Removing the setting changes the chat door's fingerprint, so a resident chat reloads without
// the directory at its next open, and every door after the removal carries none.
func TestRemovingTheSetting_RevokesAccessForNewSessions_AtTheDoor(t *testing.T) {
	t.Parallel()
	f := newAgentRootsFixture(t)
	cs := newTestChatStore(t)
	h := newRuntimeOn(context.Background(), f.work,
		fakeEngineOf(func() engineSession { return newFakeBridge() }, nil), cs, WithConfigDir(f.config), WithSettings(f.set))
	cs.wire(h)
	t.Cleanup(func() { shutdownHub(t, h) })

	granted, ok := h.sessionFingerprint()
	if !ok {
		t.Fatal("no fingerprint with the directory granted")
	}
	writeSetting(t, f.set, settings.KeyAdditionalDirectories, []string{})
	revoked, ok := h.sessionFingerprint()
	if !ok || revoked == granted {
		t.Error("removing the directory left the session fingerprint unchanged, so a resident chat never reloads without it")
	}
	if opts := h.chatSessionOpts(&marotte.Chat{}, &sessionAsk{}, nil); len(opts.AdditionalDirectories) != 0 {
		t.Errorf("a door after the removal carried %v, want none", opts.AdditionalDirectories)
	}
}
