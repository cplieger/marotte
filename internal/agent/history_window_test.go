package agent

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/settings"
	"github.com/cplieger/marotte/internal/store"
	"github.com/cplieger/marotte/internal/tabs"
	"github.com/cplieger/marotte/internal/testsupport"
)

// waitShown polls the tab store until the History list it serves is want, failing after a few seconds with the
// list it last saw.
func waitShown(t *testing.T, st *tabs.Store, want []string, after string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, recent, _ := st.Snapshot()
		got := make([]string, 0, len(recent))
		for _, e := range recent {
			got = append(got, e.Ref)
		}
		if slices.Equal(got, want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the History list %s = %v, want %v", after, got, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestSettingsWritten_ReappliesTheHistoryWindow(t *testing.T) {
	t.Parallel()
	set := testsupport.Settings(t, `{}`)
	now := time.Now()
	cs := newTestChatStore(t)
	db := testsupport.ChatDB(t, cs.Dir())
	recent := []marotte.RecentClose{
		{Ref: "c-10h", ClosedAt: now.Add(-10 * time.Hour).UnixMilli()},
		{Ref: "c-30h", ClosedAt: now.Add(-30 * time.Hour).UnixMilli()},
	}
	for _, r := range recent {
		cs.seed(t, marotte.ChatID(r.Ref), func(c *marotte.Chat) { c.Name = r.Ref })
	}
	if err := db.Save(t.Context(), func(ctx context.Context, c *store.Change) error { return c.PutTabs(ctx, nil, recent) }); err != nil {
		t.Fatalf("Setup: save Recently closed: %v", err)
	}
	st, err := tabs.NewStore(t.Context(), db, testHistoryWindow)
	if err != nil {
		t.Fatalf("Setup: tabs.NewStore: %v", err)
	}
	br := newFakeBridge()
	rt := newRuntimeOn(context.Background(), t.TempDir(), fakeEngineOf(func() engineSession { return br }, laneOf(br)), cs,
		WithTabs(st), WithSettings(set))
	cs.wire(rt)
	t.Cleanup(func() { shutdownHub(t, rt) })
	awaitBoot(rt)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		rt.Membership().RunRecentExpiry(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	waitShown(t, st, []string{"c-10h"}, "under the default 24h")

	writeSetting(t, set, settings.KeyHistoryWindowHours, 6)
	rt.SettingsWritten(t.Context(), []string{settings.KeyHistoryWindowHours})
	waitShown(t, st, []string{}, "after history_window_hours 6")

	writeSetting(t, set, settings.KeyHistoryWindowHours, 72)
	rt.SettingsWritten(t.Context(), []string{settings.KeyHistoryWindowHours})
	waitShown(t, st, []string{"c-10h", "c-30h"}, "after history_window_hours 72")

	writeSetting(t, set, settings.KeyChatRetentionDays, 1)
	rt.SettingsWritten(t.Context(), []string{settings.KeyChatRetentionDays})
	waitShown(t, st, []string{"c-10h"}, "after chat_retention_days 1 caps 72h at a day")
}
