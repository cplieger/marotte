package settings

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/sqlitestore/storetest"
	"github.com/cplieger/go/storewire/settingsapi"
	"github.com/cplieger/marotte/internal/marotte"
)

// loose has every setting that an effect rests on at a value which does more than the one held.
const loose = `{
	"chat_retention_days": 3, "prune_step_logs": true, "nightly_backup": true,
	"workspace_trust": "trusted", "additional_directories": ["/srv/a"], "security_profile": "unrestricted", "bot_auto_approve": true, "bots_by_agents_enabled": true, "supervised_default": false,
	"browse_roots": ["/tmp"], "bridge_env": ["A_TOKEN"], "acp_args": "-v", "tool_catalog_url": "https://example.com/c.json",
	"content_collection_enabled": true,
	"workflows_enabled": true, "chat_local_sessions_enabled": true, "rate_limit_retry_enabled": true
}`

// planted puts body, the body of a PATCH, into f past the check of the folders.
func planted(t *testing.T, f openFile, body string) {
	t.Helper()
	for i, part := range split(t, body) {
		if len(part) > 0 {
			b, err := json.Marshal(part)
			if err != nil {
				t.Fatal(err)
			}
			plant(t, f, all.Names()[i], string(b))
		}
	}
}

func split(t *testing.T, body string) []map[string]json.RawMessage {
	t.Helper()
	bySection, _, err := sorted(patchOf(t, body))
	if err != nil {
		t.Fatal(err)
	}
	return bySection
}

func TestNow_HoldsWhatWaitsAndChosenShowsIt(t *testing.T) {
	f := newFile(t)
	planted(t, f, loose)
	s := Open(t.Context(), f, AgentDirs{}, Past{HasData: true})
	named := 0
	for i, name := range all.Names() {
		if sections[i].isApart() {
			continue // TestBackups_NoneGoesBeforeTheConfirmation
		}
		for _, e := range effectsOf(t, s, name) {
			for _, key := range e.Fields {
				named++
				want, loosened := string(heldJSON(key)), string(patchOf(t, loose)[key])
				if got := string(fieldsOf(s.Now())[key]); got != want || want == loosened {
					t.Errorf("%s waits and reads as %s, want %s and not the chosen %s", key, got, want, loosened)
				}
				if got := string(fieldsOf(s.Chosen())[key]); got != compact(t, loosened) {
					t.Errorf("%s is shown as %s, want the chosen %s", key, got, loosened)
				}
			}
		}
	}
	if named != len(held) {
		t.Errorf("the effects name %d settings, held has %d", named, len(held))
	}
	if days, ok := s.DaysKept(t.Context()); ok || s.PrunesStepLogs(t.Context()) || !s.KeepsClosed() {
		t.Errorf("DaysKept %d, %v, prunes %v, keeps closed %v before the yes", days, ok, s.PrunesStepLogs(t.Context()), s.KeepsClosed())
	}
	confirm(t, s)
	for key := range held {
		if got, want := string(fieldsOf(s.Now())[key]), string(fieldsOf(s.Chosen())[key]); got != want {
			t.Errorf("after the yes %s reads as %s, want %s", key, got, want)
		}
	}
	if changed, _ := s.TakeLanded(); len(changed) != len(held) {
		t.Errorf("the yes brings %v into force, want all of held", changed)
	}
}

