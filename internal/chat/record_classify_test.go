package chat

import (
	"context"
	"os"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/chat/archive"
	"github.com/cplieger/marotte/internal/marotte"
)

// storeDestructive are the *Store methods that remove a chat record; each takes the identity it acts on.
var storeDestructive = []string{"Delete", "DeleteDoomed", "DeleteIf", "PurgeIdle"}

// storeNonDestructive are every other exported *Store method, each with why it removes no record.
var storeNonDestructive = map[string]string{
	"All":                       "reads every header",
	"AnnounceHeader":            "broadcasts a header it does not change",
	"Append":                    "appends to a log",
	"AppendAfterTurn":           "appends to a log",
	"AppendBetweenTurns":        "appends to a log",
	"AppendLate":                "appends to a log",
	"AppendSubagentLate":        "appends to a child log",
	"AwaitsRunName":             "reads a keep fact",
	"Boot":                      "answers the boot id",
	"BotIDs":                    "reads the Bot set",
	"ChatGone":                  "reads whether a record is absent",
	"ClearUnattributed":         "drops a run mark",
	"DepartedName":              "reads a tombstone",
	"Dir":                       "answers the base directory",
	"EmptyCompactions":          "reads a log",
	"EndStop":                   "drops a stop hold",
	"EndTeardown":               "lifts a fence a deletion installed",
	"EndTurn":                   "closes a turn in a log",
	"HeldSessions":              "reads keep facts",
	"HeldSubmission":            "reads a log",
	"Hold":                      "adds a keep fact",
	"HoldOrPend":                "adds a keep fact",
	"HoldTurn":                  "adds a keep fact",
	"HoldsTurnsOf":              "reads a log",
	"HoldUnattributed":          "adds a run mark",
	"InTeardown":                "reads a fence",
	"List":                      "reads every header",
	"Lookup":                    "reads a header",
	"Markdown":                  "reads a log",
	"Mutate":                    "writes or creates a header",
	"NewestRevert":              "reads a log",
	"NewestTurn":                "reads a log",
	"OpenSubagentTurn":          "opens a turn in a child log",
	"OpenTurn":                  "opens a turn in a log",
	"Page":                      "reads a log",
	"PromptAttachmentPaths":     "reads a log",
	"PromptReceipt":             "reads a log",
	"PromptTarget":              "reads a log",
	"PromptTexts":               "reads a log",
	"PublishIfPresent":          "publishes a header it does not change",
	"ReadBound":                 "reads a log position",
	"Reconcile":                 "rewrites a log",
	"ReconcileKeep":             "rewrites keep facts",
	"RecordSubagent":            "writes a child record",
	"Reconciled":                "reads the reconcile set",
	"RegisterRoutes":            "mounts read routes",
	"ResentKeys":                "reads a log",
	"Release":                   "drops a keep fact",
	"Revert":                    "appends a rewind record",
	"Rollback":                  "drops a keep fact",
	"SearchAll":                 "reads every log",
	"SessionInTeardown":         "reads a fence",
	"SessionOwners":             "reads every header",
	"SetAttachments":            "writes composer state",
	"SetDraft":                  "writes composer state",
	"SuggestDraft":              "writes composer state",
	"Sink":                      "answers a log sink",
	"SubagentEntries":           "reads a child log",
	"SubagentSink":              "answers a child log sink",
	"SwapTabForStop":            "swaps keep facts",
	"SyncBotFiles":              "writes each Bot's bot.json copy",
	"TurnCount":                 "reads a header counter",
	"TurnPage":                  "reads a log",
	"TurnSeq":                   "reads a log",
	"UnsettledWorkflowMessages": "reads a log",
	"WakeCauses":                "reads wake causes",
	"Warm":                      "opens a log",
	"WriteCounters":             "writes header counters",
}

// serviceNonDestructive are the exported *archive.Service methods: Purge lists (id, record) pairs and removes only
// through PurgeIdle, which takes the listed record.
var serviceNonDestructive = map[string]string{"Purge": "removes only through Store.PurgeIdle with the listed record"}

