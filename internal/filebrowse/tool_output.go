package filebrowse

import (
	"io/fs"
	"regexp"
	"strings"

	"github.com/cplieger/go/kirocli"
)

// toolOutputName is KAS's writeToolOutput file name: the tool id with every byte
// outside [A-Za-z0-9_-] replaced, a dash, and the first 8 hex digits of a UUID.
var toolOutputName = regexp.MustCompile(`^[A-Za-z0-9_-]+-[0-9a-f]{8}\.txt$`)

// AllowToolOutputs grants read-only access to the large tool outputs KAS offloads
// under sessionsDir (`<KiroHome>/sessions`) where the mount policy refuses them, as
// the /config/home deny-list does. Only `<bucket>/sess_*/tool-outputs/<tool>-<8hex>.txt`
// is readable there; nothing is writable, deletable or listable.
func (h *Handler) AllowToolOutputs(sessionsDir string) {
	h.allowRead(sessionsDir, readOnlyToolOutput, toolOutputRel)
}

func toolOutputRel(rel string) bool {
	parts := strings.Split(rel, "/")
	if len(parts) != 4 {
		return false
	}
	_, err := kirocli.ParseSessionID(parts[1])
	return err == nil &&
		parts[0] != "" && !strings.HasPrefix(parts[0], ".") &&
		parts[2] == "tool-outputs" &&
		toolOutputName.MatchString(parts[3])
}
