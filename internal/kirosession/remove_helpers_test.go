//go:build linux

package kirosession

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// testReaper is New with a storage authority and a journal attached, as composition attaches them: the config
// root sits in the home's parent-free test folder, ws is a configured work dir when it exists.
func testReaper(t *testing.T, sessions, ws string) *Reaper {
	t.Helper()
	r := New(sessions, ws)
	key := t.Name() + "\x00" + sessions + "\x00" + ws
	if rc, ok := testRecoveries.Load(key); ok {
		r.attachRecovery(rc.(*recovery))
		return r
	}
	home := filepath.Dir(sessions)
	cfg := filepath.Join(home, ".test-config")
	if err := os.MkdirAll(cfg, 0o700); err != nil {
		t.Fatal(err)
	}
	var work []string
	if info, err := os.Stat(ws); err == nil && info.IsDir() {
		work = append(work, filepath.Clean(ws))
	}
	asLocal(t, append([]string{cfg, home}, work...)...)
	// A first ledger on a boot under a day old holds every backlog run pending; the tests run on an old boot unless
	// they set the clock themselves.
	if prev := bootNow; !clockFaked && prev() < runClockQuarantine {
		bootNow = func() time.Duration { return prev() + runClockQuarantine }
		t.Cleanup(func() { bootNow = prev })
	}
	a := openTestAuthority(t, authRoots{cfg: cfg, home: home}, true)
	l, err := openEndLedger(a.cfg, func() time.Duration { return bootNow() })
	if err != nil {
		t.Fatalf("openEndLedger: %v", err)
	}
	j, err := openRemovalJournal(a.cfg, work)
	if err != nil {
		t.Fatalf("openRemovalJournal: %v", err)
	}
	t.Cleanup(j.Close)
	dirs := map[string]*dirHandle{}
	for _, w := range work {
		d := openTestRoot(t, w, kindWork)
		dirs[w] = d
	}
	rc := &recovery{
		Authority: a, Journal: j, Ledger: l, Work: dirs, Refs: func(string) (bool, error) { return false, nil },
		Clock: func() (R, bool) { return 100, true },
	}
	testRecoveries.Store(key, rc)
	t.Cleanup(func() { testRecoveries.Delete(key) })
	r.attachRecovery(rc)
	return r
}

// clockFaked is set while a test's fakeClock stands in for CLOCK_BOOTTIME and the wall.
var clockFaked bool

// testRecoveries shares one authority and journal among a test's reapers over one store, as one process would.
var testRecoveries sync.Map

// rAt is wall instant t on the recorded clock of a test reaper's first ledger: on a host booted more than a day ago
// that ledger starts R at the wall, so R and the wall agree to within the test's runtime.
func rAt(t time.Time) R { return R(t.UnixNano()) }
