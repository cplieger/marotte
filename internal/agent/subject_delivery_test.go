package agent

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/cplieger/marotte/internal/forges"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/subject"
)

// deliveryGolden is the frame each kind's canned change publishes, which subject-delivery.browser.test.ts
// delivers into a page holding that kind shown.
const deliveryGolden = "testdata/subject-delivery.golden.json"

// deliveryCase is one kind's golden row. Topic is what the hub publishes on; Scope is the topic the
// page holds for (Kind, TopicRef) through topicOf, so the suite can check the two agree.
type deliveryCase struct {
	Data     json.RawMessage   `json:"data"`
	Kind     subject.Kind      `json:"kind"`
	Ref      string            `json:"ref"`
	TopicRef string            `json:"topic_ref"`
	Type     marotte.EventType `json:"type"`
	Topic    string            `json:"topic"`
	Scope    string            `json:"scope"`
}

// cannedFacts is the canned instance the Browser Mode suite boots (static-src/perf/canned/facts.json):
// each change names its chats, run and tabs so its frame lands on a subject the booted page holds.
type cannedFacts struct {
	Run        string            `json:"run"`
	LongChat   marotte.ChatID    `json:"long_chat"`
	StreamChat marotte.ChatID    `json:"stream_chat"`
	RunParent  marotte.ChatID    `json:"run_parent"`
	Tabs       map[string]string `json:"tabs"`
	// LongHeader is the long chat's header as the canned chat list answers it.
	LongHeader marotte.ChatHeader `json:"-"`
	// StreamTurn is the turn the stream chat's recorded live window opens.
	StreamTurn string `json:"-"`
}

func readCannedFacts(t *testing.T) cannedFacts {
	t.Helper()
	raw, err := os.ReadFile(filepath.FromSlash("../../static-src/perf/canned/facts.json"))
	if err != nil {
		t.Fatalf("read the canned facts: %v", err)
	}
	var f cannedFacts
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatalf("decode the canned facts: %v", err)
	}
	if f.Run == "" || f.LongChat == "" || f.StreamChat == "" || f.RunParent == "" || f.Tabs[string(f.LongChat)] == "" {
		t.Fatalf("the canned facts name no run, long, stream or run-parent chat, or no tab for the long chat: %+v", f)
	}
	f.LongHeader = cannedHeader(t, f.LongChat)
	f.StreamTurn = cannedStreamTurn(t)
	return f
}

// cannedHeader is chatID's row in the canned GET /api/chats answer.
func cannedHeader(t *testing.T, chatID marotte.ChatID) marotte.ChatHeader {
	t.Helper()
	files, err := filepath.Glob(filepath.FromSlash("../../static-src/perf/canned/answers/GET-api-chats.*.json"))
	if err != nil || len(files) != 1 {
		t.Fatalf("the canned set has %d chat list answers, want 1 (%v)", len(files), err)
	}
	raw, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatalf("read the canned chat list: %v", err)
	}
	var answer struct {
		Body struct {
			Chats []marotte.ChatHeader `json:"chats"`
		} `json:"body"`
	}
	if err := json.Unmarshal(raw, &answer); err != nil {
		t.Fatalf("decode the canned chat list: %v", err)
	}
	for _, h := range answer.Body.Chats {
		if h.ID == string(chatID) {
			return h
		}
	}
	t.Fatalf("the canned chat list has no %s", chatID)
	return marotte.ChatHeader{}
}

// cannedStreamTurn is the turn the stream chat's recorded live window opens with its first frame.
func cannedStreamTurn(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.FromSlash("../../static-src/perf/canned/frames/stream.prompt-shown.chat-stream-live.json"))
	if err != nil {
		t.Fatalf("read the stream chat's live window: %v", err)
	}
	var window struct {
		Frames []struct {
			Envelope struct {
				Type    marotte.EventType `json:"type"`
				Payload struct {
					Entry struct {
						Turn string `json:"turn"`
					} `json:"entry"`
				} `json:"payload"`
			} `json:"envelope"`
		} `json:"frames"`
	}
	if err := json.Unmarshal(raw, &window); err != nil {
		t.Fatalf("decode the stream chat's live window: %v", err)
	}
	if len(window.Frames) == 0 || window.Frames[0].Envelope.Type != marotte.EventTurnOpened || window.Frames[0].Envelope.Payload.Entry.Turn == "" {
		t.Fatal("the stream chat's live window does not open with a turn_opened naming its turn")
	}
	return window.Frames[0].Envelope.Payload.Entry.Turn
}

