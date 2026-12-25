package composition

import (
	"context"
	"log/slog"
	"os"

	"github.com/cplieger/go/envx/v3"
	"github.com/cplieger/marotte/internal/agent"
	"github.com/cplieger/marotte/internal/calls"
	"github.com/cplieger/marotte/internal/chat"
)

// RunCalls is "marotte calls" and "marotte call": it asks the marotte that runs with the same config folder and returns
// the exit code.
func RunCalls(ctx context.Context, args []string) int {
	return calls.Run(ctx, resolveBootPaths(envx.Source{Lookup: os.LookupEnv}).configDir, args)
}

// startCalls answers the calls on marotte's socket. The page needs none of it, so a folder that takes no socket is
// logged and marotte runs on.
func startCalls(ctx context.Context, configDir string, h *agent.Runtime, chats *chat.Store) (stop func(), err error) {
	life, end := context.WithCancel(ctx)
	list, err := calls.New(calls.Core{Chats: chats, Commands: h}, calls.ProgramGuard(life), slog.Default())
	if err != nil {
		end()
		return nil, err
	}
	stopServing := runBackground(life, "calls", func(ctx context.Context) {
		if err := calls.Serve(ctx, configDir, h.AdmitUnlessDraining(list.Bare()), slog.Default()); err != nil {
			slog.Error("programs cannot use marotte's calls", "error", err)
		}
	})
	return func() {
		list.Stop()
		stopServing()
		end()
	}, nil
}
