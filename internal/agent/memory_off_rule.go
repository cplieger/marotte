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
// load and offers no session setter for it, but checks context/memory before every memory read and write
// (TestMemoryOffRuleMatchesBundle). The rule is the Memory setting's: it is in the file exactly while the mode is Off.
func memoryOffRule() policyfile.Rule {
	return policyfile.Rule{Capability: "context", Match: []string{"memory"}, Effect: policyfile.EffectDeny}
}

// errMemoryOffRule is a failed write of memoryOffRule; the device mode it follows is already stored.
var errMemoryOffRule = errors.New("the user permissions file could not hold the Memory Off rule")

// holdMemoryOffRule puts memoryOffRule in the user permissions file while the cached device mode is Off and takes it
// out otherwise; with no view read yet it does nothing.
func (st *Settings) holdMemoryOffRule(ctx context.Context) error {
	m := st.DeviceMemory()
	if m == nil {
		return nil
	}
	home, err := st.kiroHomeDir()
	if err != nil {
		return fmt.Errorf("%w: %w", errMemoryOffRule, err)
	}
	path, err := policyfile.PathFor(policyfile.ScopeUser, policyfile.Roots{KiroHome: home})
	if err != nil {
		return fmt.Errorf("%w: %w", errMemoryOffRule, err)
	}
	off, rule := m.Mode == marotte.DeviceMemoryOff, memoryOffRule()
	if err := policyfile.Mutate(ctx, path, func(f *policyfile.File) (bool, error) {
		if off {
			return f.Upsert(&rule)
		}
		return f.Remove(&rule), nil
	}); err != nil {
		return fmt.Errorf("%w: %w", errMemoryOffRule, err)
	}
	return nil
}

// followMemoryOffRule is holdMemoryOffRule for a view KAS pushed, which no request waits on.
func (st *Settings) followMemoryOffRule() {
	if err := st.holdMemoryOffRule(context.Background()); err != nil {
		slog.Warn("the Memory Off rule does not follow the device memory choice; choose it again in Settings to retry",
			"error", logsafe.Field(err.Error()))
	}
}

func writeMemoryOffRuleErr(w http.ResponseWriter, err error) {
	slog.Warn("a Memory change was stored, but its rule in the user permissions file was not", "error", logsafe.Field(err.Error()))
	msg := "Memory is changed for new chats, but marotte could not update the rule in your user permissions file " +
		"that stops open chats using memory. Fix that file under Permissions, then choose this option again."
	if errors.Is(err, policyfile.ErrUnreadable) {
		msg = "Memory is changed for new chats, but your user permissions file could not be read, so open chats may " +
			"still use memory. Fix that file under Permissions, then choose this option again."
	}
	httpserver.WriteJSONStatus(w, http.StatusConflict, httpreply.ErrorJSONWithCode(msg, "memory_rule_unwritten"))
}
