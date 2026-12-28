// Package chattest opens a chat store for the tests of other packages.
package chattest

import (
	"testing"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/testsupport"
)

// Open is chat.NewStore over a database in dir (testsupport.ChatDB), with dir for the Bots' folders too.
func Open(t testing.TB, dir string, opts ...chat.StoreOption) (*chat.Store, error) {
	t.Helper()
	return chat.NewStore(testsupport.ChatDB(t, dir), dir, opts...)
}
