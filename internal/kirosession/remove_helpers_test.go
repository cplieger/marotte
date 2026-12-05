//go:build linux

package kirosession

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// testReaper is New with a storage authority and a journal attached, as composition attaches them: the config
// root sits in the home's parent-free test folder, ws is a configured work dir when it exists.
func testReaper(t *testing.T, sessions, ws string) *Reaper {
	t.Helper()
	r := New(sessions, ws)
	key := t.Name() + "\x00" + sessions + "\x00" + ws
	if rc, ok := testRecoveries.Load(key); ok {
		r.attachRecovery(rc.(*Recovery))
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
	a := openTestAuthority(t, authRoots{cfg: cfg, home: home}, true)
	l, err := OpenEndLedger(a.cfg)
	if err != nil {
		t.Fatalf("OpenEndLedger: %v", err)
	}
	j, err := OpenJournal(a.cfg, work)
	if err != nil {
		t.Fatalf("OpenJournal: %v", err)
	}
	t.Cleanup(j.Close)
	dirs := map[string]*Dir{}
	for _, w := range work {
		d := openTestRoot(t, w, kindWork)
		dirs[w] = d
	}
	rc := &Recovery{
		Authority: a, Journal: j, Ledger: l, Work: dirs, Refs: func(string) (bool, error) { return false, nil },
		Clock: func() (R, bool) { return 100, true },
	}
	testRecoveries.Store(key, rc)
	t.Cleanup(func() { testRecoveries.Delete(key) })
	r.attachRecovery(rc)
	return r
}

// testRecoveries shares one authority and journal among a test's reapers over one store, as one process would.
var testRecoveries sync.Map
