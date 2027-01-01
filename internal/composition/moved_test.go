package composition

import (
	"strings"
	"testing"
)

func TestMovedStillSet_NamesEachWithItsPlaceAndNeverItsValue(t *testing.T) {
	for _, v := range movedVariables {
		t.Setenv(v.Name, "")
	}
	logs := captureDefaultLogger(t)
	if got := movedStillSet(); len(got) != 0 || logs.String() != "" {
		t.Fatalf("with none set: %v, logs %q; want silence", got, logs)
	}
	t.Setenv("KIRO_API_KEY", marker)
	t.Setenv("VAPID_SUBJECT", marker)
	got := movedStillSet()
	if len(got) != 2 || got[0].Name != "VAPID_SUBJECT" || got[1].Name != "KIRO_API_KEY" {
		t.Errorf("movedStillSet = %v, want the two that are set", got)
	}
	for _, want := range []string{"VAPID_SUBJECT (General, Notifications, Contact address)", "KIRO_API_KEY (account menu, Use an API key)"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("logs = %q, want %q", logs, want)
		}
	}
	if strings.Contains(logs.String(), marker) {
		t.Error("the log holds a value")
	}
}
