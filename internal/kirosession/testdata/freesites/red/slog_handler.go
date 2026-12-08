package red

import (
	"log/slog"
	"os"
)

func handler(f *os.File) slog.Handler { return slog.NewJSONHandler(f, nil) }
