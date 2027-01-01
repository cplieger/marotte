package notice

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/cplieger/marotte/internal/marotte"
)

func TestBuilders_titleIsTheTabAndBodyIsPhraseThenDetail(t *testing.T) {
	chat := ChatTarget("c1", "Fix the login bug")
	run := RunTarget("wf1", "nightly · scheduled")
	ruleCaller := &marotte.Caller{Kind: marotte.CallerKindRule, Label: "Weekly questions", Rule: "r1", Event: "e1", Depth: 1}
	tests := []struct {
		name string
		got  marotte.NotificationPayload
		want marotte.NotificationPayload
	}{
		{"turn finished with focus", TurnFinished(chat, "Refactored the auth handler"), marotte.NotificationPayload{
			PushSubject: marotte.ChatSubject("c1"), Kind: marotte.PushKindAgentFinished,
			Title: "Fix the login bug", Body: "Response complete · Refactored the auth handler",
		}},
		{"turn finished without focus", TurnFinished(chat, "  "), marotte.NotificationPayload{
			PushSubject: marotte.ChatSubject("c1"), Kind: marotte.PushKindAgentFinished,
			Title: "Fix the login bug", Body: "Response complete",
		}},
		{"turn failed", TurnFailed(chat, "The model refused the request."), marotte.NotificationPayload{
			PushSubject: marotte.ChatSubject("c1"), Kind: marotte.PushKindAgentFinished,
			Title: "Fix the login bug", Body: "Turn failed · The model refused the request.",
		}},
		{"a rule's turn finished with focus", RuleTurnFinished(chat, ruleCaller, "Asked the review queue"), marotte.NotificationPayload{
			PushSubject: marotte.ChatSubject("c1"), Kind: marotte.PushKindBotRule,
			Title: "Fix the login bug", Body: "Response complete · Rule: Weekly questions · Asked the review queue",
		}},
		{"an agent started a Bot", BotStarted(BotTarget("c1", chat.Name), "Plan\nthe week"), marotte.NotificationPayload{
			PushSubject: marotte.BotSetupSubject("c1"), Kind: marotte.PushKindBotSetup,
			Title: "Fix the login bug", Body: "An agent in \u201cPlan the week\u201d started this Bot",
		}},
		{"an agent changed one thing", BotChanged(BotTarget("c1", chat.Name), "Plan", []string{"goal"}), marotte.NotificationPayload{
			PushSubject: marotte.BotSetupSubject("c1"), Kind: marotte.PushKindBotSetup,
			Title: "Fix the login bug", Body: "An agent in \u201cPlan\u201d changed its goal",
		}},
		{"a rule's turn finished without focus", RuleTurnFinished(chat, ruleCaller, " "), marotte.NotificationPayload{
			PushSubject: marotte.ChatSubject("c1"), Kind: marotte.PushKindBotRule,
			Title: "Fix the login bug", Body: "Response complete · Rule: Weekly questions",
		}},
		{"the wake after a rule's run finished with focus", RuleTurnFinished(chat, nil, "Read the run's result"), marotte.NotificationPayload{
			PushSubject: marotte.ChatSubject("c1"), Kind: marotte.PushKindBotRule,
			Title: "Fix the login bug", Body: "Response complete · Read the run's result",
		}},
		{"the wake after a rule's run finished without focus", RuleTurnFinished(chat, nil, ""), marotte.NotificationPayload{
			PushSubject: marotte.ChatSubject("c1"), Kind: marotte.PushKindBotRule,
			Title: "Fix the login bug", Body: "Response complete",
		}},
		{"a rule's prompt not delivered", RuleNotDelivered(chat, "Weekly questions", errors.New("the chat is starting")), marotte.NotificationPayload{
			PushSubject: marotte.ChatSubject("c1"), Kind: marotte.PushKindAgentFinished,
			Title: "Fix the login bug", Body: "Rule could not run · Weekly questions: the chat is starting",
		}},
		{"tool permission", Permission(chat, "", "rm -rf build", 0), marotte.NotificationPayload{
			PushSubject: marotte.ChatSubject("c1"), Kind: marotte.PushKindPermission,
			Title: "Fix the login bug", Body: "Permission required · rm -rf build",
		}},
		{"turn approval of one file", Permission(chat, "", "ignored", 1), marotte.NotificationPayload{
			PushSubject: marotte.ChatSubject("c1"), Kind: marotte.PushKindPermission,
			Title: "Fix the login bug", Body: "Permission required · Review 1 changed file",
		}},
		{"turn approval of several files", Permission(chat, "", "", 3), marotte.NotificationPayload{
			PushSubject: marotte.ChatSubject("c1"), Kind: marotte.PushKindPermission,
			Title: "Fix the login bug", Body: "Permission required · Review 3 changed files",
		}},
		{"step permission", Permission(run, "builder", "git push", 0), marotte.NotificationPayload{
			PushSubject: marotte.RunSubject("wf1"), Kind: marotte.PushKindPermission,
			Title: "nightly · scheduled", Body: "Permission required · builder: git push",
		}},
		{"chat question", Question(chat, "", "Which branch?"), marotte.NotificationPayload{
			PushSubject: marotte.ChatSubject("c1"), Kind: marotte.PushKindPermission,
			Title: "Fix the login bug", Body: "Input required · Which branch?",
		}},
		{"step question with no text", Question(run, "reviewer", ""), marotte.NotificationPayload{
			PushSubject: marotte.RunSubject("wf1"), Kind: marotte.PushKindPermission,
			Title: "nightly · scheduled", Body: "Input required · reviewer",
		}},
		{"auto-resume stopped on throttling", AutoResumeStopped(run, true), marotte.NotificationPayload{
			PushSubject: marotte.RunSubject("wf1"), Kind: marotte.PushKindRunOutcome,
			Title: "nightly · scheduled", Body: "Workflow paused · marotte stopped resuming it after repeated model throttling",
		}},
		{"auto-resume stopped on another cause", AutoResumeStopped(run, false), marotte.NotificationPayload{
			PushSubject: marotte.RunSubject("wf1"), Kind: marotte.PushKindRunOutcome,
			Title: "nightly · scheduled", Body: "Workflow paused · marotte stopped resuming it after repeated pauses",
		}},
		{"a step that ended on an empty model turn", StepEmptyAnswer(run, "wf1:seat-b"), marotte.NotificationPayload{
			PushSubject: marotte.RunSubject("wf1"), Kind: marotte.PushKindRunOutcome,
			Title: "nightly · scheduled", Body: "Step failed · wf1:seat-b: ended with an empty model turn and no completion signal",
		}},
		{"sign-in failing", SignInFailing(), marotte.NotificationPayload{
			Kind: marotte.PushKindSignIn, Title: "Kiro sign-in",
			Body: "Kiro sign-in is failing · the Kiro sign-in service is unreachable",
		}},
		{"sign-in ended", SignInEnded(), marotte.NotificationPayload{
			Kind: marotte.PushKindSignIn, Title: "Kiro sign-in", Body: "Kiro sign-in ended · sign in to Kiro to continue",
		}},
		{"API key refused", SignInKeyRefused(), marotte.NotificationPayload{
			Kind: marotte.PushKindSignIn, Title: "Kiro sign-in",
			Body: "Kiro sign-in ended · Kiro refused the KIRO_API_KEY marotte signs in with. Replace the key in marotte's environment, then restart marotte",
		}},
		{"pr flip", PRStatus(marotte.PRSubject("github:github.com", "r1", 7), "acme/web", 7, "Add login", true), marotte.NotificationPayload{
			PushSubject: marotte.PRSubject("github:github.com", "r1", 7), Kind: marotte.PushKindPRStatus,
			Title: "acme/web #7", Body: "Checks passed · Add login",
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if !reflect.DeepEqual(tc.got, tc.want) {
				t.Errorf("got %+v, want %+v", tc.got, tc.want)
			}
		})
	}
}

