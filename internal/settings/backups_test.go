package settings

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/cplieger/go/storewire/settingsapi"
)

func TestBackups_TheHourAndTheNumbersTakeAPerson(t *testing.T) {
	f := newFile(t)
	s := Open(t.Context(), f, AgentDirs{}, Past{})
	want := func(when string, hour, nightly, byHand int) {
		t.Helper()
		if h, n, b := s.Backups(t.Context()); h != hour || n != nightly || b != byHand {
			t.Errorf("%s = %d, %d, %d; want %d, %d, %d", when, h, n, b, hour, nightly, byHand)
		}
	}
	put := func(page bool, value string) (int, string) {
		t.Helper()
		status, _, body := call(t, s, page, http.MethodPut, "backups", tagOf(t, s, "backups"), `{"value": `+value+`}`)
		return status, body
	}
	want("at the start", 2, 2, 2)
	if status, body := put(false, `{"hour": 4, "nightly": 5, "by_hand": 3, "by_key": 0}`); status != http.StatusForbidden {
		t.Errorf("a program = %d %s, want 403", status, body)
	}
	if status, body := put(true, `{"hour": 4, "nightly": 5, "by_hand": 3, "by_key": 0}`); status != http.StatusOK {
		t.Fatalf("a person = %d %s", status, body)
	}
	want("more of them", 4, 5, 3)
	if e := s.Effective(); e.BackupHour != 4 || e.BackupsNightly != 5 || e.BackupsByHand != 3 {
		t.Errorf("GET /api/settings = %d, %d, %d", e.BackupHour, e.BackupsNightly, e.BackupsByHand)
	}
	if status, _ := put(true, `{"hour": 24, "nightly": 5, "by_hand": 3, "by_key": 0}`); status < 400 {
		t.Errorf("hour 24 = %d", status)
	}

	s.CountsBackups(func(_ context.Context, kind string, keep int) (settingsapi.Loss, error) {
		return settingsapi.Loss{Count: 100*len(kind) + keep}, nil
	})
	const fewer = `{"hour": 4, "nightly": 1, "by_hand": 3, "by_key": 0}`
	if _, _, body := call(t, s, true, http.MethodPost, "backups/check", "", `{"value": `+fewer+`}`); !strings.Contains(body, `"count":701`) || strings.Contains(body, `"by_hand"`) {
		t.Errorf("the check of fewer nights = %s, want what goes of them alone", body)
	}
	if status, body := put(true, fewer); status != http.StatusOK {
		t.Fatalf("fewer = %d %s", status, body)
	}
	want("in the day after fewer", 4, AllBackups, AllBackups)
	if _, days := s.DaysKept(t.Context()); days {
		t.Error("chats go by age in the day to think again")
	}
	f.run(t, "delete from settingsapi_shorter")
	want("a day later", 4, 1, 3)
	if n, err := BackupsByHand(t.Context(), f); n != 3 || err != nil {
		t.Errorf("for the command = %d (%v), want 3", n, err)
	}

	mustPatch(t, s, `{"nightly_backup": false}`)
	want("switched off", 4, 0, 3)
	f.run(t, `update settings_sections set body = replace(body, '"by_hand":3', '"by_hand":-3') where name = 'backups'`)
	s = Open(t.Context(), f, AgentDirs{}, Past{})
	want("with a number that does not pass", 4, 0, AllBackups)
}

func TestBackups_NoneGoesBeforeTheConfirmation(t *testing.T) {
	f := newFile(t)
	s := Open(t.Context(), f, AgentDirs{}, Past{HasData: true})
	if h, nightly, byHand := s.Backups(t.Context()); h != 2 || nightly != 0 || byHand != AllBackups {
		t.Errorf("= %d, %d, %d; want none at night and none to go", h, nightly, byHand)
	}
	if n, err := BackupsByHand(t.Context(), f); n != AllBackups || err != nil {
		t.Errorf("for the command = %d (%v), want that none goes", n, err)
	}
}
