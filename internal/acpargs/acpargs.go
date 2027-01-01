// Package acpargs holds which of a person's own flags for `kiro-cli acp` marotte refuses: those it gives itself, those
// kiro-cli rejects on v3 and those that make it exit instead of serving. -v and future flags pass.
package acpargs

import (
	"fmt"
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

// Refused is the first of flags, separated by spaces, that marotte's wire and session configuration own, and why.
func Refused(flags string) error {
	for f := range strings.FieldsSeq(flags) {
		name, _, _ := strings.Cut(f, "=")
		if reason, refused := refuseReason(name); refused {
			return fmt.Errorf("%s cannot be set here: %s", name, reason)
		}
	}
	return nil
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
