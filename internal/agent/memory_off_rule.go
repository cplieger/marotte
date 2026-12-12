package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/policyfile"
)

// memoryOffRule holds Memory Off in every session that reads the user permissions file, kiro-cli in the Shell panel
// included, while the device mode is disabled: KAS keeps the memory mode of a session it decided explicitly through any
// load and offers no session setter for it, but checks context/memory again before every memory write and extraction
// (TestMemoryOffRuleMatchesBundle). Reads and the memory index follow it only in a session built after it landed.
// The rule is the Memory setting's: it is in the file exactly while the mode is Off.
func memoryOffRule() policyfile.Rule {
	return policyfile.Rule{Capability: "context", Match: []string{"memory"}, Effect: policyfile.EffectDeny}
}

// A failed write of memoryOffRule, by direction; the device mode it follows is already stored.
var (
	errMemoryOffRuleMissing = errors.New("the user permissions file could not take the Memory Off rule")
	errMemoryOffRuleStuck   = errors.New("the Memory Off rule could not be taken out of the user permissions file")
)

// holdMemoryOffRule puts memoryOffRule in the user permissions file while the cached device mode is Off and takes it
// out otherwise; with no view read yet it does nothing.
func (st *Settings) holdMemoryOffRule(ctx context.Context) error {
	m := st.DeviceMemory()
	if m == nil {
		return nil
	}
	off := m.Mode == marotte.DeviceMemoryOff
	fail := func(err error) error {
		if off {
			return fmt.Errorf("%w: %w", errMemoryOffRuleMissing, err)
		}
		return fmt.Errorf("%w: %w", errMemoryOffRuleStuck, err)
	}
	home, err := st.kiroHomeDir()
	if err != nil {
		return fail(err)
	}
	path, err := policyfile.PathFor(policyfile.ScopeUser, policyfile.Roots{KiroHome: home})
	if err != nil {
		return fail(err)
	}
	rule := memoryOffRule()
	if err := policyfile.Mutate(ctx, path, func(f *policyfile.File) (bool, error) {
		// Read under the file's lock, so the last of two overlapping holds writes the mode cached last.
		m := st.DeviceMemory()
		if m == nil {
			return false, nil
		}
		if off = m.Mode == marotte.DeviceMemoryOff; off {
			return f.Upsert(&rule)
		}
		return f.Remove(&rule), nil
	}); err != nil {
		return fail(err)
	}
	return nil
}

// followMemoryOffRule is holdMemoryOffRule for a push from KAS, which no request waits on.
func (st *Settings) followMemoryOffRule() {
	if err := st.holdMemoryOffRule(context.Background()); err != nil {
		slog.Warn("the Memory Off rule does not follow the device memory choice; choose it again in Settings to retry",
			"error", logsafe.Field(err.Error()))
	}
}

// onPolicyChanged is _kiro/policy/changed, which also puts back a Memory Off rule taken out of the user file while
// Memory is Off.
func (rt *Runtime) onPolicyChanged(ctx context.Context, chatID marotte.ChatID, msg *marotte.RPCResponse) {
	rt.translator.HandlePolicyChanged(ctx, chatID, msg)
	rt.config.followMemoryOffRule()
}

func writeMemoryOffRuleErr(w http.ResponseWriter, err error) {
	slog.Warn("a Memory change was stored, but its rule in the user permissions file was not", "error", logsafe.Field(err.Error()))
	unreadable := errors.Is(err, policyfile.ErrUnreadable)
	var msg string
	switch {
	case errors.Is(err, errMemoryOffRuleStuck) && unreadable:
		msg = "Memory is changed, but your user permissions file could not be read, so marotte could not take out the " +
			"rule that turns memory off, if the file holds it. Fix that file under Permissions, then choose this option again."
	case errors.Is(err, errMemoryOffRuleStuck):
		msg = "Memory is changed, but marotte could not take the rule that turns memory off out of your user permissions " +
			"file, so new chats get no memory either until it is removed. Remove it under Permissions, or choose this option again."
	case unreadable:
		msg = "Memory is off for new chats, but your user permissions file could not be read, so chats started before " +
			"can still add memories. Fix that file under Permissions, then choose Off again."
	default:
		msg = "Memory is off for new chats, but marotte could not add the rule to your user permissions file that " +
			"stops chats started before from using memory, so they can still add memories. Fix that file under " +
			"Permissions, then choose Off again."
	}
	httpserver.WriteJSONStatus(w, http.StatusConflict, httpreply.ErrorJSONWithCode(msg, "memory_rule_unwritten"))
}
