package composition

import (
	"log/slog"
	"os"
	"slices"
	"strings"

	"github.com/cplieger/marotte/internal/marotte"
)

// movedVariables did what a setting does now. Nobody reads their values.
var movedVariables = []marotte.MovedVariable{
	{Name: "VAPID_SUBJECT", Place: "General, Notifications, Contact address"},
	{Name: "MAROTTE_BROWSE_ROOTS", Place: "Permissions, Folders in the file browser"},
	{Name: "MAROTTE_ALLOW_BRIDGE_ENV", Place: "Permissions, Variables that pass through"},
	{Name: "MAROTTE_KIRO_ACP_ARGS", Place: "Permissions, Flags for kiro-cli"},
	{Name: "MAROTTE_TOOL_CATALOG_URL", Place: "Tools, Address of the tool catalog"},
	{Name: "KIRO_API_KEY", Place: "account menu, Use an API key"},
}

// movedStillSet are those of movedVariables that somebody still sets, said once in the log.
func movedStillSet() []marotte.MovedVariable {
	still := slices.Clone(movedVariables)
	still = slices.DeleteFunc(still, func(v marotte.MovedVariable) bool { return os.Getenv(v.Name) == "" })
	if len(still) > 0 {
		names := make([]string, len(still))
		for i, v := range still {
			names[i] = v.Name + " (" + v.Place + ")"
		}
		slog.Warn("config: these environment variables do nothing any more; enter what they said on the page, then remove them",
			"variables", strings.Join(names, "; "))
	}
	return still
}
