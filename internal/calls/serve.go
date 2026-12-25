package calls

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"

	"github.com/cplieger/go/process/command"
)

// socketIn is the socket the running marotte answers its commands on, in a folder of its own that marotte's user alone
// can enter.
func socketIn(configDir string) string { return filepath.Join(configDir, "run", "marotte.sock") }

// Serve answers the calls on the socket until ctx ends. h must be behind ProgramGuard: the agents run as the same user.
func Serve(ctx context.Context, configDir string, h http.Handler, log *slog.Logger) error {
	return command.ServeFor(ctx, socketIn(configDir), os.Geteuid(), h, log)
}

// IsCommand reports whether the program was started as one of Run's commands.
func IsCommand(args []string) bool {
	return len(args) > 0 && (args[0] == "calls" || args[0] == "call")
}

// Run is "marotte calls" and "marotte call": it asks the running marotte and returns the exit code.
func Run(ctx context.Context, configDir string, args []string) int {
	return command.Run(ctx, command.Env{
		In: os.Stdin, Out: os.Stdout, Err: os.Stderr, Socket: socketIn(configDir), Describe: description,
	}, args)
}