// Only what rests on the effect that waits is held, as after a new version that changed what it trusts alone.
func TestNow_HoldsByTheEffect(t *testing.T) {
	f := newFile(t)
	planted(t, f, loose)
	Open(t.Context(), f, AgentDirs{}, Past{})
	planted(t, f, `{"workspace_trust": "trusted", "additional_directories": ["/srv/a", "/srv/b"], "security_profile": "unrestricted"}`)
	s := Open(t.Context(), f, AgentDirs{}, Past{HasData: true})
	if v := s.Now(); v.May(settingsapi.Trusts) || !v.May(settingsapi.Deletes) || v.SecurityProfile != "guarded" || !v.WorkflowsEnabled || isClosed(s.WhenStarted()) {
		t.Errorf("trusts %v, deletes %v, profile %q, workflows %v; want the trust held alone, and no start", v.May(settingsapi.Trusts), v.May(settingsapi.Deletes), v.SecurityProfile, v.WorkflowsEnabled)
	}
	confirm(t, s)
	if v := s.Now(); !v.May(settingsapi.Trusts) || v.SecurityProfile != "unrestricted" || !isClosed(s.WhenStarted()) {
		t.Errorf("after the yes: trusts %v, profile %q", v.May(settingsapi.Trusts), v.SecurityProfile)
	}
}

// A value that marotte can no longer read is nobody's choice, and neither is the start value in its place.
func TestNow_HoldsWhatDoesNotPass(t *testing.T) {
	for key := range held {
		f := newFile(t)
		plant(t, f, all.Names()[home[key]], `{"`+key+`": {"a": 1}}`)
		s := Open(t.Context(), f, AgentDirs{}, Past{})
		if got, want := string(fieldsOf(s.Now())[key]), string(heldJSON(key)); got != want || !s.Now().Invalid(key) {
			t.Errorf("%s reads as %s, invalid %v; want %s until a person chooses again", key, got, s.Now().Invalid(key), want)
		}
	}
}

