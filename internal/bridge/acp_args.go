// Operator-supplied kiro-cli launch flags (MAROTTE_KIRO_ACP_ARGS). marotte emits --agent-engine, the sign-in backend's --auth-method
// and --workspace-trust,
// refuses every flag that conflicts with them, that kiro-cli rejects on v3 or that makes it exit instead of serving,
// and passes -v and future flags.

package bridge

import (
	"log/slog"
	"strings"
)

const (
	flagAgentEngine     = "--agent-engine"
	flagAuthMethod      = "--auth-method"
	flagAuthMethodAlias = "--authMethod"
	flagAgent           = "--agent"
	flagTrustAll        = "--trust-all-tools"
	flagTrustAllShort   = "-a"
	flagTrustTools      = "--trust-tools"
	flagModel           = "--model"
	flagEffort          = "--effort"
	flagLogin           = "--login"
	flagHelp            = "--help"
	flagHelpShort       = "-h"
	flagWorkspaceTrust  = "--workspace-trust"
)

var valueBearing = map[string]bool{
	flagAgentEngine:     true,
	flagAuthMethod:      true,
	flagAuthMethodAlias: true,
	flagAgent:           true,
	flagTrustTools:      true,
	flagModel:           true,
	flagEffort:          true,
	flagWorkspaceTrust:  true,
}

// ParseACPArgs splits an operator-supplied flag string and filters refused flags.
func ParseACPArgs(raw string) []string {
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return nil
	}
	kept := filterACPArgs(fields)
	slog.Info("appending extra kiro-cli acp flags",
		"acp_args_count", len(kept), "refused_count", len(fields)-len(kept))
	return kept
}

// filterACPArgs drops flags owned by marotte's wire and session configuration.
func filterACPArgs(fields []string) []string {
	kept := make([]string, 0, len(fields))
	skipValue := false
	for _, f := range fields {
		if skipValue {
			skipValue = false
			continue
		}
		name, _, hasInlineValue := strings.Cut(f, "=")
		if reason, refused := refuseReason(name); refused {
			slog.Warn("refusing kiro-cli acp flag", "flag", name, "reason", reason)
			skipValue = valueBearing[name] && !hasInlineValue
			continue
		}
		kept = append(kept, f)
	}
	return kept
}

// v3Refused opens every reason for a flag kiro-cli rejects alongside --agent-engine=v3.
const v3Refused = "kiro-cli refuses this alongside --agent-engine=v3 and exits before initialize, so it would stop the agent engine; "

func refuseReason(name string) (reason string, refused bool) {
	switch name {
	case flagAgentEngine:
		return "marotte is v3-only on the wire, and a v1 or v2 engine refuses the sign-in's --auth-method and exits before initialize", true
	case flagAuthMethod, flagAuthMethodAlias:
		return "marotte owns the sign-in, so the backend's declaration sets the auth method", true
	case flagModel, flagEffort:
		return v3Refused + "pick the model and reasoning effort per chat in the composer instead", true
	case flagAgent:
		return v3Refused + "pick the role per chat with the mode pill instead", true
	case flagTrustAll, flagTrustAllShort, flagTrustTools:
		return v3Refused + "tool authorization is kiro-cli's Cedar policy; edit permissions.yaml (Settings → Permissions) instead", true
	case flagLogin:
		return "kiro-cli runs an interactive login and exits instead of starting the agent engine; sign in on the page instead", true
	case flagWorkspaceTrust:
		// buildACPArgs sends it from the setting, and kiro-cli exits on a repeated --workspace-trust.
		return "marotte owns workspace trust; choose it in Settings → General → Agent engine → Workspace trust", true
	case flagHelp, flagHelpShort:
		return "kiro-cli prints its help and exits instead of starting the agent engine", true
	default:
		return "", false
	}
}