// cannedChange is one kind's canned change: the digest ref it changes, the ref its topic is
// spelled from (the chat for live_turn, else the digest ref), and the event its writer publishes.
type cannedChange struct {
	ref, topicRef string
	ev            marotte.ServerEvent
}

// cannedForge is the forge connection the canned inventory answer lists.
const cannedForge = `gitea:127.0.0.1\:19960`

// deliveryChanges is one canned change per kind, built with the payload and stamp its writer publishes.
// A kind with no entry fails TestSubjectDelivery_Golden.
func deliveryChanges(t *testing.T, f cannedFacts) map[subject.Kind]func() cannedChange {
	t.Helper()
	stamp := func(k subject.Kind, ref, v string) *marotte.SubjectStamp {
		return marotte.NewSubjectStamp(string(k), ref, v)
	}
	at := func(ref string, ev marotte.ServerEvent) cannedChange {
		return cannedChange{ref: ref, topicRef: ref, ev: ev}
	}
	// The page opens it with the live window's first frame before this change is sent.
	liveTurn := f.StreamTurn
	return map[subject.Kind]func() cannedChange{
		subject.KindChats: func() cannedChange {
			h := f.LongHeader
			h.Name = "Renamed"
			ev := marotte.NewEvent(marotte.EventChatUpdated, f.LongChat, h)
			ev.Subject = stamp(subject.KindChats, "", "2")
			return at("", ev)
		},
		// A resend taking the draft: the one draft_changed the chat a device is typing in applies
		// (a plain draft frame is for the chats it is not typing in).
		subject.KindChat: func() cannedChange {
			ev := marotte.NewEvent(marotte.EventDraftChanged, f.LongChat, marotte.DraftChangedPayload{Taken: "draft"})
			ev.Subject = stamp(subject.KindChat, string(f.LongChat), "2")
			return at(string(f.LongChat), ev)
		},
		// A live turn's change is its next entry; its version is the entry's seq.
		subject.KindLiveTurn: func() cannedChange {
			return cannedChange{ref: liveTurn, topicRef: string(f.StreamChat), ev: marotte.NewEvent(marotte.EventEntryAppended, f.StreamChat,
				marotte.EntryAppendedPayload{Entry: textEntry(t, liveTurn, 1, "hello")})}
		},
		subject.KindRunTurn: func() cannedChange {
			const turn = "t-syn00001012"
			ev := marotte.NewEvent(marotte.EventEntryAppended, "",
				marotte.EntryAppendedPayload{WorkflowID: f.Run, Entry: textEntry(t, turn, 19, "step")})
			ev.Topic = marotte.RunTopic(f.Run)
			return at(f.Run+"/"+turn, ev)
		},
		subject.KindPending: func() cannedChange {
			return at("", marotte.NewEvent(marotte.EventPermissionNeeded, f.LongChat,
				marotte.PermissionNeededPayload{ToolCallID: "call-1", Title: "Run ls"}))
		},
		subject.KindRuns: func() cannedChange {
			ev := marotte.NewEvent(marotte.EventLiveRun, "",
				marotte.LiveRunPayload{WorkflowID: f.Run, ChatID: string(f.RunParent), Live: false})
			ev.Subject = stamp(subject.KindRuns, "", "2")
			return at("", ev)
		},
		subject.KindTabs: func() cannedChange {
			ev := marotte.NewEvent(marotte.EventTabsChanged, "", marotte.TabsChangedPayload{
				RemovedIDs: []string{f.Tabs[string(f.LongChat)]}, Version: 2,
			})
			ev.Subject = stamp(subject.KindTabs, "", "2")
			return at("", ev)
		},
		// The catalog has no change event: its holders read it when they open, so its case is the
		// read the holder issues, with no frame.
		subject.KindCatalog: nil,
		subject.KindStatus: func() cannedChange {
			// The run parent's tab is not the shown one and its last turn completed, so its dot
			// draws the wait (a failed turn's dot outranks it).
			return at("", marotte.NewEvent(marotte.EventChatStatus, f.RunParent,
				marotte.ChatStatusPayload{Status: marotte.ChatStatusWaitingOnUser, Description: "the diff"}))
		},
		subject.KindForgeInventory: func() cannedChange {
			ev := marotte.NewEvent(marotte.EventForgeInventory, "", forges.InventoryChangedPayload{Entry: forges.InventoryEntry{
				ForgeID: cannedForge, Account: "CA000000000000000000000000", State: "ready", CycleID: "3", Credential: "expired",
			}})
			ev.Subject = stamp(subject.KindForgeInventory, cannedForge, "2")
			return at(cannedForge, ev)
		},
		subject.KindMCPStatus: func() cannedChange {
			ev := marotte.NewEvent(marotte.EventMCPStatus, "", marotte.MCPStatusPayload{
				Server: "server-000", Status: &marotte.MCPServerStatus{Name: "server-000", State: "connected", Origin: "user"},
			})
			ev.Subject = stamp(subject.KindMCPStatus, "", "2")
			return at("", ev)
		},
		subject.KindMCPIdentityProvider: func() cannedChange {
			ev := marotte.NewEvent(marotte.EventMCPIdentityProvider, "", marotte.MCPIdentityProviderPayload{
				Known: true, SigningIn: true,
			})
			ev.Subject = stamp(subject.KindMCPIdentityProvider, "", "2")
			return at("", ev)
		},
	}
}

