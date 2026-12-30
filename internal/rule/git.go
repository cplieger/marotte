package rule

import (
	"encoding/json"
	"slices"
	"strconv"
	"time"
)

// Account is one account at a git site as the rules read it.
type Account struct {
	// ID is its connection's id, Forge the kind of site and Login who is signed in.
	ID, Forge, Login string
	// SignInAgain says that only a new sign-in revives it.
	SignInAgain bool
}

// Reconnects compares accounts with st's note, the watched ones that had to sign in again at the last look: it answers
// an event for each that has to now and did not then, and moves the note. A trigger just armed has no note, so its first
// look answers none. moved is false when the note stands.
func Reconnects(spec Spec, t Trigger, st *TriggerState, accounts []Account, now time.Time) (events []QueuedEvent, moved bool) {
	var before []string
	first := json.Unmarshal(st.Cursor, &before) != nil || before == nil
	out := []string{}
	for _, a := range accounts {
		if !a.SignInAgain || (t.Git.Connection != "" && t.Git.Connection != a.ID) {
			continue
		}
		out = append(out, a.ID)
		if !first && !slices.Contains(before, a.ID) {
			events = append(events, reconnectEvent(spec, t, a, now))
		}
	}
	if !first && slices.Equal(before, out) {
		return nil, false
	}
	st.Cursor, _ = json.Marshal(out) // a list of strings always marshals
	if len(events) > 0 {
		Evaluated(st, now)
	}
	return events, true
}

func reconnectEvent(spec Spec, t Trigger, a Account, now time.Time) QueuedEvent {
	id := "reconnect:" + t.ID + ":" + a.ID + ":" + strconv.FormatInt(now.UnixMilli(), 10)
	fields := eventBase(spec, id, string(t.Kind), triggerPhrase(t), now, 0)
	fields[fieldForge], fields[fieldConnection], fields[fieldAccount] = a.Forge, a.ID, a.Login
	return QueuedEvent{Stage: StageNew, Trigger: t.ID, EventID: id, Data: ownEvent(fields), SeenAt: now.UnixMilli(), Depth: 1}
}

// Look is what a trigger that watches a git site asks of one, nil for a kind that asks no site.
func (t *Trigger) Look() *GitTrigger {
	if t.Kind == KindPROpened || t.Kind == KindRunConcluded {
		return t.Git
	}
	return nil
}

// Found is what a look at a git site brought one trigger.
type Found struct {
	// Note is the trigger's next Cursor: what the look after this one compares with, nil for a look without one.
	Note json.RawMessage
	// Anew is why this look could not tell what happened since the last one, "" for one that could.
	Anew string
	// Events are what happened since the last look, oldest first.
	Events []QueuedEvent
}

// PROpened is a pull request as its event names it.
type PROpened struct {
	Repo, URL, Title, Author, AuthorKind, SourceBranch, TargetBranch string
	Labels                                                           []string
	Number                                                           int
	Draft                                                            bool
}

// RunConcluded is a run that ended, as its event names it.
type RunConcluded struct {
	Repo, URL, Title, Branch, Workflow, WorkflowName, RunTrigger, HeadSHA string
	Result                                                                RunResult
	ID                                                                    int64
}

// PROpenedEvent is t's event for p, seen by a look at now at a site of the kind forge.
func PROpenedEvent(spec Spec, t Trigger, forge string, p *PROpened, now time.Time) QueuedEvent {
	return gitEvent(spec, t, forge, p.Repo+"#"+strconv.Itoa(p.Number), map[string]any{
		fieldRepo: p.Repo, fieldURL: p.URL, fieldTitle: p.Title, fieldPRNumber: float64(p.Number), fieldAuthor: p.Author,
		fieldAuthorKind: p.AuthorKind, fieldSourceBranch: p.SourceBranch, fieldTargetBranch: p.TargetBranch,
		fieldDraft: p.Draft, fieldLabels: p.Labels,
	}, now)
}

// RunConcludedEvent is t's event for r, seen by a look at now at a site of the kind forge.
func RunConcludedEvent(spec Spec, t Trigger, forge string, r *RunConcluded, now time.Time) QueuedEvent {
	id := strconv.FormatInt(r.ID, 10)
	return gitEvent(spec, t, forge, id, map[string]any{
		fieldRepo: r.Repo, fieldURL: r.URL, fieldTitle: r.Title, fieldBranch: r.Branch, fieldResult: string(r.Result),
		fieldWorkflow: r.Workflow, fieldWorkflowName: r.WorkflowName, fieldRunTrigger: r.RunTrigger, fieldRunID: id,
		fieldHeadSHA: r.HeadSHA,
	}, now)
}

// gitEvent names its event by the time of the look too, since a run that is started again ends again. A field the site
// left empty is left out, so a condition reads it as not set.
func gitEvent(spec Spec, t Trigger, forge, subject string, own map[string]any, now time.Time) QueuedEvent {
	id := string(t.Kind) + ":" + t.ID + ":" + subject + ":" + strconv.FormatInt(now.UnixMilli(), 10)
	fields := eventBase(spec, id, string(t.Kind), triggerPhrase(t), now, 0)
	fields[fieldForge], fields[fieldConnection] = forge, t.Git.Connection
	for name, v := range own {
		if v != "" {
			fields[name] = v
		}
	}
	return QueuedEvent{Stage: StageNew, Trigger: t.ID, EventID: id, Data: ownEvent(fields), SeenAt: now.UnixMilli(), Depth: 1}
}
