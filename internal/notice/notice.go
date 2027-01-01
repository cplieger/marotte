// Package notice owns every notification's words, kind and subject, for the Web Push and the
// in-page notification alike. The title is the name of the tab a click opens; the body is
// kiro-cli's own phrase for what happened, then a short detail.
package notice

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/cplieger/go/core/textsafe"
	"github.com/cplieger/marotte/internal/marotte"
)

// kiro-cli's own notification phrases (its OSC 9 text and its workflow transcript rows), so
// marotte and web-terminal-kiro say the same thing about the same event.
const (
	phraseResponseComplete   = "Response complete"
	phrasePermissionRequired = "Permission required"
	phraseInputRequired      = "Input required"
	phraseTurnFailed         = "Turn failed"
	phraseChecksPassed       = "Checks passed"
	phraseChecksFailed       = "Checks failed"
)

// Rune bounds: a tray shows one title line and two to four body lines.
const (
	titleRunes  = 60
	detailRunes = 120
	bodyRunes   = 160
)

const (
	separator = " · "
	ellipsis  = "…"
	// fallbackRunName names a run with neither a label nor an id.
	fallbackRunName = "Workflow run"
	// shortIDRunes is `wf_` plus eight characters, the client's `runLabelText` fallback, so a
	// notification and the card or tab a click opens name an unlabelled run alike.
	shortIDRunes = 11
)

// Target is the tab a notification's click opens, and that tab's name.
type Target struct {
	Name    string
	Subject marotte.PushSubject
}

// ChatTarget is one chat's tab; an unnamed chat reads as the tab strip's default name.
func ChatTarget(chatID marotte.ChatID, name string) Target {
	if strings.TrimSpace(name) == "" {
		name = marotte.DefaultChatName
	}
	return Target{Subject: marotte.ChatSubject(chatID), Name: name}
}

// BotTarget is one Bot's tab, for what an agent did to its setup.
func BotTarget(chatID marotte.ChatID, name string) Target {
	return Target{Subject: marotte.BotSetupSubject(chatID), Name: name}
}

// RunTarget is one workflow run's tab; an unlabelled run reads as its id's short form.
func RunTarget(workflowID, label string) Target {
	if strings.TrimSpace(label) == "" {
		label = shortRunID(workflowID)
	}
	return Target{Subject: marotte.RunSubject(workflowID), Name: label}
}

func shortRunID(workflowID string) string {
	if workflowID == "" {
		return fallbackRunName
	}
	if utf8.RuneCountInString(workflowID) <= shortIDRunes {
		return workflowID
	}
	return string([]rune(workflowID)[:shortIDRunes])
}

// AskSubject is the subject an ask's notification is shown and retracted under: its run's when a step asks, else its
// chat's. The client's askTarget draws the same line, so a settled ask retracts the tag it was shown under.
func AskSubject(chatID marotte.ChatID, runID string) marotte.PushSubject {
	if runID != "" {
		return marotte.RunSubject(runID)
	}
	return marotte.ChatSubject(chatID)
}

// AskKey is the NotificationPayload.Ask of a chat ask's notification, from its ask id: the one its retraction names.
func AskKey(requestID int64) string {
	return strconv.FormatInt(requestID, 10)
}

// TurnFinished is a chat turn that ended cleanly; focus is the agent's own description of
// what it was doing.
func TurnFinished(t Target, focus string) marotte.NotificationPayload {
	return build(marotte.PushKindAgentFinished, t, phraseResponseComplete, focus)
}

// RuleTurnFinished is an automatic Bot turn that ended cleanly: a rule's prompt, or the wake after a run one
// launched. from is the turn's caller, named only when it is a rule's (a wake turn has none); focus is the agent's
// own description of what it was doing, and a blank focus is dropped.
func RuleTurnFinished(t Target, from *marotte.Caller, focus string) marotte.NotificationPayload {
	var parts []string
	if from != nil && from.Kind == marotte.CallerKindRule {
		parts = append(parts, from.SentBy())
	}
	if strings.TrimSpace(focus) != "" {
		parts = append(parts, focus)
	}
	return build(marotte.PushKindBotRule, t, phraseResponseComplete, strings.Join(parts, separator))
}

