package store

import (
	"errors"

	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/marotte/internal/marotte"
)

// keyRefusedError is why there is no key.
type keyRefusedError struct {
	fault marotte.KeyFault
	says  string
}

func (e *keyRefusedError) Error() string { return e.says }

// refusals are the errors of a store that is away, full or shut, the one that says most first.
var refusals = []struct {
	err  error
	code string
}{
	{sqlitestore.ErrLost, sqlitestore.CondLost},
	{sqlitestore.ErrGone, sqlitestore.CondGone},
	{sqlitestore.ErrUnknown, sqlitestore.CondUnknown},
	{sqlitestore.ErrFull, string(httpwire.CodeStoreFull)},
	{sqlitestore.ErrDisk, sqlitestore.CondFailing},
	{ErrUnavailable, sqlitestore.CondUnreadable},
	{ErrNoSetup, sqlitestore.CondUnreadable},
}

// Refusal is the code of an error that says nothing against the request: the store or the key file is away, and the same
// request can pass later. The codes are those of what is wrong with marotte (internal/conditions), and httpwire's for a
// full disk.
func Refusal(err error) (code string, is bool) {
	if key, ok := errors.AsType[*keyRefusedError](err); ok {
		return string(key.fault), true
	}
	for _, r := range refusals {
		if errors.Is(err, r.err) {
			return r.code, true
		}
	}
	return "", false
}