// misclassified names each exported method of typ that is in neither table or in both, and each destructive one
// that takes no RecordID.
func misclassified(typ reflect.Type, destructive []string, nonDestructive map[string]string) []string {
	var out []string
	record := reflect.TypeFor[marotte.RecordID]()
	for m := range typ.Methods() {
		d, n := slices.Contains(destructive, m.Name), nonDestructive[m.Name] != ""
		switch {
		case d == n:
			out = append(out, m.Name+": classified in neither table or both")
		case d && !takesRecord(m.Type, record):
			out = append(out, m.Name+": destructive but takes no RecordID")
		}
	}
	return out
}

// takesRecord reports whether fn has a RecordID parameter, or a struct parameter with a RecordID field.
func takesRecord(fn, record reflect.Type) bool {
	for in := range fn.Ins() {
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

func TestClassification_EveryExportedMethodIsClassified(t *testing.T) {
	for name, tc := range map[string]struct {
		typ            reflect.Type
		destructive    []string
		nonDestructive map[string]string
	}{
		"chat.Store":      {reflect.TypeFor[*Store](), storeDestructive, storeNonDestructive},
		"archive.Service": {reflect.TypeFor[*archive.Service](), nil, serviceNonDestructive},
	} {
		t.Run(name, func(t *testing.T) {
			if bad := misclassified(tc.typ, tc.destructive, tc.nonDestructive); len(bad) != 0 {
				t.Errorf("misclassified methods: %v", bad)
			}
		})
	}
}

type classifyFixture struct{}

func (classifyFixture) Listed()                       {}
func (classifyFixture) Unlisted()                     {}
func (classifyFixture) Destroy(string)                {}
func (classifyFixture) DestroyNamed(marotte.RecordID) {}

func TestClassification_RefusesAnUnclassifiedMethodAndAnUnnamedDestroy(t *testing.T) {
	got := misclassified(reflect.TypeFor[classifyFixture](), []string{"Destroy", "DestroyNamed"},
		map[string]string{"Listed": "reads"})

	want := []string{"Destroy: destructive but takes no RecordID", "Unlisted: classified in neither table or both"}
	if !slices.Equal(got, want) {
		t.Errorf("misclassified = %v, want %v", got, want)
	}
}

// Every destructive Store method, handed record A's identity while record B holds the id, leaves B whole: its
// header, its directory and its sessions, and announces nothing.
func TestDestructive_RecordBAtTheIdSurvivesRecordAsIdentity(t *testing.T) {
	rows := map[string]func(ctx context.Context, s *Store, a marotte.RecordID) error{
		"Delete": func(ctx context.Context, s *Store, a marotte.RecordID) error {
			_, err := s.Delete(ctx, "c1", a)
			return err
		},
		"DeleteIf": func(ctx context.Context, s *Store, a marotte.RecordID) error {
			_, _, err := s.DeleteIf(ctx, "c1", a, nil)
			return err
		},
		"DeleteDoomed": func(ctx context.Context, s *Store, a marotte.RecordID) error {
			_, _, err := s.DeleteDoomed(ctx, DoomedSample{Chat: "c1", Record: a, Chain: []string{"sess_old"}},
				func(*marotte.Chat) bool { return true })
			return err
		},
		"PurgeIdle": func(ctx context.Context, s *Store, a marotte.RecordID) error {
			_, err := s.PurgeIdle(ctx, "c1", a, time.Now().Add(time.Hour))
			return err
		},
	}
	for _, name := range storeDestructive {
		if rows[name] == nil {
			t.Errorf("destructive %s has no B-at-the-id row", name)
		}
	}
	for name, run := range rows {
		t.Run(name, func(t *testing.T) {
			s, b := newTestStore(t)
			a, replacement := replaceRecord(t, s, "c1")
			ageChat(t, s, "c1", time.Hour)
			s.markReconciled("c1")
			b.reset()

			_ = run(t.Context(), s, a)

			if got := recordOf(t, s, "c1"); got != replacement {
				t.Errorf("record at the id = %q, want B %q", got, replacement)
			}
			dir, err := s.pathFor("c1")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(dir); err != nil {
				t.Errorf("B's directory: %v", err)
			}
			if s.inTeardown("c1") || s.SessionInTeardown("sess_new") {
				t.Error("B's id or session was fenced")
			}
			for _, f := range b.snapshot() {
				if f.Type == marotte.EventChatDeleted {
					t.Errorf("announced %+v for B", f)
				}
			}
		})
	}
}
