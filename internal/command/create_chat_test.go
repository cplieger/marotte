package command

// Server-minted ids remove the free idempotency a client-chosen id gave, so a retry would mint a
// second chat; the Idempotency-Key header covers its 5-minute cache and the op ledger the
// fall-through. These tests read the STORE, since "one chat, not two" is a store fact.

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/ids"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport"
)

// createReq builds a create_chat envelope. chatID is normally EMPTY — that
// absence is what tells the handler to mint.
func createReq(t *testing.T, chatID marotte.ChatID, p marotte.CreateChatCommand) *marotte.ClientCommand {
	t.Helper()
	payload, err := json.Marshal(p)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return &marotte.ClientCommand{Type: marotte.CmdCreateChat, ChatID: chatID, Payload: payload}
}

// The reply is what makes server minting workable at all, so a test that only inspected the store
// would pass with the chat returned to nobody.
func chatIDOfResponse(t *testing.T, body any) marotte.ChatID {
	t.Helper()
	m, ok := body.(map[string]any)
	if !ok {
		t.Fatalf("response is %T, want a map carrying the chat", body)
	}
	h, ok := m["chat"].(marotte.ChatHeader)
	if !ok {
		t.Fatalf("response has no chat header: %+v", m)
	}
	return marotte.ChatID(h.ID)
}

// storedIDs is every chat the store holds, which is the population "one chat, not
// two" is a claim about.
func storedIDs(t *testing.T, store *testsupport.InMemoryChatStore) []marotte.ChatID {
	t.Helper()
	var out []marotte.ChatID
	headers, err := store.List(t.Context())
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	for _, h := range headers {
		out = append(out, marotte.ChatID(h.ID))
	}
	return out
}

func TestCmdCreateChat_MintsAndReturns(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	host := newTestHost(t, store)

	body, err := cmdCreateChat(t.Context(), newTestMembership(t, host),
		createReq(t, "", marotte.CreateChatCommand{OpID: "op-1", Name: "Tangent notes", Model: "model-a-5"}))

	if statusOf(err) != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", statusOf(err), errText(err))
	}
	id := chatIDOfResponse(t, body)
	if !strings.HasPrefix(string(id), "c-") || !ids.ValidChatID(string(id)) {
		t.Errorf("returned id %q is not a valid minted chat id", id)
	}
	c, ok, _ := store.Lookup(t.Context(), id)
	if !ok {
		t.Fatalf("the returned chat %q is not in the store", id)
	}
	if c.Name != "Tangent notes" || c.Model != "model-a-5" {
		t.Errorf("stored chat = {name:%q model:%q}, want the payload's name and model", c.Name, c.Model)
	}
}

// TestCmdCreateChat_RepeatOpReturnsOneChat — a server-minted id must not be minted
// twice for one op, which is the ledger's whole reason to exist. Both attempts carry the same
// op id, which is what the client sends when the action framework retries a
// dispatch or the user presses Retry on the failure toast.
func TestCmdCreateChat_RepeatOpReturnsOneChat(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	host := newTestHost(t, store)
	ops := newTestMembership(t, host)
	req := func() *marotte.ClientCommand {
		return createReq(t, "", marotte.CreateChatCommand{OpID: "op-retry"})
	}

	first, err := cmdCreateChat(t.Context(), ops, req())
	if statusOf(err) != http.StatusOK {
		t.Fatalf("first attempt: status = %d, want 200 (%s)", statusOf(err), errText(err))
	}
	second, err := cmdCreateChat(t.Context(), ops, req())
	if statusOf(err) != http.StatusOK {
		t.Fatalf("retry: status = %d, want 200 (%s)", statusOf(err), errText(err))
	}

	if got, want := chatIDOfResponse(t, second), chatIDOfResponse(t, first); got != want {
		t.Errorf("retry returned chat %q, want the first attempt's %q", got, want)
	}
	if got := storedIDs(t, store); len(got) != 1 {
		t.Errorf("store holds %d chats (%v), want exactly 1: one gesture is one chat", len(got), got)
	}
}

