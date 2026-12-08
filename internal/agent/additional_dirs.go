package agent

import (
	"context"
	"log/slog"
	"path/filepath"

	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/settings"
	"github.com/cplieger/marotte/internal/workspace"
)

func (lt *lifetime) agentDirs() settings.AgentDirs {
	return settings.AgentDirs{Workspace: lt.workDir, Config: lt.configDir}
}

// grantedDirs is the additional directories agents may reach at this moment, read per call so a
// removal revokes access at once.
func (lt *lifetime) grantedDirs(ctx context.Context) []string {
	granted, _, _ := lt.agentDirs().Granted(ctx)
	return granted
}

// inWorkspaceRoot reports whether the absolute path p sits under workDir or a granted directory, the roots a session
// sends KAS as its workspace.
func (lt *lifetime) inWorkspaceRoot(ctx context.Context, p string) bool {
	if !filepath.IsAbs(p) {
		return false
	}
	for _, root := range append([]string{lt.workDir}, lt.grantedDirs(ctx)...) {
		if rel, err := filepath.Rel(root, p); err == nil && filepath.IsLocal(rel) {
			return true
		}
	}
	return false
}

// sessionDirs is the directories a session door grants from entries, the stored list, logging each it does not grant.
// unreadable grants nothing: no readable config.json since boot, or a stored list that does not decode.
func (lt *lifetime) sessionDirs(entries []string, unreadable bool) []string {
	if unreadable {
		slog.Warn("additional directories not granted to agents: config unreadable", "key", settings.KeyAdditionalDirectories)
		return nil
	}
	granted, refused := lt.agentDirs().Assess(entries)
	for i, entry := range entries {
		if reason, ok := refused[entry]; ok {
			slog.Warn("additional directory not granted to agents", "key", settings.KeyAdditionalDirectories,
				"entry", i+1, "error", logsafe.Field(reason))
		}
	}
	return granted
}

// resolveCwd is a shell command's working directory: p resolved into the workspace or a granted
// additional directory, symlinks followed. A verdict only, since the kernel resolves the path
// again at chdir.
func (lt *lifetime) resolveCwd(ctx context.Context, p string) (string, error) {
	root, rel, err := workspace.ConfineAnyAbs(append([]string{lt.workDir}, lt.grantedDirs(ctx)...), p)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, rel), nil
}
