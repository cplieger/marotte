package forges

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/cplieger/go/core/systembin"
)

// scrubCleartext has git take host's sign-ins out of ~/.git-credentials: one left there keeps answering git. git takes the
// lock its own helper takes, so no other change of that file is lost.
func scrubCleartext(ctx context.Context, host string) {
	for _, scheme := range []string{"https", "http"} {
		if err := eraseStored(ctx, scheme, host); err != nil {
			slog.Warn("forges: git-credentials scrub failed", "host", host, "error", err)
		}
	}
}

func eraseStored(ctx context.Context, scheme, host string) error {
	ctx, cancel := context.WithTimeout(ctx, gitConfigBudget)
	defer cancel()
	cmd, err := systembin.Command(ctx, "git", "credential-store", "erase")
	if err != nil {
		return err
	}
	cmd.Stdin = strings.NewReader("protocol=" + scheme + "\nhost=" + host + "\n\n")
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git credential-store erase: %w", err)
	}
	return nil
}
