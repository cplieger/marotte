// Package keyedlock is a mutex per key, for writes that must not interleave per resource rather
// than per process. A key's entry lives only while a holder or a waiter has it, so the map holds
// only keys in use.
package keyedlock

import (
	"context"
	"sync"
)

// Locks is a set of mutexes by key. Its zero value is ready to use.
type Locks[K comparable] struct {
	m  map[K]*entry
	mu sync.Mutex
}

type entry struct {
	// held is a one-slot semaphore, so a waiter can give up on its context.
	held chan struct{}
	refs int
}

// Lock takes key's lock, waiting while another holder has it, and answers the unlock, which must
// be called once.
func (l *Locks[K]) Lock(key K) (unlock func()) {
	unlock, _ = l.LockContext(context.Background(), key)
	return unlock
}

// LockContext is Lock giving up when ctx ends first, with ctx's error and no lock held.
func (l *Locks[K]) LockContext(ctx context.Context, key K) (unlock func(), err error) {
	l.mu.Lock()
	if l.m == nil {
		l.m = make(map[K]*entry)
	}
	e, ok := l.m[key]
	if !ok {
		e = &entry{held: make(chan struct{}, 1)}
		l.m[key] = e
	}
	e.refs++
	l.mu.Unlock()
	release := func() {
		l.mu.Lock()
		e.refs--
		if e.refs == 0 {
			delete(l.m, key)
		}
		l.mu.Unlock()
	}
	unlock = func() {
		<-e.held
		release()
	}
	select {
	case e.held <- struct{}{}:
	case <-ctx.Done():
		release()
		return nil, ctx.Err()
	}
	// select picks at random between two ready cases, so the send can win against an ended ctx.
	if err := ctx.Err(); err != nil {
		unlock()
		return nil, err
	}
	return unlock, nil
}

// Len is how many keys have a holder or a waiter.
func (l *Locks[K]) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.m)
}
