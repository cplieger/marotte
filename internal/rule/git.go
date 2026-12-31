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
	if t.Kind == KindForgeReconnect {
		return nil
	}
	return t.Git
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

// GitItem is a pull request or an issue as its event names it. Label is the one it got, "" for one that opened.
type GitItem struct {
	// Changed is its last change.
	Changed                                                                 time.Time
	Repo, URL, Title, Author, AuthorKind, SourceBranch, TargetBranch, Label string
	Labels                                                                  []string
	// RepoID is the site's number for Repo, which stays when it gets another name.
	RepoID int64
	Number int
	Draft  bool
}

// RunConcluded is a run that ended, as its event names it.
type RunConcluded struct {
	Repo, URL, Title, Branch, Workflow, WorkflowName, RunTrigger, HeadSHA string
	// Attempt is when the run was last started.
	Attempt time.Time
	Result  RunResult
	ID      int64
}

// ReleasePublished is a release that came out, as its event names it. Made is the time that tells it from another one with
// its tag.
type ReleasePublished struct {
	Made                 time.Time
	Repo, URL, Tag, Name string
	Prerelease           bool
}

// ItemEvent is t's event for the pull request or issue p, seen by a look at now at a site of the kind forge.
func ItemEvent(spec Spec, t Trigger, forge string, p *GitItem, now time.Time) QueuedEvent {
	subject := strconv.FormatInt(p.RepoID, 10) + "#" + strconv.Itoa(p.Number)
	if p.Label != "" {
		// It can get the label more than once.
		subject += ":" + strconv.FormatInt(p.Changed.Unix(), 10)
	}
	fields := map[string]any{
		fieldRepo: p.Repo, fieldURL: p.URL, fieldTitle: p.Title, fieldAuthor: p.Author, fieldAuthorKind: p.AuthorKind,
		fieldLabel: p.Label, fieldLabels: p.Labels,
	}
	if t.Kind == KindIssueOpened || t.Kind == KindIssueLabeled {
		fields[fieldIssueNumber] = float64(p.Number)
	} else {
		fields[fieldPRNumber], fields[fieldDraft] = float64(p.Number), p.Draft
		fields[fieldSourceBranch], fields[fieldTargetBranch] = p.SourceBranch, p.TargetBranch
	}
	return gitEvent(spec, t, forge, subject, fields, now)
}

// ReleaseEvent is t's event for r, seen by a look at now at a site of the kind forge.
func ReleaseEvent(spec Spec, t Trigger, forge string, r *ReleasePublished, now time.Time) QueuedEvent {
	// A nightly build comes out again and again under one tag.
	return gitEvent(spec, t, forge, r.Tag+":"+strconv.FormatInt(r.Made.Unix(), 10), map[string]any{
		fieldRepo: r.Repo, fieldURL: r.URL, fieldTag: r.Tag, fieldName: r.Name, fieldPrerelease: r.Prerelease,
	}, now)
}

// RunConcludedEvent is t's event for r, seen by a look at now at a site of the kind forge.
func RunConcludedEvent(spec Spec, t Trigger, forge string, r *RunConcluded, now time.Time) QueuedEvent {
	id := strconv.FormatInt(r.ID, 10)
	return gitEvent(spec, t, forge, id+":"+strconv.FormatInt(r.Attempt.Unix(), 10), map[string]any{
		fieldRepo: r.Repo, fieldURL: r.URL, fieldTitle: r.Title, fieldBranch: r.Branch, fieldResult: string(r.Result),
		fieldWorkflow: r.Workflow, fieldWorkflowName: r.WorkflowName, fieldRunTrigger: r.RunTrigger, fieldRunID: id,
		fieldHeadSHA: r.HeadSHA,
	}, now)
}

// gitEvent names its event by subject, the same at every look. A field the site left empty is left out, so a condition
// reads it as not set.
func gitEvent(spec Spec, t Trigger, forge, subject string, own map[string]any, now time.Time) QueuedEvent {
	id := string(t.Kind) + ":" + t.ID + ":" + subject
	fields := eventBase(spec, id, string(t.Kind), triggerPhrase(t), now, 0)
	fields[fieldForge], fields[fieldConnection] = forge, t.Git.Connection
	for name, v := range own {
		if v != "" {
			fields[name] = v
		}
	}
	return QueuedEvent{Stage: StageNew, Trigger: t.ID, EventID: id, Data: ownEvent(fields), SeenAt: now.UnixMilli(), Depth: 1}
}
