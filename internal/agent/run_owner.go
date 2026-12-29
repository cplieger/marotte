package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/cplieger/go/kirocli"
	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/marotte"
)

var (
	// errRunOwnersUnread: no chat was found for the run while one could not be read, which may be its chat.
	errRunOwnersUnread = errors.New("a chat file could not be read, so which chat owns the run is unknown")
	// errRunNoLauncher: nothing names the run's launcher, and the run could be a chat's.
	errRunNoLauncher = errors.New("the run names no launching session")
	// errRunLeasesUnread: the leases could not be read, so the running runs are unknown.
	errRunLeasesUnread = errors.New("the run leases could not be read")
)

// RunOwner answers the chat a run belongs to (command.runOwner). A leased run answers from its lease and the chats; an
// unleased one from its own inspect reply, read by key, and the chats. RunUnknown when kiro-cli answers it does not know
// the run, or with a reply about another run. The error is a read kiro-cli refused or did not answer, a chat that could
// not be read while none was found, or a run that names no launcher.
func (rs *Runs) RunOwner(ctx context.Context, workflowID string) (command.RunOwner, error) {
	l, held := rs.lease(workflowID)
	out := command.RunOwner{Verdict: command.RunOwned, Chat: marotte.ChatID(l.ChatID), Session: l.ParentSessionID}
	if !held {
		r, err := rs.rawInspect(ctx, workflowID)
		if workflowNotFound(err) {
			return command.RunOwner{Verdict: command.RunUnknown}, nil
		}
		if err != nil {
			return command.RunOwner{}, fmt.Errorf("%w: reading the run: %w", errRunHostStart, runReadErr(err))
		}
		var res inspectRunState
		if json.Unmarshal(r.raw, &res) != nil || !res.names(workflowID) {
			return command.RunOwner{Verdict: command.RunUnknown}, nil
		}
		out.Session = res.State.ParentSessionID
	}
	if out.Chat != "" {
		return out, nil
	}
	chatID, complete := rs.chatOfSession(ctx, out.Session)
	_, badSession := kirocli.ParseSessionID(out.Session)
	switch out.Chat = chatID; {
	case chatID != "":
	case !complete:
		return command.RunOwner{}, fmt.Errorf("%w: %w", errRunHostStart, errRunOwnersUnread)
	case badSession != nil:
		return command.RunOwner{}, errRunNoLauncher
	default:
		out.Verdict = command.RunNoChat
	}
	return out, nil
}

// RunsParentedBy answers the runs sessionID launched (command.runOwner): live holds every lease naming it as parent and
// every other run of it that has not ended; all adds those that have. It errors when the leases or the runs could not be
// read.
func (rs *Runs) RunsParentedBy(ctx context.Context, sessionID string) (live, all []string, err error) {
	if unread := rs.leaseStore().Err(); unread != nil {
		return nil, nil, fmt.Errorf("%w: %w", errRunLeasesUnread, unread)
	}
	runs, err := rs.runInventory(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("reading the run inventory: %w", err)
	}
	liveSet, allSet := map[string]struct{}{}, map[string]struct{}{}
	leases := rs.leaseStore().List()
	for i := range leases {
		if leases[i].ParentSessionID == sessionID {
			liveSet[leases[i].WorkflowID] = struct{}{}
		}
	}
	for i := range runs {
		r := &runs[i]
		if r.WorkflowID == "" || r.ParentSessionID != sessionID {
			continue
		}
		allSet[r.WorkflowID] = struct{}{}
		if !marotte.RunStatus(r.Status).Terminal() {
			liveSet[r.WorkflowID] = struct{}{}
		}
	}
	maps.Copy(allSet, liveSet)
	return slices.Sorted(maps.Keys(liveSet)), slices.Sorted(maps.Keys(allSet)), nil
}