// BotStarted is a Bot that the agent of the chat named chat started.
func BotStarted(t Target, chat string) marotte.NotificationPayload {
	return build(marotte.PushKindBotSetup, t, byAgent(chat)+" started this Bot", "")
}

// BotChanged is a running Bot whose setup that agent changed; fields are the parts it changed, in words.
func BotChanged(t Target, chat string, fields []string) marotte.NotificationPayload {
	what := strings.Join(fields, ", ")
	if last := len(fields) - 1; last > 0 {
		what = strings.Join(fields[:last], ", ") + " and " + fields[last]
	}
	return build(marotte.PushKindBotSetup, t, byAgent(chat)+" changed its "+what, "")
}

func byAgent(chat string) string {
	return "An agent in \u201c" + clip(chat, titleRunes) + "\u201d"
}

// RuleNotDelivered is a Bot's rule whose prompt could not be handed to its chat after every try, with the last
// refusal. It notifies under agent_finished: nobody watches an automatic prompt.
func RuleNotDelivered(t Target, ruleName string, cause error) marotte.NotificationPayload {
	return build(marotte.PushKindAgentFinished, t, "Rule could not run", stepped(ruleName, cause.Error()))
}

// TurnFailed is a chat turn that ended broken, with the reason its card shows.
func TurnFailed(t Target, reason string) marotte.NotificationPayload {
	return build(marotte.PushKindAgentFinished, t, phraseTurnFailed, reason)
}

// Permission is a tool permission ask. files > 0 marks a turn approval, which names its
// changed files rather than a tool. step names the asking workflow step, "" for a chat's ask.
func Permission(t Target, step, toolTitle string, files int) marotte.NotificationPayload {
	detail := toolTitle
	if files > 0 {
		detail = "Review " + strconv.Itoa(files) + " changed file"
		if files != 1 {
			detail += "s"
		}
	}
	return build(marotte.PushKindPermission, t, phrasePermissionRequired, stepped(step, detail))
}

// Question is an ask for a person's words: a `_kiro/userInput` question, an MCP elicitation's
// message, or a workflow step's question.
func Question(t Target, step, question string) marotte.NotificationPayload {
	return build(marotte.PushKindPermission, t, phraseInputRequired, stepped(step, question))
}

// RunEnded is a run's `run_complete`. parent names the chat that launched it, "" while
// that could not be named. stopReason is KAS's `finalState.stopReason`. False means no
// notification: a run that still goes on or is paused, since a step's own ask notifies as a
// Question and kiro-cli tells the launching agent of every other pause.
func RunEnded(t Target, status marotte.RunStatus, parent, stopReason string) (marotte.NotificationPayload, bool) {
	var phrase, detail string
	switch status {
	case marotte.RunStatusCompleted:
		phrase = "Workflow completed"
	case marotte.RunStatusFailed:
		phrase, detail = "Workflow failed", stopReason
	case marotte.RunStatusAborted:
		phrase, detail = "Workflow aborted", stopReason
	case marotte.RunStatusCancelled:
		phrase, detail = "Workflow cancelled", stopReason
	default:
		return marotte.NotificationPayload{}, false
	}
	if detail == "" && parent != "" {
		detail = "from " + parent
	}
	return build(marotte.PushKindRunOutcome, t, phrase, detail), true
}

// AutoResumeStopped is marotte giving up resuming a paused run on its own after it kept pausing again soon after each
// resume; throttled names a model throttle, the cause a person can wait out, as the run view does.
func AutoResumeStopped(t Target, throttled bool) marotte.NotificationPayload {
	cause := "pauses"
	if throttled {
		cause = "model throttling"
	}
	return build(marotte.PushKindRunOutcome, t, "Workflow paused", "marotte stopped resuming it after repeated "+cause)
}

