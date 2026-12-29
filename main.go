// Marotte for Kiro: ACP-based web interface for kiro-cli.
//
// One kiro-cli agent engine hosts every chat's session; browsers on the same chat share it.
// The server is the source of truth; the browser projects its state via SSE + GET /api/chats.
package main

import (
	"context"
	_ "embed"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"

	"github.com/cplieger/marotte/internal/agentshell"
	"github.com/cplieger/marotte/internal/composition"
	"github.com/cplieger/marotte/internal/forges"
	"github.com/cplieger/marotte/internal/kasnode"
	"github.com/cplieger/marotte/internal/workspace"
	"github.com/cplieger/toolbelt/v3"
	"github.com/cplieger/web-terminal-engine/v6/osc52copy"
)

// requiredToolsList is the required-tools.txt the image build verifies the baked catalog
// against, embedded so every runtime catalog refresh applies the same gate.
//
//go:embed required-tools.txt
var requiredToolsList string

func main() {
	os.Exit(runMain())
}

// runMain is the startup sequence, split from main so deferred shutdown runs (os.Exit skips defers).
func runMain() int {
	// Started through the image's xclip link, this binary is the clipboard tool kiro-cli calls, and must log nothing.
	if slices.Contains(osc52copy.Names(), filepath.Base(os.Args[0])) {
		return osc52copy.Main(os.Args[0], os.Args[1:], osc52copy.Streams{Stdin: os.Stdin, Stderr: os.Stderr})
	}
	// As the agent's shell this process is replaced by bash, and its output belongs to the command.
	if agentshell.Invoked(os.Args[0]) {
		err := agentshell.Exec(os.Args)
		fmt.Fprintf(os.Stderr, "marotte: cannot start the agent shell: %v\n", err)
		return 127
	}
	// As the agent server's node launcher this process is replaced by node, and writes nothing on the way but the line
	// the engine reads (kasnode.ParseFallback).
	if _, ok := os.LookupEnv(kasnode.LaunchVar); ok {
		err := kasnode.Exec(os.Environ(), os.Args, os.Stderr)
		fmt.Fprintf(os.Stderr, "marotte: cannot start the agent engine's node: %v\n", err)
		return 127
	}
	// Ahead of ConfigFromEnv, whose warnings reach stderr: git shows a helper's stderr to the user.
	if len(os.Args) > 1 && os.Args[1] == forges.HelperCommand {
		return forges.RunCredentialHelper(context.Background(), os.Args[2:], os.Stdin, os.Stdout, os.Stderr)
	}
	if len(os.Args) > 1 && os.Args[1] == composition.PathsCommand {
		return composition.RunPaths(os.Stdout, os.Stderr)
	}
	if len(os.Args) > 1 && os.Args[1] == composition.HealthCommand {
		return composition.RunHealth(os.Stderr)
	}
	if len(os.Args) > 1 && os.Args[1] == composition.StoreCommand {
		return composition.RunStore(context.Background(), os.Args[2:], os.Stdout, os.Stderr)
	}
	cfg := composition.ConfigFromEnv()
	if err := composition.DropListenerEnv(); err != nil {
		slog.Warn("config: children may inherit the listener settings", "error", err)
	}
	cfg.ToolCatalogRequire = toolbelt.ParseRequireList(requiredToolsList)

	workspace.SetKiroHomeResolver(func() string {
		home, err := os.UserHomeDir()
		if err != nil {
			return ".kiro"
		}
		dir, _ := workspace.ResolveKiroHome(os.Getenv("KIRO_HOME"), home)
		return dir
	})

	app, err := composition.Build(context.Background(), &cfg, appStatic())
	if err != nil {
		slog.Error("build", "error", err)
		return 1
	}
	defer app.Shutdown()
	if err := app.Run(); err != nil {
		return 1
	}
	return 0
}