// TestSubjectDelivery_Golden runs each kind's canned change through emit and pins the published
// type, topic and data in deliveryGolden, in internal/subject's declaration order, which the
// Browser Mode suite reads. Regenerate with
// UPDATE_GOLDEN=1 go test ./internal/agent/ -run TestSubjectDelivery_Golden.
func TestSubjectDelivery_Golden(t *testing.T) {
	changes := deliveryChanges(t, readCannedFacts(t))
	var cases []deliveryCase
	for _, kind := range subjectKinds(t) {
		change, listed := changes[kind]
		if !listed {
			t.Errorf("subject.Kind %q has no canned change: subject-delivery cannot prove its event reaches a shown holder", kind)
			continue
		}
		scope := func(ref string) string {
			topic, ok := subject.TopicOf(kind, ref)
			if !ok {
				t.Errorf("subject.Kind %q has no topic row", kind)
			}
			return topic
		}
		if change == nil {
			cases = append(cases, deliveryCase{Kind: kind, Scope: scope("")})
			continue
		}
		h, _, _ := newTestHub()
		base := len(h.bus.fanout.Snapshot())
		c := change()
		h.bus.emit(c.ev)
		ring := h.bus.fanout.Snapshot()[base:]
		if len(ring) != 1 {
			t.Errorf("%s: emit published %d frames, want 1", kind, len(ring))
			continue
		}
		var frame struct {
			Subject *marotte.SubjectStamp `json:"subject"`
			Type    marotte.EventType     `json:"type"`
		}
		if err := json.Unmarshal(ring[0].Event.Data, &frame); err != nil {
			t.Fatalf("%s: decode the published frame: %v", kind, err)
		}
		if frame.Subject != nil && frame.Subject.Kind != string(kind) {
			t.Errorf("%s: the frame is stamped %q, not its own kind", kind, frame.Subject.Kind)
		}
		cases = append(cases, deliveryCase{
			Kind: kind, Ref: c.ref, TopicRef: c.topicRef, Type: frame.Type, Topic: ring[0].Event.Topic, Scope: scope(c.topicRef),
			Data: json.RawMessage(ring[0].Event.Data),
		})
	}
	got, err := json.MarshalIndent(cases, "", "  ")
	if err != nil {
		t.Fatalf("marshal the golden: %v", err)
	}
	got = append(got, '\n')
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(filepath.FromSlash(deliveryGolden), got, 0o600); err != nil {
			t.Fatalf("write %s: %v", deliveryGolden, err)
		}
		return
	}
	want, err := os.ReadFile(filepath.FromSlash(deliveryGolden))
	if err != nil {
		t.Fatalf("read %s: %v\nRegenerate with: UPDATE_GOLDEN=1 go test ./internal/agent/ -run TestSubjectDelivery_Golden", deliveryGolden, err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s is stale\nRegenerate with: UPDATE_GOLDEN=1 go test ./internal/agent/ -run TestSubjectDelivery_Golden\ngot:\n%s", deliveryGolden, got)
	}
}
