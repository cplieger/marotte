package marotte

import "testing"

// KAS hands the model only an answered reply with text; any other reply reads to it as a yes.
func TestUserInputNonAnswers_AreAnsweredWithText(t *testing.T) {
	for name, got := range map[string]UserInputResult{
		"skipped":    UserInputSkipped(),
		"unanswered": UserInputUnanswered(),
	} {
		t.Run(name, func(t *testing.T) {
			if got.Action != UserInputActionAnswered || got.Answer == "" {
				t.Errorf("reply = %+v, want action %q with a non-empty answer", got, UserInputActionAnswered)
			}
			if !IsUserInputNonAnswer(got.Answer) {
				t.Errorf("IsUserInputNonAnswer(%q) = false, want true", got.Answer)
			}
		})
	}
	if UserInputSkippedAnswer == UserInputUnansweredAnswer {
		t.Error("the skipped and unanswered texts are equal, want the model told which happened")
	}
	for _, typed := range []string{"yes", "", UserInputAnswer("Use Postgres").Answer} {
		if IsUserInputNonAnswer(typed) {
			t.Errorf("IsUserInputNonAnswer(%q) = true, want false for a real answer", typed)
		}
	}
}
