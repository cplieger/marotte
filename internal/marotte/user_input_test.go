package marotte

import (
	"encoding/json"
	"testing"
)

// KAS reads a dismissed reply as nothing chosen and nothing approved, so it carries no answer text.
func TestUserInputDismissed_IsTheDismissedActionWithNoAnswer(t *testing.T) {
	got, err := json.Marshal(UserInputDismissed())
	if err != nil {
		t.Fatalf("marshal UserInputDismissed() = %v", err)
	}
	if want := `{"action":"dismissed"}`; string(got) != want {
		t.Errorf("UserInputDismissed() = %s, want %s", got, want)
	}
}