// StepSilent is a chat-launched run whose open step turn has sent nothing for an hour; the run keeps running.
func StepSilent(t Target) marotte.NotificationPayload {
	return build(marotte.PushKindRunOutcome, t, "No activity for 1 hour", "a step is still running")
}

// StepEmptyAnswer is a run's step that KAS counted completed after it ended with an empty model turn and no
// completion signal; step is its path.
func StepEmptyAnswer(t Target, step string) marotte.NotificationPayload {
	return build(marotte.PushKindRunOutcome, t, "Step failed", stepped(step, "ended with an empty model turn and no completion signal"))
}

// PRStatus is a pull request's CI verdict settling green or red.
func PRStatus(subject marotte.PushSubject, repo string, number int, prTitle string, passed bool) marotte.NotificationPayload {
	phrase := phraseChecksFailed
	if passed {
		phrase = phraseChecksPassed
	}
	t := Target{Subject: subject, Name: repo + " #" + strconv.Itoa(number)}
	return build(marotte.PushKindPRStatus, t, phrase, prTitle)
}

// stepped prefixes a run ask's detail with the step that asks; a bare step stands alone.
func stepped(step, detail string) string {
	step, detail = clip(step, detailRunes), clip(detail, detailRunes)
	switch {
	case step == "":
		return detail
	case detail == "":
		return step
	}
	return step + ": " + detail
}

func build(kind marotte.PushKind, t Target, phrase, detail string) marotte.NotificationPayload {
	body := phrase
	if d := clip(detail, detailRunes); d != "" {
		body = clip(phrase+separator+d, bodyRunes)
	}
	return marotte.NotificationPayload{
		PushSubject: t.Subject,
		Kind:        kind,
		Title:       clip(t.Name, titleRunes),
		Body:        body,
	}
}

// clip makes s one sanitized line of at most n runes, whitespace runs collapsed, a cut
// ending in the ellipsis and never inside one sign (an emoji sequence, a flag, a letter with its marks).
func clip(s string, n int) string {
	s = strings.Join(strings.Fields(textsafe.SanitizeSingleLine(s)), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	cut := n - 1
	for cut > 0 && splitsSign(r, cut) {
		cut--
	}
	return strings.TrimSpace(string(r[:cut])) + ellipsis
}

// splitsSign reports whether a cut before r[i] parts what a reader sees as one sign.
func splitsSign(r []rune, i int) bool {
	const joiner = '\u200d'
	if r[i] == joiner || r[i-1] == joiner || unicode.Is(unicode.M, r[i]) ||
		r[i] >= '\U0001F3FB' && r[i] <= '\U0001F3FF' || // skin tones
		r[i] >= '\U000E0020' && r[i] <= '\U000E007F' { // the tags of a region's flag
		return true
	}
	// A flag is a pair of regional indicators, so an odd number of them before the cut parts one.
	halves := 0
	for halves < i && isFlagHalf(r[i-1-halves]) {
		halves++
	}
	return isFlagHalf(r[i]) && halves%2 == 1
}

func isFlagHalf(r rune) bool { return r >= '\U0001F1E6' && r <= '\U0001F1FF' }

// signInTarget is the workspace: a sign-in problem belongs to no one tab.
var signInTarget = Target{Name: "Kiro sign-in"}

// SignInFailing is the Kiro sign-in failing for longer than marotte's grace: no renewal is usable.
func SignInFailing() marotte.NotificationPayload {
	return build(marotte.PushKindSignIn, signInTarget, "Kiro sign-in is failing", marotte.SignInUnreachableCause)
}

// SignInKeyRefused is Kiro refusing the KIRO_API_KEY the engine signs in with.
func SignInKeyRefused() marotte.NotificationPayload {
	return build(marotte.PushKindSignIn, signInTarget, "Kiro sign-in ended",
		marotte.SignInAPIKeyCause+". "+marotte.SignInAPIKeyRemedy)
}

// SignInEnded is the Kiro sign-in ending without a sign-out.
func SignInEnded() marotte.NotificationPayload {
	return build(marotte.PushKindSignIn, signInTarget, "Kiro sign-in ended", marotte.SignInRequiredCause+" to continue")
}
