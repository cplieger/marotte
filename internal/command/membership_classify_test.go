package command

import (
	"context"
	"os"
	"reflect"
	"slices"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

// membershipDestructive are the *Membership methods that remove a chat record or tear one down; each takes the
// identity it acts on.
var membershipDestructive = []string{"DeleteChatAndCloseTabs", "RetentionClose"}

// membershipNonDestructive are every other exported *Membership method, each with why it removes no record.
var membershipNonDestructive = map[string]string{
	"AdmitRunPurge":        "gates a run's purge; it removes no chat record",
	"BeginMessage":         "admits a message into an existing chat",
	"CreateChatAndOpen":    "creates a record and opens its tab",
	"EditorTabAt":          "reads the tab set",
	"FollowRename":         "moves file tabs",
	"HealBotTabs":          "reopens or clears Bot tabs; a closed Bot is left",
	"HistoryWindowChanged": "wakes the History expiry",
	"OpenTab":              "opens a tab for an existing record",
	"ReconcileTabs":        "rewrites keep facts",
	"RunRecentExpiry":      "hides expired History rows",
	"SetLaunchChats":       "grows a run tab's holders",
	"SetRetentionWake":     "wires a callback",
	"SetRuleIndex":         "wires the rule index",
	"SettleOwed":           "releases owed keep facts",
	"WakeRetention":        "asks for a purge pass",
}

// membershipMisclassified names each exported method of typ in neither table or both, and each destructive one that
// takes no RecordID, directly or as a field of a struct it takes by value or pointer.
func membershipMisclassified(typ reflect.Type, destructive []string, nonDestructive map[string]string) []string {
	var out []string
	for m := range typ.Methods() {
		d, n := slices.Contains(destructive, m.Name), nonDestructive[m.Name] != ""
		switch {
		case d == n:
			out = append(out, m.Name+": classified in neither table or both")
		case d && !takesRecordID(m.Type):
			out = append(out, m.Name+": destructive but takes no RecordID")
		}
	}
	return out
}

func takesRecordID(fn reflect.Type) bool {
	record := reflect.TypeFor[marotte.RecordID]()
	for in := range fn.Ins() {
		if in.Kind() == reflect.Pointer {
			in = in.Elem()
		}
		if in == record {
			return true
		}
		if in.Kind() == reflect.Struct {
			for f := range in.Fields() {
				if f.Type == record {
					return true
				}
			}
		}
	}
	return false
}

func TestMembershipClassification_EveryExportedMethodIsClassified(t *testing.T) {
	if bad := membershipMisclassified(reflect.TypeFor[*Membership](), membershipDestructive, membershipNonDestructive); len(bad) != 0 {
		t.Errorf("misclassified methods: %v", bad)
	}
}

type membershipClassifyFixture struct{}

func (membershipClassifyFixture) Listed()                   {}
func (membershipClassifyFixture) Unlisted()                 {}
func (membershipClassifyFixture) Destroy(string)            {}
func (membershipClassifyFixture) DestroyNamed(*DeleteCheck) {}

func TestMembershipClassification_RefusesAnUnclassifiedMethodAndAnUnnamedDestroy(t *testing.T) {
	got := membershipMisclassified(reflect.TypeFor[membershipClassifyFixture](), []string{"Destroy", "DestroyNamed"},
		map[string]string{"Listed": "reads"})

	want := []string{"Destroy: destructive but takes no RecordID", "Unlisted: classified in neither table or both"}
	if !slices.Equal(got, want) {
		t.Errorf("misclassified = %v, want %v", got, want)
	}
}

// Every destructive Membership method, handed record A's identity while record B holds the id, leaves B whole: its
// header, its directory with its memory file, and its sessions, with no chat_deleted and no teardown.
func TestMembershipDestructive_RecordBAtTheIdSurvivesRecordAsIdentity(t *testing.T) {
	rows := map[string]func(ctx context.Context, h *recordHost, id marotte.ChatID, a marotte.RecordID){
		"DeleteChatAndCloseTabs": func(ctx context.Context, h *recordHost, id marotte.ChatID, a marotte.RecordID) {
			_ = h.mem.DeleteChatAndCloseTabs(ctx, id, "op-del", nil, recordCheck(a, true))
		},
		"RetentionClose": func(ctx context.Context, h *recordHost, id marotte.ChatID, a marotte.RecordID) {
			h.mem.RetentionClose(ctx, id, a, []string{"sess_b"})
		},
	}
	for _, name := range membershipDestructive {
		if rows[name] == nil {
			t.Errorf("destructive %s has no B-at-the-id row", name)
		}
	}
	for name, run := range rows {
		t.Run(name, func(t *testing.T) {
			real := newRealStore(t)
			h := newRecordHost(t, real, real, retentionOn)
			id := createBot(t, h.mem, "op-b")
			if _, err := real.Mutate(t.Context(), id, func(c *marotte.Chat, _ bool) bool { c.RecordSession("sess_b"); return true }); err != nil {
				t.Fatal(err)
			}
			memory := h.writeMemory(t, id)
			mark := len(eventTypes(h.bus))

			run(t.Context(), h, id, "r-a")
			h.life.wg.Wait()

			if _, found, _ := real.Lookup(t.Context(), id); !found {
				t.Fatal("B's header is gone")
			}
			if _, err := os.Stat(memory); err != nil {
				t.Errorf("B's memory file: %v", err)
			}
			if real.SessionInTeardown("sess_b") || real.InTeardown(id) {
				t.Error("B's id or session was fenced")
			}
			if _, ran := h.teardown.deletedByChain[id]; ran {
				t.Error("a teardown ran for B")
			}
			for _, typ := range eventTypes(h.bus)[mark:] {
				if typ == marotte.EventChatDeleted {
					t.Error("chat_deleted was published for B")
				}
			}
		})
	}
}