func TestTargets_unnamedTabsReadAsTheirDefaultLabels(t *testing.T) {
	if got := ChatTarget("c1", "").Name; got != marotte.DefaultChatName {
		t.Errorf("ChatTarget(c1, \"\").Name = %q, want %q", got, marotte.DefaultChatName)
	}
	for _, tc := range []struct{ id, want string }{
		{"wf_0123456789abcdef", "wf_01234567"},
		{"wf1", "wf1"},
		{"", fallbackRunName},
	} {
		if got := RunTarget(tc.id, " ").Name; got != tc.want {
			t.Errorf("RunTarget(%q, \" \").Name = %q, want %q", tc.id, got, tc.want)
		}
	}
}

func TestRunEnded(t *testing.T) {
	run := RunTarget("wf1", "deploy")
	tests := []struct {
		name         string
		status       marotte.RunStatus
		parent, stop string
		wantBody     string
		wantOK       bool
	}{
		{name: "completed, its chat unnamed", status: marotte.RunStatusCompleted, wantBody: "Workflow completed", wantOK: true},
		{name: "completed from a chat", status: marotte.RunStatusCompleted, parent: "Ship it", wantBody: "Workflow completed · from Ship it", wantOK: true},
		{name: "failed", status: marotte.RunStatusFailed, wantBody: "Workflow failed", wantOK: true},
		{name: "aborted with a stop reason", status: marotte.RunStatusAborted, parent: "Ship it", stop: "operator stop", wantBody: "Workflow aborted · operator stop", wantOK: true},
		{name: "cancelled", status: marotte.RunStatusCancelled, wantBody: "Workflow cancelled", wantOK: true},
		{name: "paused", status: marotte.RunStatusPaused, parent: "Ship it"},
		{name: "running", status: marotte.RunStatusRunning},
		{name: "an unknown status", status: "exploded"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			n, ok := RunEnded(run, tc.status, tc.parent, tc.stop)
			if ok != tc.wantOK {
				t.Fatalf("RunEnded(%q, parent %q) ok = %v, want %v", tc.status, tc.parent, ok, tc.wantOK)
			}
			if !ok {
				return
			}
			if n.Body != tc.wantBody || n.Title != "deploy" || n.Kind != marotte.PushKindRunOutcome || n.PushSubject != marotte.RunSubject("wf1") {
				t.Errorf("RunEnded(%q) = %+v, want body %q under run wf1", tc.status, n, tc.wantBody)
			}
		})
	}
}

