package agent

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/translate"
)

// observedOpsCap bounds the operations hookTriggers remembers a trigger for: a replay restores a recent lost card,
// and an older one's trigger stays unknown.
const observedOpsCap = 4096

// hookTriggers maps each KAS hook id to its canonical trigger, for the translator's hook cards. It holds the
// workspace list (_kiro/hooks/list, replaced on each list) and each session's projection of the current engine
// generation (_kiro/hooks/didChange, replaced per session, since only a projection names an agent profile's hooks and
// two sessions can define one profile slot differently). A frame's hookId, a list entry's id and a projection entry's
// id are all the KAS registry hook's id. observed is the trigger each live operation was named under, the only one a
// replay of that operation can trust: a slot's definition can change after it ran.
type hookTriggers struct {
	ctx      context.Context
	list     func(context.Context) ([]kasHook, error)
	spawn    func(func()) bool
	listed   map[string]string
	sessions map[string]map[string]string
	observed map[string]string
	// observedOrder is observed's keys oldest first, for observedOpsCap.
	observedOrder []string
	mu            sync.Mutex
	// fresh: the last list ran after the last change, so a miss is a hook no list names and lists nothing.
	fresh bool
	// listedOnce: a list has succeeded, so a later failure leaves a map worth keeping.
	listedOnce bool
	listing    bool
	again      bool
}

// newHookTriggers lists through list on goroutines spawn starts; ctx bounds every list.
func newHookTriggers(ctx context.Context, list func(context.Context) ([]kasHook, error), spawn func(func()) bool) *hookTriggers {
	return &hookTriggers{
		ctx: ctx, list: list, spawn: spawn,
		listed: map[string]string{}, sessions: map[string]map[string]string{}, observed: map[string]string{},
	}
}

// HookTrigger names a live operation's trigger from its session's projection, else the workspace list, and remembers
// it for the operation's replay. It never waits: a miss since the last change starts one list.
func (c *hookTriggers) HookTrigger(op translate.HookOperation) (string, bool) {
	c.mu.Lock()
	trigger, ok := c.sessions[op.SessionID][op.HookID]
	if !ok {
		trigger, ok = c.listed[op.HookID]
	}
	if ok && op.OperationID != "" {
		c.observeLocked(op.OperationID, trigger)
	}
	stale := !ok && !c.fresh
	c.mu.Unlock()
	if stale {
		c.refresh()
	}
	return trigger, ok
}

// ObservedHookTrigger is the trigger a live operation was named under, false for one this process did not name.
func (c *hookTriggers) ObservedHookTrigger(operationID string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	trigger, ok := c.observed[operationID]
	return trigger, ok
}

func (c *hookTriggers) observeLocked(operationID, trigger string) {
	if _, seen := c.observed[operationID]; !seen {
		if len(c.observedOrder) == observedOpsCap {
			delete(c.observed, c.observedOrder[0])
			c.observedOrder = c.observedOrder[1:]
		}
		c.observedOrder = append(c.observedOrder, operationID)
	}
	c.observed[operationID] = trigger
}

// changed applies a _kiro/hooks/didChange: its projection becomes its session's, and the workspace list is read again.
func (c *hookTriggers) changed(params json.RawMessage) {
	var p struct {
		SessionID string    `json:"sessionId"`
		Hooks     []kasHook `json:"hooks"`
	}
	if len(params) > 0 && json.Unmarshal(params, &p) == nil && p.SessionID != "" {
		projected := map[string]string{}
		addTriggers(projected, p.Hooks)
		c.mu.Lock()
		c.sessions[p.SessionID] = projected
		c.mu.Unlock()
	}
	c.stale()
}

// newGeneration drops every session's projection: a new engine sends its own as each session opens on it.
func (c *hookTriggers) newGeneration() {
	c.mu.Lock()
	c.sessions = map[string]map[string]string{}
	c.mu.Unlock()
}

// stale marks the list out of date and reads it again: a new engine, or a hook file changed.
func (c *hookTriggers) stale() {
	c.mu.Lock()
	c.fresh = false
	c.mu.Unlock()
	c.refresh()
}

// refresh lists once at a time; a call during a list makes that list run again when it ends.
func (c *hookTriggers) refresh() {
	c.mu.Lock()
	if c.listing {
		c.again = true
		c.mu.Unlock()
		return
	}
	c.listing = true
	c.mu.Unlock()
	if !c.spawn(c.runLists) {
		c.mu.Lock()
		c.listing = false
		c.mu.Unlock()
	}
}

func (c *hookTriggers) runLists() {
	for {
		hooks, err := c.list(c.ctx)
		c.mu.Lock()
		if err == nil {
			c.listed = map[string]string{}
			addTriggers(c.listed, hooks)
			c.listedOnce = true
		}
		// A failure after a good list counts as fresh, or every hook frame would list again; the next change retries.
		// Before one, the map is empty and the next miss retries.
		c.fresh = err == nil || c.listedOnce
		kept := c.listedOnce
		rerun := c.again
		c.again = false
		c.listing = rerun
		c.mu.Unlock()
		switch {
		case err == nil:
		case kept:
			slog.Warn("hooks: the hook list failed; hook cards keep the last known triggers until the next change "+
				"(engine ready or a hook change)", "error", err)
		default:
			slog.Warn("hooks: the hook list failed; the next hook frame lists again", "error", err)
		}
		if !rerun {
			return
		}
	}
}

func addTriggers(into map[string]string, hooks []kasHook) {
	for i := range hooks {
		if trigger, ok := marotte.CanonicalHookTrigger(hooks[i].Meta.Trigger); ok && hooks[i].ID != "" {
			into[hooks[i].ID] = trigger
		}
	}
}