// TestCmdCreateChat_OpMintedPerAttemptMakesTwoChats pins the client's rule: `op_id` is a dispatch
// ARGUMENT, never minted inside run(), because @cplieger/reactive/actions' runWithRetry re-invokes run() per
// attempt while the idempotency key is computed once. A per-attempt id makes two chats, and no
// server guard can prevent it.
func TestCmdCreateChat_OpMintedPerAttemptMakesTwoChats(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	host := newTestHost(t, store)
	ops := newTestMembership(t, host)

	for _, op := range []string{"op-attempt-1", "op-attempt-2"} {
		if _, err := cmdCreateChat(t.Context(), ops,
			createReq(t, "", marotte.CreateChatCommand{OpID: op})); err != nil {
			t.Fatalf("attempt %s: %v", op, err)
		}
	}

	if got := storedIDs(t, store); len(got) != 2 {
		t.Errorf("store holds %d chats (%v), want 2: a per-attempt op id defeats the ledger, "+
			"which is why the client mints one per GESTURE", len(got), got)
	}
}

// TestCmdCreateChat_NoOpIDMintsEveryTime is the other side of the same rule, and
// it is deliberate rather than a gap: with no correlation id there is no key to
// record a chat under, so every attempt is a new gesture. It is also the shape two
// separate clicks on New chat take, which is accepted rather than guarded against.
func TestCmdCreateChat_NoOpIDMintsEveryTime(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	host := newTestHost(t, store)
	ops := newTestMembership(t, host)

	for range 2 {
		if _, err := cmdCreateChat(t.Context(), ops,
			createReq(t, "", marotte.CreateChatCommand{})); err != nil {
			t.Fatalf("create: %v", err)
		}
	}

	if got := storedIDs(t, store); len(got) != 2 {
		t.Errorf("store holds %d chats (%v), want 2", len(got), got)
	}
}

// TestCmdCreateChat_AcceptsAnExplicitID keeps the cheapest compatibility the
// change allows: the envelope id still works, so no caller is broken by the mint.
func TestCmdCreateChat_AcceptsAnExplicitID(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	host := newTestHost(t, store)

	body, err := cmdCreateChat(t.Context(), newTestMembership(t, host),
		createReq(t, "c-chosen", marotte.CreateChatCommand{}))
	if statusOf(err) != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", statusOf(err), errText(err))
	}

	if got := chatIDOfResponse(t, body); got != "c-chosen" {
		t.Errorf("returned %q, want the id the envelope named", got)
	}
	if _, ok, _ := store.Lookup(t.Context(), "c-chosen"); !ok {
		t.Error("the chat was not created under the id the envelope named")
	}
}

func TestCmdCreateChat_Refusals(t *testing.T) {
	cases := []struct {
		desc    string
		payload marotte.CreateChatCommand
	}{
		{desc: "a model id that is not an identifier", payload: marotte.CreateChatCommand{Model: "../etc/passwd"}},
		{desc: "a name over the cap", payload: marotte.CreateChatCommand{Name: strings.Repeat("n", marotte.MaxChatNameBytes+1)}},
		{desc: "an op id with a path separator", payload: marotte.CreateChatCommand{OpID: "op/../x"}},
		{desc: "an op id over the identifier cap", payload: marotte.CreateChatCommand{OpID: strings.Repeat("o", 129)}},
	}
	for _, tc := range cases {
		t.Run(tc.desc, func(t *testing.T) {
			store := testsupport.NewInMemoryChatStore()
			host := newTestHost(t, store)

			_, err := cmdCreateChat(t.Context(), newTestMembership(t, host), createReq(t, "", tc.payload))

			if statusOf(err) != http.StatusBadRequest {
				t.Errorf("status = %d, want 400 for %s", statusOf(err), tc.desc)
			}
			if got := storedIDs(t, store); len(got) != 0 {
				t.Errorf("a refused create left %d chats behind (%v), want none", len(got), got)
			}
		})
	}
}

