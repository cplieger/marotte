// Package keyedlock is a mutex per key, for writes that must not interleave per resource rather
// than per process. A key's entry lives only while a holder or a waiter has it, so the map holds
// only keys in use.
package keyedlock

import "sync"

// Locks is a set of mutexes by key. Its zero value is ready to use.
type Locks[K comparable] struct {
	m  map[K]*entry
	mu sync.Mutex
}

type entry struct {
	mu   sync.Mutex
	refs int
}

// Lock takes key's mutex, waiting while another holder has it, and answers the unlock, which
// must be called once.
func (l *Locks[K]) Lock(key K) (unlock func()) {
	l.mu.Lock()
	if l.m == nil {
		l.m = make(map[K]*entry)
	}
	e, ok := l.m[key]
	if !ok {
		e = &entry{}
		l.m[key] = e
	}
	e.refs++
	l.mu.Unlock()
	e.mu.Lock()
	return func() {
		e.mu.Unlock()
		l.mu.Lock()
		e.refs--
		if e.refs == 0 {
			delete(l.m, key)
		}
		l.mu.Unlock()
	}
}

// Len is how many keys have a holder or a waiter.
func (l *Locks[K]) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.m)
}