func compact(t *testing.T, raw string) string {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func effectsOf(t *testing.T, s *Store, name string) []settingsapi.SectionEffect {
	t.Helper()
	_, a, _ := call(t, s, true, http.MethodGet, "sections", "", "")
	var list []struct {
		Name    string
		Effects []settingsapi.SectionEffect
	}
	if err := json.Unmarshal(a.Sections, &list); err != nil {
		t.Fatal(err)
	}
	for _, sec := range list {
		if sec.Name == name {
			return sec.Effects
		}
	}
	t.Fatalf("no section %q", name)
	return nil
}

// blindFile is a file that can be saved and, while blind, not read.
type blindFile struct {
	openFile
	blind *atomic.Bool
}

var errBlind = errors.New("a made-up fault of the disk")

func (f blindFile) Read(ctx context.Context, fn func(context.Context, *sqlitestore.Tx) error) error {
	if f.blind.Load() {
		return errBlind
	}
	return f.openFile.Read(ctx, fn)
}

func TestStore_HoldsEverythingWhileASaveCannotBeReadBack(t *testing.T) {
	db := newFile(t)
	planted(t, db, loose)
	f := blindFile{openFile: db, blind: new(atomic.Bool)}
	s := open(t.Context(), f, AgentDirs{}, Past{}, 20*time.Millisecond)
	told := make(chan []string, 1)
	s.OnReadAgain(func(_ context.Context, changed []string) { told <- changed })
	if !s.Now().May(settingsapi.Shares) || !s.Now().ContentCollection {
		t.Fatal("a new installation waits")
	}
	_, a, _ := call(t, s, true, http.MethodGet, "app", "", "")
	a.Value["content_collection_enabled"] = false
	whole, _ := json.Marshal(map[string]any{"value": a.Value})
	f.blind.Store(true)
	if status, _, _ := call(t, s, true, http.MethodPut, "app", a.Tag, string(whole)); status < 500 {
		t.Errorf("a save that cannot be read back = %d", status)
	}
	for key := range held {
		if got, want := string(fieldsOf(s.Now())[key]), string(heldJSON(key)); got != want {
			t.Errorf("%s reads as %s, want %s until the settings can be read", key, got, want)
		}
	}
	for _, e := range settingsapi.Effect("").Values() {
		if s.Now().May(settingsapi.Effect(e)) {
			t.Errorf("marotte %s by settings it cannot read", e)
		}
	}
	if _, ok := s.DaysKept(t.Context()); ok || s.Known() || s.Effective().SettingsFault == marotte.SettingsFine {
		t.Error("the settings from before the save count on")
	}
	if _, err := s.Patch(t.Context(), ByPage, patchOf(t, `{"debug_logs": true}`)); !errors.Is(err, errBlind) {
		t.Errorf("Patch = %v, want why it cannot be read", err)
	}

	f.blind.Store(false)
	select {
	case changed := <-told:
		if !slices.Contains(changed, KeySecurityProfile) {
			t.Errorf("told of %v, want all that is in force again", changed)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("marotte does not read the settings again by itself")
	}
	if v := s.Now(); !v.Known() || v.ContentCollection || v.SecurityProfile != "unrestricted" || !v.May(settingsapi.Trusts) {
		t.Errorf("afterwards: known %v, shares %v, profile %q", v.Known(), v.ContentCollection, v.SecurityProfile)
	}
}

// A PATCH that cannot read what is stored finds out that nobody knows it any more.
func TestPatch_HoldsEverythingWhenItCannotReadWhatIsStored(t *testing.T) {
	f := newFile(t)
	planted(t, f, loose)
	s := Open(t.Context(), f, AgentDirs{}, Past{})
	plant(t, f, "chats", `not json`)
	if _, err := s.Patch(t.Context(), ByPage, patchOf(t, `{"debug_logs": true}`)); err == nil {
		t.Error("Patch = nil")
	}
	if v := s.Now(); v.Known() || v.SecurityProfile != "guarded" || s.Effective().SettingsFault != marotte.SettingsUnread {
		t.Errorf("afterwards known %v, profile %q, fault %q", v.Known(), v.SecurityProfile, s.Effective().SettingsFault)
	}
}

// A file that did not open stays shut until a restart, and nobody hears of it again and again.
func TestStore_OfAShutFileSaysItOnce(t *testing.T) {
	s := open(t.Context(), shutFile{}, AgentDirs{}, Past{}, time.Millisecond)
	var events atomic.Int32
	s.OnSave(func(context.Context, marotte.ServerEvent) { events.Add(1) })
	time.Sleep(50 * time.Millisecond)
	if n := events.Load(); n != 0 || s.Effective().SettingsFault != marotte.SettingsShut {
		t.Errorf("%d events in 50 tries, fault %q; want none and shut", n, s.Effective().SettingsFault)
	}
	f := newFile(t)
	undo := storetest.RefuseSaves(t, f.db, errors.New("the disk is full"))
	defer undo()
	s = open(t.Context(), f, AgentDirs{}, Past{}, time.Millisecond)
	s.OnSave(func(context.Context, marotte.ServerEvent) { events.Add(1) })
	time.Sleep(50 * time.Millisecond)
	if n := events.Load(); n != 0 || s.Effective().SettingsFault != marotte.SettingsUnsaved {
		t.Errorf("%d events in 50 tries on a full disk, fault %q; want none and unsaved", n, s.Effective().SettingsFault)
	}
}

// The start after an update has to save that a person is asked. Without it an old yes would count for what is new.
func TestOpen_GoesByNoOldYesWhileItCannotSaveTheQuestion(t *testing.T) {
	f := newFile(t)
	planted(t, f, loose)
	confirm(t, Open(t.Context(), f, AgentDirs{}, Past{HasData: true}))
	undo := storetest.RefuseSaves(t, f.db, errors.New("the disk is full"))
	s := open(t.Context(), f, AgentDirs{}, Past{HasData: true}, 20*time.Millisecond)
	if v := s.Now(); v.Known() || v.May(settingsapi.Deletes) || v.SecurityProfile != "guarded" || isClosed(s.WhenStarted()) {
		t.Errorf("on a full disk: known %v, may delete %v, profile %q", v.Known(), v.May(settingsapi.Deletes), v.SecurityProfile)
	}
	undo()
	for deadline := time.Now().Add(10 * time.Second); !s.Known(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("with room on the disk again marotte does not go on")
		}
	}
	if !s.Effective().Confirmed || !isClosed(s.WhenStarted()) {
		t.Error("the yes from before does not count for the same settings")
	}
}