// TestCreateLedger_ResolvesOncePerOp is the property every caller relies on:
// reserve and mint happen under ONE lock, so an overlapping repeat cannot mint a
// second id.
func TestCreateLedger_ResolvesOncePerOp(t *testing.T) {
	l := newCreateLedger()
	mints := 0
	mint := func() marotte.ChatID {
		mints++
		return marotte.NewChatID()
	}

	first, replay := l.resolve("op-a", mint)
	if replay {
		t.Error("the first resolve reported a replay")
	}
	second, replay := l.resolve("op-a", mint)
	if !replay {
		t.Error("the repeat did not report a replay")
	}

	if first != second {
		t.Errorf("resolve returned %q then %q, want one id for one op", first, second)
	}
	if mints != 1 {
		t.Errorf("minted %d ids, want 1", mints)
	}
}

// TestCreateLedger_ExpiresAndBounds covers the two things that make the map safe
// to keep in memory. The TTL is checked through an injected clock rather than a
// sleep: the real value is ten minutes.
func TestCreateLedger_ExpiresAndBounds(t *testing.T) {
	t.Run("an op past its TTL mints again", func(t *testing.T) {
		l := newCreateLedger()
		now := time.Now()
		l.now = func() time.Time { return now }

		first, _ := l.resolve("op-a", marotte.NewChatID)
		now = now.Add(createOpTTL + time.Second)
		second, replay := l.resolve("op-a", marotte.NewChatID)

		if replay {
			t.Error("an expired op reported a replay")
		}
		if first == second {
			t.Error("an expired op resolved to the same chat, so the TTL did nothing")
		}
	})

	t.Run("the map stays under its cap", func(t *testing.T) {
		l := newCreateLedger()
		l.maxN = 8
		for i := range 200 {
			l.resolve("op-"+string(rune('a'+i%26))+string(rune('a'+i/26)), marotte.NewChatID)
		}

		l.mu.Lock()
		n := len(l.ops)
		l.mu.Unlock()
		if n > l.maxN {
			t.Errorf("ledger holds %d entries, want at most %d", n, l.maxN)
		}
	})

	t.Run("an empty op is never recorded", func(t *testing.T) {
		l := newCreateLedger()
		first, replay := l.resolve("", marotte.NewChatID)
		second, _ := l.resolve("", marotte.NewChatID)

		if replay {
			t.Error("an empty op reported a replay")
		}
		if first == second {
			t.Error("an empty op resolved to one chat twice; there is no key to record it under")
		}
		l.mu.Lock()
		n := len(l.ops)
		l.mu.Unlock()
		if n != 0 {
			t.Errorf("ledger recorded %d entries for an empty op, want 0", n)
		}
	})
}

// A create naming no model opens on kiro-cli's saved default; one naming a model keeps it.
func TestCmdCreateChat_SeedsKiroDefaultModel(t *testing.T) {
	cases := map[string]struct {
		named, want string
	}{
		"no model names the default": {want: "claude-default"},
		"a named model is kept":      {named: "model-a-5", want: "model-a-5"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			store := testsupport.NewInMemoryChatStore()
			host := newTestHost(t, store)
			mem := newMembership(&membershipDeps{
				Teardown: &recordingTeardown{}, Chats: withKeep(host), Sessions: claimsOf(host), Runs: &fakeRunOwner{},
				DefaultModel: func() string { return "claude-default" },
			})

			body, err := cmdCreateChat(t.Context(), mem,
				createReq(t, "", marotte.CreateChatCommand{OpID: "op-seed", Model: tc.named}))
			if statusOf(err) != http.StatusOK {
				t.Fatalf("status = %d, want 200 (%s)", statusOf(err), errText(err))
			}
			c, ok, _ := store.Lookup(t.Context(), chatIDOfResponse(t, body))
			if !ok {
				t.Fatal("the created chat is not in the store")
			}
			if c.Model != tc.want {
				t.Errorf("stored model = %q, want %q", c.Model, tc.want)
			}
		})
	}
}
