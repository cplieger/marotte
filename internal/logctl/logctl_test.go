package logctl

import (
	"log/slog"
	"testing"

	"github.com/cplieger/go/core/slogx/capture"
)

func TestSetDebug_MovesTheLevelOfTheInstalledLogger(t *testing.T) {
	was := slog.Default()
	capture.SwapDefault(t, was) // put back at the end
	Install()
	if slog.Default() == was {
		t.Fatal("Install left the default logger as it was")
	}
	for _, on := range []bool{false, true, true, false, false} {
		if on != Debug() {
			SetDebug(on)
		}
		SetDebug(on)
		if Debug() != on || slog.Default().Enabled(t.Context(), slog.LevelDebug) != on || !slog.Default().Enabled(t.Context(), slog.LevelInfo) {
			t.Errorf("after SetDebug(%v): Debug = %v, the logger takes debug lines %v", on, Debug(), slog.Default().Enabled(t.Context(), slog.LevelDebug))
		}
	}
}

func TestInstall_BeginsAtInfo(t *testing.T) {
	capture.SwapDefault(t, slog.Default())
	SetDebug(true)
	Install()
	if Debug() {
		t.Error("Debug = true right after Install")
	}
}
