// Package logctl owns the process-wide slog handler so the debug_logs setting
// flips the level at runtime: SetDebug moves a shared slog.LevelVar the handler of Install reads at log time.
package logctl

import (
	"log/slog"

	"github.com/cplieger/go/core/slogx"
	"github.com/cplieger/go/httpclient/v2"
	"github.com/cplieger/marotte/internal/obs"
)

// Pre-initialized so no exported call can nil-deref before Install (FuzzSetDebug trips that
// directly); a pre-Install Set lands on this throwaway, and Install swaps in slogx's.
var levelVar = new(slog.LevelVar)

// Install wires the shared LevelVar into slog's default logger, at Info, and counts each line at ERROR; call once at
// startup, before any slog call that matters.
func Install() {
	levelVar, _ = slogx.Setup(slogx.Options{Format: slogx.Text, Cause: httpclient.CauseWord, Errors: obs.ErrorLogged})
}

// Debug reports whether the active log level is debug.
func Debug() bool { return levelVar.Level() <= slog.LevelDebug }

// SetDebug flips the active log level at runtime.
func SetDebug(on bool) {
	if on {
		levelVar.Set(slog.LevelDebug)
	} else {
		levelVar.Set(slog.LevelInfo)
	}
}