func TestAskSubject_aStepAskIsTheRuns(t *testing.T) {
	tests := []struct {
		chatID marotte.ChatID
		runID  string
		want   marotte.PushSubject
	}{
		{"c1", "", marotte.ChatSubject("c1")},
		{"c1", "wf1", marotte.RunSubject("wf1")},
	}
	for _, tc := range tests {
		if got := AskSubject(tc.chatID, tc.runID); got != tc.want {
			t.Errorf("AskSubject(%q, %q) = %+v, want %+v", tc.chatID, tc.runID, got, tc.want)
		}
	}
}

func TestBuild_boundsAndSanitizesEveryField(t *testing.T) {
	long := strings.Repeat("é", 300)
	n := Question(ChatTarget("c1", long), "", "line one\n\n  line\u202etwo\t"+long)
	if c := utf8.RuneCountInString(n.Title); c != titleRunes || !strings.HasSuffix(n.Title, ellipsis) {
		t.Errorf("title = %d runes %q, want %d ending in %q", c, n.Title, titleRunes, ellipsis)
	}
	if c := utf8.RuneCountInString(n.Body); c > bodyRunes || !strings.HasSuffix(n.Body, ellipsis) {
		t.Errorf("body = %d runes, want at most %d ending in %q", c, bodyRunes, ellipsis)
	}
	if !strings.HasPrefix(n.Body, "Input required · line one line two ") {
		t.Errorf("body = %q, want one line with whitespace collapsed and the bidi control gone", n.Body)
	}
}

func TestBuild_aDetailThatSanitizesToNothingLeavesNoSeparator(t *testing.T) {
	if got := Question(ChatTarget("c1", "x"), "", "\u202e\n\t").Body; got != "Input required" {
		t.Errorf("Question body = %q, want %q", got, "Input required")
	}
}

// A cut never leaves part of one sign: the title drops a sign that would not fit whole.
func TestTitle_ACutKeepsEverySignWhole(t *testing.T) {
	for _, tc := range []struct{ name, sign string }{
		{"a family joined from three", "\U0001F468\u200d\U0001F469\u200d\U0001F467"},
		{"a flag", "\U0001F1EB\U0001F1F7"},
		{"a region's flag", "\U0001F3F4\U000E0067\U000E0062\U000E0065\U000E006E\U000E0067\U000E007F"},
		{"a skin tone", "\U0001F44D\U0001F3FD"},
		{"a variation selector", "\u2764\ufe0f"},
		{"a combining mark", "e\u0301"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inSign := utf8.RuneCountInString(tc.sign)
			for before := titleRunes - 1 - inSign; before < titleRunes; before++ {
				lead := strings.Repeat("a", before)
				want := lead + ellipsis
				if before+inSign <= titleRunes-1 {
					want = lead + tc.sign + ellipsis
				}
				got := TurnFinished(ChatTarget("c1", lead+tc.sign+strings.Repeat("b", titleRunes)), "").Title
				if got != want {
					t.Errorf("title with the sign after %d letters = %+q, want %+q", before, got, want)
				}
			}
		})
	}
}

// Flags in a row pair from the first, so a cut between two of them parts none.
func TestTitle_ACutBetweenTwoFlagsKeepsTheFirst(t *testing.T) {
	const flag = "\U0001F1EB\U0001F1F7"
	lead := strings.Repeat("a", titleRunes-1-2*2)
	got := TurnFinished(ChatTarget("c1", lead+strings.Repeat(flag, 4)), "").Title
	if want := lead + flag + flag + ellipsis; got != want {
		t.Errorf("title = %+q, want %+q", got, want)
	}
}
