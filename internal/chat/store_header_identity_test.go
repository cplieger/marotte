package chat

import (
	"errors"
	"os"
	"testing"
)

// A record names its chat; one saved as a's that names b, or no chat at all, is corruption. Read as a's record, a
// foreign one would hand b's Bot block (and its memory directory) to a's session-chain check.
var foreignHeaders = map[string]string{
	"another chat's id": `{"id":"b","name":"b","bot":{"memory":true}}`,
	"null":              `null`,
	"an empty object":   `{}`,
}

func TestLookup_AHeaderNamingAnotherChatIsCorruption(t *testing.T) {
	for name, body := range foreignHeaders {
		t.Run(name, func(t *testing.T) {
			s, _ := newTestStore(t)
			seedChats(t, s, "a", "b")
			writeRawChat(t, s.dir, "a", body)

			c, found, err := s.Lookup(t.Context(), "a")
			if err == nil || errors.Is(err, os.ErrNotExist) {
				t.Fatalf("Lookup(a) = %+v, found %v, err %v; want a corruption error, never a record or absence", c, found, err)
			}
			if found || c != nil {
				t.Errorf("Lookup(a) answered a record (found %v, %+v) beside its error", found, c)
			}
		})
	}
}

func TestList_AHeaderNamingAnotherChatFailsTheList(t *testing.T) {
	for name, body := range foreignHeaders {
		t.Run(name, func(t *testing.T) {
			s, _ := newTestStore(t)
			seedChats(t, s, "a", "b")
			writeRawChat(t, s.dir, "a", body)

			if headers, err := s.List(t.Context()); !errors.Is(err, errChatsUnread) {
				t.Errorf("List() = %+v, %v; want errChatsUnread: a's header names no chat a", headers, err)
			}
		})
	}
}
