// Command wire-codegen generates the TypeScript interfaces, validating decoders, SSE
// event decoders and property-test arbitraries in static-src/wire/ from the Go wire
// types, and the Values methods of the enums (enum_values.gen.go). The contract lives in internal/wirespec.
//
// Run: go run ./cmd/wire-codegen   (from the marotte repo root)
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/cplieger/go/wiregen/v3"
	"github.com/cplieger/marotte/internal/wirespec"
)

func main() {
	os.Exit(run())
}

// run returns the exit code so the deferred cancel runs on every path. The context is a
// signal context because loading packages runs `go` as a subprocess that can fetch for
// minutes; an interrupt must cancel it so the staged output is cleaned up.
func run() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	changed, err := wirespec.WriteValues(ctx)
	if err == nil && changed {
		// The old lists are compiled into this program.
		again := exec.CommandContext(ctx, "go", "run", "./cmd/wire-codegen")
		again.Stdout, again.Stderr = os.Stdout, os.Stderr
		if again.Run() != nil {
			return 1
		}
		return 0
	}
	outDir := filepath.Join("static-src", "wire")
	if err == nil {
		err = generate(ctx, outDir)
	}
	if err != nil {
		// Name the signal so a cancelled run does not read as a broken registry.
		if errors.Is(err, context.Canceled) {
			fmt.Fprintln(os.Stderr, "wire-codegen: interrupted")
			return 130
		}
		fmt.Fprintf(os.Stderr, "wire-codegen: %v\n", err)
		return 1
	}
	fmt.Println("wire-codegen: generated " + outDir + "/{types,decoders,events,validators,arbitraries}.gen.ts")
	return 0
}

func generate(ctx context.Context, outDir string) error {
	return wirespec.Registry().Generate(ctx,
		wiregen.WithTSDir(outDir),
		// The property test iterates ARBITRARY_BY_TYPE, so a new wire type needs an arbitrary.
		wiregen.WithArbitraries(true),
	)
}
