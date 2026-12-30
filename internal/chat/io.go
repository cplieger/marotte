package chat

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/cplieger/go/core/filesafe"
	"github.com/cplieger/go/core/pathinside"
)

// OpenRegularNoFollow, not os.Open: open(2) on a FIFO blocks with no deadline (go1.27.0), and the agent's
// shell can write this directory, so one mkfifo wedges every reader.
func openChatFile(path string) (*os.File, error) {
	// For CodeQL's go/path-injection analyzer, which does not follow ValidChatID across packages. It runs on the cleaned
	// value, so the traversal test cannot fire.
	clean := filepath.Clean(path)
	if !filepath.IsAbs(clean) || pathinside.HasDotDot(clean) {
		return nil, fmt.Errorf("chat file: rejected unsafe path %q", path)
	}
	f, _, err := filesafe.OpenRegularNoFollow(clean)
	return f, err
}
