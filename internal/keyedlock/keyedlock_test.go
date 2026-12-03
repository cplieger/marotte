package keyedlock

import (
	"sync"
	"testing"
	"time"
)

// One key's holders never overlap; other keys do not wait on it.
func TestLocks_SerializesOneKeyOnly(t *testing.T) {
	var l Locks[string]
	unlock := l.Lock("a")
	other := make(chan struct{})
	go func() {
		l.Lock("b")()
		close(other)
	}()
	select {
	case <-other:
	case <-time.After(5 * time.Second):
		t.Fatal("key b waited on key a")
	}
	got := make(chan struct{})
	go func() {
		l.Lock("a")()
		close(got)
	}()
	select {
	case <-got:
		t.Fatal("a second holder of key a ran while the first held it")
	case <-time.After(50 * time.Millisecond):
	}
	unlock()
	select {
	case <-got:
	case <-time.After(5 * time.Second):
		t.Fatal("the waiter never got key a")
	}
}

// A key is dropped once its last holder unlocks, so the table holds only keys in use.
func TestLocks_DropsAKeyNoOneHolds(t *testing.T) {
	var l Locks[int]
	var wg sync.WaitGroup
	for i := range 64 {
		wg.Go(func() { l.Lock(i % 4)() })
	}
	wg.Wait()
	if n := l.Len(); n != 0 {
		t.Errorf("Len = %d after every holder unlocked, want 0", n)
	}
}

// Concurrent holders of one key see a counter they each bump once with no lost update.
func TestLocks_Concurrent(t *testing.T) {
	var l Locks[string]
	var wg sync.WaitGroup
	n := 0
	for range 200 {
		wg.Go(func() {
			defer l.Lock("k")()
			n++
		})
	}
	wg.Wait()
	if n != 200 {
		t.Errorf("n = %d, want 200", n)
	}
}
