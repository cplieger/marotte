// Command api-codegen writes internal/calls/openapi.json, the description of marotte's calls: the running server hands
// it out, and "marotte calls" reads it.
//
// Run: go run ./cmd/api-codegen   (from the marotte repo root)
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/cplieger/marotte/internal/calls"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "api-codegen: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	list, err := calls.New(calls.Core{}, calls.ProgramGuard(context.Background()), slog.New(slog.DiscardHandler))
	if err != nil {
		return err
	}
	description, _, err := list.Generate()
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join("internal", "calls", "openapi.json"), description, 0o600)
}
