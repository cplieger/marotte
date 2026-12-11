package agent

import (
	"context"
	"slices"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/runlease"
)

// chatHoldsLiveRun reports whether any of leases belongs to a run chatID launched, asked before
// a push claims a turn's work is finished. Presence over marotte's own leases: no KAS round
// trip. Bounded() is not consulted: it reads false for a parked or restored run, exactly the
// case the push must not call over. An empty ChatID or chatID matches nothing.
func chatHoldsLiveRun(leases []runlease.Lease, chatID marotte.ChatID) bool {
	return len(chatLiveRuns(leases, chatID)) > 0
}

// chatLiveRuns is the workflow ids of the leases chatID launched, the runs its close names.
func chatLiveRuns(leases []runlease.Lease, chatID marotte.ChatID) []string {
	if chatID == "" {
		return nil
	}
	var ids []string
	for i := range leases {
		if leases[i].ChatID != "" && marotte.ChatID(leases[i].ChatID) == chatID {
			ids = append(ids, leases[i].WorkflowID)
		}
	}
	return ids
}

// sessionHoldsLiveRun reports whether a lease keeps acpSessionID, chatID's session: one launched from it (launchedFrom),
// or one of chatID's that has not recorded its launching session yet, which may be this one; a new session would cut
// that run off.
func sessionHoldsLiveRun(leases []runlease.Lease, chatID marotte.ChatID, acpSessionID string) bool {
	return chatID != "" && slices.ContainsFunc(leases, func(l runlease.Lease) bool {
		return launchedFrom(&l, chatID, acpSessionID) || (marotte.ChatID(l.ChatID) == chatID && l.ParentSessionID == "")
	})
}

// launchedFrom reports whether l is a run chatID launched from acpSessionID. A lease the engine lane granted names no
// chat, so its launching session alone attributes it.
func launchedFrom(l *runlease.Lease, chatID marotte.ChatID, acpSessionID string) bool {
	return acpSessionID != "" && l.ParentSessionID == acpSessionID && (l.ChatID == "" || marotte.ChatID(l.ChatID) == chatID)
}

// sessionLeased is sessionHoldsLiveRun over the run leases.
func (rs *Runs) sessionLeased(chatID marotte.ChatID, acpSessionID string) bool {
	return sessionHoldsLiveRun(rs.leaseStore().List(), chatID, acpSessionID)
}

// inventoryNames reports whether the run inventory (runInventory) names a run not yet terminal launched from
// acpSessionID, as a run whose lease a restart lost is named; an error is an inventory that could not be read.
func (rs *Runs) inventoryNames(ctx context.Context, acpSessionID string) (bool, error) {
	runs, err := rs.runInventory(ctx)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(runs, func(r kasWorkflowRun) bool {
		return r.ParentSessionID == acpSessionID && !marotte.RunStatus(r.Status).Terminal()
	}), nil
}

// returnSession is the earlier session chatID goes back to: the one id in prior that a lease of chatID names as its
// launching session. It answers "" while current launched a live run (sessionHoldsLiveRun), or when no prior id or
// several qualify, since a chat can hold only one session and KAS lets only the launching session drive a run.
func returnSession(leases []runlease.Lease, chatID marotte.ChatID, current string, prior []string) string {
	if chatID == "" || (current != "" && sessionHoldsLiveRun(leases, chatID, current)) {
		return ""
	}
	back := ""
	for _, id := range prior {
		if id == "" || id == current || id == back {
			continue
		}
		if !slices.ContainsFunc(leases, func(l runlease.Lease) bool { return launchedFrom(&l, chatID, id) }) {
			continue
		}
		if back != "" {
			return ""
		}
		back = id
	}
	return back
}
